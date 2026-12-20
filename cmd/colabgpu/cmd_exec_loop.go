// cmd_exec_loop.go handles TTY GPU cockpit telemetry, periodic checkpoint pulls, and graceful signals.
package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/SmitMachhi/colabgpu/internal/colab"
)

func splitAtDoubleDash(args []string) (flags, cmd []string) {
	for i, a := range args {
		if a == "--" {
			return args[:i], args[i+1:]
		}
	}
	return args, nil
}

func reorderBeforePositional(args []string, valueFlags map[string]bool) []string {
	var flags []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "-") || a == "-" {
			return append(flags, args[i:]...)
		}
		flags = append(flags, a)
		name := strings.TrimLeft(a, "-")
		if !strings.Contains(name, "=") && valueFlags[name] && i+1 < len(args) {
			i++
			flags = append(flags, args[i])
		}
	}
	return flags
}

func parseEnvPairs(items []string) map[string]string {
	if len(items) == 0 {
		return nil
	}
	out := map[string]string{}
	for _, item := range items {
		if k, v, ok := strings.Cut(item, "="); ok {
			out[k] = v
		} else if val, exists := os.LookupEnv(item); exists {
			out[item] = val
		}
	}
	return out
}

func runExecPullLoop(ctx context.Context, ag *colab.ExecAgent, cl *colab.Client, rt colab.Runtime, rPath, lDst string, interval time.Duration, cw io.Writer) func() {
	if rPath == "" {
		return func() {}
	}
	var lastSince float64
	var mu sync.Mutex
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(interval)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-stop:
				return
			case <-tick.C:
				pullOnce(ctx, ag, cl, rt, rPath, lDst, &lastSince, &mu, cw, false)
			}
		}
	}()
	return func() {
		close(stop)
		<-done
		pullOnce(context.Background(), ag, cl, rt, rPath, lDst, &lastSince, &mu, cw, true)
	}
}

func pullOnce(ctx context.Context, ag *colab.ExecAgent, cl *colab.Client, rt colab.Runtime, rPath, lDst string, lastSince *float64, mu *sync.Mutex, cw io.Writer, final bool) {
	mu.Lock()
	since := *lastSince
	mu.Unlock()
	ag.Refresh(ctx, cl, rt, colab.DefaultAgentPort)
	timeout := 2 * time.Minute
	if final {
		timeout = 5 * time.Minute
	}
	pctx, cancel := context.WithTimeout(ctx, timeout)
	n, nextSince, err := ag.PullPath(pctx, rPath, lDst, since)
	cancel()
	if err != nil {
		if final {
			fmt.Fprintf(cw, "  [colabgpu] pull warning: %v\n", err)
		}
		return
	}
	if nextSince > 0 {
		mu.Lock()
		*lastSince = nextSince
		mu.Unlock()
	}
	if n > 0 && final {
		fmt.Fprintf(cw, "  \x1b[32mPulled\x1b[0m %d file(s) -> %s\n", n, lDst)
	} else if n > 0 {
		fmt.Fprintf(cw, "  \x1b[2m[colabgpu] mirrored %d updated checkpoint file(s) -> %s\x1b[0m\n", n, lDst)
	}
}

func startInterruptWatcher(ctx context.Context, cr computeRuntime, ag *colab.ExecAgent, jobID string, maxCU float64, cw *cockpitWriter, cancelJob context.CancelFunc) func() {
	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	stopWatch := make(chan struct{})
	trigger := func(reason string) {
		fmt.Fprintf(cw, "\n  [colabgpu] %s — sending SIGINT for checkpoint save (Ctrl+C again to force)...\n", reason)
		kctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		ag.Refresh(kctx, cr.cl, cr.rt, colab.DefaultAgentPort)
		_ = ag.Kill(kctx, jobID, "INT")
		cancel()
		time.AfterFunc(10*time.Second, cancelJob)
	}
	wctx, cancelCU := context.WithCancel(ctx)
	go watchMaxCU(wctx, cr.cl, maxCU, cr.startCU, 60*time.Second, func(spent float64) {
		trigger(fmt.Sprintf("budget guard reached (%.1f/%.1f CU)", spent, maxCU))
	})
	go func() {
		first := true
		for {
			select {
			case <-stopWatch:
				return
			case <-ctx.Done():
				return
			case <-sigCh:
				if first {
					first = false
					go trigger("Ctrl+C received")
				} else {
					cancelJob()
					return
				}
			}
		}
	}()
	return func() {
		signal.Stop(sigCh)
		cancelCU()
		close(stopWatch)
	}
}

func shellJoinArgs(args []string) string {
	if len(args) == 0 {
		return ""
	}
	if len(args) == 1 {
		return strings.TrimSpace(args[0])
	}
	out := make([]string, len(args))
	for i, a := range args {
		if a == "" || strings.ContainsAny(a, " \t\n\r;&|()<>*?[]$'\"\\!#~`") {
			out[i] = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
		} else {
			out[i] = a
		}
	}
	return strings.TrimSpace(strings.Join(out, " "))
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
