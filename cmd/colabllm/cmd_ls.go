// cmd_ls.go implements `colabllm status` (`ls`) and the 2-screen interactive picker + PQC gateway UI.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/SmitMachhi/colabllm/internal/auth"
	"github.com/SmitMachhi/colabllm/internal/catalog"
	"github.com/SmitMachhi/colabllm/internal/colab"
	"github.com/SmitMachhi/colabllm/internal/hf"
	"github.com/SmitMachhi/colabllm/internal/opencode"
	"github.com/SmitMachhi/colabllm/internal/tui"
)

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
	st, err := cl.FetchAccountStatus(ctx)
	if err != nil {
		return lsPayload{}, err
	}
	var warm *colab.ProxyInfo
	if info, ok := colab.ProbeLocalProxy(ctx, auth.DefaultDir(), port); ok {
		warm = &info
	}
	fits, err := fetchModelsForQuery(ctx, st.EligibleGPUs, hfQuery)
	if err != nil {
		return lsPayload{}, err
	}
	return lsPayload{
		Tier: st.Tier, RawTier: st.RawTier, CCU: st.CCU, Specs: st.Specs,
		EligibleGPUs: st.EligibleGPUs, EligibleTPUs: st.EligibleTPUs,
		Models: fits, Runtimes: st.ActiveRuntimes, WarmProxy: warm, OAuthPath: auth.DefaultOAuthPath(),
	}, nil
}

func fetchModelsForQuery(ctx context.Context, eligible []string, query string) ([]catalog.ModelFit, error) {
	client, bench := auth.NewHTTPClient(12*time.Second), catalog.LoadBench(benchPath())
	norm := hf.NormalizeRepoInput(query)
	if strings.Contains(norm, "/") {
		gpu := ""
		if len(eligible) > 0 {
			gpu = eligible[0]
		}
		if one, err := hf.FetchRepo(ctx, client, hf.DefaultAPIURL, norm, gpu, bench); err == nil {
			return []catalog.ModelFit{one}, nil
		}
	}
	return hf.SearchGGUF(ctx, client, hf.DefaultAPIURL, query, eligible, bench, 12)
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
		TierLabel: label, RawTier: p.RawTier, CCU: p.CCU, ActiveRuntimes: len(p.Runtimes),
		Specs: p.Specs, EligibleGPUs: p.EligibleGPUs, SelectedGPU: gpu, Warm: p.WarmProxy,
	}
}

func runTUI(ctx context.Context, in io.Reader, out io.Writer) error {
	f, ok := in.(*os.File)
	if !ok {
		printUsage(out)
		return nil
	}
	payload, err := gatherLS(ctx, "", "", "", 18100)
	if errors.Is(err, auth.ErrNotAuthenticated) {
		if lerr := cmdLogin(ctx, nil, f, out); lerr != nil {
			return lerr
		}
		payload, err = gatherLS(ctx, "", "", "", 18100)
	}
	if err != nil {
		return err
	}
	sum, fits := summaryFromPayload(payload), payload.Models
	for {
		gpu, quit, perr := tui.PickGPU(f, out, sum)
		if perr != nil || quit {
			return perr
		}
		sum.SelectedGPU = gpu
		for {
			modelID, isQuery, goBack, quitM, merr := tui.PickModel(f, out, sum, fits)
			if merr != nil || quitM {
				return merr
			}
			if goBack {
				break
			}
			if isQuery {
				if found, ferr := fetchModelsForQuery(ctx, []string{gpu}, modelID); ferr == nil && len(found) > 0 {
					if strings.Contains(hf.NormalizeRepoInput(modelID), "/") {
						return deployAndServeInteractive(ctx, found[0].Model.ID, gpu, f, out)
					}
					fits = found
				}
				continue
			}
			return deployAndServeInteractive(ctx, modelID, gpu, f, out)
		}
	}
}

func deployAndServeInteractive(ctx context.Context, modelID, gpuCode string, in io.Reader, out io.Writer) error {
	return startInteractiveSession(ctx, modelID, gpuCode, 18100, in, out, func(info colab.ProxyInfo) string {
		cfgPath, err := opencode.Configure("", info)
		if err != nil {
			return "error: " + err.Error()
		}
		return cfgPath
	})
}
