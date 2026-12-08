// cmd_ls.go implements `colabgpu status` and concurrent live account/HF model discovery.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/SmitMachhi/colabgpu/internal/auth"
	"github.com/SmitMachhi/colabgpu/internal/catalog"
	"github.com/SmitMachhi/colabgpu/internal/colab"
	"github.com/SmitMachhi/colabgpu/internal/hf"
	"github.com/SmitMachhi/colabgpu/internal/tui"
)

type lsPayload struct {
	Tier         string                 `json:"tier"`
	RawTier      string                 `json:"raw_tier"`
	CCU          *colab.CCUInfo         `json:"ccu,omitempty"`
	CCUError     string                 `json:"ccu_error,omitempty"`
	Specs        []colab.UnlockedSpec   `json:"specs"`
	EligibleGPUs []string               `json:"eligible_gpus"`
	EligibleTPUs []string               `json:"eligible_tpus,omitempty"`
	Models       []catalog.ModelFit     `json:"models"`
	Runtimes     []colab.Runtime        `json:"runtimes,omitempty"`
	Running      []colab.RunningRuntime `json:"running,omitempty"`
	WarmProxy    *colab.ProxyInfo       `json:"warm_proxy,omitempty"`
	OAuthPath    string                 `json:"oauth_path"`
}

func cmdLS(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	jsonOut := fs.Bool("json", false, "Output machine-readable JSON")
	hfQuery := fs.String("hf", "", "Search Hugging Face GGUF LLMs or pass org/repo")
	port := fs.Int("port", 18100, "Local PQC proxy port")
	oauthPath := fs.String("oauth-config", "", "Path to OAuth Desktop JSON")
	project := fs.String("project", "", "Google Cloud quota project ID")
	if err := fs.Parse(reorderFlags(args, map[string]bool{"hf": true, "port": true, "oauth-config": true, "project": true})); err != nil {
		return err
	}
	query := strings.TrimSpace(*hfQuery)
	if query == "" && fs.NArg() > 0 {
		query = strings.TrimSpace(strings.Join(fs.Args(), " "))
	}
	payload, err := gatherLS(ctx, *oauthPath, *project, query, *port)
	if err != nil {
		return err
	}
	if *jsonOut {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(payload)
	}
	tui.RenderScreen(out, summaryFromPayload(payload), payload.Models, query, 0, false)
	return nil
}

func gatherLS(ctx context.Context, oauthPath, project, hfQuery string, port int) (lsPayload, error) {
	cfg := authConfig(oauthPath, project, 15*time.Second)
	creds, err := auth.GetCredentials(ctx, cfg)
	if err != nil {
		return lsPayload{}, mapAuthErr(err)
	}
	cl := &colab.Client{Token: creds.AccessToken, QuotaProject: creds.QuotaProject, HTTP: cfg.HTTPClient}
	var st colab.AccountStatus
	var fits []catalog.ModelFit
	var stErr, hfErr error
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); st, stErr = cl.FetchAccountStatus(ctx) }()
	go func() { defer wg.Done(); fits, hfErr = fetchModelsForQuery(ctx, "G4", hfQuery) }()
	wg.Wait()
	if stErr != nil {
		return lsPayload{}, stErr
	}
	if hfErr != nil {
		return lsPayload{}, hfErr
	}
	fits = filterStatusFits(fits, st.EligibleGPUs, hfQuery)
	if len(st.EligibleGPUs) > 0 {
		applyBenchGPU(fits, st.EligibleGPUs[0])
	}
	var warm *colab.ProxyInfo
	if info, ok := colab.ProbeLocalProxy(ctx, auth.DefaultDir(), port); ok {
		warm = &info
	}
	var running []colab.RunningRuntime
	if len(st.ActiveRuntimes) > 0 || warm != nil {
		running = colab.ProbeRunningRuntimes(ctx, cl, st.ActiveRuntimes, warm)
	}
	return lsPayload{
		Tier: st.Tier, RawTier: st.RawTier, CCU: st.CCU, CCUError: st.CCUError, Specs: st.Specs,
		EligibleGPUs: st.EligibleGPUs, EligibleTPUs: st.EligibleTPUs,
		Models: fits, Runtimes: st.ActiveRuntimes, Running: running, WarmProxy: warm, OAuthPath: auth.DefaultOAuthPath(),
	}, nil
}

func filterStatusFits(fits []catalog.ModelFit, eligible []string, query string) []catalog.ModelFit {
	if query != "" {
		return fits
	}
	allowNinfer := hasGPUCode(eligible, "G4")
	out := make([]catalog.ModelFit, 0, min(len(fits), 5))
	for _, f := range fits {
		if f.Model.IsNinfer && !allowNinfer {
			continue
		}
		out = append(out, f)
		if len(out) >= 5 {
			break
		}
	}
	return out
}

func applyBenchGPU(fits []catalog.ModelFit, gpu string) {
	bench := catalog.LoadBench(benchPath())
	for i := range fits {
		fits[i].BestGPU = gpu
		fits[i].MeasuredTPS = bench[fits[i].Model.ID+"@"+gpu]
	}
}

func fetchModelsForQuery(ctx context.Context, gpu, query string) ([]catalog.ModelFit, error) {
	limit := 5
	if strings.TrimSpace(query) == "" {
		limit = 8
	}
	return fetchModelsForCategory(ctx, gpu, "trending", query, limit)
}

func fetchModelsForCategory(ctx context.Context, gpu, category, query string, limit int) ([]catalog.ModelFit, error) {
	client, bench := auth.NewHTTPClient(12*time.Second), catalog.LoadBench(benchPath())
	norm := hf.NormalizeRepoInput(query)
	if strings.Contains(norm, "/") {
		one, err := hf.FetchRepo(ctx, client, hf.DefaultAPIURL, norm, gpu, bench)
		if err != nil {
			return nil, err
		}
		return []catalog.ModelFit{one}, nil
	}
	var eligible []string
	if gpu != "" {
		eligible = []string{gpu}
	}
	return hf.SearchCategory(ctx, client, hf.DefaultAPIURL, category, query, eligible, bench, limit)
}

func summaryFromPayload(p lsPayload) tui.ComputeSummary {
	gpu := ""
	if len(p.EligibleGPUs) > 0 {
		gpu = p.EligibleGPUs[0]
	}
	label := p.RawTier
	switch p.Tier {
	case "PRO_PLUS":
		label = "Pro+"
	case "PRO":
		label = "Pro"
	case "FREE":
		label = "Free"
	}
	return tui.ComputeSummary{
		TierLabel: label, RawTier: p.RawTier, CCU: p.CCU, CCUError: p.CCUError,
		ActiveRuntimes: len(p.Runtimes), Running: p.Running, Specs: p.Specs, EligibleGPUs: p.EligibleGPUs,
		SelectedGPU: gpu, Warm: p.WarmProxy,
	}
}
