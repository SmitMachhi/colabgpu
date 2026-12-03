// colabllm - native CLI to run open LLMs on Colab GPUs included with your Google AI plan.
// Honest limits: v0.1 uses Google's official Colab REST API (colaboratory.googleapis.com/v1beta) natively on all OSes.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/SmitMachhi/colabllm/internal/auth"
	"github.com/SmitMachhi/colabllm/internal/colab"
	"github.com/SmitMachhi/colabllm/internal/tools"
	"github.com/SmitMachhi/colabllm/internal/ui"
)

const version = "v0.1.0"

var errAuthHandled = errors.New("")

func main() {
	if err := run(context.Background(), os.Args[1:], os.Stdin, os.Stdout, os.Stderr); err != nil {
		if !errors.Is(err, errAuthHandled) {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
		}
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, in io.Reader, out, errOut io.Writer) error {
	if len(args) == 0 {
		if isInteractive(in) {
			return runPick(ctx, nil, in, out, errOut)
		}
		ui.RenderUsage(out, version, ui.UseColor(out, false))
		return nil
	}
	if args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		ui.RenderUsage(out, version, ui.UseColor(out, false))
		return nil
	}
	if args[0] == "version" || args[0] == "-v" || args[0] == "--version" {
		fmt.Fprintf(out, "colabllm %s\n", version)
		return nil
	}
	if strings.HasPrefix(args[0], "-") {
		return runPick(ctx, args, in, out, errOut)
	}
	switch args[0] {
	case "pick":
		return runPick(ctx, args[1:], in, out, errOut)
	case "login":
		return runLogin(ctx, args[1:], in, out, errOut)
	case "status":
		return runStatus(ctx, args[1:], out, errOut)
	case "run":
		return runModel(ctx, args[1:], in, out, errOut)
	case "stop":
		return runStop(ctx, args[1:], out, errOut)
	case "doctor":
		return runDoctor(ctx, args[1:], out)
	case "snippet":
		return runSnippet(args[1:], out)
	default:
		return fmt.Errorf("unknown command %q (run \"colabllm help\" for commands)", args[0])
	}
}

func authCfg(oauthPath, project string, timeout time.Duration) auth.Config {
	return auth.Config{
		OAuthConfigPath: oauthPath, AccessTokenEnv: os.Getenv("COLABLLM_ACCESS_TOKEN"),
		QuotaProject: project, HTTPClient: &http.Client{Timeout: timeout},
	}
}

func isInteractive(in io.Reader) bool {
	f, ok := in.(*os.File)
	if !ok {
		return false
	}
	fi, err := f.Stat()
	return err == nil && (fi.Mode()&os.ModeCharDevice) != 0
}

func runLogin(ctx context.Context, args []string, in io.Reader, out, errOut io.Writer) error {
	fs := flag.NewFlagSet("login", flag.ContinueOnError)
	oauthPath := fs.String("oauth-config", "", "Path to Google OAuth Desktop client JSON")
	project := fs.String("project", "", "Google Cloud quota project ID")
	plain := fs.Bool("plain", false, "Plain text output without colors")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg := authCfg(*oauthPath, *project, 15*time.Second)
	if err := auth.Login(ctx, cfg, in, out, errOut); err != nil {
		var noCfg *auth.NoOAuthConfigError
		if errors.As(err, &noCfg) {
			ui.RenderLoginSetup(errOut, noCfg.Path, ui.UseColor(errOut, *plain))
			return errAuthHandled
		}
		return err
	}
	if creds, err := auth.GetCredentials(ctx, cfg); err == nil {
		c := &colab.Client{Token: creds.AccessToken, QuotaProject: creds.QuotaProject, HTTP: cfg.HTTPClient}
		if st, err := c.FetchAccountStatus(ctx); err != nil {
			fmt.Fprintf(out, "Signed in, but Colab check returned: %v\n", err)
		} else {
			fmt.Fprintf(out, "Signed in: plan=%s, gpus=%s\n", st.Tier, strings.Join(st.EligibleGPUs, ","))
		}
	}
	return nil
}

func runDoctor(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	plain := fs.Bool("plain", false, "Plain text output without colors")
	port := fs.Int("port", 18100, "Local port to check")
	oauthPath := fs.String("oauth-config", "", "Path to Google OAuth Desktop client JSON")
	project := fs.String("project", "", "Google Cloud quota project ID")
	if err := fs.Parse(args); err != nil {
		return err
	}
	ui.RenderDoctor(out, tools.RunDoctor(ctx, authCfg(*oauthPath, *project, 4*time.Second), *port), ui.UseColor(out, *plain))
	return nil
}

func runSnippet(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("snippet", flag.ContinueOnError)
	plain := fs.Bool("plain", false, "Plain text output without colors")
	tool := fs.String("tool", "all", "Target tool: claude, codex, opencode, or all")
	shell := fs.String("shell", "", "Shell format: sh or pwsh (auto-detected if empty)")
	port := fs.Int("port", 18100, "Local proxy port")
	ordered := reorderFlags(args, map[string]bool{"tool": true, "shell": true, "port": true})
	if err := fs.Parse(ordered); err != nil {
		return err
	}
	modelID := "glm-5.3-flash-2.51bpw"
	if fs.NArg() > 0 {
		modelID = fs.Arg(0)
	}
	title, lines, err := tools.Snippet(modelID, *tool, *shell, *port)
	if err != nil {
		return err
	}
	ui.RenderSnippet(out, modelID, title, lines, ui.UseColor(out, *plain))
	return nil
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
