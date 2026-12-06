// Package tui implements the calm 3-step wizard for GPU choice, model choice, and PQC API actions.
package tui

import (
	"io"
	"os"
	"strings"

	"github.com/SmitMachhi/colabllm/internal/catalog"
	"github.com/SmitMachhi/colabllm/internal/colab"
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

// PickModel runs Step 2 of 3: choose a model (max 5 visible), Tab category, paste a HF URL, or Left back.
func PickModel(in io.Reader, out io.Writer, sum ComputeSummary, allFits []catalog.ModelFit, notice string) (modelID string, catDelta int, isQuery, goBack, quit bool, err error) {
	query, cursor, buf := "", 0, make([]byte, 512)
	for {
		shown := filterFits(allFits, query)
		if cursor >= len(shown) {
			cursor = 0
		}
		RenderStepModel(out, sum, shown, query, notice, cursor)
		n, readErr := in.Read(buf)
		if readErr != nil || n == 0 {
			return "", 0, false, false, true, nil
		}
		k, chunk := DecodeInput(buf[:n])
		switch k {
		case KeyUp:
			if len(shown) > 0 {
				cursor = (cursor - 1 + len(shown)) % len(shown)
			}
		case KeyDown:
			if len(shown) > 0 {
				cursor = (cursor + 1) % len(shown)
			}
		case KeyTab:
			if len(sum.Categories) > 1 {
				return "", 1, false, false, false, nil
			}
		case KeyShiftTab:
			if len(sum.Categories) > 1 {
				return "", -1, false, false, false, nil
			}
		case KeyLeft:
			if query == "" {
				return "", 0, false, true, false, nil
			}
		case KeyBackspace:
			if len(query) > 0 {
				query, notice, cursor = query[:len(query)-1], "", 0
			}
		case KeyEnter:
			if len(shown) > 0 && (query == "" || !strings.Contains(query, "/")) {
				return shown[cursor].Model.ID, 0, false, false, false, nil
			}
			return strings.TrimSpace(query), 0, true, false, false, nil
		case KeyEsc, KeyQuit:
			return "", 0, false, false, true, nil
		case KeyChar:
			query, notice, cursor = appendPrintable(query, chunk), "", 0
		}
	}
}

type DeployedAction int

const (
	ActionChat DeployedAction = iota
	ActionSwitch
	ActionDetach
	ActionStop
)

// WaitDeployedAction runs Step 3 of 3: OpenCode, Chat, Switch model, Close/Keep Warm (Esc), or Stop/Delete (Ctrl+C).
func WaitDeployedAction(in *os.File, out io.Writer, info colab.ProxyInfo, envCmd string, onOpenCode func() string) DeployedAction {
	restore, err := BeginScreen(in, out)
	if err != nil {
		return ActionChat
	}
	defer restore()

	cursor, note, buf := 0, "", make([]byte, 16)
	for {
		RenderDeployed(out, info, cursor, note, envCmd)
		n, rerr := in.Read(buf)
		if rerr != nil || n == 0 {
			return ActionDetach
		}
		k, _ := DecodeInput(buf[:n])
		switch k {
		case KeyUp:
			cursor = (cursor + 4) % 5
		case KeyDown:
			cursor = (cursor + 1) % 5
		case KeyEnter:
			switch cursor {
			case 0:
				note = onOpenCode()
			case 1:
				return ActionChat
			case 2:
				return ActionSwitch
			case 3:
				return ActionDetach
			default:
				return ActionStop
			}
		case KeyEsc:
			return ActionDetach
		case KeyQuit:
			return ActionStop
		}
	}
}
