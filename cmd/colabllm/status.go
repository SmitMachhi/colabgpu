// status.go handles `colabllm status` including offline preview and Hugging Face discovery.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/SmitMachhi/colabllm/internal/auth"
	"github.com/SmitMachhi/colabllm/internal/catalog"
	"github.com/SmitMachhi/colabllm/internal/colab"
	"github.com/SmitMachhi/colabllm/internal/hf"
	"github.com/SmitMachhi/colabllm/internal/ui"
)

func runStatus(ctx context.Context, args []string, out, errOut io.Writer) error {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	raw := fs.Bool("raw", false, "Print raw JSON from Google Colab endpoints")
	plain := fs.Bool("plain", false, "Plain text output without colors")
	all := fs.Bool("all", false, "Show all built-in models in the catalog")
	hfFlag := fs.Bool("hf", false, "Fetch trending models from Hugging Face")
	query := fs.String("query", "", "Filter Hugging Face search (with --hf)")
	gpuFlag := fs.String("gpu", "", "Simulate offline with comma-separated GPU codes")
	cuFlag := fs.Float64("cu", 200, "Compute Units balance used with --gpu")
	oauthPath := fs.String("oauth-config", "", "Path to Google OAuth Desktop client JSON")
	project := fs.String("project", "", "Google Cloud quota project ID")
	if err := fs.Parse(args); err != nil {
		return err
	}
	color := ui.UseColor(out, *plain)
	if *all {
		ui.RenderModels(out, nil, catalog.Models(), color)
		return nil
	}
	if strings.TrimSpace(*gpuFlag) != "" {
		printPreviewStatus(ctx, out, *gpuFlag, *cuFlag, *hfFlag, *query, color)
		return nil
	}
	cfg := authCfg(*oauthPath, *project, 15*time.Second)
	creds, err := auth.GetCredentials(ctx, cfg)
	if err != nil {
		if errors.Is(err, auth.ErrNotAuthenticated) {
			ui.RenderAuthHint(errOut, ui.UseColor(errOut, *plain))
			return errAuthHandled
		}
		return err
	}
	client := &colab.Client{Token: creds.AccessToken, QuotaProject: creds.QuotaProject, HTTP: cfg.HTTPClient}
	st, err := client.FetchAccountStatus(ctx)
	if err != nil {
		return err
	}
	printLiveStatus(ctx, out, st, *hfFlag, *query, color, *raw)
	return nil
}

func printPreviewStatus(ctx context.Context, out io.Writer, gpuFlag string, balance float64, showHF bool, query string, color bool) {
	if balance < 0 {
		balance = 0
	}
	codes := catalog.ParseGPUList(gpuFlag)
	hfRows, hfErr := maybeFetchHF(ctx, showHF, codes, query)
	ui.RenderStatus(out, ui.StatusView{
		Tier: "SIMULATED", Balance: balance,
		EligibleCodes: codes, Matches: catalog.MatchModels(codes),
		ShowHF: showHF, HFQuery: query, HFRows: hfRows, HFErr: hfErr, Color: color,
	})
}

func printLiveStatus(ctx context.Context, out io.Writer, st colab.AccountStatus, showHF bool, query string, color, raw bool) {
	hfRows, hfErr := maybeFetchHF(ctx, showHF, st.EligibleGPUs, query)
	ui.RenderStatus(out, ui.StatusView{
		Tier: st.Tier, Assignments: len(st.ActiveRuntimes),
		EligibleCodes: st.EligibleGPUs, Matches: catalog.MatchModels(st.EligibleGPUs),
		ShowHF: showHF, HFQuery: query, HFRows: hfRows, HFErr: hfErr, Color: color,
	})
	if raw {
		fmt.Fprintf(out, "\n--- raw subscription ---\n%s\n\n--- raw runtimespecs ---\n%s\n", st.RawSub, st.RawSpecs)
	}
}

func maybeFetchHF(ctx context.Context, enabled bool, gpuCodes []string, query string) ([]ui.HFModelRow, string) {
	if !enabled {
		return nil, ""
	}
	rows, err := fetchHFRows(ctx, gpuCodes, query)
	if err != nil {
		return nil, shortHFError(err)
	}
	return rows, ""
}

func fetchHFRows(ctx context.Context, gpuCodes []string, query string) ([]ui.HFModelRow, error) {
	client := &http.Client{Timeout: 15 * time.Second}
	models, err := hf.FetchModels(ctx, client, hf.DefaultAPIURL, query, hf.DefaultCachePath(), 40)
	if err != nil {
		return nil, err
	}
	matches := hf.MatchHardware(models, gpuCodes, 10)
	rows := make([]ui.HFModelRow, 0, len(matches))
	for _, m := range matches {
		rows = append(rows, ui.HFModelRow{
			ID: m.ID, GPU: m.BestGPU.Code, Size: fmt.Sprintf("%.1f GB", m.SizeGB),
			Format: m.Format, Fit: m.FitKind, EstTPS: m.EstTPS,
		})
	}
	return rows, nil
}

func shortHFError(err error) string {
	msg := err.Error()
	low := strings.ToLower(msg)
	switch {
	case strings.Contains(low, "x509"), strings.Contains(low, "tls"):
		return "Hugging Face TLS check failed (check system certs or proxy)"
	case strings.Contains(low, "timeout"), strings.Contains(low, "deadline"):
		return "Hugging Face request timed out"
	case strings.Contains(low, "no such host"):
		return "cannot reach Hugging Face (check internet connection)"
	case strings.HasPrefix(msg, "Hugging Face HTTP "):
		return msg
	}
	r := []rune(msg)
	if len(r) > 60 {
		return "Hugging Face lookup failed: " + string(r[:57]) + "..."
	}
	return "Hugging Face lookup failed: " + msg
}
