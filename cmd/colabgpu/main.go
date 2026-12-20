// colabgpu exposes Google AI Pro/Ultra Colab GPUs via a 3-step TUI, PQC local HTTPS API, and 3-verb CLI.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/SmitMachhi/colabgpu/internal/auth"
	"github.com/SmitMachhi/colabgpu/internal/tui"
)

var version = "dev"

type exitError struct {
	code int
	err  error
}

func (e exitError) Error() string { return e.err.Error() }
func (e exitError) Unwrap() error { return e.err }

func main() {
	tui.EnableANSI()
	err := dispatch(context.Background(), os.Args[1:], os.Stdin, os.Stdout, os.Stderr)
	if err == nil {
		return
	}
	var re remoteExitError
	if errors.As(err, &re) {
		os.Exit(re.code)
	}
	d := diagnoseError(err, os.Args[1:])
	writeDiagnostic(os.Stderr, d, wantsDiagJSON(os.Args[1:]))
	if d.ExitCode > 0 {
		os.Exit(d.ExitCode)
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
		fmt.Fprintf(out, "colabgpu %s\n", version)
		return nil
	case "login":
		return cmdLogin(ctx, args[1:], in, out)
	case "logout":
		return cmdLogout(args[1:], out)
	case "status":
		return cmdLS(ctx, args[1:], out)
	case "stop":
		return cmdStop(ctx, args[1:], out)
	case "daemon":
		return cmdDaemon(ctx, args[1:], out)
	case "exec":
		return cmdExec(ctx, args[1:], in, out, errOut)
	case "shell":
		return cmdShell(ctx, args[1:], in, out, errOut)
	case "init":
		return cmdInit(args[1:], out)
	case "doctor":
		return cmdDoctor(ctx, args[1:], out)
	case "completion":
		return cmdCompletion(args[1:], out)
	case "skill":
		return cmdSkill(args[1:], out)
	default:
		if strings.Contains(args[0], "/") || strings.HasPrefix(args[0], "http") || strings.HasPrefix(args[0], "-") {
			return cmdDirect(ctx, args, in, out, errOut)
		}
		return fmt.Errorf("unknown command %q (run \"colabgpu help\")", args[0])
	}
}

func printUsage(w io.Writer) {
	fmt.Fprintf(w, "colabgpu %s - PQC-safe local OpenAI API on your Google Colab GPUs\n\n", version)
	fmt.Fprintln(w, "Usage:")
	fmt.Fprintln(w, "  colabgpu                              Interactive GPU + HF model picker -> PQC API / chat")
	fmt.Fprintln(w, "  colabgpu <hf-repo> [prompt]           Auto-warm prompt, stdin pipe, or JSONL batch")
	fmt.Fprintln(w, "  colabgpu <hf-repo> --serve [--json]   Deploy PQC HTTPS API + --pi setup")
	fmt.Fprintln(w, "  colabgpu daemon [hf-repo]             Always-on PQC daemon (0 CU until first prompt)")
	fmt.Fprintln(w, "  colabgpu exec [-g GPU] [-n N] -- <cmd> Run single or multi-GPU training/eval jobs")
	fmt.Fprintln(w, "  colabgpu shell [-g GPU] [--port N]    Interactive remote GPU PTY shell + PQC port forward")
	fmt.Fprintln(w, "  colabgpu init <grpo|sft|eval>         Create hackable PEP 723 starter script (SIGINT safe)")
	fmt.Fprintln(w, "  colabgpu status [query] [--json]      Live CU balance, unlocked GPUs, & LLM fit table")
	fmt.Fprintln(w, "  colabgpu stop                         Stop local PQC API and delete active Colab GPU")
	fmt.Fprintln(w, "  colabgpu login | logout | skill       Google OAuth setup, sign out, or agent SKILL.md install")
	fmt.Fprintln(w, "  colabgpu doctor [--json] | completion Diagnose setup or output bash/zsh/powershell completions")
}

func authConfig(oauthPath, project string, timeout time.Duration) auth.Config {
	tokEnv := os.Getenv("COLABGPU_ACCESS_TOKEN")
	if tokEnv == "" {
		tokEnv = os.Getenv("COLABLLM_ACCESS_TOKEN")
	}
	return auth.Config{
		OAuthConfigPath: oauthPath,
		AccessTokenEnv:  tokEnv,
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

func flagVisited(fs *flag.FlagSet, names ...string) bool {
	found := false
	fs.Visit(func(f *flag.Flag) {
		for _, n := range names {
			if f.Name == n {
				found = true
			}
		}
	})
	return found
}
