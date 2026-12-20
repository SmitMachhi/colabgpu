// cmd_exec.go runs remote GPU commands with workspace sync, checkpoint pull, and budget protection.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/SmitMachhi/colabgpu/internal/auth"
	"github.com/SmitMachhi/colabgpu/internal/catalog"
	"github.com/SmitMachhi/colabgpu/internal/colab"
	"github.com/SmitMachhi/colabgpu/internal/pqc"
)

type remoteExitError struct{ code int }

func (e remoteExitError) Error() string {
	return fmt.Sprintf("remote command exited with status %d", e.code)
}

type envList []string

func (e *envList) String() string     { return strings.Join(*e, ",") }
func (e *envList) Set(v string) error { *e = append(*e, v); return nil }

func cmdExec(ctx context.Context, args []string, in io.Reader, out, errOut io.Writer) error {
	opts, specs, dryRun, jsonMode, err := parseExecArgs(args)
	if err != nil {
		return err
	}
	if dryRun {
		if len(specs) > 1 {
			return writeFleetDryRun(specs, opts, jsonMode, out)
		}
		return writeExecDryRun(opts, jsonMode, out)
	}
	if len(specs) > 1 {
		if opts.rtName != "" || opts.rport > 0 {
			return errors.New("--runtime and --port only support single-GPU exec")
		}
		return executeFleetJob(ctx, opts, specs, in, errOut)
	}
	return executeRemoteJob(ctx, opts, out, errOut)
}

func parseExecArgs(args []string) (execJobOpts, []string, bool, bool, error) {
	flagArgs, cmdArgs := splitAtDoubleDash(args)
	fs := flag.NewFlagSet("exec", flag.ContinueOnError)
	vFlags := map[string]bool{"g": true, "gpu": true, "n": true, "workers": true, "sync": true, "pull": true, "max-cu": true, "port": true, "runtime": true, "e": true, "oauth-config": true, "project": true}
	gpu := fs.String("g", "auto", "GPU spec (e.g. A100, rtx6000, 2xrtx6000,1xA100, or auto)")
	gpuLong := fs.String("gpu", "", "Alias for -g")
	workers := fs.Int("n", 1, "Run cmd concurrently across N fresh GPUs (1..8)")
	workersLong := fs.Int("workers", 0, "Alias for -n")
	syncDir := fs.String("sync", "", "Sync local directory to /content/work before run")
	pullSpec := fs.String("pull", "", "Mirror remote checkpoints/outputs to local dir (e.g. ./out or /tmp/run:./out)")
	maxCU := fs.Float64("max-cu", 0, "Auto-stop gracefully when CU spent reaches limit (polled every 60s)")
	rport := fs.Int("port", 0, "Forward remote GPU port to PQC HTTPS localhost")
	rtName := fs.String("runtime", "", "Reuse specific active Colab runtime name")
	oauthPath := fs.String("oauth-config", "", "Path to OAuth Desktop JSON")
	project := fs.String("project", "", "Google Cloud quota project ID")
	keep := fs.Bool("keep", false, "Keep Colab GPU warm after job exits")
	wait := fs.Bool("wait", false, "Retry every 30s when Colab GPUs are at capacity")
	forceNew := fs.Bool("new", false, "Provision a fresh GPU instead of reusing a warm runtime")
	jsonMode := fs.Bool("json", false, "JSON output for --dry-run")
	dryRun := fs.Bool("dry-run", false, "Print resolved execution plan")
	var envs envList
	fs.Var(&envs, "e", "Set remote env var KEY=VAL or forward local KEY")
	if err := fs.Parse(reorderBeforePositional(flagArgs, vFlags)); err != nil {
		return execJobOpts{}, nil, false, false, err
	}
	if len(cmdArgs) == 0 {
		cmdArgs = fs.Args()
	}
	cmdStr := shellJoinArgs(cmdArgs)
	if cmdStr == "" {
		return execJobOpts{}, nil, false, false, errors.New("usage: colabgpu exec [-g GPU] [-n N] [--new] [--sync .] [--pull ./out] [--max-cu N] -- <cmd>")
	}
	n := *workers
	if *workersLong > 0 {
		n = *workersLong
	}
	gpuMode := firstNonEmpty(*gpuLong, *gpu)
	specs, err := parseGPUSpec(gpuMode, n)
	if err != nil {
		return execJobOpts{}, nil, false, false, err
	}
	rawMode := specs[0]
	if len(specs) > 1 {
		rawMode = gpuMode
	}
	opts := execJobOpts{rawMode, cmdStr, *syncDir, *pullSpec, *rtName, *oauthPath, *project, *maxCU, *rport, *keep, *wait, *forceNew, parseEnvPairs(envs), 0}
	return opts, specs, *dryRun, *jsonMode, nil
}

