// Package tui implements the calm 3-step wizard for GPU choice, model choice, and PQC API actions.
package tui

import (
	"io"

	"github.com/SmitMachhi/colabgpu/internal/catalog"
)

// PickGPU runs Step 1 of 3: resume/reuse running compute, pick "auto", or pick a specific GPU.
func PickGPU(in io.Reader, out io.Writer, sum ComputeSummary, startCursor int, notice string, busy map[string]bool) (choice Step1Choice, quit bool, err error) {
	opts := BuildStep1Choices(sum)
	if len(sum.EligibleGPUs) == 0 && len(sum.Running) == 0 {
		return Step1Choice{}, true, nil
	}
	cursor := startCursor
	if cursor < 0 || cursor >= len(opts) {
		cursor = 0
	}
	buf := make([]byte, 32)
	for {
		RenderStepGPU(out, sum, cursor, notice, busy)
		n, readErr := in.Read(buf)
		if readErr != nil || n == 0 {
			return Step1Choice{}, true, nil
		}
		k, _ := DecodeInput(buf[:n])
		switch k {
		case KeyUp:
			cursor = (cursor - 1 + len(opts)) % len(opts)
		case KeyDown:
			cursor = (cursor + 1) % len(opts)
		case KeyEnter:
			return opts[cursor], false, nil
		case KeyEsc, KeyQuit:
			return Step1Choice{}, true, nil
		}
	}
}

type ModelPick struct {
	ModelID    string
	ManualSeed string
	CatDelta   int
	OpenManual bool
	GoBack     bool
	Quit       bool
}

// PickModel runs Step 2 of 3: [Enter Manually] + scrollable category models, Tab category, or Left back.
func PickModel(in io.Reader, out io.Writer, sum ComputeSummary, allFits []catalog.ModelFit, searchLabel, notice string) (ModelPick, error) {
	return PickModelWithHover(in, out, sum, allFits, searchLabel, notice, nil)
}

// PickModelWithHover runs Step 2 of 3 and notifies onHover whenever cursor highlights a model row.
func PickModelWithHover(in io.Reader, out io.Writer, sum ComputeSummary, allFits []catalog.ModelFit, searchLabel, notice string, onHover func(modelID string)) (ModelPick, error) {
	cursor, buf, total := 0, make([]byte, 512), 1+len(allFits)
	notifyHover := func() {
		if onHover != nil && cursor > 0 && cursor-1 < len(allFits) {
			onHover(allFits[cursor-1].Model.ID)
		}
	}
	notifyHover()
	for {
		if cursor >= total {
			cursor = 0
		}
		RenderStepModel(out, sum, allFits, searchLabel, notice, cursor)
		n, readErr := in.Read(buf)
		if readErr != nil || n == 0 {
			return ModelPick{Quit: true}, nil
		}
		k, chunk := DecodeInput(buf[:n])
		switch k {
		case KeyUp:
			cursor = (cursor - 1 + total) % total
			notifyHover()
		case KeyDown:
			cursor = (cursor + 1) % total
			notifyHover()
		case KeyTab, KeyRight:
			if len(sum.Categories) > 1 {
				return ModelPick{CatDelta: 1}, nil
			}
		case KeyShiftTab:
			if len(sum.Categories) > 1 {
				return ModelPick{CatDelta: -1}, nil
			}
		case KeyLeft:
			return ModelPick{GoBack: true}, nil
		case KeyEnter:
			if cursor == 0 {
				return ModelPick{OpenManual: true}, nil
			}
			return ModelPick{ModelID: allFits[cursor-1].Model.ID}, nil
		case KeyEsc, KeyQuit:
			return ModelPick{Quit: true}, nil
		case KeyChar:
			if len(chunk) == 1 && chunk[0] == '/' {
				return ModelPick{OpenManual: true}, nil
			}
			return ModelPick{OpenManual: true, ManualSeed: appendPrintable("", chunk)}, nil
		}
	}
}
