// cmd_exec.go runs remote GPU commands with workspace sync, checkpoint pull, and budget protection.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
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
	if len(specs) > 1 && (opts.rtName != "" || len(opts.ports) > 0 || opts.noAlloc) {
		return errors.New("--runtime, --port, and --no-alloc only support single-GPU exec")
	}
	if dryRun {
		if len(specs) > 1 {
			return writeFleetDryRun(specs, opts, jsonMode, out)
		}
		return writeExecDryRun(opts, jsonMode, out)
	}
	if len(specs) > 1 {
		return executeFleetJob(ctx, opts, specs, in, errOut)
	}
	if opts.cmdStr == "" && len(opts.ports) > 0 {
		return executePortForwardOnly(ctx, opts, errOut)
	}
	return executeRemoteJob(ctx, opts, out, errOut)
}

func parseExecArgs(args []string) (execJobOpts, []string, bool, bool, error) {
	flagArgs, cmdArgs := splitAtDoubleDash(args)
	fs := flag.NewFlagSet("exec", flag.ContinueOnError)
	vFlags := map[string]bool{"g": true, "gpu": true, "n": true, "workers": true, "sync": true, "pull": true, "max-cu": true, "port": true, "runtime": true, "e": true, "oauth-config": true, "project": true}
	var o execJobOpts
	var gpuLong string
	var workers, workersLong int
	var dryRun, jsonMode bool
	var envs envList
	fs.StringVar(&o.gpuMode, "g", "auto", "GPU spec (e.g. A100, rtx6000, 2xrtx6000,1xA100, or auto)")
	fs.StringVar(&gpuLong, "gpu", "", "Alias for -g")
	fs.IntVar(&workers, "n", 1, "Run cmd concurrently across N fresh GPUs (1..8)")
	fs.IntVar(&workersLong, "workers", 0, "Alias for -n")
	fs.StringVar(&o.syncDir, "sync", "", "Sync local directory to /content/work before run")
	fs.StringVar(&o.pullSpec, "pull", "", "Mirror remote checkpoints/outputs to local dir")
	fs.Float64Var(&o.maxCU, "max-cu", 0, "Auto-stop when CU spent reaches limit")
	fs.StringVar(&o.rtName, "runtime", "", "Reuse specific active Colab runtime name")
	fs.StringVar(&o.oauthPath, "oauth-config", "", "Path to OAuth Desktop JSON")
	fs.StringVar(&o.project, "project", "", "Google Cloud quota project ID")
	fs.BoolVar(&o.keep, "keep", false, "Keep Colab GPU warm after job exits")
	fs.BoolVar(&o.wait, "wait", false, "Retry every 30s when Colab GPUs are at capacity")
	fs.BoolVar(&o.forceNew, "new", false, "Provision a fresh GPU instead of reusing a warm runtime")
	fs.BoolVar(&o.noAlloc, "no-alloc", false, "Reuse an active runtime only; fail instead of provisioning")
	fs.BoolVar(&jsonMode, "json", false, "JSON output for --dry-run")
	fs.BoolVar(&dryRun, "dry-run", false, "Print resolved execution plan")
	fs.Var(&envs, "e", "Set remote env var KEY=VAL or forward local KEY")
	fs.Var(&o.ports, "port", "Forward remote GPU port to loopback HTTP (repeatable or comma-separated)")
	if err := fs.Parse(reorderBeforePositional(flagArgs, vFlags)); err != nil {
		return execJobOpts{}, nil, false, false, err
	}
	if len(cmdArgs) == 0 {
		cmdArgs = fs.Args()
	}
	o.cmdStr, o.gpuExplicit, o.env = shellJoinArgs(cmdArgs), flagVisited(fs, "g", "gpu"), parseEnvPairs(envs)
	if o.cmdStr == "" && len(o.ports) == 0 {
		return execJobOpts{}, nil, false, false, errors.New("usage: colabgpu exec [-g GPU] [-n N] [--new] [--port P] [--sync .] [--pull ./out] -- <cmd>")
	}
	gpuMode := firstNonEmpty(gpuLong, o.gpuMode)
	specs, err := parseGPUSpec(gpuMode, max(workersLong, workers))
	if err != nil {
		return execJobOpts{}, nil, false, false, err
	}
	o.gpuMode = specs[0]
	if len(specs) > 1 {
		o.gpuMode = gpuMode
	}
	return o, specs, dryRun, jsonMode, nil
}

type execJobOpts struct {
	gpuMode, cmdStr, syncDir, pullSpec, rtName, oauthPath, project string
	maxCU                                                          float64
	ports                                                          portList
	keep, wait, forceNew, noAlloc, gpuExplicit                     bool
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
	cr, err := acquireComputeRuntime(ctx, computeOpts{
		gpuMode: o.gpuMode, runtimeName: o.rtName, oauthPath: o.oauthPath, project: o.project,
		label: "exec", wait: o.wait, forceNew: o.forceNew, noAlloc: o.noAlloc, gpuExplicit: o.gpuExplicit,
	}, errOut)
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
	if len(o.ports) > 0 {
		if _, cancelFwd, err = startForwardProxies(ctx, cr.cl, cr.rt, o.ports, errOut); err != nil {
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