type execJobOpts struct {
	gpuMode, cmdStr, syncDir, pullSpec, rtName, oauthPath, project string
	maxCU                                                          float64
	rport                                                          int
	keep, wait, forceNew                                           bool
	env                                                            map[string]string
	retryWait                                                      time.Duration
}

func executeRemoteJob(ctx context.Context, o execJobOpts, out, errOut io.Writer) error {
	cr, ag, cancelFwd, err := prepareExecAgent(ctx, o, errOut)
	if err != nil {
		return err
	}
	defer teardownCompute(cr, o.keep, errOut)
	if cancelFwd != nil {
		defer cancelFwd()
	}
	rPath, lDst := parsePullSpec(o.pullSpec, "/content/work")
	cw := newCockpitWriter(errOut, cr.rate)
	jobCtx, cancelJob := context.WithCancel(ctx)
	defer cancelJob()
	jobID := colab.NewJobID()
	stopWatch := startInterruptWatcher(ctx, cr, ag, jobID, o.maxCU, cw, cancelJob)
	defer stopWatch()
	stopKA := colab.StartKeepAlive(jobCtx, cr.cl, cr.rt, colab.DefaultKeepAliveInterval)
	defer stopKA()
	finalPull := runExecPullLoop(jobCtx, ag, cr.cl, cr.rt, rPath, lDst, 2*time.Minute, cw)

	fmt.Fprintf(cw, "  \x1b[2mRunning on %s (%s):\x1b[0m %s\n", catalog.ChipDisplayName(cr.gpu), cr.shape, o.cmdStr)
	env := workerEnv(o.env, 0, 1, "w1", cr.gpu, cr.rt.Name)
	rc, runErr := ag.Run(jobCtx, colab.ExecRequest{ID: jobID, Cmd: o.cmdStr, CWD: "/content/work", Env: env}, cw.Wrap(out), cw, cw.UpdateGPU)
	cw.Clear()
	finalPull()
	if runErr != nil {
		return runErr
	}
	if rc != 0 {
		return remoteExitError{code: rc}
	}
	return nil
}

func prepareExecAgent(ctx context.Context, o execJobOpts, errOut io.Writer) (computeRuntime, *colab.ExecAgent, context.CancelFunc, error) {
	cr, err := acquireComputeRuntime(ctx, computeOpts{o.gpuMode, o.rtName, o.oauthPath, o.project, "exec", o.wait, o.forceNew}, errOut)
	if err != nil {
		return computeRuntime{}, nil, nil, err
	}
	tok := cr.agentToken
	if tok == "" {
		if tok, err = pqc.NewAPIKey(); err != nil {
			teardownCompute(cr, false, errOut)
			return computeRuntime{}, nil, nil, err
		}
	}
	ag, _, err := colab.EnsureExecAgent(ctx, cr.cl, cr.rt, colab.DefaultAgentPort, tok, errOut)
	if err != nil {
		teardownCompute(cr, false, errOut)
		return computeRuntime{}, nil, nil, err
	}
	saveExecSession(auth.DefaultDir(), execSession{
		RuntimeName: cr.rt.Name, GPU: cr.gpu, Shape: cr.shape,
		AgentToken: tok, AgentPort: colab.DefaultAgentPort, UseSubpath: ag.UseSubpath, CreatedAt: time.Now(),
	})
	var cancelFwd context.CancelFunc
	if o.rport > 0 {
		if _, cancelFwd, err = startForwardProxy(ctx, cr.cl, cr.rt, o.rport, errOut); err != nil {
			teardownCompute(cr, false, errOut)
			return computeRuntime{}, nil, nil, err
		}
	}
	if o.syncDir != "" {
		n, serr := ag.SyncDir(ctx, o.syncDir, "/content/work")
		if serr != nil {
			if cancelFwd != nil {
				cancelFwd()
			}
			teardownCompute(cr, false, errOut)
			return computeRuntime{}, nil, nil, serr
		}
		fmt.Fprintf(errOut, "  \x1b[32mSynced\x1b[0m %d files -> /content/work\n", n)
	}
	return cr, ag, cancelFwd, nil
}

func parsePullSpec(spec, workdir string) (remotePath, localDst string) {
	s := strings.TrimSpace(spec)
	if s == "" {
		return "", ""
	}
	if idx := strings.Index(s[min(len(s), 2):], ":"); idx >= 0 {
		split := idx + 2
		return strings.TrimSpace(s[:split]), strings.TrimSpace(s[split+1:])
	}
	return path.Join(workdir, strings.TrimPrefix(filepath.ToSlash(s), "./")), s
}
