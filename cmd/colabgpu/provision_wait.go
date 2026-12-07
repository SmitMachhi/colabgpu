// provision_wait.go handles self-healing auto GPU provisioning, health ranking, and retry pauses.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/SmitMachhi/colabgpu/internal/catalog"
	"github.com/SmitMachhi/colabgpu/internal/colab"
	"github.com/SmitMachhi/colabgpu/internal/tui"
)

type ProvisionEvent struct {
	Kind      string
	GPU       string
	Shape     string
	NextGPU   string
	NextShape string
	Round     int
	Pause     time.Duration
	Detail    string
}

func gpuShapeLabel(gpu, shape string) string {
	name := catalog.ChipDisplayName(gpu)
	if name == "" {
		return ""
	}
	switch shape {
	case "SHAPE_HIGHMEM":
		return name + " High-RAM"
	case "SHAPE_STANDARD":
		return name + " Standard"
	default:
		return name
	}
}

func adaptivePause(retryEvery time.Duration, round int) time.Duration {
	if retryEvery > 0 {
		return retryEvery
	}
	secs := []time.Duration{8, 15, 25, 30}
	return secs[min(max(round-1, 0), len(secs)-1)] * time.Second
}

func provisionWithFallback(ctx context.Context, cl *colab.Client, gpuMode string, st colab.AccountStatus, needBytes int64, progress io.Writer, onStage func(int, string)) (colab.Runtime, string, string, error) {
	return provisionWithWaitEvents(ctx, cl, gpuMode, st, needBytes, false, 0, "", progress, onStage, nil)
}

func provisionWithWait(ctx context.Context, cl *colab.Client, gpuMode string, st colab.AccountStatus, needBytes int64, wait bool, retryEvery time.Duration, progress io.Writer, onStage func(int, string)) (colab.Runtime, string, string, error) {
	return provisionWithWaitEvents(ctx, cl, gpuMode, st, needBytes, wait, retryEvery, "", progress, onStage, nil)
}

func provisionWithWaitEvents(ctx context.Context, cl *colab.Client, gpuMode string, st colab.AccountStatus, needBytes int64, wait bool, retryEvery time.Duration, healthFile string, progress io.Writer, onStage func(int, string), onProv func(ProvisionEvent)) (colab.Runtime, string, string, error) {
	for round := 1; ; round++ {
		attempts, candidates, err := buildAttempts(gpuMode, st, needBytes)
		if err != nil {
			return colab.Runtime{}, "", "", err
		}
		if isAutoGPU(gpuMode) && healthFile != "" {
			attempts = rankAttemptsByHealth(attempts, healthFile)
		}
		rt, gpu, shape, err := tryAttempts(ctx, cl, attempts, candidates, round, healthFile, progress, onStage, onProv)
		if err == nil || !wait || !errors.Is(err, errGPUBusy) {
			return rt, gpu, shape, err
		}
		pause := adaptivePause(retryEvery, round)
		nextGPU, nextShape := nextRoundAttempt(attempts, gpuMode, healthFile)
		nextLbl := gpuShapeLabel(nextGPU, nextShape)
		emitProv(onProv, ProvisionEvent{Kind: "pause", Round: round, Pause: pause, NextGPU: nextGPU, NextShape: nextShape})
		if onStage != nil && onProv == nil {
			onStage(1, fmt.Sprintf("Pausing %s — continuing on %s (round %d)...", pause.Round(time.Second), nextLbl, round+1))
		}
		fmt.Fprintf(progress, "  \x1b[33mColab GPUs busy (round %d)\x1b[0m — retrying in %s on %s \x1b[2m(Ctrl+C to cancel)\x1b[0m...\n", round, pause.Round(time.Second), nextLbl)
		select {
		case <-ctx.Done():
			return colab.Runtime{}, "", "", ctx.Err()
		case <-time.After(pause):
		}
	}
}

