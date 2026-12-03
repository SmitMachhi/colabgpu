// cmd_ls.go implements `colabllm ls` and the bare-command interactive arrow-key TUI.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"

	"github.com/SmitMachhi/colabllm/internal/auth"
	"github.com/SmitMachhi/colabllm/internal/catalog"
	"github.com/SmitMachhi/colabllm/internal/colab"
	"github.com/SmitMachhi/colabllm/internal/hf"
	"github.com/SmitMachhi/colabllm/internal/tui"
)

func resolveTopHFModel(ctx context.Context, client *http.Client, eligible []string) (string, error) {
	if client == nil {
		client = auth.NewHTTPClient(12 * time.Second)
	}
	fits, err := hf.SearchGGUF(ctx, client, hf.DefaultAPIURL, "", eligible, nil, 1)
	if err != nil {
		return "", err
	}
	if len(fits) == 0 {
		return "", fmt.Errorf("no GGUF models returned by Hugging Face")
	}
	return fits[0].Model.ID, nil
}

type lsPayload struct {
	Tier         string               `json:"tier"`
	RawTier      string               `json:"raw_tier"`
	CCU          *colab.CCUInfo       `json:"ccu,omitempty"`
	Specs        []colab.UnlockedSpec `json:"specs"`
	EligibleGPUs []string             `json:"eligible_gpus"`
	EligibleTPUs []string             `json:"eligible_tpus,omitempty"`
	Models       []catalog.ModelFit   `json:"models"`
	Runtimes     []colab.Runtime      `json:"runtimes,omitempty"`
	WarmProxy    *colab.ProxyInfo     `json:"warm_proxy,omitempty"`
	OAuthPath    string               `json:"oauth_path"`
}

func cmdLS(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("ls", flag.ContinueOnError)
	jsonOut := fs.Bool("json", false, "Output machine-readable JSON")
	hfQuery := fs.String("hf", "", "Search Hugging Face GGUF models")
	port := fs.Int("port", 18100, "Local proxy port to check for warm runtime")
	oauthPath := fs.String("oauth-config", "", "Path to OAuth Desktop JSON")
	project := fs.String("project", "", "Google Cloud quota project ID")
	if err := fs.Parse(reorderFlags(args, map[string]bool{"hf": true, "port": true, "oauth-config": true, "project": true})); err != nil {
		return err
	}
	payload, err := gatherLS(ctx, *oauthPath, *project, *hfQuery, *port)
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

func gatherLS(ctx context.Context, oauthPath, project, hfQuery string, port int) (lsPayload, error) {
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
	var warm *colab.ProxyInfo
	if info, ok := colab.ProbeLocalProxy(ctx, port); ok {
		warm = &info
	}
	bench := catalog.LoadBench(benchPath())
	fits, err := hf.SearchGGUF(ctx, auth.NewHTTPClient(12*time.Second), hf.DefaultAPIURL, hfQuery, st.EligibleGPUs, bench, 12)
	if err != nil {
		return lsPayload{}, err
	}
	return lsPayload{
		Tier: st.Tier, RawTier: st.RawTier, CCU: st.CCU, Specs: st.Specs,
		EligibleGPUs: st.EligibleGPUs, EligibleTPUs: st.EligibleTPUs,
		Models: fits, Runtimes: st.ActiveRuntimes, WarmProxy: warm, OAuthPath: auth.DefaultOAuthPath(),
	}, nil
}

func summaryFromPayload(p lsPayload) tui.ComputeSummary {
	return tui.ComputeSummary{
		RawTier: p.RawTier, CCU: p.CCU, ActiveRuntimes: len(p.Runtimes),
		Specs: p.Specs, EligibleGPUs: p.EligibleGPUs, Warm: p.WarmProxy,
	}
}

func runTUI(ctx context.Context, in io.Reader, out io.Writer) error {
	f, ok := in.(*os.File)
	if !ok {
		printUsage(out)
		return nil
	}
	payload, err := gatherLS(ctx, "", "", "", 18100)
	if err != nil {
		return err
	}
	sum, fits, bench := summaryFromPayload(payload), payload.Models, catalog.LoadBench(benchPath())
	client := auth.NewHTTPClient(12 * time.Second)
	for {
		picked, hfQuery, quit, perr := tui.PickModel(f, out, sum, fits, bench)
		if perr != nil || quit {
			return perr
		}
		if hfQuery != "" {
			if found, serr := hf.SearchGGUF(ctx, client, hf.DefaultAPIURL, hfQuery, sum.EligibleGPUs, bench, 12); serr == nil && len(found) > 0 {
				fits = found
			}
			continue
		}
		return startAndChat(ctx, picked.Model.ID, picked.BestGPU, 18100, f, out)
	}
}
