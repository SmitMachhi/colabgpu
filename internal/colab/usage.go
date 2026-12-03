// usage.go parses JSON or plain-text quota and GPU information from `colab usage`.
package colab

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
)

var firstFloatRe = regexp.MustCompile(`\d+(?:\.\d+)?`)

// AccountStatus summarizes the user's Google Colab balance, tier, and eligible GPUs.
type AccountStatus struct {
	Tier         string
	Balance      float64
	BurnRate     float64
	Assignments  int
	EligibleGPUs []string
	RawUsage     string
}

// ParseUsage parses JSON or plain-text output from `colab usage`.
func ParseUsage(raw string) AccountStatus {
	trimmed := strings.TrimSpace(raw)
	st := AccountStatus{RawUsage: raw}
	if strings.HasPrefix(trimmed, "{") && parseUsageJSON(trimmed, &st) {
		fillUsageDefaults(&st)
		return st
	}
	parseUsageText(raw, &st)
	fillUsageDefaults(&st)
	return st
}

func parseUsageJSON(trimmed string, st *AccountStatus) bool {
	var j struct {
		Tier         string   `json:"tier"`
		SubTier      string   `json:"subscriptionTier"`
		Balance      float64  `json:"balance"`
		CurBalance   float64  `json:"currentBalance"`
		PaidBalance  float64  `json:"paidComputeUnitsBalance"`
		Rate         float64  `json:"rate"`
		HourlyRate   float64  `json:"consumptionRateHourly"`
		Assignments  int      `json:"assignments"`
		AssignCount  int      `json:"assignmentsCount"`
		GPUs         []string `json:"gpus"`
		EligibleGPUs []string `json:"eligibleGPUs"`
	}
	if json.Unmarshal([]byte(trimmed), &j) != nil {
		return false
	}
	if j.Tier != "" {
		st.Tier = normalizeTier(j.Tier)
	} else {
		st.Tier = normalizeTier(j.SubTier)
	}
	for _, v := range []float64{j.Balance, j.CurBalance, j.PaidBalance} {
		if v > 0 {
			st.Balance = v
			break
		}
	}
	if j.Rate > 0 {
		st.BurnRate = j.Rate
	} else {
		st.BurnRate = j.HourlyRate
	}
	st.Assignments = max(j.Assignments, j.AssignCount)
	st.EligibleGPUs = dedupeGPUs(append(j.GPUs, j.EligibleGPUs...))
	return true
}

func parseUsageText(raw string, st *AccountStatus) {
	upper := strings.ToUpper(raw)
	for _, code := range []string{"G4", "H100", "A100", "L4", "T4"} {
		if strings.Contains(upper, code) {
			st.EligibleGPUs = append(st.EligibleGPUs, code)
		}
	}
	switch {
	case strings.Contains(upper, "ULTRA"), strings.Contains(upper, "PRO+"), strings.Contains(upper, "PRO_PLUS"):
		st.Tier = "PRO_PLUS"
	case strings.Contains(upper, "PRO"):
		st.Tier = "PRO"
	case strings.Contains(upper, "FREE"):
		st.Tier = "FREE"
	}
	for _, line := range strings.Split(strings.ToLower(raw), "\n") {
		num, ok := extractFloat(line)
		if !ok {
			continue
		}
		switch {
		case strings.Contains(line, "rate") || strings.Contains(line, "/hr"):
			st.BurnRate = num
		case strings.Contains(line, "active") || strings.Contains(line, "session") || strings.Contains(line, "assignment"):
			st.Assignments = int(num)
		case strings.Contains(line, "compute unit") || strings.Contains(line, "balance") || strings.Contains(line, "remaining") || strings.Contains(line, " cu"):
			st.Balance = num
		}
	}
}

func fillUsageDefaults(st *AccountStatus) {
	if len(st.EligibleGPUs) == 0 && st.Balance > 0 {
		st.EligibleGPUs = []string{"T4", "L4", "A100", "G4"}
	}
	if st.Tier == "" {
		if st.Balance > 0 {
			st.Tier = "PRO"
		} else {
			st.Tier = "FREE"
		}
	}
}

func normalizeTier(s string) string {
	u := strings.TrimPrefix(strings.ToUpper(strings.TrimSpace(s)), "SUBSCRIPTION_TIER_")
	if u == "ULTRA" {
		return "PRO_PLUS"
	}
	return u
}

func dedupeGPUs(codes []string) []string {
	seen := make(map[string]bool)
	var out []string
	for _, c := range codes {
		if u := strings.ToUpper(strings.TrimSpace(c)); u != "" && !seen[u] {
			seen[u] = true
			out = append(out, u)
		}
	}
	return out
}

func extractFloat(line string) (float64, bool) {
	m := firstFloatRe.FindString(line)
	if m == "" {
		return 0, false
	}
	v, err := strconv.ParseFloat(m, 64)
	return v, err == nil
}