func tryAttempts(ctx context.Context, cl *colab.Client, attempts []gpuAttempt, candidates []string, round int, healthFile string, progress io.Writer, onStage func(int, string), onProv func(ProvisionEvent)) (colab.Runtime, string, string, error) {
	var lastErr error
	sawBusy := false
	for i, a := range attempts {
		var nextGPU, nextShape string
		if i+1 < len(attempts) {
			nextGPU, nextShape = attempts[i+1].gpu, attempts[i+1].shape
		}
		curLbl := gpuShapeLabel(a.gpu, a.shape)
		emitProv(onProv, ProvisionEvent{Kind: "try", GPU: a.gpu, Shape: a.shape, NextGPU: nextGPU, NextShape: nextShape, Round: round})
		stageFn := onStage
		if onProv != nil {
			stageFn = nil
		}
		if stageFn != nil {
			stageFn(1, fmt.Sprintf("Requesting %s...", curLbl))
		}
		fmt.Fprintf(progress, "  \x1b[2mRequesting %s...\x1b[0m\n", curLbl)
		rt, err := cl.CreateRuntime(ctx, a.gpu, a.shape)
		if err == nil {
			catalog.RecordGPUOutcome(healthFile, a.gpu, true)
			emitProv(onProv, ProvisionEvent{Kind: "acquired", GPU: a.gpu, Shape: a.shape, Round: round})
			return rt, a.gpu, a.shape, nil
		}
		lastErr = err
		if isCapacityErr(err) {
			sawBusy = true
			catalog.RecordGPUOutcome(healthFile, a.gpu, false)
			emitProv(onProv, ProvisionEvent{Kind: "busy", GPU: a.gpu, Shape: a.shape, NextGPU: nextGPU, NextShape: nextShape, Round: round, Detail: shortReason(err)})
			logAttemptErr(progress, stageFn, curLbl, "busy", err, nextGPU != "")
		} else if i+1 < len(attempts) {
			emitProv(onProv, ProvisionEvent{Kind: "failed", GPU: a.gpu, Shape: a.shape, NextGPU: nextGPU, NextShape: nextShape, Round: round, Detail: shortReason(err)})
			logAttemptErr(progress, stageFn, curLbl, "failed", err, true)
		}
	}
	return colab.Runtime{}, "", "", busySummaryErr(candidates, sawBusy, lastErr)
}

func rankAttemptsByHealth(attempts []gpuAttempt, healthFile string) []gpuAttempt {
	h := catalog.LoadHealth(healthFile)
	if len(attempts) <= 1 || len(h) == 0 {
		return attempts
	}
	byGPU := map[string][]gpuAttempt{}
	var order []string
	for _, a := range attempts {
		if _, seen := byGPU[a.gpu]; !seen {
			order = append(order, a.gpu)
		}
		byGPU[a.gpu] = append(byGPU[a.gpu], a)
	}
	ranked := catalog.RankByHealth(order, h, time.Now().UTC())
	out := make([]gpuAttempt, 0, len(attempts))
	for _, g := range ranked {
		out = append(out, byGPU[g]...)
	}
	return out
}

func nextRoundAttempt(attempts []gpuAttempt, gpuMode, healthFile string) (string, string) {
	if isAutoGPU(gpuMode) && healthFile != "" {
		attempts = rankAttemptsByHealth(attempts, healthFile)
	}
	if len(attempts) > 0 {
		return attempts[0].gpu, attempts[0].shape
	}
	return gpuMode, ""
}

func emitProv(fn func(ProvisionEvent), ev ProvisionEvent) {
	if fn != nil {
		fn(ev)
	}
}

func applyProvisionMsg(v *tui.DeployView, ev ProvisionEvent) {
	cur := gpuShapeLabel(ev.GPU, ev.Shape)
	next := gpuShapeLabel(ev.NextGPU, ev.NextShape)
	switch ev.Kind {
	case "try":
		v.Step, v.Round, v.NextGPU, v.NextRetryAt, v.Note = 1, ev.Round, "", time.Time{}, ""
		v.ActiveTry, v.ActiveNext = cur, next
	case "busy":
		suffix := fmt.Sprintf("-> pausing for round %d", ev.Round+1)
		if next != "" {
			suffix = "-> trying " + next + " next"
		}
		v.Attempts = appendTail(v.Attempts, fmt.Sprintf("\x1b[33m✗\x1b[0m  %s \x1b[2m— busy %s\x1b[0m", cur, suffix), 5)
		v.ActiveTry, v.ActiveNext, v.Note = next, "", ""
	case "failed":
		v.Attempts = appendTail(v.Attempts, fmt.Sprintf("\x1b[33m✗\x1b[0m  %s \x1b[2m— %s\x1b[0m", cur, ev.Detail), 5)
		v.Note = ""
	case "pause":
		v.Round, v.PauseTotal, v.NextRetryAt, v.NextGPU, v.ActiveTry, v.ActiveNext, v.Note = ev.Round, ev.Pause, time.Now().Add(ev.Pause), next, "", "", ""
	case "acquired":
		v.GPU, v.Shape, v.NextGPU, v.NextRetryAt, v.ActiveTry, v.ActiveNext, v.Note = ev.GPU, ev.Shape, "", time.Time{}, "", "", ""
		v.Attempts = appendTail(v.Attempts, fmt.Sprintf("\x1b[32m✓\x1b[0m  Acquired %s", cur), 5)
	}
}

func appendTail(list []string, item string, limit int) []string {
	list = append(list, item)
	if len(list) > limit {
		return list[len(list)-limit:]
	}
	return list
}
