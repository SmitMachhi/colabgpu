// serve.go builds loopback-only Colab GPU launch plans and a local proxy (zero 0.0.0.0 binds).
package colab

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"time"

	"github.com/SmitMachhi/colabllm/internal/catalog"
)

// LaunchPlan holds the resolved GPU, runner, remote serve command, local port, and API steps.
type LaunchPlan struct {
	ModelID    string
	GPU        string
	Runner     string
	RemoteCmd  string
	LocalPort  int
	RemotePort int
	Steps      []string
}

// BuildLaunchPlan resolves a built-in preset or Hugging Face repo ID into a LaunchPlan.
func BuildLaunchPlan(modelID, gpuOverride string, localPort int) (LaunchPlan, error) {
	id := strings.TrimSpace(modelID)
	if id == "" {
		return LaunchPlan{}, fmt.Errorf("model ID is required")
	}
	if localPort <= 0 {
		localPort = 18100
	}
	gpu := ""
	if strings.TrimSpace(gpuOverride) != "" {
		g, ok := catalog.LookupGPU(gpuOverride)
		if !ok {
			return LaunchPlan{}, fmt.Errorf("unknown GPU %q (valid: T4, L4, A100, H100, G4)", gpuOverride)
		}
		gpu = g.Code
	}
	runner, remoteCmd, resolvedGPU := resolveRunnerAndGPU(id, gpu)
	return LaunchPlan{
		ModelID: id, GPU: resolvedGPU, Runner: runner, RemoteCmd: remoteCmd,
		LocalPort: localPort, RemotePort: 8000,
		Steps: []string{
			fmt.Sprintf("POST /v1beta/runtimes (VARIANT_GPU, %s)", resolvedGPU),
			fmt.Sprintf("Remote runner (%s): %s", runner, remoteCmd),
			fmt.Sprintf("Local loopback proxy: http://127.0.0.1:%d (X-Colab-Runtime-Proxy-Token)", localPort),
			"Cleanup on exit: DELETE /v1beta/runtimes/<id>?allowMissing=true",
		},
	}, nil
}

// PortProxyURL rewrites Colab's 8080-* runtime proxy host to expose a target remote port.
func PortProxyURL(baseURL string, remotePort int) (string, error) {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "", fmt.Errorf("invalid runtime connection URL %q", baseURL)
	}
	if remotePort > 0 && strings.HasPrefix(u.Host, "8080-") {
		u.Host = fmt.Sprintf("%d-%s", remotePort, strings.TrimPrefix(u.Host, "8080-"))
	}
	return u.String(), nil
}

// StartLocalProxy binds strictly on 127.0.0.1 and injects X-Colab-Runtime-Proxy-Token upstream.
func StartLocalProxy(ctx context.Context, conn ConnectionInfo, localPort int) (*http.Server, string, error) {
	proxyURL, err := PortProxyURL(conn.URL, 8000)
	if err != nil {
		return nil, "", err
	}
	target, err := url.Parse(proxyURL)
	if err != nil {
		return nil, "", fmt.Errorf("parse proxy URL %q: %w", proxyURL, err)
	}
	if localPort < 0 {
		localPort = 18100
	}
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", localPort))
	if err != nil {
		return nil, "", fmt.Errorf("listen loopback proxy: %w", err)
	}
	proxy := httputil.NewSingleHostReverseProxy(target)
	orig := proxy.Director
	proxy.Director = func(req *http.Request) {
		orig(req)
		req.Host = target.Host
		if conn.Token != "" {
			req.Header.Set("X-Colab-Runtime-Proxy-Token", conn.Token)
		}
	}
	srv := &http.Server{Handler: proxy, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(sctx)
	}()
	return srv, ln.Addr().String(), nil
}

func resolveRunnerAndGPU(id, gpuOverride string) (runner, remoteCmd, gpu string) {
	if spec, ok := catalog.LookupModel(id); ok {
		gpu = gpuOverride
		if gpu == "" {
			gpu = cheapestFittingGPU(spec.ID)
		}
		return spec.Engine, presetServeCmd(spec), gpu
	}
	gpu = gpuOverride
	if gpu == "" {
		gpu = "L4"
	}
	if strings.Contains(strings.ToLower(id), "gguf") {
		cmd := fmt.Sprintf("llama-server -hf %s --host 127.0.0.1 --port 8000 -c 32768 --jinja", id)
		return "llama.cpp", cmd, gpu
	}
	cmd := fmt.Sprintf("command -v vllm >/dev/null || pip install -q vllm; vllm serve %s --host 127.0.0.1 --port 8000 --enable-auto-tool-choice", id)
	return "vLLM", cmd, gpu
}

// FallbackGPUs orders primary first followed by other eligible GPUs with at least minVRAM GB.
func FallbackGPUs(primary string, eligible []string, minVRAM int) []string {
	var out []string
	seen := make(map[string]bool)
	if p := strings.ToUpper(strings.TrimSpace(primary)); p != "" {
		seen[p] = true
		out = append(out, p)
	}
	for _, c := range eligible {
		u := strings.ToUpper(strings.TrimSpace(c))
		if u == "" || seen[u] {
			continue
		}
		if g, ok := catalog.LookupGPU(u); ok && g.VRAMGB >= minVRAM {
			seen[u] = true
			out = append(out, u)
		}
	}
	return out
}

func cheapestFittingGPU(modelID string) string {
	for _, m := range catalog.MatchModels([]string{"T4", "L4", "A100", "H100", "G4"}) {
		if m.Model.ID == modelID {
			return m.BestGPU.Code
		}
	}
	return "G4"
}

func presetServeCmd(spec catalog.ModelSpec) string {
	ctx := spec.ContextK * 1024
	switch spec.Engine {
	case "vLLM":
		return fmt.Sprintf("command -v vllm >/dev/null || pip install -q vllm; vllm serve %s --host 127.0.0.1 --port 8000 --max-model-len %d --enable-auto-tool-choice", spec.HFRepo, ctx)
	case "llama.cpp":
		return fmt.Sprintf("llama-server -hf %s --host 127.0.0.1 --port 8000 -c %d --jinja", spec.HFRepo, ctx)
	default:
		return fmt.Sprintf("python3 -m exllamav2.server --model %s --host 127.0.0.1 --port 8000", spec.HFRepo)
	}
}
