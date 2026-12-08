// deploy_menu.go drives the post-deploy 5-row menu and Launch agent submenu.
package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"

	"github.com/SmitMachhi/colabgpu/internal/catalog"
	"github.com/SmitMachhi/colabgpu/internal/colab"
	"github.com/SmitMachhi/colabgpu/internal/piagent"
	"github.com/SmitMachhi/colabgpu/internal/tui"
)

func runDeployedMenu(ctx context.Context, f *os.File, out io.Writer, stopScreen *func(), c *http.Client, h runtimeHandles, envCmd string, onOC func() string, onTPS func(float64)) error {
	var updates <-chan colab.ProxyInfo
	cancelWarmup := func() {}
	if h.info.LastTPS == 0 {
		h.info.Warming = true
		model, gpu := h.info.Model, h.info.GPU
		updates, cancelWarmup = startBackgroundWarmup(ctx, c, h.info, func(tps float64) {
			catalog.SaveBench(benchPath(), model, gpu, tps)
		})
	}
	defer cancelWarmup()

	for {
		var act tui.DeployedAction
		act, h.info = tui.WaitDeployedActionWithUpdates(f, out, h.info, envCmd, onOC, updates)
		select {
		case u, ok := <-updates:
			if ok && u.LastTPS > 0 {
				h.info.LastTPS, h.info.TPSHistory = u.LastTPS, u.TPSHistory
			}
		default:
		}
		updates = nil
		cancelWarmup()
		h.info.Warming = false
		done, err := execDeployedAction(ctx, act, f, out, stopScreen, c, &h, onTPS)
		if done || err != nil {
			return err
		}
	}
}

func refreshContextSize(ctx context.Context, c *http.Client, h *runtimeHandles) {
	if nCtx := piagent.ProbeContextSize(ctx, c, h.info.LocalURL, h.info.APIKey); nCtx > 0 {
		h.info.ContextSize = nCtx
	}
}

func execDeployedAction(ctx context.Context, act tui.DeployedAction, f *os.File, out io.Writer, stopScreen *func(), c *http.Client, h *runtimeHandles, onTPS func(float64)) (bool, error) {
	switch act {
	case tui.ActionAgentMenu:
		runAgentSubmenu(ctx, f, out, c, h)
	case tui.ActionPi:
		refreshContextSize(ctx, c, h)
		if perr := launchAgentChild(AgentPi, h.info, f, out, os.Stderr); perr != nil {
			fmt.Fprintf(os.Stderr, "\n  pi failed: %v\n", perr)
		}
	case tui.ActionInstallPi:
		refreshContextSize(ctx, c, h)
		if ierr := piagent.InstallPi(f, out, os.Stderr); ierr != nil {
			fmt.Fprintf(os.Stderr, "\n  pi install failed: %v\n", ierr)
		} else if perr := launchAgentChild(AgentPi, h.info, f, out, os.Stderr); perr != nil {
			fmt.Fprintf(os.Stderr, "\n  pi failed: %v\n", perr)
		}
	case tui.ActionSwitch:
		h.detachFn()
		if s, serr := tui.BeginScreen(f, out); serr == nil {
			*stopScreen = s
		}
		return true, errSwitchModel{gpu: h.info.GPU, runtimeName: h.info.RuntimeName}
	case tui.ActionDetach:
		h.detachFn()
		fmt.Fprintf(out, "\n  Kept %s warm with %s on Colab.\n  Resume anytime: colabgpu  |  Stop billing: colabgpu stop\n", catalog.ChipDisplayName(h.info.GPU), h.info.Model)
		return true, nil
	case tui.ActionStop:
		h.deleteFn()
		fmt.Fprintf(out, "\n  Stopped & deleted %s runtime.\n", catalog.ChipDisplayName(h.info.GPU))
		return true, nil
	case tui.ActionChat:
		chatTPS := func(tps float64) {
			recordTPS(&h.info, tps)
			if onTPS != nil {
				onTPS(tps)
			}
		}
		if err := tui.ChatLoop(ctx, c, h.info.LocalURL, h.info.APIKey, h.info.RemoteModel, f, out, chatTPS); err != nil || ctx.Err() != nil {
			h.deleteFn()
			return true, err
		}
	}
	return false, nil
}

func recordTPS(info *colab.ProxyInfo, tps float64) {
	info.LastTPS = tps
	info.TPSHistory = append(info.TPSHistory, tps)
	if len(info.TPSHistory) > 12 {
		info.TPSHistory = info.TPSHistory[len(info.TPSHistory)-12:]
	}
}

func runAgentSubmenu(ctx context.Context, f *os.File, out io.Writer, c *http.Client, h *runtimeHandles) {
	refreshContextSize(ctx, c, h)
	restore, err := tui.BeginScreen(f, out)
	if err != nil {
		return
	}
	note := ""
	for {
		ch := tui.PickAgentMenu(f, out, h.info, note)
		switch ch {
		case tui.AgentPickEnv:
			note = formatAgentEnv(h.info)
		case tui.AgentPickBack:
			restore()
			return
		case tui.AgentPickPi, tui.AgentPickClaude, tui.AgentPickCodex:
			kind := map[tui.AgentChoice]AgentKind{tui.AgentPickPi: AgentPi, tui.AgentPickClaude: AgentClaude, tui.AgentPickCodex: AgentCodex}[ch]
			restore()
			if lerr := launchAgentChild(kind, h.info, f, out, os.Stderr); lerr != nil {
				fmt.Fprintf(os.Stderr, "\n  %s: %v\n", kind, lerr)
			}
			return
		}
	}
}
