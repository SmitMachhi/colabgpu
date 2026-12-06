// cmd_tui.go drives the optimistic flicker-free 3-step interactive terminal wizard.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/SmitMachhi/colabllm/internal/auth"
	"github.com/SmitMachhi/colabllm/internal/catalog"
	"github.com/SmitMachhi/colabllm/internal/colab"
	"github.com/SmitMachhi/colabllm/internal/tui"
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

	hfCh := startHFSearch(ctx, "", "")
	sr := loadStatusAnimated(ctx, creds, out)
	if sr.err != nil {
		return sr.err
	}
	return runWizardLoop(ctx, f, out, &stopScreen, sr.sum, hfCh)
}

func startHFSearch(ctx context.Context, gpu, query string) <-chan hfResult {
	ch := make(chan hfResult, 1)
	go func() {
		fits, err := fetchModelsForQuery(ctx, gpu, query)
		ch <- hfResult{fits, err}
	}()
	return ch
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
	return waitWithSpinner(out, "Connecting to Google Colab", "Checking live Compute Units & GPU availability...", ch)
}

func waitWithSpinner[T any](out io.Writer, title, detail string, ch <-chan T) T {
	tick, i := time.NewTicker(100*time.Millisecond), 0
	defer tick.Stop()
	for {
		tui.RenderLoading(out, title, detail, i)
		select {
		case res := <-ch:
			return res
		case <-tick.C:
			i++
		}
	}
}

func runWizardLoop(ctx context.Context, f *os.File, out io.Writer, stopScreen *func(), sum tui.ComputeSummary, hfCh <-chan hfResult) error {
	var defaultFits []catalog.ModelFit
	busy := make(map[string]bool)
	gpuNotice, pendingModel, switchGPU, switchRT := "", "", "", ""
	opts := tui.BuildStep1Choices(sum)
	for {
		var choice tui.Step1Choice
		if switchRT != "" {
			choice = tui.Step1Choice{Kind: "reuse", GPU: switchGPU, RuntimeName: switchRT}
			switchGPU, switchRT = "", ""
		} else {
			c, quit, err := tui.PickGPU(f, out, sum, firstAvailableChoice(opts, busy), gpuNotice, busy)
			if err != nil || quit {
				return err
			}
			choice = c
		}
		sum.SelectedGPU, gpuNotice = choice.GPU, ""
		modelID := pendingModel
		if choice.Kind == "resume" {
			modelID = choice.Model
		} else if modelID == "" {
			if defaultFits == nil {
				df, err := resolveDefaultFits(out, sum.EligibleGPUs, hfCh)
				if err != nil {
					gpuNotice = err.Error()
					continue
				}
				defaultFits = df
			}
			m, goBack, quitM, perr := pickModelStep(ctx, f, out, sum, defaultFits)
			if perr != nil || quitM {
				return perr
			}
			if goBack {
				continue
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
		busy[choice.GPU], pendingModel = true, modelID
		gpuNotice = fmt.Sprintf("%s is busy on Colab — pick another GPU for %s", choice.GPU, modelID)
	}
}

func resolveDefaultFits(out io.Writer, eligible []string, hfCh <-chan hfResult) ([]catalog.ModelFit, error) {
	hr := waitWithSpinner(out, "Loading Hugging Face GGUF models", "Fetching live Q4 sizes...", hfCh)
	if hr.err != nil {
		return nil, hr.err
	}
	if len(eligible) > 0 {
		applyBenchGPU(hr.fits, eligible[0])
	}
	return hr.fits, nil
}

func pickModelStep(ctx context.Context, f *os.File, out io.Writer, sum tui.ComputeSummary, defaultFits []catalog.ModelFit) (modelID string, goBack, quit bool, err error) {
	fits, notice := defaultFits, ""
	for {
		picked, isQuery, back, q, merr := tui.PickModel(f, out, sum, fits, notice)
		if merr != nil || back || q || !isQuery {
			return picked, back, q, merr
		}
		hr := waitWithSpinner(out, "Searching Hugging Face", "Fetching "+picked+"...", startHFSearch(ctx, sum.SelectedGPU, picked))
		if hr.err != nil {
			notice = hr.err.Error()
		} else if len(hr.fits) == 0 {
			notice = fmt.Sprintf("No GGUF models matched %q", picked)
		} else {
			fits, notice = hr.fits, ""
		}
	}
}

func firstAvailableChoice(opts []tui.Step1Choice, busy map[string]bool) int {
	for i, c := range opts {
		if !busy[c.GPU] {
			return i
		}
	}
	return 0
}
