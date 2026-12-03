// colabllm - a simple CLI to run open LLMs on the Colab GPUs in your Google AI plan.
// Honest limits: v0.1 covers account discovery, setup checks, and tool snippets (`run`/`stop` next).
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
	if err := run(context.Background(), os.Args[1:], os.Stdout, os.Stderr); err != nil {
		if !errors.Is(err, errAuthHandled) {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
		}
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, out, errOut io.Writer) error {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		ui.RenderUsage(out, version, ui.UseColor(out, false))
		return nil
	}
	switch args[0] {
	case "version", "-v", "--version":
		fmt.Fprintf(out, "colabllm %s\n", version)
		return nil
	case "login":
		return runLogin(ctx, args[1:], out, errOut)
	case "status":
		return runStatus(ctx, args[1:], out, errOut)
	case "doctor":
		return runDoctor(ctx, args[1:], out)
	case "snippet":
		return runSnippet(args[1:], out)
	default:
		return fmt.Errorf("unknown command %q (run \"colabllm help\" for commands)", args[0])
	}
}

func authCfg(oauthPath string, timeout time.Duration) auth.Config {
	return auth.Config{OAuthConfigPath: oauthPath, AccessTokenEnv: os.Getenv("COLABLLM_ACCESS_TOKEN"), HTTPClient: &http.Client{Timeout: timeout}}
}

func runLogin(ctx context.Context, args []string, out, errOut io.Writer) error {
	fs := flag.NewFlagSet("login", flag.ContinueOnError)
	oauthPath := fs.String("oauth-config", "", "Path to Google OAuth Desktop client JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg := authCfg(*oauthPath, 15*time.Second)
	if err := auth.Login(ctx, cfg, out); err != nil {
		var noCfg *auth.NoOAuthConfigError
		if errors.As(err, &noCfg) {
			ui.RenderLoginSetup(errOut, noCfg.Path, ui.UseColor(errOut, false))
			return errAuthHandled
		}
		return err
	}
	if tok, err := auth.GetAccessToken(ctx, cfg); err == nil {
		if st, err := colab.FetchAccountStatus(ctx, cfg.HTTPClient, colab.UserInfoURL, colab.CCUInfoURL, tok); err != nil {
			fmt.Fprintf(out, "Login succeeded, but account check returned: %v\n", err)
		} else {
			fmt.Fprintf(out, "Signed in: plan=%s, units=%.1f CU, gpus=%s\n", st.UserInfo.SubscriptionTier, st.EffectiveBalance(), strings.Join(st.EligibleGPUs(), ","))
		}
	}
	return nil
}

func runDoctor(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	plain := fs.Bool("plain", false, "Plain text output without colors")
	port := fs.Int("port", 18100, "Local port to check for tunneling")
	oauthPath := fs.String("oauth-config", "", "Path to Google OAuth Desktop client JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	ui.RenderDoctor(out, tools.RunDoctor(ctx, authCfg(*oauthPath, 4*time.Second), *port), ui.UseColor(out, *plain))
	return nil
}

func runSnippet(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("snippet", flag.ContinueOnError)
	plain := fs.Bool("plain", false, "Plain text output without colors")
	tool := fs.String("tool", "all", "Target tool: claude, codex, opencode, or all")
	shell := fs.String("shell", "", "Shell format: sh or pwsh (auto-detected if empty)")
	port := fs.Int("port", 18100, "Local tunnel port")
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
