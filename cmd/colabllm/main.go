// colabllm detects your Google AI / Colab subscription tier, Compute Units,
// eligible GPU shapes, and the local open-weight LLMs that fit on them.
// Honest limits: v0.1 is read-only discovery (`run`/`stop` are next). Go stdlib only.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/SmitMachhi/colabllm/internal/auth"
	"github.com/SmitMachhi/colabllm/internal/catalog"
	"github.com/SmitMachhi/colabllm/internal/colab"
)

const version = "v0.1.0"

func main() {
	if err := run(context.Background(), os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, out, errOut io.Writer) error {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		printUsage(out)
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
	default:
		printUsage(errOut)
		return fmt.Errorf("unknown command %q", args[0])
	}
}

func printUsage(w io.Writer) {
	fmt.Fprint(w, `colabllm - a simple CLI to run open LLMs on the Colab GPUs in your Google AI plan

Usage:
  colabllm login  [--oauth-config path]              Sign in with Google OAuth
  colabllm status [--raw] [--gpu T4,L4,G4] [--cu N]  Show plan, GPUs, and runnable models
  colabllm models [--gpu G4]                         List supported models (all or by GPU)
  colabllm version                                   Print CLI version
`)
}

func runLogin(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("login", flag.ContinueOnError)
	oauthPath := fs.String("oauth-config", "", "Path to Google OAuth Desktop client JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg := auth.Config{OAuthConfigPath: *oauthPath, AccessTokenEnv: os.Getenv("COLABLLM_ACCESS_TOKEN"), HTTPClient: &http.Client{Timeout: 15 * time.Second}}
	if err := auth.Login(ctx, cfg, out); err != nil {
		return err
	}
	tok, err := auth.GetAccessToken(ctx, cfg)
	if err != nil {
		return nil
	}
	st, err := colab.FetchAccountStatus(ctx, cfg.HTTPClient, colab.UserInfoURL, colab.CCUInfoURL, tok)
	if err != nil {
		fmt.Fprintf(out, "Login succeeded, but account check returned: %v\n", err)
		return nil
	}
	fmt.Fprintf(out, "Verified: tier=%s, balance=%.2f CU, gpus=%s\n", st.UserInfo.SubscriptionTier, st.EffectiveBalance(), strings.Join(st.EligibleGPUs(), ","))
	return nil
}

func runStatus(ctx context.Context, args []string, out, errOut io.Writer) error {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	raw := fs.Bool("raw", false, "Print raw JSON from Google Colab endpoints")
	gpuFlag := fs.String("gpu", "", "Simulate offline with comma-separated GPU codes")
	cuFlag := fs.Float64("cu", 200, "Compute Units balance used with --gpu")
	oauthPath := fs.String("oauth-config", "", "Path to Google OAuth Desktop client JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*gpuFlag) != "" {
		printStatusReport(out, "SIMULATED", *cuFlag, -1, 0, parseGPUList(*gpuFlag))
		return nil
	}
	cfg := auth.Config{OAuthConfigPath: *oauthPath, AccessTokenEnv: os.Getenv("COLABLLM_ACCESS_TOKEN"), HTTPClient: &http.Client{Timeout: 15 * time.Second}}
	tok, err := auth.GetAccessToken(ctx, cfg)
	if err != nil {
		return err
	}
	st, err := colab.FetchAccountStatus(ctx, cfg.HTTPClient, colab.UserInfoURL, colab.CCUInfoURL, tok)
	if err != nil {
		return err
	}
	if st.UserInfoErr != nil {
		fmt.Fprintf(errOut, "warning: user-info unavailable: %v\n", st.UserInfoErr)
	}
	if st.CCUInfoErr != nil {
		fmt.Fprintf(errOut, "warning: ccu-info unavailable: %v\n", st.CCUInfoErr)
	}
	tier := string(st.UserInfo.SubscriptionTier)
	if tier == "" {
		tier = "UNKNOWN"
	}
	rate, assign := -1.0, 0
	if st.CCUInfoErr == nil {
		rate, assign = st.CCUInfo.ConsumptionRateHourly, st.CCUInfo.AssignmentsCount
	}
	printStatusReport(out, tier, st.EffectiveBalance(), rate, assign, st.EligibleGPUs())
	if *raw {
		fmt.Fprintf(out, "\n--- raw user-info ---\n%s\n\n--- raw ccu-info ---\n%s\n", st.RawUserInfo, st.RawCCUInfo)
	}
	return nil
}

func runModels(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("models", flag.ContinueOnError)
	gpuFlag := fs.String("gpu", "", "Filter models fitting comma-separated GPU codes")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*gpuFlag) != "" {
		if matches := catalog.MatchModels(parseGPUList(*gpuFlag)); len(matches) == 0 {
			fmt.Fprintf(out, "No catalog models fit GPU(s): %s\n", *gpuFlag)
		} else {
			printMatchesTable(out, matches)
		}
		return nil
	}
	w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "ID\tPARAMS\tQUANT\tMIN VRAM\tMIN TOTAL\tCTX\tTOK/S\tENGINE")
	for _, m := range catalog.Models() {
		fmt.Fprintf(w, "%s\t%s\t%s\t%d GB\t%d GB\t%dK\t~%d\t%s\n", m.ID, m.Params, m.Quant, m.MinVRAMGB, m.MinTotalGB, m.ContextK, m.EstTokPerSec, m.Engine)
	}
	return w.Flush()
}

