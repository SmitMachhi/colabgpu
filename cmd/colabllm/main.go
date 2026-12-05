// colabllm exposes Google AI Pro/Ultra Colab GPUs via a 2-screen TUI, PQC local HTTPS API, and 3-verb CLI.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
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
	case "status", "ls":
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
		if strings.Contains(args[0], "/") || strings.HasPrefix(args[0], "http") || strings.HasPrefix(args[0], "-") {
			return cmdDirect(ctx, args, in, out, errOut)
		}
		return fmt.Errorf("unknown command %q (run \"colabllm help\")", args[0])
	}
}

func printUsage(w io.Writer) {
	fmt.Fprintf(w, "colabllm %s - PQC-safe local OpenAI API on your Google Colab GPUs\n\n", version)
	fmt.Fprintln(w, "Usage:")
	fmt.Fprintln(w, "  colabllm                              Interactive GPU + HF model picker -> PQC API / chat")
	fmt.Fprintln(w, "  colabllm <hf-repo> [prompt]           Auto-warm prompt, stdin pipe, or JSONL batch")
	fmt.Fprintln(w, "  colabllm <hf-repo> --serve [--json]   Deploy PQC HTTPS API + optional --opencode setup")
	fmt.Fprintln(w, "  colabllm status [query] [--json]      Live CU balance, unlocked GPUs, & LLM fit table")
	fmt.Fprintln(w, "  colabllm stop                         Stop local PQC API and delete active Colab GPU")
	fmt.Fprintln(w, "  colabllm login | skill install        Google OAuth setup or agent SKILL.md install")
}

func authConfig(oauthPath, project string, timeout time.Duration) auth.Config {
	return auth.Config{
		OAuthConfigPath: oauthPath,
		AccessTokenEnv:  os.Getenv("COLABLLM_ACCESS_TOKEN"),
		QuotaProject:    project,
		HTTPClient:      auth.NewHTTPClient(timeout),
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
