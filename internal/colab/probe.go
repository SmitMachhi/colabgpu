// probe.go inspects active Colab runtimes and queries live /v1/models endpoints concurrently.
package colab

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

type RunningRuntime struct {
	RuntimeName string   `json:"runtime_name"`
	GPU         string   `json:"gpu"`
	Shape       string   `json:"shape,omitempty"`
	Models      []string `json:"models,omitempty"`
	LocalURL    string   `json:"local_url,omitempty"`
	BaseURL     string   `json:"base_url,omitempty"`
}

// ProbeRunningRuntimes concurrently probes active Colab runtimes for live served AI models.
func ProbeRunningRuntimes(ctx context.Context, client *http.Client, runtimes []Runtime, warm *ProxyInfo) []RunningRuntime {
	if client == nil {
		client = &http.Client{Timeout: 2 * time.Second, Transport: envTransport()}
	}
	pctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	out := make([]RunningRuntime, len(runtimes))
	var wg sync.WaitGroup
	for i, rt := range runtimes {
		wg.Add(1)
		go func(idx int, r Runtime) {
			defer wg.Done()
			out[idx] = probeOneRuntime(pctx, client, r, warm)
		}(i, rt)
	}
	wg.Wait()

	if warm != nil && !hasMatchedWarm(out, warm.RuntimeName) {
		var models []string
		if warm.Model != "" {
			models = []string{warm.Model}
		}
		out = append(out, RunningRuntime{
			RuntimeName: warm.RuntimeName, GPU: warm.GPU, Shape: warm.Shape,
			Models: models, LocalURL: warm.LocalURL, BaseURL: warm.BaseURL,
		})
	}
	return out
}

func probeOneRuntime(ctx context.Context, client *http.Client, rt Runtime, warm *ProxyInfo) RunningRuntime {
	gpu := strings.TrimSpace(rt.RuntimeSpec.Accelerator)
	if gpu == "" || strings.EqualFold(gpu, "NONE") {
		gpu = "CPU"
	}
	models := probeRuntimeModels(ctx, client, rt.ConnectionInfo)
	item := RunningRuntime{
		RuntimeName: rt.Name,
		GPU:         gpu,
		Shape:       strings.TrimSpace(rt.RuntimeSpec.Shape),
		Models:      models,
	}
	if warm != nil && warm.RuntimeName == rt.Name {
		item.LocalURL, item.BaseURL = warm.LocalURL, warm.BaseURL
		if len(item.Models) == 0 && warm.Model != "" {
			item.Models = []string{warm.Model}
		}
	}
	return item
}

func probeRuntimeModels(ctx context.Context, client *http.Client, conn ConnectionInfo) []string {
	rawBase := strings.TrimRight(strings.TrimSpace(conn.URL), "/")
	if rawBase == "" {
		return nil
	}
	if portURL, err := PortProxyURL(rawBase, 8000); err == nil {
		if m := fetchServedModels(ctx, client, strings.TrimRight(portURL, "/")+"/v1/models", conn.Token); len(m) > 0 {
			return m
		}
	}
	return fetchServedModels(ctx, client, rawBase+"/proxy/8000/v1/models", conn.Token)
}

func fetchServedModels(ctx context.Context, client *http.Client, url, token string) []string {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil
	}
	req.Header.Set("X-Colab-Client-Agent", "colab-cli")
	if token != "" {
		req.Header.Set("X-Colab-Runtime-Proxy-Token", token)
	}
	resp, err := client.Do(req)
	if err != nil || resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if resp != nil {
			resp.Body.Close()
		}
		return nil
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<18))
	if err != nil {
		return nil
	}
	var payload struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if json.Unmarshal(raw, &payload) != nil {
		return nil
	}
	var models []string
	for _, d := range payload.Data {
		if id := strings.TrimSpace(d.ID); id != "" {
			models = append(models, id)
		}
	}
	return models
}

func hasMatchedWarm(list []RunningRuntime, rtName string) bool {
	if rtName == "" {
		return false
	}
	for _, r := range list {
		if r.RuntimeName == rtName {
			return true
		}
	}
	return false
}
