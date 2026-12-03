// pick.go runs the friction-free Best->Worst model picker (`colabllm` / `colabllm pick`).
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/SmitMachhi/colabllm/internal/auth"
	"github.com/SmitMachhi/colabllm/internal/catalog"
	"github.com/SmitMachhi/colabllm/internal/colab"
	"github.com/SmitMachhi/colabllm/internal/hf"
	"github.com/SmitMachhi/colabllm/internal/tools"
	"github.com/SmitMachhi/colabllm/internal/ui"
)

func runPick(ctx context.Context, args []string, in io.Reader, out, errOut io.Writer) error {
	fs := flag.NewFlagSet("pick", flag.ContinueOnError)
	gpuFlag := fs.String("gpu", "", "Simulate offline with comma-separated GPU codes")
	cuFlag := fs.Float64("cu", 200, "Compute Units balance used with --gpu")
	query := fs.String("query", "", "Filter Hugging Face search")
	port := fs.Int("port", 18100, "Local loopback proxy port")
	oauthPath := fs.String("oauth-config", "", "Path to Google OAuth Desktop client JSON")
	project := fs.String("project", "", "Google Cloud quota project ID")
	tool := fs.String("tool", "", "Auto-launch coding tool (claude, codex, opencode)")
	claude := fs.Bool("claude", false, "Auto-launch Claude Code once model is ready")
	codex := fs.Bool("codex", false, "Auto-launch Codex once model is ready")
	opencode := fs.Bool("opencode", false, "Auto-launch OpenCode once model is ready")
	noBoot := fs.Bool("no-boot", false, "Skip remote Jupyter runner auto-boot")
	dryRun := fs.Bool("dry-run", false, "Print resolved launch plan instead of creating runtime")
	plain := fs.Bool("plain", false, "Plain text output without colors")
	if err := fs.Parse(args); err != nil {
		return err
	}
	toolName, err := tools.ResolveToolFlag(*tool, *claude, *codex, *opencode)
	if err != nil {
		return err
	}
	cfg := authCfg(*oauthPath, *project, 15*time.Second)
	tier, balance, gpus, forceDry, err := resolvePickHardware(ctx, cfg, *gpuFlag, *cuFlag, *plain, in, out, errOut)
	if err != nil {
		return err
	}
	items, note := buildPickItems(ctx, tier, gpus, *query, balance)
	color := ui.UseColor(out, *plain)
	ui.RenderPicker(out, tier, balance, gpus, items, note, color)
	if len(items) == 0 {
		return nil
	}
	idx, err := promptChoice(in, out, len(items))
	if err != nil || idx < 0 {
		return err
	}
	plan, err := colab.BuildLaunchPlan(items[idx].ID, items[idx].GPU, *port)
	if err != nil {
		return err
	}
	if *dryRun || forceDry {
		printDryPlan(out, plan, toolName, color)
		return nil
	}
	opts := launchOpts{tool: toolName, skipBoot: *noBoot, forcedGPU: false, plain: *plain, color: color, in: in}
	return launchLive(ctx, cfg, out, errOut, plan, gpus, opts)
}

func resolvePickHardware(ctx context.Context, cfg auth.Config, gpuFlag string, cu float64, plain bool, in io.Reader, out, errOut io.Writer) (string, float64, []string, bool, error) {
	if strings.TrimSpace(gpuFlag) != "" {
		if cu < 0 {
			cu = 0
		}
		return "SIMULATED", cu, catalog.ParseGPUList(gpuFlag), true, nil
	}
	creds, err := auth.GetCredentials(ctx, cfg)
	if errors.Is(err, auth.ErrNotAuthenticated) {
		if lerr := auth.Login(ctx, cfg, in, out, errOut); lerr != nil {
			var noCfg *auth.NoOAuthConfigError
			if errors.As(lerr, &noCfg) {
				ui.RenderLoginSetup(errOut, noCfg.Path, ui.UseColor(errOut, plain))
				return "", 0, nil, false, errAuthHandled
			}
			return "", 0, nil, false, lerr
		}
		creds, err = auth.GetCredentials(ctx, cfg)
	}
	if err != nil {
		return "", 0, nil, false, err
	}
	client := &colab.Client{Token: creds.AccessToken, QuotaProject: creds.QuotaProject, HTTP: cfg.HTTPClient}
	st, err := client.FetchAccountStatus(ctx)
	if err != nil {
		return "", 0, nil, false, err
	}
	return st.Tier, 0, st.EligibleGPUs, false, nil
}

func buildPickItems(ctx context.Context, tier string, gpus []string, query string, balance float64) ([]ui.PickerItem, string) {
	client := &http.Client{Timeout: 15 * time.Second}
	models, err := hf.FetchModels(ctx, client, hf.DefaultAPIURL, query, hf.DefaultCachePath(), 40)
	if err == nil {
		if matches := hf.MatchHardware(models, gpus, 10); len(matches) > 0 {
			items := make([]ui.PickerItem, 0, len(matches))
			for _, m := range matches {
				items = append(items, ui.PickerItem{
					ID: m.ID, GPU: m.BestGPU.Code, Size: fmt.Sprintf("%.1f GB", m.SizeGB),
					Format: m.Format, Fit: m.FitKind, EstTPS: m.EstTPS,
					Hours: formatHoursCell(tier, balance, m.BestGPU.CUPerHour),
				})
			}
			return items, ""
		}
	}
	cat := catalog.MatchModels(gpus)
	items := make([]ui.PickerItem, 0, len(cat))
	for _, m := range cat {
		items = append(items, ui.PickerItem{
			ID: m.Model.ID, GPU: m.BestGPU.Code, Size: fmt.Sprintf("%d GB", m.Model.MinVRAMGB),
			Format: m.Model.Quant, Fit: "GPU", EstTPS: m.Model.EstTokPerSec,
			Hours: formatHoursCell(tier, balance, m.BestGPU.CUPerHour),
		})
	}
	if err != nil {
		return items, "Showing built-in models (Hugging Face unavailable)."
	}
	return items, ""
}

func formatHoursCell(tier string, balance, cuPerHour float64) string {
	if tier != "SIMULATED" && balance <= 0 {
		if tier == "FREE" {
			return "free"
		}
		return "included"
	}
	return fmt.Sprintf("%.1f hrs", catalog.HoursRemaining(balance, cuPerHour))
}

func promptChoice(in io.Reader, out io.Writer, maxN int) (int, error) {
	fmt.Fprintf(out, "  Pick [1-%d] (Enter = 1, q = quit): ", maxN)
	line, err := bufio.NewReader(in).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return -1, err
	}
	if errors.Is(err, io.EOF) && line == "" {
		return -1, nil
	}
	s := strings.ToLower(strings.TrimSpace(line))
	if s == "" {
		return 0, nil
	}
	if s == "q" || s == "quit" {
		return -1, nil
	}
	n, perr := strconv.Atoi(s)
	if perr != nil || n < 1 || n > maxN {
		return -1, fmt.Errorf("invalid choice %q (choose 1-%d or q)", s, maxN)
	}
	return n - 1, nil
}
