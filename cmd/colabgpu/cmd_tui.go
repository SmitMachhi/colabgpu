// cmd_tui.go drives the optimistic flicker-free 3-step interactive terminal wizard.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/SmitMachhi/colabgpu/internal/auth"
	"github.com/SmitMachhi/colabgpu/internal/catalog"
	"github.com/SmitMachhi/colabgpu/internal/colab"
	"github.com/SmitMachhi/colabgpu/internal/tui"
	"github.com/SmitMachhi/colabgpu/skills/colabgpu"
)

type hfResult struct {
	fits []catalog.ModelFit
	err  error
}

type statusResult struct {
	sum tui.ComputeSummary
	err error
}

func runTUI(ctx context.Context, in io.Reader, out io.Writer) error {
	f, ok := in.(*os.File)
	if !ok {
		printUsage(out)
		return nil
	}
	_, _ = skill.EnsureInstalled()
	cfg := authConfig("", "", 15*time.Second)
	creds, err := auth.GetCredentials(ctx, cfg)
	if errors.Is(err, auth.ErrNotAuthenticated) {
		if lerr := cmdLogin(ctx, nil, f, out); lerr != nil {
			return lerr
		}
		creds, err = auth.GetCredentials(ctx, cfg)
	}
	if err != nil {
		return mapAuthErr(err)
	}

	stopScreen, err := tui.BeginScreen(f, out)
	if err != nil {
		return err
	}
	defer func() {
		if stopScreen != nil {
			stopScreen()
		}
	}()

	store := newCategoryStore(ctx)
	sr := loadStatusAnimated(ctx, creds, out)
	if sr.err != nil {
		return sr.err
	}
	return runWizardLoop(ctx, f, out, &stopScreen, sr.sum, store)
}

func loadStatusAnimated(ctx context.Context, creds auth.Credentials, out io.Writer) statusResult {
	ch := make(chan statusResult, 1)
	go func() {
		cl := &colab.Client{Token: creds.AccessToken, QuotaProject: creds.QuotaProject, HTTP: authConfig("", "", 15*time.Second).HTTPClient}
		st, err := cl.FetchAccountStatus(ctx)
		if err != nil {
			ch <- statusResult{err: err}
			return
		}
		var warm *colab.ProxyInfo
		if info, ok := colab.ProbeLocalProxy(ctx, auth.DefaultDir(), 18100); ok {
			warm = &info
		}
		var running []colab.RunningRuntime
		if len(st.ActiveRuntimes) > 0 || warm != nil {
			running = colab.ProbeRunningRuntimes(ctx, cl, st.ActiveRuntimes, warm)
		}
		p := lsPayload{Tier: st.Tier, RawTier: st.RawTier, CCU: st.CCU, CCUError: st.CCUError, Specs: st.Specs, EligibleGPUs: st.EligibleGPUs, Runtimes: st.ActiveRuntimes, Running: running, WarmProxy: warm}
		ch <- statusResult{sum: summaryFromPayload(p)}
	}()
	return waitAnimated(ch, func(i int) { tui.RenderStepGPULoading(out, i) })
}

func waitWithSpinner[T any](out io.Writer, title, detail string, ch <-chan T) T {
	return waitAnimated(ch, func(i int) { tui.RenderLoading(out, title, detail, i) })
}

func waitAnimated[T any](ch <-chan T, render func(int)) T {
	tick, i := time.NewTicker(80*time.Millisecond), 0
	defer tick.Stop()
	for {
		render(i)
		select {
		case res := <-ch:
			return res
		case <-tick.C:
			i++
		}
	}
}

func runWizardLoop(ctx context.Context, f *os.File, out io.Writer, stopScreen *func(), sum tui.ComputeSummary, store *categoryStore) error {
	busy := make(map[string]bool)
	gpuNotice, pendingModel, switchGPU, switchRT := "", "", "", ""
	opts := tui.BuildStep1Choices(sum)
	for {
		choice, quit, err := nextStep1Choice(f, out, sum, opts, busy, gpuNotice, switchGPU, switchRT)
		switchGPU, switchRT = "", ""
		if err != nil || quit {
			return err
		}
		sum.SelectedGPU, gpuNotice = choice.GPU, ""
		modelID := pendingModel
		if choice.Kind == "resume" {
			modelID = choice.Model
		} else if modelID == "" {
			m, pg, pr, goBack, quitM, perr := pickModelStep(ctx, f, out, sum, store)
			if perr != nil || quitM {
				return perr
			}
			if goBack {
				continue
			}
			if pg != "" {
				choice.GPU, choice.RuntimeName, sum.SelectedGPU = pg, pr, pg
			}
			modelID = m
		}
		derr := deployInteractiveView(ctx, f, out, stopScreen, modelID, choice.GPU, choice.RuntimeName)
		var sw errSwitchModel
		if errors.As(derr, &sw) {
			switchGPU, switchRT, pendingModel = sw.gpu, sw.runtimeName, ""
			continue
		}
		if !errors.Is(derr, errGPUBusy) {
			return derr
		}
		if strings.EqualFold(choice.GPU, "auto") {
			pendingModel = modelID
			gpuNotice = "All GPUs are busy on Colab — retry or pick one"
		} else {
			busy[choice.GPU], pendingModel = true, modelID
			gpuNotice = fmt.Sprintf("%s is busy on Colab — pick another GPU for %s", choice.GPU, modelID)
		}
	}
}

func nextStep1Choice(f *os.File, out io.Writer, sum tui.ComputeSummary, opts []tui.Step1Choice, busy map[string]bool, notice, switchGPU, switchRT string) (tui.Step1Choice, bool, error) {
	if switchRT != "" {
		return tui.Step1Choice{Kind: "reuse", GPU: switchGPU, RuntimeName: switchRT}, false, nil
	}
	return tui.PickGPU(f, out, sum, firstAvailableChoice(opts, busy), notice, busy)
}

func firstAvailableChoice(opts []tui.Step1Choice, busy map[string]bool) int {
	for i, c := range opts {
		if !busy[c.GPU] {
			return i
		}
	}
	return 0
}
