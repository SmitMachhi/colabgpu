// deploy_menu.go drives the post-deploy 5-row menu and Launch agent submenu.
package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"

	"github.com/SmitMachhi/colabgpu/internal/catalog"
	"github.com/SmitMachhi/colabgpu/internal/piagent"
	"github.com/SmitMachhi/colabgpu/internal/tui"
)

func runDeployedMenu(ctx context.Context, f *os.File, out io.Writer, stopScreen *func(), c *http.Client, h runtimeHandles, envCmd string, onOC func() string, onTPS func(float64)) error {
	for {
		switch tui.WaitDeployedAction(f, out, h.info, envCmd, onOC) {
		case tui.ActionAgentMenu:
			runAgentSubmenu(ctx, f, out, c, h)
		case tui.ActionPi:
			if perr := launchAgentChild(AgentPi, h.info, f, out, os.Stderr); perr != nil {
				fmt.Fprintf(os.Stderr, "\n  pi failed: %v\n", perr)
			}
		case tui.ActionInstallPi:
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
			return errSwitchModel{gpu: h.info.GPU, runtimeName: h.info.RuntimeName}
		case tui.ActionDetach:
			h.detachFn()
			fmt.Fprintf(out, "\n  Kept %s warm with %s on Colab.\n  Resume anytime: colabgpu  |  Stop billing: colabgpu stop\n", catalog.ChipDisplayName(h.info.GPU), h.info.Model)
			return nil
		case tui.ActionStop:
			h.deleteFn()
			fmt.Fprintf(out, "\n  Stopped & deleted %s runtime.\n", catalog.ChipDisplayName(h.info.GPU))
			return nil
		case tui.ActionChat:
			if err := tui.ChatLoop(ctx, c, h.info.LocalURL, h.info.APIKey, h.info.RemoteModel, f, out, onTPS); err != nil || ctx.Err() != nil {
				h.deleteFn()
				return err
			}
		}
	}
}

func runAgentSubmenu(ctx context.Context, f *os.File, out io.Writer, c *http.Client, h runtimeHandles) {
	if nCtx := piagent.ProbeContextSize(ctx, c, h.info.LocalURL, h.info.APIKey); nCtx > 0 {
		h.info.ContextSize = nCtx
	}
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
