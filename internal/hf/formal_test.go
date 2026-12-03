//go:build formal

package hf

import (
	"math/rand"
	"strings"
	"testing"
	"testing/quick"

	"github.com/SmitMachhi/colabllm/internal/catalog"
)

func TestFormalHardwareFitAndTPSMonotonicity(t *testing.T) {
	allGPUs := []string{"T4", "L4", "A100", "H100", "G4"}
	sizes := []float64{1, 5, 10, 20, 40, 80, 120}
	for _, code := range allGPUs {
		g, _ := catalog.LookupGPU(code)
		for _, fit := range []string{"GPU", "GPU+RAM"} {
			prev := int(1e9)
			for _, sz := range sizes {
				tps := catalog.EstimateTPS(g, sz, fit)
				if tps < 1 || tps > prev {
					t.Fatalf("counterexample TPS non-monotonic: gpu=%s fit=%s size=%.0f tps=%d prev=%d", code, fit, sz, tps, prev)
				}
				prev = tps
			}
		}
	}

	cfg := &quick.Config{MaxCount: 500, Rand: rand.New(rand.NewSource(7))}
	prop := func(seed int64, gpuMask uint8, maxRes int) bool {
		rng := rand.New(rand.NewSource(seed))
		var gpus []string
		for i, code := range allGPUs {
			if (gpuMask & (1 << i)) != 0 {
				gpus = append(gpus, code)
			}
		}
		nModels := rng.Intn(16)
		models := make([]Model, 0, nModels)
		for i := 0; i < nModels; i++ {
			id := "org/model-" + string(rune('a'+i))
			switch rng.Intn(5) {
			case 0:
				id += "-mlx"
			case 1:
				id += "-Instruct-GGUF"
			case 2:
				id += "-moe"
			}
			total := int64(rng.Intn(180)+1) * 1_000_000_000
			m := Model{ID: id, Downloads: rng.Intn(500000), TrendingScore: float64(rng.Intn(500))}
			if rng.Intn(2) == 0 {
				m.GGUF = &GGUFInfo{Total: total, ContextLength: 32768}
			} else {
				dtypes := []string{"BF16", "F8_E4M3", "F4", "F32"}
				dt := dtypes[rng.Intn(len(dtypes))]
				m.Safetensors = &SafetensorsInfo{Parameters: map[string]int64{dt: total}, Total: total}
			}
			models = append(models, m)
		}

		out := MatchHardware(models, gpus, maxRes)
		capRes := maxRes
		if capRes <= 0 {
			capRes = 10
		}
		if len(out) > capRes {
			return false
		}
		for i, m := range out {
			low := strings.ToLower(m.ID)
			for _, bad := range []string{"mlx", "coreml", "onnx", "openvino"} {
				if strings.Contains(low, bad) {
					return false
				}
			}
			if m.ParamsB < 2.0 || m.EstTPS < 1 {
				return false
			}
			if m.FitKind == "GPU" && m.SizeGB*1.15 > float64(m.BestGPU.VRAMGB) {
				return false
			}
			if i > 0 {
				if out[i-1].FitKind == "GPU+RAM" && m.FitKind == "GPU" {
					return false
				}
				if out[i-1].FitKind == m.FitKind && out[i-1].Score < m.Score {
					return false
				}
			}
		}
		return true
	}
	if err := quick.Check(prop, cfg); err != nil {
		t.Fatal(err)
	}
}

func FuzzMatchHardware(f *testing.F) {
	f.Add("Qwen/Qwen3-32B-GGUF", int64(32000000000), uint8(0x1f), false)
	f.Add("mlx-community/Qwen-7B", int64(7000000000), uint8(0x01), false)
	f.Fuzz(func(t *testing.T, id string, total int64, gpuMask uint8, moe bool) {
		var tags []string
		if moe {
			tags = []string{"moe"}
		}
		var gpus []string
		for i, c := range []string{"T4", "L4", "A100", "H100", "G4"} {
			if (gpuMask & (1 << i)) != 0 {
				gpus = append(gpus, c)
			}
		}
		out := MatchHardware([]Model{{ID: id, Tags: tags, GGUF: &GGUFInfo{Total: total}}}, gpus, 5)
		for _, m := range out {
			if m.FitKind == "GPU" && m.SizeGB*1.15 > float64(m.BestGPU.VRAMGB) {
				t.Fatalf("fit exceeded VRAM: %+v", m)
			}
		}
	})
}
