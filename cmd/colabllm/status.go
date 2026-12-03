// status.go handles `colabllm status` including offline preview and Hugging Face discovery.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"runtime"
	"strings"
	"time"

	"github.com/SmitMachhi/colabllm/internal/catalog"
	"github.com/SmitMachhi/colabllm/internal/colab"
	"github.com/SmitMachhi/colabllm/internal/hf"
	"github.com/SmitMachhi/colabllm/internal/ui"
)

func runStatus(ctx context.Context, args []string, out, errOut io.Writer) error {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	raw := fs.Bool("raw", false, "Print raw output from `colab usage`")
	plain := fs.Bool("plain", false, "Plain text output without colors")
	all := fs.Bool("all", false, "Show all built-in models in the catalog")
	hfFlag := fs.Bool("hf", false, "Fetch trending models from Hugging Face")
	query := fs.String("query", "", "Filter Hugging Face search (with --hf)")
	gpuFlag := fs.String("gpu", "", "Simulate offline with comma-separated GPU codes")
	cuFlag := fs.Float64("cu", 200, "Compute Units balance used with --gpu")
	refresh := fs.Bool("refresh", false, "Re-probe eligible GPUs instead of reading cache")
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
	c, err := colab.NewClient()
	if err != nil {
		if errors.Is(err, colab.ErrCLINotFound) {
			ui.RenderColabSetup(errOut, runtime.GOOS == "windows", ui.UseColor(errOut, *plain))
			return errAuthHandled
		}
		return err
	}
	st, err := c.FetchUsage(ctx)
	if err != nil {
		if errors.Is(err, colab.ErrNotSignedIn) {
			ui.RenderAuthHint(errOut, ui.UseColor(errOut, *plain))
			return errAuthHandled
		}
		return err
	}
	st.EligibleGPUs, _ = c.DiscoverGPUs(ctx, st, colab.DefaultGPUCachePath(), *refresh)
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
		Tier: st.Tier, Balance: st.Balance, Assignments: st.Assignments,
		EligibleCodes: st.EligibleGPUs, Matches: catalog.MatchModels(st.EligibleGPUs),
		ShowHF: showHF, HFQuery: query, HFRows: hfRows, HFErr: hfErr, Color: color,
	})
	if raw {
		fmt.Fprintf(out, "\n--- raw colab usage ---\n%s\n", st.RawUsage)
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
			ID:     m.ID,
			GPU:    m.BestGPU.Code,
			Size:   fmt.Sprintf("%.1f GB", m.SizeGB),
			Format: m.Format,
			Fit:    m.FitKind,
			EstTPS: m.EstTPS,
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
