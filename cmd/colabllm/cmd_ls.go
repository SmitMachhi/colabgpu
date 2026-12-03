// cmd_ls.go implements `colabllm ls` and the bare-command interactive arrow-key TUI.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/SmitMachhi/colabllm/internal/auth"
	"github.com/SmitMachhi/colabllm/internal/catalog"
	"github.com/SmitMachhi/colabllm/internal/colab"
	"github.com/SmitMachhi/colabllm/internal/hf"
	"github.com/SmitMachhi/colabllm/internal/tui"
)

type lsPayload struct {
	Tier      string             `json:"tier"`
	Plan      string             `json:"plan"`
	GPUs      []catalog.GPU      `json:"gpus"`
	Models    []catalog.ModelFit `json:"models"`
	Runtimes  []colab.Runtime    `json:"runtimes,omitempty"`
	WarmProxy *colab.ProxyInfo   `json:"warm_proxy,omitempty"`
	OAuthPath string             `json:"oauth_path"`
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
	var codes []string
	for _, g := range payload.GPUs {
		codes = append(codes, g.Code)
	}
	tui.RenderScreen(out, payload.Plan, planBadge(payload.Tier), codes, payload.WarmProxy, payload.Models, 0, false)
	return nil
}

func planBadge(tier string) string {
	if tier == "SIMULATED" {
		return "[PREVIEW]"
	}
	return "[LIVE]"
}

func gatherLS(ctx context.Context, oauthPath, project, gpuFlag, hfQuery string, port int) (lsPayload, error) {
	tier, codes, runtimes := "SIMULATED", catalog.ParseGPUList(gpuFlag), ([]colab.Runtime)(nil)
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
		tier, codes, runtimes = st.Tier, st.EligibleGPUs, st.ActiveRuntimes
	}
	var gpuObjs []catalog.GPU
	for _, c := range codes {
		if g, ok := catalog.LookupGPU(c); ok {
			gpuObjs = append(gpuObjs, g)
		}
	}
	var warm *colab.ProxyInfo
	if info, ok := colab.ProbeLocalProxy(ctx, port); ok {
		warm = &info
	}
	fits, err := resolveFits(ctx, codes, hfQuery)
	if err != nil {
		return lsPayload{}, err
	}
	return lsPayload{
		Tier: tier, Plan: catalog.DescribePlan(tier), GPUs: gpuObjs,
		Models: fits, Runtimes: runtimes, WarmProxy: warm, OAuthPath: auth.DefaultOAuthPath(),
	}, nil
}

func resolveFits(ctx context.Context, codes []string, hfQuery string) ([]catalog.ModelFit, error) {
	if strings.TrimSpace(hfQuery) == "" {
		return catalog.MatchModels(codes, catalog.LoadBench(benchPath())), nil
	}
	return hf.SearchGGUF(ctx, &http.Client{Timeout: 12 * time.Second}, hf.DefaultAPIURL, hfQuery, codes, 10)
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
	var codes []string
	for _, g := range payload.GPUs {
		codes = append(codes, g.Code)
	}
	fits := payload.Models
	for {
		picked, hfQuery, quit, perr := tui.PickModel(f, out, payload.Plan, planBadge(payload.Tier), codes, payload.WarmProxy, fits)
		if perr != nil || quit {
			return perr
		}
		if hfQuery != "" {
			if found, serr := resolveFits(ctx, codes, hfQuery); serr == nil && len(found) > 0 {
				fits = found
			}
			continue
		}
		return startAndChat(ctx, picked.Model.ID, picked.BestGPU.Code, 18100, f, out)
	}
}
