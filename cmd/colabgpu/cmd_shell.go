// cmd_shell.go implements `colabgpu shell` with interactive PTY streaming, sync, and port forwarding.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/SmitMachhi/colabgpu/internal/auth"
	"github.com/SmitMachhi/colabgpu/internal/catalog"
	"github.com/SmitMachhi/colabgpu/internal/colab"
	"github.com/SmitMachhi/colabgpu/internal/pqc"
	"github.com/SmitMachhi/colabgpu/internal/tui"
)

func cmdShell(ctx context.Context, args []string, in io.Reader, out, errOut io.Writer) error {
	fs := flag.NewFlagSet("shell", flag.ContinueOnError)
	vFlags := map[string]bool{"g": true, "gpu": true, "sync": true, "port": true, "runtime": true, "oauth-config": true, "project": true}
	gpu := fs.String("g", "auto", "GPU mode or code (auto, rtx6000, H100, A100, L4, T4)")
	gpuLong := fs.String("gpu", "", "Alias for -g")
	syncDir := fs.String("sync", "", "Sync local directory to /content/work before opening shell")
	rtName := fs.String("runtime", "", "Reuse specific active Colab runtime name")
	oauthPath := fs.String("oauth-config", "", "Path to OAuth Desktop JSON")
	project := fs.String("project", "", "Google Cloud quota project ID")
	keep := fs.Bool("keep", false, "Keep Colab GPU warm after exiting shell")
	wait := fs.Bool("wait", false, "Retry every 30s when Colab GPUs are at capacity")
	forceNew := fs.Bool("new", false, "Provision a fresh GPU instead of reusing a warm runtime")
	noAlloc := fs.Bool("no-alloc", false, "Reuse an active runtime only; fail instead of provisioning a new GPU")
	jsonMode := fs.Bool("json", false, "JSON output for --dry-run")
	dryRun := fs.Bool("dry-run", false, "Print resolved shell plan")
	var ports portList
	fs.Var(&ports, "port", "Forward remote GPU port to loopback HTTP (repeatable or comma-separated)")
	if err := fs.Parse(reorderFlags(args, vFlags)); err != nil {
		return err
	}
	if *dryRun {
		return writeShellDryRun(firstNonEmpty(*gpuLong, *gpu), *syncDir, ports, *keep, *wait, *forceNew, *noAlloc, *jsonMode, out)
	}
	runCtx, stopSig := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stopSig()
	cr, err := acquireComputeRuntime(runCtx, computeOpts{
		gpuMode: firstNonEmpty(*gpuLong, *gpu), runtimeName: *rtName, oauthPath: *oauthPath, project: *project,
		label: "shell", wait: *wait, forceNew: *forceNew, noAlloc: *noAlloc, gpuExplicit: flagVisited(fs, "g", "gpu"),
	}, errOut)
	if err != nil {
		return err
	}
	return runShellSession(runCtx, cr, *syncDir, ports, *keep, in, out, errOut)
}

func runShellSession(ctx context.Context, cr computeRuntime, syncDir string, ports portList, keep bool, in io.Reader, out, errOut io.Writer) error {
	keepAfter := false
	defer func() { teardownCompute(cr, keepAfter, errOut) }()
	defer colab.StartKeepAlive(ctx, cr.cl, cr.rt, colab.DefaultKeepAliveInterval)()
	if syncDir != "" {
		if err := syncWorkspace(ctx, cr, syncDir, errOut); err != nil {
			return err
		}
	}
	if len(ports) > 0 {
		_, cancelFwd, err := startForwardProxies(ctx, cr.cl, cr.rt, ports, errOut)
		if err != nil {
			return err
		}
		defer cancelFwd()
	}
	restore, sizeFn := setupShellTTY(in)
	defer restore()
	fmt.Fprintf(errOut, "  Connected to %s (%s) — workspace /content/work\n", catalog.ChipDisplayName(cr.gpu), cr.shape)
	err := colab.RunShell(ctx, cr.cl.HTTP, cr.rt.ConnectionInfo, in, out, sizeFn)
	if err == nil {
		keepAfter = keep
	}
	return err
}

func setupShellTTY(in io.Reader) (func(), func() (int, int)) {
	if !isTTY(in) {
		return func() {}, nil
	}
	inFile, ok := in.(*os.File)
	if !ok {
		return func() {}, nil
	}
	restore, err := tui.EnableRaw(inFile)
	if err != nil {
		restore = func() {}
	}
	return restore, func() (int, int) { return tui.TerminalSize(os.Stdout) }
}

func syncWorkspace(ctx context.Context, cr computeRuntime, dir string, errOut io.Writer) error {
	tok := cr.agentToken
	if tok == "" {
		var err error
		if tok, err = pqc.NewAPIKey(); err != nil {
			return err
		}
	}
	ag, _, err := colab.EnsureExecAgent(ctx, cr.cl, cr.rt, colab.DefaultAgentPort, tok, errOut)
	if err != nil {
		return err
	}
	saveExecSession(auth.DefaultDir(), execSession{
		RuntimeName: cr.rt.Name, GPU: cr.gpu, Shape: cr.shape,
		AgentToken: tok, AgentPort: colab.DefaultAgentPort, UseSubpath: ag.UseSubpath, CreatedAt: time.Now(),
	})
	n, err := ag.SyncDir(ctx, dir, "/content/work")
	if err != nil {
		return err
	}
	fmt.Fprintf(errOut, "  \x1b[32mSynced\x1b[0m %d files -> /content/work\n", n)
	return nil
}

func writeShellDryRun(gpuMode, syncDir string, ports portList, keep, wait, forceNew, noAlloc, asJSON bool, out io.Writer) error {
	if asJSON {
		return json.NewEncoder(out).Encode(map[string]any{
			"dry_run": true, "mode": "shell", "gpu_mode": gpuMode, "sync": syncDir,
			"port": ports.firstRemote(), "ports": ports.specs(), "keep": keep, "wait": wait, "new": forceNew, "no_alloc": noAlloc,
		})
	}
	fmt.Fprintf(out, "[DRY RUN] colabgpu shell\n  GPU: %s\n  Workdir: /content/work\n", gpuMode)
	if syncDir != "" {
		fmt.Fprintf(out, "  Sync: %s -> /content/work\n", syncDir)
	}
	for _, m := range ports {
		fmt.Fprintf(out, "  Forward: :%d -> http://127.0.0.1:%d (HTTP loopback · upstream PQC TLS 1.3)\n", m.Remote, m.Local)
	}
	return nil
}

func teardownCompute(cr computeRuntime, keep bool, errOut io.Writer) {
	if keep || cr.reused {
		cr.detachFn()
		fmt.Fprintf(errOut, "\n  \x1b[2mKeeping %s warm (run \"colabgpu stop\" when done)\x1b[0m\n", catalog.ChipDisplayName(cr.gpu))
		return
	}
	cr.deleteFn()
	fmt.Fprintf(errOut, "\n  \x1b[1;32mDeleted %s runtime (0 CU idle)\x1b[0m\n", catalog.ChipDisplayName(cr.gpu))
}
