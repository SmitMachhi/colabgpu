// colabllm - a simple CLI to run open LLMs on the Colab GPUs in your Google AI plan.
// Honest limits: v0.2 is discovery, diagnostics, snippets, and OLED wave UI (`run`/`stop` next).
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/SmitMachhi/colabllm/internal/auth"
	"github.com/SmitMachhi/colabllm/internal/catalog"
	"github.com/SmitMachhi/colabllm/internal/colab"
	"github.com/SmitMachhi/colabllm/internal/tools"
	"github.com/SmitMachhi/colabllm/internal/ui"
)

const version = "v0.2.0"

func main() {
	if err := run(context.Background(), os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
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
		return runLogin(ctx, args[1:], out)
	case "status":
		return runStatus(ctx, args[1:], out, errOut)
	case "models":
		return runModels(args[1:], out)
	case "doctor":
		return runDoctor(ctx, args[1:], out)
	case "snippet":
		return runSnippet(args[1:], out)
	case "wave":
		return runWave(ctx, args[1:], out)
	default:
		ui.RenderUsage(errOut, version, ui.UseColor(errOut, false))
		return fmt.Errorf("unknown command %q", args[0])
	}
}

func authCfg(oauthPath string, timeout time.Duration) auth.Config {
	return auth.Config{OAuthConfigPath: oauthPath, AccessTokenEnv: os.Getenv("COLABLLM_ACCESS_TOKEN"), HTTPClient: &http.Client{Timeout: timeout}}
}

func runLogin(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("login", flag.ContinueOnError)
	oauthPath := fs.String("oauth-config", "", "Path to Google OAuth Desktop client JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg := authCfg(*oauthPath, 15*time.Second)
	if err := auth.Login(ctx, cfg, out); err != nil {
		return err
	}
	if tok, err := auth.GetAccessToken(ctx, cfg); err == nil {
		if st, err := colab.FetchAccountStatus(ctx, cfg.HTTPClient, colab.UserInfoURL, colab.CCUInfoURL, tok); err != nil {
			fmt.Fprintf(out, "Login succeeded, but account check returned: %v\n", err)
		} else {
			fmt.Fprintf(out, "Verified: tier=%s, balance=%.2f CU, gpus=%s\n", st.UserInfo.SubscriptionTier, st.EffectiveBalance(), strings.Join(st.EligibleGPUs(), ","))
		}
	}
	return nil
}

func runStatus(ctx context.Context, args []string, out, errOut io.Writer) error {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	raw := fs.Bool("raw", false, "Print raw JSON from Google Colab endpoints")
	plain := fs.Bool("plain", false, "Disable ANSI TrueColor output")
	gpuFlag := fs.String("gpu", "", "Simulate offline with comma-separated GPU codes")
	cuFlag := fs.Float64("cu", 200, "Compute Units balance used with --gpu")
	oauthPath := fs.String("oauth-config", "", "Path to Google OAuth Desktop client JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	color := ui.UseColor(out, *plain)
	if strings.TrimSpace(*gpuFlag) != "" {
		codes := catalog.ParseGPUList(*gpuFlag)
		ui.RenderStatus(out, ui.StatusView{Tier: "SIMULATED", Balance: *cuFlag, BurnRate: -1, EligibleCodes: codes, Matches: catalog.MatchModels(codes), Color: color})
		return nil
	}
	cfg := authCfg(*oauthPath, 15*time.Second)
	tok, err := auth.GetAccessToken(ctx, cfg)
	if err != nil {
		return err
	}
	st, err := colab.FetchAccountStatus(ctx, cfg.HTTPClient, colab.UserInfoURL, colab.CCUInfoURL, tok)
	if err != nil {
		return err
	}
	printLiveStatus(out, errOut, st, color, *raw)
	return nil
}

func printLiveStatus(out, errOut io.Writer, st colab.AccountStatus, color, raw bool) {
	for _, werr := range []error{st.UserInfoErr, st.CCUInfoErr} {
		if werr != nil {
			fmt.Fprintf(errOut, "warning: %v\n", werr)
		}
	}
	tier := string(st.UserInfo.SubscriptionTier)
	if tier == "" {
		tier = "UNKNOWN"
	}
	rate, assign := -1.0, 0
	if st.CCUInfoErr == nil {
		rate, assign = st.CCUInfo.ConsumptionRateHourly, st.CCUInfo.AssignmentsCount
	}
	codes := st.EligibleGPUs()
	ui.RenderStatus(out, ui.StatusView{Tier: tier, Balance: st.EffectiveBalance(), BurnRate: rate, Assignments: assign, EligibleCodes: codes, Matches: catalog.MatchModels(codes), Color: color})
	if raw {
		fmt.Fprintf(out, "\n--- raw user-info ---\n%s\n\n--- raw ccu-info ---\n%s\n", st.RawUserInfo, st.RawCCUInfo)
	}
}

func runModels(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("models", flag.ContinueOnError)
	plain := fs.Bool("plain", false, "Disable ANSI TrueColor output")
	gpuFlag := fs.String("gpu", "", "Filter models fitting comma-separated GPU codes")
	if err := fs.Parse(args); err != nil {
		return err
	}
	color := ui.UseColor(out, *plain)
	if strings.TrimSpace(*gpuFlag) == "" {
		ui.RenderModels(out, nil, catalog.Models(), color)
		return nil
	}
	if matches := catalog.MatchModels(catalog.ParseGPUList(*gpuFlag)); len(matches) == 0 {
		fmt.Fprintf(out, "No catalog models fit GPU(s): %s\n", *gpuFlag)
	} else {
		ui.RenderModels(out, matches, nil, color)
	}
	return nil
}

func runDoctor(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	plain := fs.Bool("plain", false, "Disable ANSI TrueColor output")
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
	plain := fs.Bool("plain", false, "Disable ANSI TrueColor output")
	tool := fs.String("tool", "all", "Target harness: claude, codex, opencode, or all")
	port := fs.Int("port", 18100, "Local tunnel port")
	if err := fs.Parse(args); err != nil {
		return err
	}
	modelID := "glm-5.3-flash-2.51bpw"
	if fs.NArg() > 0 {
		modelID = fs.Arg(0)
	}
	title, lines, err := tools.Snippet(modelID, *tool, *port)
	if err != nil {
		return err
	}
	ui.RenderSnippet(out, modelID, title, lines, ui.UseColor(out, *plain))
	return nil
}

func runWave(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("wave", flag.ContinueOnError)
	plain := fs.Bool("plain", false, "Render one static ASCII/Braille frame")
	fps := fs.Int("fps", 24, "Animation frames per second")
	sec := fs.Float64("sec", 3.0, "Duration in seconds (0 for infinite until Ctrl+C)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	sigCtx, stop := signal.NotifyContext(ctx, os.Interrupt)
	defer stop()
	return ui.AnimateWave(sigCtx, out, ui.UseColor(out, *plain), *fps, time.Duration(*sec*float64(time.Second)))
}
