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
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/SmitMachhi/colabllm/internal/catalog"
	"github.com/SmitMachhi/colabllm/internal/colab"
	"github.com/SmitMachhi/colabllm/internal/hf"
	"github.com/SmitMachhi/colabllm/internal/ui"
)

func runPick(ctx context.Context, args []string, in io.Reader, out, errOut io.Writer) error {
	fs := flag.NewFlagSet("pick", flag.ContinueOnError)
	gpuFlag := fs.String("gpu", "", "Simulate offline with comma-separated GPU codes")
	cuFlag := fs.Float64("cu", 200, "Compute Units balance used with --gpu")
	query := fs.String("query", "", "Filter Hugging Face search")
	port := fs.Int("port", 18100, "Local loopback port for forwarding")
	session := fs.String("session", "colabllm", "Colab session name")
	refresh := fs.Bool("refresh", false, "Re-probe eligible GPUs instead of reading cache")
	dryRun := fs.Bool("dry-run", false, "Print resolved launch plan instead of starting VM")
	plain := fs.Bool("plain", false, "Plain text output without colors")
	if err := fs.Parse(args); err != nil {
		return err
	}
	tier, balance, gpus, forceDry, hwNote, err := resolvePickHardware(ctx, *gpuFlag, *cuFlag, *refresh, in, out, errOut)
	if err != nil {
		return err
	}
	items, hfNote := buildPickItems(ctx, gpus, *query, balance)
	note := strings.TrimSpace(hwNote + " " + hfNote)
	color := ui.UseColor(out, *plain)
	ui.RenderPicker(out, tier, balance, gpus, items, note, color)
	if len(items) == 0 {
		return nil
	}
	idx, err := promptChoice(in, out, len(items))
	if err != nil || idx < 0 {
		return err
	}
	chosen := items[idx]
	plan, err := colab.BuildLaunchPlan(chosen.ID, chosen.GPU, *session, *port)
	if err != nil {
		return err
	}
	if *dryRun || forceDry {
		ui.RenderRunPlan(out, plan.ModelID, plan.GPU, plan.Session, plan.Runner, plan.LocalPort, plan.Steps, true, color)
		return nil
	}
	return launchLive(ctx, out, errOut, plan, gpus, false, *plain, color)
}

func resolvePickHardware(ctx context.Context, gpuFlag string, cu float64, refresh bool, in io.Reader, out, errOut io.Writer) (string, float64, []string, bool, string, error) {
	if strings.TrimSpace(gpuFlag) != "" {
		if cu < 0 {
			cu = 0
		}
		return "SIMULATED", cu, catalog.ParseGPUList(gpuFlag), true, "", nil
	}
	c, err := colab.NewClient()
	if err != nil {
		if errors.Is(err, colab.ErrCLINotFound) {
			note := "Preview mode (install google-colab-cli for live GPUs)."
			if runtime.GOOS == "windows" {
				note = "Preview mode (install google-colab-cli in WSL for live GPUs)."
			}
			return "SIMULATED", 200, []string{"T4", "L4", "A100", "G4"}, true, note, nil
		}
		return "", 0, nil, false, "", err
	}
	st, err := c.FetchUsage(ctx)
	if errors.Is(err, colab.ErrNotSignedIn) {
		if lerr := c.Login(ctx, in, out, errOut); lerr != nil {
			return "", 0, nil, false, "", lerr
		}
		st, err = c.FetchUsage(ctx)
	}
	if err != nil {
		return "", 0, nil, false, "", err
	}
	gpus, _ := c.DiscoverGPUs(ctx, st, colab.DefaultGPUCachePath(), refresh)
	return st.Tier, st.Balance, gpus, false, "", nil
}

func buildPickItems(ctx context.Context, gpus []string, query string, balance float64) ([]ui.PickerItem, string) {
	client := &http.Client{Timeout: 15 * time.Second}
	models, err := hf.FetchModels(ctx, client, hf.DefaultAPIURL, query, hf.DefaultCachePath(), 40)
	if err == nil {
		if matches := hf.MatchHardware(models, gpus, 10); len(matches) > 0 {
			items := make([]ui.PickerItem, 0, len(matches))
			for _, m := range matches {
				items = append(items, ui.PickerItem{
					ID: m.ID, GPU: m.BestGPU.Code, Size: fmt.Sprintf("%.1f GB", m.SizeGB),
					Format: m.Format, Fit: m.FitKind, EstTPS: m.EstTPS,
					Hours: fmt.Sprintf("%.1f hrs", catalog.HoursRemaining(balance, m.BestGPU.CUPerHour)),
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
			Hours: fmt.Sprintf("%.1f hrs", catalog.HoursRemaining(balance, m.BestGPU.CUPerHour)),
		})
	}
	if err != nil {
		return items, "Showing built-in models (Hugging Face unavailable)."
	}
	return items, ""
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
