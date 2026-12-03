// route.go computes GPU eligibility fitting, routing, and tokens/sec estimates.
package catalog

import (
	"fmt"
	"sort"
	"strings"
)

func EstimateTPS(sizeGB float64, g GPU) int {
	if sizeGB <= 0 || g.BandwidthGBs <= 0 {
		return 15
	}
	tps := int((g.BandwidthGBs * 0.55) / sizeGB)
	if tps < 2 {
		return 2
	}
	if tps > 160 {
		return 160
	}
	return tps
}

// FittingGPUs returns eligible GPUs with >= minVRAM GB, sorted by VRAM then bandwidth desc.
func FittingGPUs(minVRAM int, eligible []string) []GPU {
	var out []GPU
	for _, g := range eligibleGPUs(eligible) {
		if g.VRAMGB >= minVRAM {
			out = append(out, g)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].VRAMGB != out[j].VRAMGB {
			return out[i].VRAMGB > out[j].VRAMGB
		}
		return out[i].BandwidthGBs > out[j].BandwidthGBs
	})
	return out
}

// MatchModels returns fitting catalog models paired with the fastest eligible GPU.
func MatchModels(eligible []string, bench map[string]float64) []ModelFit {
	avail := eligibleGPUs(eligible)
	var out []ModelFit
	for _, m := range models {
		best, ok := fastestFittingGPU(m.MinVRAMGB, avail)
		if !ok {
			continue
		}
		tps, measured := EstimateTPS(m.SizeGB, best), false
		if v, ok := bench[m.ID+"@"+best.Code]; ok && v > 0 {
			tps, measured = int(v), true
		}
		out = append(out, ModelFit{Model: m, BestGPU: best, EstTPS: tps, Measured: measured})
	}
	return out
}

// RouteGPU resolves cheap, smart, auto, or explicit GPU codes against eligible GPUs.
func RouteGPU(mode string, eligible []string, minVRAM int) (string, error) {
	fitting := FittingGPUs(minVRAM, eligible)
	if len(fitting) == 0 && len(eligible) == 0 {
		for _, g := range gpus {
			if g.VRAMGB >= minVRAM {
				fitting = append(fitting, g)
			}
		}
	}
	if len(fitting) == 0 {
		return "", fmt.Errorf("no eligible GPU has >= %d GB VRAM", minVRAM)
	}
	switch m := strings.ToLower(strings.TrimSpace(mode)); m {
	case "", "auto", "cheap":
		sort.Slice(fitting, func(i, j int) bool { return fitting[i].CUPerHour < fitting[j].CUPerHour })
		return fitting[0].Code, nil
	case "smart":
		sort.Slice(fitting, func(i, j int) bool { return fitting[i].BandwidthGBs > fitting[j].BandwidthGBs })
		return fitting[0].Code, nil
	default:
		if g, ok := LookupGPU(m); ok {
			return g.Code, nil
		}
		return "", fmt.Errorf("unknown GPU or mode %q (use cheap, smart, auto, or T4/L4/A100/H100/G4)", mode)
	}
}

func eligibleGPUs(codes []string) []GPU {
	var out []GPU
	for _, c := range codes {
		if g, ok := LookupGPU(c); ok {
			out = append(out, g)
		}
	}
	return out
}

func fastestFittingGPU(minVRAM int, avail []GPU) (GPU, bool) {
	var best GPU
	found := false
	for _, g := range avail {
		if g.VRAMGB >= minVRAM && (!found || g.BandwidthGBs > best.BandwidthGBs) {
			best, found = g, true
		}
	}
	return best, found
}
