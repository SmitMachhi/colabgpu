// serve.go builds loopback-only Colab GPU launch and SSH forwarding plans (zero I/O).
package colab

import (
	"fmt"
	"strings"

	"github.com/SmitMachhi/colabllm/internal/catalog"
)

// LaunchPlan holds the resolved GPU, remote serve command, local tunnel port, and CLI steps.
type LaunchPlan struct {
	ModelID    string
	GPU        string
	Session    string
	Runner     string
	RemoteCmd  string
	LocalPort  int
	RemotePort int
	Steps      []string
}

// BuildLaunchPlan resolves a built-in preset or Hugging Face repo ID into a LaunchPlan.
func BuildLaunchPlan(modelID, gpuOverride, session string, localPort int) (LaunchPlan, error) {
	id := strings.TrimSpace(modelID)
	if id == "" {
		return LaunchPlan{}, fmt.Errorf("model ID is required")
	}
	if strings.TrimSpace(session) == "" {
		session = "colabllm"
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
	tunnel := fmt.Sprintf(
		"ssh -N -L 127.0.0.1:%d:127.0.0.1:8000 -o \"ProxyCommand=colab ssh --proxy-mode -s %s\" root@colab",
		localPort, session,
	)
	return LaunchPlan{
		ModelID:    id,
		GPU:        resolvedGPU,
		Session:    session,
		Runner:     runner,
		RemoteCmd:  remoteCmd,
		LocalPort:  localPort,
		RemotePort: 8000,
		Steps: []string{
			fmt.Sprintf("colab new -s %s --gpu %s", session, resolvedGPU),
			fmt.Sprintf("colab ssh -s %s -- %s", session, remoteCmd),
			tunnel,
			fmt.Sprintf("colab stop -s %s", session),
		},
	}, nil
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
