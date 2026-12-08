// deploy_tui.go runs the live TUI deploy progress view and hands off to Step 3 / chat.
package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/SmitMachhi/colabgpu/internal/catalog"
	"github.com/SmitMachhi/colabgpu/internal/colab"
	"github.com/SmitMachhi/colabgpu/internal/piagent"
	"github.com/SmitMachhi/colabgpu/internal/pqc"
	"github.com/SmitMachhi/colabgpu/internal/tui"
)

type bootResult struct {
	h   runtimeHandles
	err error
}

type deployMsg struct {
	isEvent bool
	ev      colab.BootEvent
	prov    *ProvisionEvent
	stage   int
	note    string
}

type errSwitchModel struct{ gpu, runtimeName string }

func (e errSwitchModel) Error() string { return "switch model on " + e.gpu }

func deployInteractiveView(ctx context.Context, f *os.File, out io.Writer, stopScreen *func(), modelID, gpuCode, runtimeName string, ctxLen int, waitBusy bool) error {
	sessCtx, stopSig := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stopSig()
	sessCtx, cancelAll := context.WithCancel(sessCtx)
	defer cancelAll()

	h, err := runBootMonitor(sessCtx, cancelAll, f, out, modelID, gpuCode, runtimeName, ctxLen, waitBusy)
	if err != nil {
		return err
	}
	if *stopScreen != nil {
		(*stopScreen)()
		*stopScreen = nil
	}

	c := pqc.ClientHTTP("127.0.0.1", h.info.CACertPath, 15*time.Minute)
	if nCtx := piagent.ProbeContextSize(sessCtx, c, h.info.LocalURL, h.info.APIKey); nCtx > 0 {
		h.info.ContextSize = nCtx
	}
	envCmd := piagent.CAEnvCommand(h.info.CACertPath)
	onPi := func() string {
		if nCtx := piagent.ProbeContextSize(sessCtx, c, h.info.LocalURL, h.info.APIKey); nCtx > 0 {
			h.info.ContextSize = nCtx
		}
		path, cerr := piagent.Configure("", h.info)
		if cerr != nil {
			return "error: " + cerr.Error()
		}
		_, trustNote := piagent.PersistCATrust(h.info.CACertPath)
		if piagent.HasPi() {
			return "launch:pi"
		}
		note := "install:pi|pi (" + path + ") · pi not installed"
		if trustNote != "" {
			note += " · " + trustNote
		}
		return note + " (" + piagent.InstallCommand() + ")"
	}
	onTPS := func(tps float64) {
		h.info.LastTPS = tps
		h.info.TPSHistory = append(h.info.TPSHistory, tps)
		if len(h.info.TPSHistory) > 12 {
			h.info.TPSHistory = h.info.TPSHistory[len(h.info.TPSHistory)-12:]
		}
		catalog.SaveBench(benchPath(), h.info.Model, h.info.GPU, tps)
	}
	return runDeployedMenu(sessCtx, f, out, stopScreen, c, h, envCmd, onPi, onTPS)
}

func runDeployedMenu(ctx context.Context, f *os.File, out io.Writer, stopScreen *func(), c *http.Client, h runtimeHandles, envCmd string, onOC func() string, onTPS func(float64)) error {
	for {
		switch tui.WaitDeployedAction(f, out, h.info, envCmd, onOC) {
		case tui.ActionPi:
			if perr := piagent.LaunchPi(h.info, f, out, os.Stderr); perr != nil {
				fmt.Fprintf(os.Stderr, "\n  pi failed: %v\n", perr)
			}
		case tui.ActionInstallPi:
			if ierr := piagent.InstallPi(f, out, os.Stderr); ierr != nil {
				fmt.Fprintf(os.Stderr, "\n  pi install failed: %v\n", ierr)
			} else if perr := piagent.LaunchPi(h.info, f, out, os.Stderr); perr != nil {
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

func runBootMonitor(ctx context.Context, cancelAll context.CancelFunc, f *os.File, out io.Writer, modelID, gpuCode, runtimeName string, ctxLen int, waitBusy bool) (runtimeHandles, error) {
	msgCh, resCh := make(chan deployMsg, 32), make(chan bootResult, 1)
	opts := upOptions{
		model: modelID, gpuMode: gpuCode, runtimeName: runtimeName, port: 18100, ctxLen: ctxLen, ttl: 2 * time.Hour, idle: 30 * time.Minute, wait: waitBusy || isAutoGPU(gpuCode),
		OnStage: func(st int, note string) {
			select {
			case msgCh <- deployMsg{stage: st, note: note}:
			default:
			}
		},
		OnEvent: func(ev colab.BootEvent) {
			select {
			case msgCh <- deployMsg{isEvent: true, ev: ev}:
			default:
			}
		},
		OnProvision: func(ev ProvisionEvent) {
			select {
			case msgCh <- deployMsg{prov: &ev}:
			default:
			}
		},
	}
	go func() {
		h, err := bootManagedRuntime(ctx, cancelAll, opts, io.Discard)
		resCh <- bootResult{h, err}
	}()

	view := tui.DeployView{Model: modelID, GPU: gpuCode, StartedAt: time.Now()}
	tick := time.NewTicker(80 * time.Millisecond)
	defer tick.Stop()
	for {
		tui.RenderDeploy(out, view)
		select {
		case r := <-resCh:
			return r.h, r.err
		case m := <-msgCh:
			applyDeployMsg(&view, m)
		case <-tick.C:
			view.Tick++
			if tui.PollCancelKey(f) {
				view.Note = "Cancelling & freeing Colab GPU..."
				cancelAll()
			}
		}
	}
}

func applyDeployMsg(v *tui.DeployView, m deployMsg) {
	if m.prov != nil {
		applyProvisionMsg(v, *m.prov)
		return
	}
	if !m.isEvent {
		v.Step, v.Note = m.stage, m.note
		return
	}
	ev := m.ev
	switch ev.Stage {
	case "hardware":
		if ev.GPU != "" {
			v.GPU = ev.GPU
		}
		v.VMHW = fmt.Sprintf("VM: %s · %.1f GB VRAM · %.1f GB RAM · %.1f GB free", ev.GPU, ev.VRAMGB, ev.RAMGB, ev.DiskGB)
	case "select":
		v.Step, v.File, v.FileTotal, v.Total = 2, ev.File, ev.Of, ev.Total
	case "runtime":
		v.Step, v.File, v.FileIdx, v.FileTotal = 2, ev.File, ev.Idx, ev.Of
		v.Done, v.Total, v.BPS, v.Note = ev.Done, ev.Total, ev.BPS, ev.Detail
	case "download":
		v.Step, v.File, v.FileIdx, v.FileTotal = 3, ev.File, ev.Idx, ev.Of
		v.Done, v.Total, v.BPS, v.Note = ev.Done, ev.Total, ev.BPS, ""
	case "load":
		v.Step, v.Done, v.Total, v.BPS, v.Note = 4, 0, 0, 0, ev.Detail
	}
}
