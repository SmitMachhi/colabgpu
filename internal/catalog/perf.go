// perf.go computes hardware-calibrated TPS and time-to-first-token estimates for GGUF models.
// Honest limits: approximates single-request decode/prefill from hardware bandwidth; MoE models without -AxB tags default to dense worst case.
package catalog

import (
	"math"
	"regexp"
	"strconv"
	"strings"
)

type PerfEstimate struct {
	ModelID     string
	TargetGPU   string
	AutoPicked  bool
	VRAMGB      int
	Quant       string
	ModelBytes  int64
	FitGrade    string
	FitLabel    string
	EstTPS      float64
	MeasuredTPS float64
	EstTTFT     float64
}

var moeRe = regexp.MustCompile(`(?i)(\d+(?:\.\d+)?)B[-_]A(\d+(?:\.\d+)?)B`)

// EstimatePerf resolves the target GPU (supporting "auto") and estimates decode TPS and TTFT.
func EstimatePerf(m Model, gpuMode string, eligible []string, quantLabel string, resolvedBytes int64, measuredTPS float64) PerfEstimate {
	bytes := resolvedBytes
	if bytes <= 0 {
		bytes = m.Q4Bytes
	}
	targetGPU := strings.TrimSpace(gpuMode)
	autoPicked := targetGPU == "" || strings.EqualFold(targetGPU, "auto")
	if autoPicked {
		if ordered := OrderGPUsForModel(eligible, bytes); len(ordered) > 0 {
			targetGPU = ordered[0]
		}
	}
	vram := ChipVRAMGB(targetGPU)
	grade, label := FitGrade(Model{Q4Bytes: bytes}, targetGPU)
	tps, ttft := estimateSpeed(m.ID, m.Params, bytes, targetGPU, vram)
	if quantLabel == "" {
		quantLabel = "Q4"
	}
	return PerfEstimate{
		ModelID: m.ID, TargetGPU: targetGPU, AutoPicked: autoPicked, VRAMGB: vram,
		Quant: quantLabel, ModelBytes: bytes, FitGrade: grade, FitLabel: label,
		EstTPS: tps, MeasuredTPS: measuredTPS, EstTTFT: ttft,
	}
}

func estimateSpeed(modelID string, params, bytes int64, gpu string, vram int) (tps, ttft float64) {
	if bytes <= 0 || vram <= 0 {
		return 0, 0
	}
	bw, tflops := gpuPerfSpec(gpu)
	ratio := moeActiveRatio(modelID)
	sizeGB := float64(bytes) / 1e9
	activeGB := math.Max(0.4, sizeGB*ratio)
	activeParamsB := activeParams(params, sizeGB, ratio)
	prefillSec := (2.0 * activeParamsB * 512.0) / (tflops * 1000.0)
	if sizeGB <= float64(vram)*0.85 {
		return math.Min(220, bw/activeGB), prefillSec + 0.15
	}
	vramFrac := math.Max(0, math.Min(1, (float64(vram)*0.80)/sizeGB))
	secPerTok := (activeGB*vramFrac)/bw + (activeGB*(1-vramFrac))/32.0
	return math.Max(0.5, 1.0/secPerTok), prefillSec*(1.0+3.5*(1.0-vramFrac)) + 0.25
}

func gpuPerfSpec(code string) (effBW, effTFLOPS float64) {
	switch strings.ToUpper(strings.TrimSpace(code)) {
	case "T4":
		return 220, 45
	case "L4":
		return 240, 80
	case "A100":
		return 1450, 220
	case "H100":
		return 2400, 650
	case "G4":
		return 1350, 350
	default:
		return 200, 50
	}
}

func moeActiveRatio(modelID string) float64 {
	m := moeRe.FindStringSubmatch(modelID)
	if len(m) != 3 {
		return 1.0
	}
	tot, _ := strconv.ParseFloat(m[1], 64)
	act, _ := strconv.ParseFloat(m[2], 64)
	if tot <= 0 || act <= 0 || act >= tot {
		return 1.0
	}
	return math.Max(0.22, act/tot)
}

func activeParams(params int64, sizeGB, ratio float64) float64 {
	if params > 0 {
		return (float64(params) / 1e9) * ratio
	}
	return sizeGB * 1.7 * ratio
}
