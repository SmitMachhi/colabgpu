// hf.go wires live Hugging Face model discovery into `colabllm status --hf`.
package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/SmitMachhi/colabllm/internal/hf"
	"github.com/SmitMachhi/colabllm/internal/ui"
)

func runHFDiscovery(ctx context.Context, out, errOut io.Writer, gpuCodes []string, query string, color bool) {
	client := &http.Client{Timeout: 15 * time.Second}
	models, err := hf.FetchModels(ctx, client, hf.DefaultAPIURL, query, hf.DefaultCachePath(), 40)
	if err != nil {
		fmt.Fprintf(errOut, "warning: Hugging Face lookup failed: %v\n", err)
		return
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
		})
	}
	ui.RenderHFSection(out, rows, query, color)
}
