// colabllm exposes Google AI Pro/Ultra Colab GPUs as an ffmpeg-style CLI and arrow-key TUI.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/SmitMachhi/colabllm/internal/auth"
)

const version = "v0.1.0"

type exitError struct {
	code int
	err  error
}

func (e exitError) Error() string { return e.err.Error() }
func (e exitError) Unwrap() error { return e.err }

func main() {
	err := dispatch(context.Background(), os.Args[1:], os.Stdin, os.Stdout, os.Stderr)
	if err == nil {
		return
	}
	fmt.Fprintf(os.Stderr, "error: %v\n", err)
	var ex exitError
	if errors.As(err, &ex) && ex.code > 0 {
		os.Exit(ex.code)
	}
	os.Exit(1)
}

func dispatch(ctx context.Context, args []string, in io.Reader, out, errOut io.Writer) error {
	if len(args) == 0 {
		if isTTY(in) {
			return runTUI(ctx, in, out)
		}
		printUsage(out)
		return nil
	}
	switch args[0] {
	case "-h", "--help", "help":
		printUsage(out)
		return nil
	case "-v", "--version", "version":
		fmt.Fprintf(out, "colabllm %s\n", version)
		return nil
	case "login":
		return cmdLogin(ctx, args[1:], in, out)
	case "ls":
		return cmdLS(ctx, args[1:], out)
	case "up":
		return cmdUp(ctx, args[1:], out)
	case "run":
		return cmdRun(ctx, args[1:], in, out, errOut)
	case "stop":
		return cmdStop(ctx, args[1:], out)
	case "skill":
		return cmdSkill(args[1:], out)
	default:
		return fmt.Errorf("unknown command %q (run \"colabllm help\")", args[0])
	}
}

func printUsage(w io.Writer) {
	fmt.Fprintf(w, "colabllm %s - run open LLMs on your Google AI Colab GPUs\n\n", version)
	fmt.Fprintln(w, "Usage:")
	fmt.Fprintln(w, "  colabllm                 Interactive arrow-key GPU & model picker + chat")
	fmt.Fprintln(w, "  colabllm ls [--json]     List subscription plan, GPUs, models, and warm runtime")
	fmt.Fprintln(w, "  colabllm up [model]      Keep GPU warm on 127.0.0.1 (--ttl 30m --idle 15m)")
	fmt.Fprintln(w, "  colabllm run \"prompt\"    ffmpeg-style inference (stdin/stdout, batch JSONL)")
	fmt.Fprintln(w, "  colabllm stop            Stop local proxy and delete active Colab runtimes")
	fmt.Fprintln(w, "  colabllm login           Sign in with Google via OAuth Desktop JSON")
	fmt.Fprintln(w, "  colabllm skill install   Install SKILL.md for Claude Code and coding agents")
}

func authConfig(oauthPath, project string, timeout time.Duration) auth.Config {
	return auth.Config{
		OAuthConfigPath: oauthPath,
		AccessTokenEnv:  os.Getenv("COLABLLM_ACCESS_TOKEN"),
		QuotaProject:    project,
		HTTPClient:      &http.Client{Timeout: timeout},
	}
}

func benchPath() string { return filepath.Join(auth.DefaultDir(), "bench.json") }

func isTTY(r io.Reader) bool {
	f, ok := r.(*os.File)
	if !ok {
		return false
	}
	fi, err := f.Stat()
	return err == nil && (fi.Mode()&os.ModeCharDevice) != 0
}

func reorderFlags(args []string, valueFlags map[string]bool) []string {
	var flags, pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "-") || a == "-" {
			pos = append(pos, a)
			continue
		}
		flags = append(flags, a)
		name := strings.TrimLeft(a, "-")
		if !strings.Contains(name, "=") && valueFlags[name] && i+1 < len(args) {
			i++
			flags = append(flags, args[i])
		}
	}
	return append(flags, pos...)
}

func mapAuthErr(err error) error {
	if errors.Is(err, auth.ErrNotAuthenticated) {
		return exitError{code: 2, err: err}
	}
	return err
}
