// provision_wait.go handles self-healing auto GPU provisioning, health ranking, and retry pauses.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/SmitMachhi/colabgpu/internal/auth"
	"github.com/SmitMachhi/colabgpu/internal/catalog"
	"github.com/SmitMachhi/colabgpu/internal/colab"
	"github.com/SmitMachhi/colabgpu/internal/tui"
)

type ProvisionEvent struct {
	Kind    string
	GPU     string
	Shape   string
	NextGPU string
	Round   int
	Pause   time.Duration
	Detail  string
}

func isAutoGPU(mode string) bool {
	m := strings.TrimSpace(mode)
	return m == "" || strings.EqualFold(m, "auto")
}

func healthPath() string {
	dir := auth.DefaultDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "gpu_health.json")
}

func adaptivePause(retryEvery time.Duration, round int) time.Duration {
	if retryEvery > 0 {
		return retryEvery
	}
	switch round {
	case 1:
		return 8 * time.Second
	case 2:
		return 15 * time.Second
	case 3:
		return 25 * time.Second
	default:
		return 30 * time.Second
	}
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
		nextGPU := nextRoundGPU(attempts, gpuMode, healthFile)
		emitProv(onProv, ProvisionEvent{Kind: "pause", Round: round, Pause: pause, NextGPU: nextGPU})
		if onStage != nil {
			onStage(1, fmt.Sprintf("Pausing %s — continuing on %s (round %d)...", pause.Round(time.Second), catalog.ChipDisplayName(nextGPU), round+1))
		}
		fmt.Fprintf(progress, "  \x1b[33mColab GPUs busy (round %d)\x1b[0m — retrying in %s on %s \x1b[2m(Ctrl+C to cancel)\x1b[0m...\n", round, pause.Round(time.Second), catalog.ChipDisplayName(nextGPU))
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
		nextGPU := ""
		if i+1 < len(attempts) {
			nextGPU = attempts[i+1].gpu
		}
		emitProv(onProv, ProvisionEvent{Kind: "try", GPU: a.gpu, Shape: a.shape, Round: round})
		if onStage != nil {
			onStage(1, fmt.Sprintf("Requesting %s (%s)...", catalog.ChipDisplayName(a.gpu), a.shape))
		}
		fmt.Fprintf(progress, "  \x1b[2mRequesting %s (%s)...\x1b[0m\n", catalog.ChipDisplayName(a.gpu), a.shape)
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
			emitProv(onProv, ProvisionEvent{Kind: "busy", GPU: a.gpu, Shape: a.shape, NextGPU: nextGPU, Round: round, Detail: shortReason(err)})
			logAttemptErr(progress, onStage, catalog.ChipDisplayName(a.gpu), "busy", err, nextGPU != "")
		} else if i+1 < len(attempts) {
			emitProv(onProv, ProvisionEvent{Kind: "failed", GPU: a.gpu, Shape: a.shape, NextGPU: nextGPU, Round: round, Detail: shortReason(err)})
			logAttemptErr(progress, onStage, catalog.ChipDisplayName(a.gpu), "failed", err, true)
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

func nextRoundGPU(attempts []gpuAttempt, gpuMode, healthFile string) string {
	if isAutoGPU(gpuMode) && healthFile != "" {
		attempts = rankAttemptsByHealth(attempts, healthFile)
	}
	if len(attempts) > 0 {
		return attempts[0].gpu
	}
	return gpuMode
}

func emitProv(fn func(ProvisionEvent), ev ProvisionEvent) {
	if fn != nil {
		fn(ev)
	}
}

func applyProvisionMsg(v *tui.DeployView, ev ProvisionEvent) {
	gpuLabel := catalog.ChipDisplayName(ev.GPU)
	if ev.Shape == "SHAPE_HIGHMEM" && gpuLabel != "" {
		gpuLabel += " High-RAM"
	}
	switch ev.Kind {
	case "try":
		v.Step, v.Round, v.NextGPU, v.NextRetryAt = 1, ev.Round, "", time.Time{}
		v.Note = fmt.Sprintf("Trying %s (round %d)...", gpuLabel, ev.Round)
	case "busy":
		v.Attempts = appendTail(v.Attempts, fmt.Sprintf("\x1b[33m✗\x1b[0m  %s \x1b[2m— busy (not available)\x1b[0m", gpuLabel), 5)
		if ev.NextGPU != "" {
			v.Note = fmt.Sprintf("%s busy — trying %s next...", gpuLabel, catalog.ChipDisplayName(ev.NextGPU))
		}
	case "failed":
		v.Attempts = appendTail(v.Attempts, fmt.Sprintf("\x1b[33m✗\x1b[0m  %s \x1b[2m— %s\x1b[0m", gpuLabel, ev.Detail), 5)
	case "pause":
		v.Round, v.PauseTotal, v.NextRetryAt, v.NextGPU, v.Note = ev.Round, ev.Pause, time.Now().Add(ev.Pause), ev.NextGPU, ""
	case "acquired":
		v.GPU, v.Shape, v.NextGPU, v.NextRetryAt, v.Note = ev.GPU, ev.Shape, "", time.Time{}, ""
		v.Attempts = appendTail(v.Attempts, fmt.Sprintf("\x1b[32m✓\x1b[0m  Acquired %s", gpuLabel), 5)
	}
}

func appendTail(list []string, item string, limit int) []string {
	list = append(list, item)
	if len(list) > limit {
		return list[len(list)-limit:]
	}
	return list
}
