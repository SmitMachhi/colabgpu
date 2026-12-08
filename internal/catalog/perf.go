// perf.go resolves live Hugging Face model fit and recorded benchmark speeds without speed guesses.
package catalog

import "strings"

type PerfEstimate struct {
	ModelID     string
	TargetGPU   string
	AutoPicked  bool
	VRAMGB      int
	Quant       string
	ModelBytes  int64
	FitGrade    string
	FitLabel    string
	IsNinfer    bool
	Vision      bool
	MaxParallel int
	MeasuredTPS float64
}

// EstimatePerf resolves the target GPU (supporting "auto"), fit grade, and any live-measured TPS.
func EstimatePerf(m Model, gpuMode string, eligible []string, quantLabel string, resolvedBytes int64, measuredTPS float64) PerfEstimate {
	bytes := resolvedBytes
	if bytes <= 0 {
		bytes = m.Q4Bytes
	}
	targetGPU := NormalizeGPUCode(gpuMode)
	autoPicked := targetGPU == "" || strings.EqualFold(targetGPU, "auto")
	if autoPicked {
		if ordered := OrderGPUsForModel(eligible, bytes); len(ordered) > 0 {
			targetGPU = ordered[0]
		}
	}
	vram := ChipVRAMGB(targetGPU)
	grade, label := FitGrade(Model{Q4Bytes: bytes}, targetGPU)
	if quantLabel == "" {
		quantLabel = "Q4"
	}
	return PerfEstimate{
		ModelID: m.ID, TargetGPU: targetGPU, AutoPicked: autoPicked, VRAMGB: vram,
		Quant: quantLabel, ModelBytes: bytes, FitGrade: grade, FitLabel: label,
		IsNinfer: m.IsNinfer, MeasuredTPS: measuredTPS,
	}
}
