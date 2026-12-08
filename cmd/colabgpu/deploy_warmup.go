// deploy_warmup.go runs a quiet non-blocking 64-token warmup stream after deploy.
package main

import (
	"context"
	"net/http"

	"github.com/SmitMachhi/colabgpu/internal/colab"
	"github.com/SmitMachhi/colabgpu/internal/infer"
)

func startBackgroundWarmup(ctx context.Context, client *http.Client, info colab.ProxyInfo, onTPS func(float64)) (<-chan colab.ProxyInfo, context.CancelFunc) {
	wCtx, cancel := context.WithCancel(ctx)
	updates := make(chan colab.ProxyInfo, 1)
	go func() {
		defer close(updates)
		st, err := infer.WarmupStreamStats(wCtx, client, info.LocalURL, info.APIKey, info.RemoteModel, 64)
		next := info
		next.Warming = false
		if err == nil && st.TPS > 0 {
			next.LastTPS = st.TPS
			next.TPSHistory = append(append([]float64(nil), info.TPSHistory...), st.TPS)
			if len(next.TPSHistory) > 12 {
				next.TPSHistory = next.TPSHistory[len(next.TPSHistory)-12:]
			}
			if onTPS != nil {
				onTPS(st.TPS)
			}
		}
		select {
		case updates <- next:
		default:
		}
	}()
	return updates, cancel
}
