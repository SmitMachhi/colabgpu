//go:build formal

package colab

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"path/filepath"
	"strings"
	"testing"
	"testing/quick"

	"github.com/SmitMachhi/colabllm/internal/catalog"
)

func TestFormalSessionTeardownAndPaidGuardrail(t *testing.T) {
	allGPUs := []string{"G4", "H100", "A100", "L4", "T4"}
	balances := []float64{-5, 0, 200}

	for _, bal := range balances {
		for _, cancelMid := range []bool{false, true} {
			for mask := 0; mask < (1 << len(allGPUs)); mask++ {
				ctx, cancel := context.WithCancel(context.Background())
				active := make(map[string]int)
				var newCalls, stopCalls int
				c := &Client{
					Bin: "colab",
					Run: func(_ context.Context, args ...string) ([]byte, error) {
						switch args[0] {
						case "new":
							newCalls++
							gpu := args[len(args)-1]
							for i, g := range allGPUs {
								if g == gpu && (mask&(1<<i)) != 0 {
									return []byte("refused"), errors.New("exit 1")
								}
							}
							active[args[2]]++
							if cancelMid {
								cancel()
							}
						case "stop":
							stopCalls++
							delete(active, args[2])
						}
						return []byte("ok"), nil
					},
				}

				got, _ := c.DiscoverGPUs(ctx, AccountStatus{Tier: "PRO", Balance: bal}, filepath.Join(t.TempDir(), "g.json"), true)
				cancel()
				if bal <= 0 && newCalls != 0 {
					t.Fatalf("counterexample: bal=%.1f triggered %d NewSession calls", bal, newCalls)
				}
				if len(active) != 0 {
					t.Fatalf("counterexample: bal=%.1f cancelMid=%v mask=%05b leaked sessions=%v got=%v", bal, cancelMid, mask, active, got)
				}
				if bal > 0 && newCalls != 5 {
					t.Fatalf("counterexample: mask=%05b probed %d GPUs instead of 5", mask, newCalls)
				}
			}
		}
	}

	for _, primary := range allGPUs {
		for _, minVRAM := range []int{0, 20, 44, 96} {
			fb := FallbackGPUs(primary, allGPUs, minVRAM)
			seen := map[string]bool{}
			for i, code := range fb {
				if seen[code] {
					t.Fatalf("counterexample: duplicate fallback GPU %s in %v", code, fb)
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

	prop := func(mIdx, gIdx uint8, rawSess string, port int) bool {
		modelID := "Qwen/Qwen3-32B-GGUF"
		if mIdx%3 == 0 {
			modelID = models[int(mIdx)%len(models)].ID
		} else if mIdx%3 == 1 {
			modelID = "org/custom-safetensors"
		}
		gpu := gpus[int(gIdx)%len(gpus)]
		sess := strings.Map(func(r rune) rune {
			if (r >= 'a' && r <= 'z') || r == '-' {
				return r
			}
			return -1
		}, rawSess)

		plan, err := BuildLaunchPlan(modelID, gpu, sess, port)
		if err != nil {
			return gpu == "BOGUS"
		}
		if !strings.Contains(plan.RemoteCmd, "--host 127.0.0.1 --port 8000") || strings.Contains(plan.RemoteCmd, "0.0.0.0") {
			t.Logf("counterexample RemoteCmd not loopback-bound: %s", plan.RemoteCmd)
			return false
		}
		tArgs := strings.Join((&Client{Bin: "colab"}).TunnelArgs(plan.Session, plan.LocalPort, plan.RemotePort), " ")
		wantFwd := fmt.Sprintf("127.0.0.1:%d:127.0.0.1:8000", plan.LocalPort)
		wantProxy := fmt.Sprintf("ProxyCommand=colab ssh --proxy-mode -s %s", plan.Session)
		if !strings.Contains(tArgs, wantFwd) || !strings.Contains(tArgs, wantProxy) || strings.Contains(tArgs, "0.0.0.0") {
			t.Logf("counterexample TunnelArgs not loopback/proxy-bound: %s", tArgs)
			return false
		}
		return true
	}
	if err := quick.Check(prop, cfg); err != nil {
		t.Fatal(err)
	}
}

func TestFormalParseUsageTotalSafety(t *testing.T) {
	cfg := &quick.Config{MaxCount: 500, Rand: rand.New(rand.NewSource(99))}
	prop := func(raw string) bool {
		st := ParseUsage(raw)
		if st.RawUsage != raw || st.Balance < 0 || st.BurnRate < 0 || st.Assignments < 0 {
			return false
		}
		up := strings.ToUpper(raw)
		hasKnown := false
		for _, code := range []string{"G4", "H100", "A100", "L4", "T4"} {
			if strings.Contains(up, code) {
				hasKnown = true
			}
		}
		return hasKnown || len(st.EligibleGPUs) == 0
	}
	if err := quick.Check(prop, cfg); err != nil {
		t.Fatal(err)
	}
}

func FuzzParseUsage(f *testing.F) {
	f.Add("Tier: Colab Pro\nCompute Units: 200.0 remaining\n")
	f.Add(`{"subscriptionTier":"PRO","currentBalance":50,"eligibleGPUs":["T4"]}`)
	f.Add("{\x00\xff")
	f.Fuzz(func(t *testing.T, raw string) {
		st := ParseUsage(raw)
		if st.RawUsage != raw {
			t.Fatalf("RawUsage mismatch")
		}
	})
}