func parseGPUList(s string) []string {
	seen := make(map[string]bool)
	var out []string
	for _, p := range strings.Split(s, ",") {
		if code := strings.ToUpper(strings.TrimSpace(p)); code != "" && !seen[code] {
			seen[code] = true
			out = append(out, code)
		}
	}
	return out
}

func printStatusReport(out io.Writer, tier string, balance, burn float64, assign int, codes []string) {
	fmt.Fprintf(out, "Plan Tier:       %s\nCompute Units:   %.2f CU\n", tier, balance)
	if burn >= 0 {
		fmt.Fprintf(out, "Active Runtimes: %d (current burn: %.2f CU/hr)\n", assign, burn)
	}
	fmt.Fprintln(out, "\nEligible GPUs:")
	if len(codes) == 0 {
		fmt.Fprintln(out, "  (none reported)")
	} else {
		w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
		fmt.Fprintln(w, "  CODE\tGPU\tVRAM\tRAM\tCU/HR\tEST. HOURS")
		for _, code := range codes {
			if g, ok := catalog.LookupGPU(code); !ok {
				fmt.Fprintf(w, "  %s\t(unmapped GPU)\t-\t-\t-\t-\n", code)
			} else {
				fmt.Fprintf(w, "  %s\t%s\t%d GB\t%d GB\t%.2f\t%.1f hr\n", g.Code, g.Name, g.VRAMGB, g.RAMGB, g.CUPerHour, catalog.HoursRemaining(balance, g.CUPerHour))
			}
		}
		_ = w.Flush()
	}
	fmt.Fprintln(out, "\nRunnable Models:")
	if matches := catalog.MatchModels(codes); len(matches) == 0 {
		fmt.Fprintln(out, "  (no catalog models match eligible GPUs)")
	} else {
		printMatchesTable(out, matches)
	}
}

func printMatchesTable(out io.Writer, matches []catalog.ModelMatch) {
	w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "  MODEL ID\tPARAMS\tQUANT\tBEST GPU\tCTX\tEST. TOK/S\tENGINE")
	for _, m := range matches {
		fmt.Fprintf(w, "  %s\t%s\t%s\t%s (%.2f CU/hr)\t%dK\t~%d\t%s\n", m.Model.ID, m.Model.Params, m.Model.Quant, m.BestGPU.Code, m.BestGPU.CUPerHour, m.Model.ContextK, m.Model.EstTokPerSec, m.Model.Engine)
	}
	_ = w.Flush()
}
