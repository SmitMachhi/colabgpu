// cmd_shell.go implements `colabgpu shell` with interactive PTY streaming, sync, and PQC port forwarding.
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
	rport := fs.Int("port", 0, "Forward remote GPU port to PQC HTTPS localhost")
	rtName := fs.String("runtime", "", "Reuse specific active Colab runtime name")
	oauthPath := fs.String("oauth-config", "", "Path to OAuth Desktop JSON")
	project := fs.String("project", "", "Google Cloud quota project ID")
	keep := fs.Bool("keep", false, "Keep Colab GPU warm after exiting shell")
	wait := fs.Bool("wait", false, "Retry every 30s when Colab GPUs are at capacity")
	forceNew := fs.Bool("new", false, "Provision a fresh GPU instead of reusing a warm runtime")
	jsonMode := fs.Bool("json", false, "JSON output for --dry-run")
	dryRun := fs.Bool("dry-run", false, "Print resolved shell plan")
	if err := fs.Parse(reorderFlags(args, vFlags)); err != nil {
		return err
	}
	if *dryRun {
		return writeShellDryRun(firstNonEmpty(*gpuLong, *gpu), *syncDir, *rport, *keep, *wait, *forceNew, *jsonMode, out)
	}
	runCtx, stopSig := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stopSig()
	cr, err := acquireComputeRuntime(runCtx, computeOpts{firstNonEmpty(*gpuLong, *gpu), *rtName, *oauthPath, *project, "shell", *wait, *forceNew}, errOut)
	if err != nil {
		return err
	}
	keepAfter := false
	defer func() { teardownCompute(cr, keepAfter, errOut) }()
	defer colab.StartKeepAlive(runCtx, cr.cl, cr.rt, colab.DefaultKeepAliveInterval)()
	if *syncDir != "" {
		if err := syncWorkspace(runCtx, cr, *syncDir, errOut); err != nil {
			return err
		}
	}
	if *rport > 0 {
		if _, cancelFwd, ferr := startForwardProxy(runCtx, cr.cl, cr.rt, *rport, errOut); ferr != nil {
			return ferr
		} else {
			defer cancelFwd()
		}
	}
	restore, sizeFn := setupShellTTY(in)
	defer restore()
	fmt.Fprintf(errOut, "  Connected to %s (%s) — workspace /content/work\n", catalog.ChipDisplayName(cr.gpu), cr.shape)
	if err = colab.RunShell(runCtx, cr.cl.HTTP, cr.rt.ConnectionInfo, in, out, sizeFn); err == nil {
		keepAfter = *keep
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

func writeShellDryRun(gpuMode, syncDir string, port int, keep, wait, forceNew, asJSON bool, out io.Writer) error {
	if asJSON {
		return json.NewEncoder(out).Encode(map[string]any{
			"dry_run": true, "mode": "shell", "gpu_mode": gpuMode, "sync": syncDir, "port": port, "keep": keep, "wait": wait, "new": forceNew,
		})
	}
	fmt.Fprintf(out, "[DRY RUN] colabgpu shell\n  GPU: %s\n  Workdir: /content/work\n", gpuMode)
	if syncDir != "" {
		fmt.Fprintf(out, "  Sync: %s -> /content/work\n", syncDir)
	}
	if port > 0 {
		fmt.Fprintf(out, "  Forward: :%d -> https://127.0.0.1:%d (TLS 1.3 X25519MLKEM768)\n", port, port)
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
