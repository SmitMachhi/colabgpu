// colab.go queries Google Colab's control-plane endpoints for subscription tier,
// Compute Unit (CU) balance, and eligible GPU accelerators.
//
// Honest limits:
//   - Targets Colab's internal client endpoints (used by google-colab-cli and
//     colab-vscode); response fields may change without notice.
package colab

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const (
	UserInfoURL = "https://colab.pa.googleapis.com/v1/user-info"
	CCUInfoURL  = "https://colab.research.google.com/tun/m/ccu-info?authuser=0"
)

type SubscriptionTier string

func (t *SubscriptionTier) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*t = "UNKNOWN"
		return nil
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return err
		}
		*t = normalizeTierString(s)
		return nil
	}
	var n int
	if err := json.Unmarshal(trimmed, &n); err != nil {
		return fmt.Errorf("invalid subscriptionTier %s: %w", string(trimmed), err)
	}
	tiers := map[int]SubscriptionTier{0: "FREE", 1: "PRO", 2: "PRO_PLUS"}
	if known, ok := tiers[n]; ok {
		*t = known
		return nil
	}
	*t = SubscriptionTier(fmt.Sprintf("TIER_%d", n))
	return nil
}

func normalizeTierString(s string) SubscriptionTier {
	u := strings.TrimPrefix(strings.ToUpper(strings.TrimSpace(s)), "SUBSCRIPTION_TIER_")
	switch u {
	case "", "UNSPECIFIED", "NONE", "FREE", "0":
		return "FREE"
	case "1", "PRO":
		return "PRO"
	case "2", "PRO_PLUS":
		return "PRO_PLUS"
	default:
		return SubscriptionTier(u)
	}
}

type AcceleratorGroup struct {
	Variant string   `json:"variant"`
	Models  []string `json:"models"`
}

type UserInfo struct {
	SubscriptionTier        SubscriptionTier   `json:"subscriptionTier"`
	PaidComputeUnitsBalance float64            `json:"paidComputeUnitsBalance"`
	EligibleAccelerators    []AcceleratorGroup `json:"eligibleAccelerators"`
	IneligibleAccelerators  []AcceleratorGroup `json:"ineligibleAccelerators"`
}

type CCUInfo struct {
	CurrentBalance        float64 `json:"currentBalance"`
	ConsumptionRateHourly float64 `json:"consumptionRateHourly"`
	AssignmentsCount      int     `json:"assignmentsCount"`
}

type AccountStatus struct {
	UserInfo    UserInfo
	CCUInfo     CCUInfo
	UserInfoErr error
	CCUInfoErr  error
	RawUserInfo []byte
	RawCCUInfo  []byte
}

func stripXSSI(b []byte) []byte {
	for _, p := range [][]byte{[]byte(")]}'\r\n"), []byte(")]}'\n"), []byte(")]}'")} {
		if bytes.HasPrefix(b, p) {
			return bytes.TrimSpace(b[len(p):])
		}
	}
	return bytes.TrimSpace(b)
}

func doColabGET(ctx context.Context, client *http.Client, targetURL, token string) ([]byte, error) {
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Colab-Client-Agent", "colabllm")

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}
	clean := stripXSSI(body)
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return clean, nil
	}
	snippet := string(clean)
	if len(snippet) > 160 {
		snippet = snippet[:160] + "..."
	}
	hint := ""
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		hint = " (check token or colaboratory scope)"
	}
	return nil, fmt.Errorf("HTTP %d from %s: %s%s", resp.StatusCode, targetURL, snippet, hint)
}

// FetchAccountStatus queries Colab's user-info and ccu-info endpoints.
func FetchAccountStatus(ctx context.Context, client *http.Client, userURL, ccuURL, token string) (AccountStatus, error) {
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	var st AccountStatus
	if raw, err := doColabGET(ctx, client, userURL, token); err != nil {
		st.UserInfoErr = err
	} else if err := json.Unmarshal(raw, &st.UserInfo); err != nil {
		st.RawUserInfo, st.UserInfoErr = raw, fmt.Errorf("decode user-info: %w", err)
	} else {
		st.RawUserInfo = raw
	}

	if raw, err := doColabGET(ctx, client, ccuURL, token); err != nil {
		st.CCUInfoErr = err
	} else if err := json.Unmarshal(raw, &st.CCUInfo); err != nil {
		st.RawCCUInfo, st.CCUInfoErr = raw, fmt.Errorf("decode ccu-info: %w", err)
	} else {
		st.RawCCUInfo = raw
	}

	if st.UserInfoErr != nil && st.CCUInfoErr != nil {
		return st, errors.Join(st.UserInfoErr, st.CCUInfoErr)
	}
	return st, nil
}

// EffectiveBalance returns the freshest Compute Unit balance across both endpoints.
func (a AccountStatus) EffectiveBalance() float64 {
	if a.CCUInfoErr == nil && a.CCUInfo.CurrentBalance > 0 {
		return a.CCUInfo.CurrentBalance
	}
	return a.UserInfo.PaidComputeUnitsBalance
}

// EligibleGPUs returns unique uppercase GPU codes permitted for the account.
func (a AccountStatus) EligibleGPUs() []string {
	seen := make(map[string]bool)
	var out []string
	for _, grp := range a.UserInfo.EligibleAccelerators {
		v := strings.ToUpper(strings.TrimSpace(grp.Variant))
		if v != "" && v != "GPU" && v != "VARIANT_GPU" && v != "1" {
			continue
		}
		for _, m := range grp.Models {
			code := strings.ToUpper(strings.TrimSpace(m))
			if code != "" && code != "NONE" && !seen[code] {
				seen[code] = true
				out = append(out, code)
			}
		}
	}
	return out
}
