package colab

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestParseUsageJSONAndText(t *testing.T) {
	jsonRaw := `{"subscriptionTier":"SUBSCRIPTION_TIER_PRO","currentBalance":198.5,"consumptionRateHourly":10.05,"assignmentsCount":1,"eligibleGPUs":["T4","G4"]}`
	got := ParseUsage(jsonRaw)
	if got.Tier != "PRO" || got.Balance != 198.5 || got.BurnRate != 10.05 || got.Assignments != 1 || len(got.EligibleGPUs) != 2 {
		t.Fatalf("ParseUsage(JSON) = %+v", got)
	}

	textRaw := `
Google Colab Usage
Tier: Colab Pro
Compute Units: 200.0 remaining
Usage rate: 4.82 CU/hr
Active sessions: 1
Hardware Access: T4, L4, A100, G4
`
	txt := ParseUsage(textRaw)
	if txt.Tier != "PRO" || txt.Balance != 200.0 || txt.BurnRate != 4.82 || txt.Assignments != 1 {
		t.Fatalf("ParseUsage(text) = %+v", txt)
	}
	if !reflect.DeepEqual(txt.EligibleGPUs, []string{"G4", "A100", "L4", "T4"}) {
		t.Fatalf("ParseUsage(text) GPUs = %v", txt.EligibleGPUs)
	}

	free := ParseUsage("Compute Units: 0.0 remaining")
	if free.Tier != "FREE" || free.Balance != 0 || len(free.EligibleGPUs) != 0 {
		t.Fatalf("ParseUsage(0 CU) = %+v", free)
	}
}

func TestClientCommandsAndTunnelArgs(t *testing.T) {
	var calls [][]string
	c := &Client{
		Bin: "colab",
		Run: func(_ context.Context, args ...string) ([]byte, error) {
			calls = append(calls, args)
			if args[0] == "usage" {
				return []byte("Tier: Colab Pro\nCompute Units: 150.0 remaining\n"), nil
			}
			return []byte("ok"), nil
		},
	}

	st, err := c.FetchUsage(context.Background())
	if err != nil || st.Balance != 150.0 || len(st.EligibleGPUs) != 4 {
		t.Fatalf("FetchUsage = (%+v, %v)", st, err)
	}
	if err := c.NewSession(context.Background(), "colabllm", "G4"); err != nil {
		t.Fatalf("NewSession err: %v", err)
	}
	if _, err := c.ExecSSH(context.Background(), "colabllm", "nvidia-smi"); err != nil {
		t.Fatalf("ExecSSH err: %v", err)
	}
	if err := c.StopSession(context.Background(), "colabllm"); err != nil {
		t.Fatalf("StopSession err: %v", err)
	}

	wantCalls := [][]string{
		{"usage"},
		{"new", "-s", "colabllm", "--gpu", "G4"},
		{"ssh", "-s", "colabllm", "--", "nvidia-smi"},
		{"stop", "-s", "colabllm"},
	}
	if !reflect.DeepEqual(calls, wantCalls) {
		t.Fatalf("calls = %v, want %v", calls, wantCalls)
	}

	unauth := &Client{
		Bin: "colab",
		Run: func(_ context.Context, _ ...string) ([]byte, error) {
			return []byte("Error: not authenticated. Run `colab login`"), errors.New("exit 1")
		},
	}
	if _, err := unauth.FetchUsage(context.Background()); !errors.Is(err, ErrNotSignedIn) {
		t.Fatalf("expected ErrNotSignedIn, got %v", err)
	}

	args := strings.Join(c.TunnelArgs("colabllm", 18100, 8000), " ")
	if !strings.Contains(args, "127.0.0.1:18100:127.0.0.1:8000") || !strings.Contains(args, "ProxyCommand=colab ssh --proxy-mode -s colabllm") {
		t.Fatalf("unexpected TunnelArgs: %s", args)
	}
}

func TestBuildLaunchPlan(t *testing.T) {
	vllmPlan, err := BuildLaunchPlan("qwen3-coder-70b-q4", "", "", 0)
	if err != nil {
		t.Fatalf("BuildLaunchPlan preset err: %v", err)
	}
	if vllmPlan.GPU != "G4" || vllmPlan.Runner != "vLLM" || !strings.Contains(vllmPlan.RemoteCmd, "vllm serve Qwen/Qwen3-Coder-70B-Instruct --host 127.0.0.1 --port 8000") {
		t.Fatalf("unexpected vLLM plan: %+v", vllmPlan)
	}

	ggufPlan, err := BuildLaunchPlan("unsloth/Qwen3-14B-GGUF", "L4", "dev", 19000)
	if err != nil {
		t.Fatalf("BuildLaunchPlan HF GGUF err: %v", err)
	}
	if ggufPlan.GPU != "L4" || ggufPlan.Runner != "llama.cpp" || ggufPlan.LocalPort != 19000 || !strings.Contains(ggufPlan.RemoteCmd, "llama-server -hf unsloth/Qwen3-14B-GGUF --host 127.0.0.1 --port 8000") {
		t.Fatalf("unexpected HF GGUF plan: %+v", ggufPlan)
	}

	if _, err := BuildLaunchPlan("qwen3-coder-70b-q4", "RTX4090", "", 0); err == nil {
		t.Fatal("expected error for unknown GPU override")
	}
}
