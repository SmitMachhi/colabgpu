// cmd_ls.go implements `colabllm ls` and the bare-command interactive arrow-key TUI.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/SmitMachhi/colabllm/internal/auth"
	"github.com/SmitMachhi/colabllm/internal/catalog"
	"github.com/SmitMachhi/colabllm/internal/colab"
	"github.com/SmitMachhi/colabllm/internal/hf"
	"github.com/SmitMachhi/colabllm/internal/tui"
)

type lsPayload struct {
	Tier        string             `json:"tier"`
	RawTier     string             `json:"raw_tier,omitempty"`
	Plan        string             `json:"plan"`
	AllowanceCU int                `json:"allowance_cu,omitempty"`
	GPUs        []catalog.GPU      `json:"gpus"`
	GPUDetails  []tui.GPUView      `json:"gpu_details,omitempty"`
	TPUs        []string           `json:"tpus,omitempty"`
	Models      []catalog.ModelFit `json:"models"`
	ModelSource string             `json:"model_source,omitempty"`
	Runtimes    []colab.Runtime    `json:"runtimes,omitempty"`
	WarmProxy   *colab.ProxyInfo   `json:"warm_proxy,omitempty"`
	OAuthPath   string             `json:"oauth_path"`
}

func cmdLS(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("ls", flag.ContinueOnError)
	jsonOut := fs.Bool("json", false, "Output machine-readable JSON")
	hfQuery := fs.String("hf", "", "Search Hugging Face GGUF models")
	gpuFlag := fs.String("gpu", "", "Preview with comma-separated GPU codes offline")
	port := fs.Int("port", 18100, "Local proxy port to check for warm runtime")
	oauthPath := fs.String("oauth-config", "", "Path to OAuth Desktop JSON")
	project := fs.String("project", "", "Google Cloud quota project ID")
	if err := fs.Parse(reorderFlags(args, map[string]bool{"hf": true, "gpu": true, "port": true, "oauth-config": true, "project": true})); err != nil {
		return err
	}
	payload, err := gatherLS(ctx, *oauthPath, *project, *gpuFlag, *hfQuery, *port)
	if err != nil {
		return err
	}
	if *jsonOut {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(payload)
	}
	tui.RenderScreen(out, summaryFromPayload(payload), payload.Models, 0, false)
	return nil
}

func planBadge(tier string) string {
	if tier == "SIMULATED" {
		return "[PREVIEW]"
	}
	return "[LIVE]"
}

func gatherLS(ctx context.Context, oauthPath, project, gpuFlag, hfQuery string, port int) (lsPayload, error) {
	tier, rawTier, codes := "SIMULATED", "", catalog.ParseGPUList(gpuFlag)
	var shapes map[string][]string
	var tpus []string
	var runtimes []colab.Runtime
	if strings.TrimSpace(gpuFlag) == "" {
		cfg := authConfig(oauthPath, project, 15*time.Second)
		creds, err := auth.GetCredentials(ctx, cfg)
		if err != nil {
			return lsPayload{}, mapAuthErr(err)
		}
		cl := &colab.Client{Token: creds.AccessToken, QuotaProject: creds.QuotaProject, HTTP: cfg.HTTPClient}
		st, err := cl.FetchAccountStatus(ctx)
		if err != nil {
			return lsPayload{}, err
		}
		tier, rawTier, codes, shapes, tpus, runtimes = st.Tier, st.RawTier, st.EligibleGPUs, st.GPUShapes, st.EligibleTPUs, st.ActiveRuntimes
	}
	allowance := catalog.PlanAllowanceCU(tier)
	gpuObjs := catalog.FittingGPUs(0, codes)
	gpuViews := buildGPUViews(gpuObjs, shapes, allowance)
	var warm *colab.ProxyInfo
	if info, ok := colab.ProbeLocalProxy(ctx, port); ok {
		warm = &info
	}
	fits, src, err := resolveFits(ctx, tier, codes, hfQuery)
	if err != nil {
		return lsPayload{}, err
	}
	return lsPayload{
		Tier: tier, RawTier: rawTier, Plan: catalog.DescribePlan(tier), AllowanceCU: allowance,
		GPUs: gpuObjs, GPUDetails: gpuViews, TPUs: tpus, Models: fits, ModelSource: src,
		Runtimes: runtimes, WarmProxy: warm, OAuthPath: auth.DefaultOAuthPath(),
	}, nil
}

func buildGPUViews(gpus []catalog.GPU, shapes map[string][]string, allowance int) []tui.GPUView {
	views := make([]tui.GPUView, 0, len(gpus))
	for _, g := range gpus {
		hrs := 0.0
		if allowance > 0 && g.CUPerHour > 0 {
			hrs = float64(allowance) / g.CUPerHour
		}
		views = append(views, tui.GPUView{GPU: g, Shapes: shapes[g.Code], HoursEst: hrs})
	}
	return views
}

func resolveFits(ctx context.Context, tier string, codes []string, hfQuery string) ([]catalog.ModelFit, string, error) {
	client := &http.Client{Timeout: 12 * time.Second}
	if strings.TrimSpace(hfQuery) != "" {
		fits, err := hf.SearchGGUF(ctx, client, hf.DefaultAPIURL, hfQuery, codes, "", 12)
		return fits, "live Hugging Face search", err
	}
	if tier == "SIMULATED" {
		return catalog.MatchModels(codes, catalog.LoadBench(benchPath())), "built-in catalog", nil
	}
	cache := filepath.Join(auth.DefaultDir(), "hf_cache.json")
	if fits, err := hf.SearchGGUF(ctx, client, hf.DefaultAPIURL, "", codes, cache, 12); err == nil && len(fits) > 0 {
		return fits, "live Hugging Face GGUF", nil
	}
	return catalog.MatchModels(codes, catalog.LoadBench(benchPath())), "built-in catalog (HF offline)", nil
}

func summaryFromPayload(p lsPayload) tui.ComputeSummary {
	codes := make([]string, 0, len(p.GPUs))
	for _, g := range p.GPUs {
		codes = append(codes, g.Code)
	}
	return tui.ComputeSummary{
		PlanName: p.Plan, RawTier: p.RawTier, Badge: planBadge(p.Tier),
		AllowanceCU: p.AllowanceCU, ActiveRuntimes: len(p.Runtimes),
		GPUs: p.GPUDetails, EligibleCodes: codes, TPUs: p.TPUs,
		ModelSource: p.ModelSource, Warm: p.WarmProxy,
	}
}

func runTUI(ctx context.Context, in io.Reader, out io.Writer) error {
	f, ok := in.(*os.File)
	if !ok {
		printUsage(out)
		return nil
	}
	payload, err := gatherLS(ctx, "", "", "", "", 18100)
	if err != nil {
		return err
	}
	sum, fits, bench := summaryFromPayload(payload), payload.Models, catalog.LoadBench(benchPath())
	for {
		picked, hfQuery, quit, perr := tui.PickModel(f, out, sum, fits, bench)
		if perr != nil || quit {
			return perr
		}
		if hfQuery != "" {
			if found, src, serr := resolveFits(ctx, payload.Tier, sum.EligibleCodes, hfQuery); serr == nil && len(found) > 0 {
				fits, sum.ModelSource = found, src
			}
			continue
		}
		return startAndChat(ctx, picked.Model.ID, picked.BestGPU.Code, 18100, f, out)
	}
}
