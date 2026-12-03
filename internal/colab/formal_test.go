//go:build formal

package colab

import (
	"context"
	"encoding/json"
	"io"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/quick"

	"github.com/SmitMachhi/colabllm/internal/catalog"
)

func TestFormalRuntimeTeardownAndFreeGuardrail(t *testing.T) {
	allGPUs := []string{"G4", "H100", "A100", "L4", "T4"}
	for _, tier := range []string{"SUBSCRIPTION_TIER_FREE", "FREE", "", "NONE"} {
		if got := normalizeTier(tier); got != "FREE" {
			t.Fatalf("counterexample: normalizeTier(%q) = %q, want FREE", tier, got)
		}
	}

	for _, cancelAfterCreate := range []bool{false, true} {
		for mask := 0; mask < (1 << len(allGPUs)); mask++ {
			active := map[string]bool{}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodPost && r.URL.Path == "/v1beta/runtimes":
					var req struct {
						Runtime struct {
							RuntimeSpec RuntimeSpecKey `json:"runtimeSpec"`
						} `json:"runtime"`
					}
					_ = json.NewDecoder(r.Body).Decode(&req)
					for i, g := range allGPUs {
						if g == req.Runtime.RuntimeSpec.Accelerator && (mask&(1<<i)) != 0 {
							http.Error(w, "unavailable", http.StatusServiceUnavailable)
							return
						}
					}
					name := "runtimes/rt-" + req.Runtime.RuntimeSpec.Accelerator
					active[name] = true
					_, _ = io.WriteString(w, `{"name":"`+name+`","connectionInfo":{"url":"https://x","token":"t"}}`)
				case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/v1beta/runtimes/"):
					delete(active, strings.TrimPrefix(r.URL.Path, "/v1beta/"))
					w.WriteHeader(http.StatusOK)
				}
			}))

			ctx, cancel := context.WithCancel(context.Background())
			c := &Client{BaseURL: srv.URL, Token: "t", HTTP: srv.Client()}
			for _, g := range FallbackGPUs("G4", allGPUs, 0) {
				rt, err := c.CreateRuntime(ctx, g)
				if err == nil {
					if cancelAfterCreate {
						cancel()
					}
					_ = c.DeleteRuntime(context.Background(), rt.Name)
					break
				}
			}
			cancel()
			srv.Close()
			if len(active) != 0 {
				t.Fatalf("counterexample: mask=%05b cancel=%v leaked active runtimes=%v", mask, cancelAfterCreate, active)
			}
		}
	}

	for _, primary := range allGPUs {
		for _, minVRAM := range []int{0, 20, 44, 96} {
			fb := FallbackGPUs(primary, allGPUs, minVRAM)
			seen := map[string]bool{}
			for i, code := range fb {
				if seen[code] {
					t.Fatalf("counterexample: duplicate fallback %s", code)
				}
				seen[code] = true
				if i > 0 {
					if g, ok := catalog.LookupGPU(code); !ok || g.VRAMGB < minVRAM {
						t.Fatalf("counterexample: fallback %s violates minVRAM=%d", code, minVRAM)
					}
				}
			}
		}
	}
}

func TestFormalLoopbackIsolation(t *testing.T) {
	models := catalog.Models()
	gpus := []string{"", "T4", "L4", "A100", "H100", "G4", "BOGUS"}
	cfg := &quick.Config{MaxCount: 500, Rand: rand.New(rand.NewSource(42))}

	prop := func(mIdx, gIdx uint8, port int) bool {
		modelID := "Qwen/Qwen3-32B-GGUF"
		if mIdx%3 == 0 {
			modelID = models[int(mIdx)%len(models)].ID
		} else if mIdx%3 == 1 {
			modelID = "org/custom-safetensors"
		}
		gpu := gpus[int(gIdx)%len(gpus)]
		plan, err := BuildLaunchPlan(modelID, gpu, port)
		if err != nil {
			return gpu == "BOGUS"
		}
		if !strings.Contains(plan.RemoteCmd, "--host 127.0.0.1 --port 8000") || strings.Contains(plan.RemoteCmd, "0.0.0.0") {
			t.Logf("counterexample RemoteCmd not loopback-bound: %s", plan.RemoteCmd)
			return false
		}
		frame, ferr := buildTerminalStdinPayload(plan.RemoteCmd)
		if ferr != nil || !strings.Contains(string(frame), "--host 127.0.0.1 --port 8000") || strings.Contains(string(frame), "0.0.0.0") {
			t.Logf("counterexample terminal payload violated isolation: %s err=%v", string(frame), ferr)
			return false
		}
		if pURL, perr := PortProxyURL("https://8080-m-s-test.prod.colab.dev", plan.RemotePort); perr != nil || !strings.HasPrefix(pURL, "https://8000-m-s-test.prod.colab.dev") {
			t.Logf("counterexample PortProxyURL=%q err=%v", pURL, perr)
			return false
		}
		return true
	}
	if err := quick.Check(prop, cfg); err != nil {
		t.Fatal(err)
	}
}

func TestFormalOfficialEndpointsAndSpecs(t *testing.T) {
	if DefaultBaseURL != "https://colaboratory.googleapis.com" {
		t.Fatalf("counterexample: unexpected DefaultBaseURL %q", DefaultBaseURL)
	}
	cfg := &quick.Config{MaxCount: 500, Rand: rand.New(rand.NewSource(99))}
	prop := func(seed int64) bool {
		rng := rand.New(rand.NewSource(seed))
		n := rng.Intn(8)
		specs := make([]RuntimeSpec, 0, n)
		allowed := map[string]bool{}
		variants := []string{"VARIANT_GPU", "VARIANT_TPU", "VARIANT_CPU"}
		accs := []string{"T4", "L4", "A100", "H100", "G4", "NONE", "V5E1"}
		for i := 0; i < n; i++ {
			v, a, elig := variants[rng.Intn(len(variants))], accs[rng.Intn(len(accs))], rng.Intn(2) == 1
			specs = append(specs, RuntimeSpec{Key: RuntimeSpecKey{Variant: v, Accelerator: a, Shape: "SHAPE_STANDARD"}, Eligible: elig})
			if elig && v == "VARIANT_GPU" && a != "NONE" {
				allowed[a] = true
			}
		}
		raw, _ := json.Marshal(map[string]any{"runtimeSpecs": specs})
		got, err := ParseEligibleGPUs(raw)
		if err != nil {
			return false
		}
		for _, g := range got {
			if !allowed[g] {
				return false
			}
		}
		return len(got) == len(allowed)
	}
	if err := quick.Check(prop, cfg); err != nil {
		t.Fatal(err)
	}
}

func FuzzParseEligibleGPUs(f *testing.F) {
	f.Add([]byte(`{"runtimeSpecs":[{"key":{"variant":"VARIANT_GPU","accelerator":"G4"},"eligible":true}]}`))
	f.Add([]byte("{bad"))
	f.Fuzz(func(t *testing.T, raw []byte) {
		gpus, err := ParseEligibleGPUs(raw)
		if err == nil {
			for _, g := range gpus {
				if g == "" || g == "NONE" {
					t.Fatalf("invalid GPU code returned: %q", g)
				}
			}
		}
	})
}
