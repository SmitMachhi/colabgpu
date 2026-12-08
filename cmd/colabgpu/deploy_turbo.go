// deploy_turbo.go holds Blackwell Turbo helper rules for G4 routing, concurrency, and GGUF fallback search.
package main

import (
	"path"
	"strings"

	"github.com/SmitMachhi/colabgpu/internal/catalog"
)

func hasGPUCode(eligible []string, want string) bool {
	target := catalog.NormalizeGPUCode(want)
	for _, g := range eligible {
		if strings.EqualFold(catalog.NormalizeGPUCode(g), target) {
			return true
		}
	}
	return false
}

func defaultMaxParallel(isNinfer bool, gpu string) int {
	g := catalog.NormalizeGPUCode(gpu)
	switch {
	case isNinfer && strings.EqualFold(g, "G4"):
		return 12
	case strings.EqualFold(g, "G4"):
		return 4
	case strings.EqualFold(g, "H100"), strings.EqualFold(g, "A100"), strings.EqualFold(g, "L4"):
		return 2
	default:
		return 1
	}
}

func ninferBaseSearchQuery(repo string) string {
	base := path.Base(strings.TrimSpace(repo))
	for _, suf := range []string{"-NInfer-v3", "-NInfer-V3", "-NInfer", "-ninfer", "_NInfer", "_ninfer"} {
		if strings.HasSuffix(base, suf) {
			base = strings.TrimSuffix(base, suf)
			break
		}
	}
	return strings.TrimSpace(base)
}
