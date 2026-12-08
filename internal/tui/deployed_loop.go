// deployed_loop.go runs the Step 3 menu with non-blocking live update redraws.
package tui

import (
	"io"
	"os"
	"strings"
	"time"

	"github.com/SmitMachhi/colabgpu/internal/colab"
)

type DeployedAction int

const (
	ActionChat DeployedAction = iota
	ActionAgentMenu
	ActionPi
	ActionInstallPi
	ActionSwitch
	ActionDetach
	ActionStop
)

func handleDeployedEnter(cursor int, offerInstall *bool, note *string, onOpenCode func() string) (DeployedAction, bool) {
	switch cursor {
	case 0:
		if *offerInstall {
			return ActionInstallPi, true
		}
		if onOpenCode == nil {
			return ActionAgentMenu, true
		}
		*note = onOpenCode()
		if *note == "launch:pi" {
			return ActionPi, true
		}
		*offerInstall = strings.HasPrefix(*note, "install:pi|")
		return 0, false
	case 1:
		return ActionChat, true
	case 2:
		return ActionSwitch, true
	case 3:
		return ActionDetach, true
	default:
		return ActionStop, true
	}
}

// WaitDeployedAction runs Step 3 of 3 without background speed updates.
func WaitDeployedAction(in *os.File, out io.Writer, info colab.ProxyInfo, envCmd string, onOpenCode func() string) DeployedAction {
	act, _ := WaitDeployedActionWithUpdates(in, out, info, envCmd, onOpenCode, nil)
	return act
}

// WaitDeployedActionWithUpdates runs Step 3 inside alt-screen, redrawing live updates without blocking keys.
func WaitDeployedActionWithUpdates(in *os.File, out io.Writer, info colab.ProxyInfo, envCmd string, onOpenCode func() string, updates <-chan colab.ProxyInfo) (DeployedAction, colab.ProxyInfo) {
	restore, err := BeginScreen(in, out)
	if err != nil {
		return ActionChat, info
	}
	defer restore()
	return RunDeployedLoop(in, out, info, envCmd, onOpenCode, updates, func() bool { return HasQueuedInput(in) })
}

// RunDeployedLoop drives the Step 3 menu loop, polling pollReady when updates may arrive asynchronously.
func RunDeployedLoop(in io.Reader, out io.Writer, info colab.ProxyInfo, envCmd string, onOpenCode func() string, updates <-chan colab.ProxyInfo, pollReady func() bool) (DeployedAction, colab.ProxyInfo) {
	if updates == nil || pollReady == nil {
		return runBlockingDeployedLoop(in, out, info, envCmd, onOpenCode, updates)
	}
	cursor, note, offerInstall, buf := 0, "", false, make([]byte, 16)
	RenderDeployed(out, info, cursor, note, envCmd)
	tick := time.NewTicker(40 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case upd, ok := <-updates:
			if !ok {
				updates = nil
				info.Warming = false
			} else {
				info = upd
			}
			RenderDeployed(out, info, cursor, note, envCmd)
		case <-tick.C:
			if !pollReady() {
				continue
			}
			if act, done := stepDeployedRead(in, buf, &info, &cursor, &note, &offerInstall, onOpenCode, &updates); done {
				return act, info
			}
			RenderDeployed(out, info, cursor, note, envCmd)
		}
	}
}

func runBlockingDeployedLoop(in io.Reader, out io.Writer, info colab.ProxyInfo, envCmd string, onOpenCode func() string, updates <-chan colab.ProxyInfo) (DeployedAction, colab.ProxyInfo) {
	cursor, note, offerInstall, buf := 0, "", false, make([]byte, 16)
	for {
		drainDeployedUpdate(&info, &updates)
		RenderDeployed(out, info, cursor, note, envCmd)
		if act, done := stepDeployedRead(in, buf, &info, &cursor, &note, &offerInstall, onOpenCode, &updates); done {
			return act, info
		}
	}
}

func drainDeployedUpdate(info *colab.ProxyInfo, updates *<-chan colab.ProxyInfo) {
	if *updates == nil {
		return
	}
	select {
	case upd, ok := <-*updates:
		if !ok {
			*updates = nil
			info.Warming = false
		} else {
			*info = upd
		}
	default:
	}
}

func stepDeployedRead(in io.Reader, buf []byte, info *colab.ProxyInfo, cursor *int, note *string, offerInstall *bool, onOpenCode func() string, updates *<-chan colab.ProxyInfo) (DeployedAction, bool) {
	n, err := in.Read(buf)
	drainDeployedUpdate(info, updates)
	if err != nil || n == 0 {
		return ActionDetach, true
	}
	k, _ := DecodeInput(buf[:n])
	switch k {
	case KeyUp:
		*cursor = (*cursor + 4) % 5
	case KeyDown:
		*cursor = (*cursor + 1) % 5
	case KeyEnter:
		return handleDeployedEnter(*cursor, offerInstall, note, onOpenCode)
	case KeyEsc:
		return ActionDetach, true
	case KeyQuit:
		return ActionStop, true
	}
	return 0, false
}
