package colab

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestStripXSSI(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "lf prefix", in: ")]}'\n{\"ok\":true}", want: "{\"ok\":true}"},
		{name: "crlf prefix", in: ")]}'\r\n{\"ok\":true}", want: "{\"ok\":true}"},
		{name: "plain json", in: "  {\"ok\":true}  ", want: "{\"ok\":true}"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := string(stripXSSI([]byte(tc.in)))
			if got != tc.want {
				t.Fatalf("stripXSSI(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestSubscriptionTierUnmarshalJSON(t *testing.T) {
	tests := []struct {
		raw  string
		want SubscriptionTier
	}{
		{raw: `0`, want: "FREE"},
		{raw: `1`, want: "PRO"},
		{raw: `2`, want: "PRO_PLUS"},
		{raw: `"SUBSCRIPTION_TIER_NONE"`, want: "FREE"},
		{raw: `"SUBSCRIPTION_TIER_PRO"`, want: "PRO"},
		{raw: `"SUBSCRIPTION_TIER_PRO_PLUS"`, want: "PRO_PLUS"},
	}

	for _, tc := range tests {
		t.Run(tc.raw, func(t *testing.T) {
			var got SubscriptionTier
			if err := json.Unmarshal([]byte(tc.raw), &got); err != nil {
				t.Fatalf("unmarshal %s: %v", tc.raw, err)
			}
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestFetchAccountStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer test-token" {
			t.Errorf("Authorization = %q, want %q", got, "Bearer test-token")
		}
		if got := r.Header.Get("X-Colab-Client-Agent"); got != "colabllm" {
			t.Errorf("X-Colab-Client-Agent = %q, want %q", got, "colabllm")
		}
		switch r.URL.Path {
		case "/v1/user-info":
			_, _ = w.Write([]byte(")]}'\n" + `{
				"subscriptionTier": 1,
				"paidComputeUnitsBalance": 195.5,
				"eligibleAccelerators": [
					{"variant": "GPU", "models": ["T4", "L4", "G4"]},
					{"variant": "TPU", "models": ["V5E1"]}
				]
			}`))
		case "/tun/m/ccu-info":
			_, _ = w.Write([]byte(")]}'\n" + `{
				"currentBalance": 200.0,
				"consumptionRateHourly": 10.05,
				"assignmentsCount": 1
			}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	status, err := FetchAccountStatus(
		context.Background(),
		srv.Client(),
		srv.URL+"/v1/user-info",
		srv.URL+"/tun/m/ccu-info",
		"test-token",
	)
	if err != nil {
		t.Fatalf("FetchAccountStatus returned unexpected error: %v", err)
	}
	if status.UserInfo.SubscriptionTier != "PRO" {
		t.Fatalf("SubscriptionTier = %q, want PRO", status.UserInfo.SubscriptionTier)
	}
	if status.EffectiveBalance() != 200.0 {
		t.Fatalf("EffectiveBalance = %.2f, want 200.00", status.EffectiveBalance())
	}
	gpus := strings.Join(status.EligibleGPUs(), ",")
	if gpus != "T4,L4,G4" {
		t.Fatalf("EligibleGPUs = %q, want T4,L4,G4", gpus)
	}
	if status.CCUInfo.AssignmentsCount != 1 {
		t.Fatalf("AssignmentsCount = %d, want 1", status.CCUInfo.AssignmentsCount)
	}
}

func TestFetchAccountStatusUnauthorized(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "invalid token", http.StatusUnauthorized)
	}))
	defer srv.Close()

	_, err := FetchAccountStatus(
		context.Background(),
		srv.Client(),
		srv.URL+"/v1/user-info",
		srv.URL+"/tun/m/ccu-info",
		"bad-token",
	)
	if err == nil {
		t.Fatal("expected error on 401 responses, got nil")
	}
	if !strings.Contains(err.Error(), "HTTP 401") {
		t.Fatalf("error %q did not mention HTTP 401", err.Error())
	}
}
