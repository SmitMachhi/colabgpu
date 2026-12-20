// fleet_spec.go parses multi-GPU fleet specs and builds per-worker environment and pull paths.
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/SmitMachhi/colabgpu/internal/catalog"
)

const maxFleetWorkers = 8

func parseGPUSpec(spec string, count int) ([]string, error) {
	if count == 0 {
		count = 1
	}
	if count < 1 || count > maxFleetWorkers {
		return nil, fmt.Errorf("invalid worker count %d (must be 1..%d)", count, maxFleetWorkers)
	}
	raw := firstNonEmpty(spec, "auto")
	if count > 1 && (strings.Contains(raw, ",") || hasMultiplierPrefix(raw)) {
		return nil, fmt.Errorf("cannot combine -n %d with multi-GPU spec %q", count, spec)
	}
	out, err := expandFleetTokens(raw)
	if err != nil {
		return nil, err
	}
	if count > 1 {
		chip := out[0]
		out = make([]string, count)
		for i := range out {
			out[i] = chip
		}
	}
	if len(out) > maxFleetWorkers {
		return nil, fmt.Errorf("too many GPUs in fleet (%d; max %d)", len(out), maxFleetWorkers)
	}
	return out, nil
}

func expandFleetTokens(raw string) ([]string, error) {
	parts := strings.Split(raw, ",")
	var out []string
	for _, p := range parts {
		tok := strings.TrimSpace(p)
		if tok == "" {
			return nil, fmt.Errorf("empty entry in GPU spec %q", raw)
		}
		n, chipRaw, err := parseFleetToken(tok)
		if err != nil {
			return nil, err
		}
		chip, err := normalizeGPUAlias(chipRaw)
		if err != nil {
			return nil, err
		}
		for i := 0; i < n; i++ {
			out = append(out, chip)
		}
	}
	return out, nil
}

func hasMultiplierPrefix(tok string) bool {
	idx := strings.IndexAny(tok, "xX")
	if idx <= 0 {
		return false
	}
	_, err := strconv.Atoi(strings.TrimSpace(tok[:idx]))
	return err == nil
}

func parseFleetToken(tok string) (int, string, error) {
	idx := strings.IndexAny(tok, "xX")
	if idx <= 0 {
		return 1, tok, nil
	}
	nStr := strings.TrimSpace(tok[:idx])
	n, err := strconv.Atoi(nStr)
	if err != nil {
		return 1, tok, nil
	}
	if n < 1 || n > maxFleetWorkers {
		return 0, "", fmt.Errorf("invalid GPU multiplier %q (must be 1..%d)", tok, maxFleetWorkers)
	}
	rest := strings.TrimSpace(tok[idx+1:])
	if rest == "" {
		return 0, "", fmt.Errorf("missing GPU name in %q", tok)
	}
	return n, rest, nil
}

func normalizeGPUAlias(raw string) (string, error) {
	k := strings.ToLower(strings.TrimSpace(raw))
	k = strings.NewReplacer("-", "", "_", "", " ", "").Replace(k)
	switch k {
	case "auto":
		return "auto", nil
	case "g4", "rtx6000", "rtxpro6000":
		return "G4", nil
	case "h100":
		return "H100", nil
	case "a100":
		return "A100", nil
	case "l4":
		return "L4", nil
	case "t4":
		return "T4", nil
	default:
		return "", fmt.Errorf("unknown GPU %q (use rtx6000, H100, A100, L4, T4, or auto)", raw)
	}
}

func workerPullDst(baseDst, workerID string, multi bool) string {
	if !multi || baseDst == "" {
		return baseDst
	}
	return filepath.Join(baseDst, workerID)
}

func workerEnv(base map[string]string, rank, world int, id, gpu, rtName string) map[string]string {
	env := make(map[string]string, len(base)+5)
	for k, v := range base {
		env[k] = v
	}
	env["COLABGPU_RANK"] = strconv.Itoa(rank)
	env["COLABGPU_WORLD_SIZE"] = strconv.Itoa(world)
	env["COLABGPU_WORKER"] = id
	env["COLABGPU_GPU"] = gpu
	env["COLABGPU_RUNTIME"] = rtName
	return env
}

func writeFleetDryRun(specs []string, o execJobOpts, asJSON bool, out io.Writer) error {
	rPath, baseDst := parsePullSpec(o.pullSpec, "/content/work")
	type dryWorker struct {
		ID   string `json:"id"`
		Rank int    `json:"rank"`
		GPU  string `json:"gpu"`
		Pull string `json:"pull,omitempty"`
	}
	rows := make([]dryWorker, len(specs))
	for i, gpu := range specs {
		id := fmt.Sprintf("w%d", i+1)
		rows[i] = dryWorker{ID: id, Rank: i, GPU: gpu, Pull: workerPullDst(baseDst, id, true)}
	}
	if asJSON {
		return json.NewEncoder(out).Encode(map[string]any{
			"dry_run": true, "mode": "exec", "gpu_mode": o.gpuMode, "workers": rows, "cmd": o.cmdStr,
			"sync": o.syncDir, "pull": o.pullSpec, "max_cu": o.maxCU, "port": o.ports.firstRemote(), "ports": o.ports.specs(),
			"keep": o.keep, "wait": o.wait, "new": o.forceNew, "no_alloc": o.noAlloc,
		})
	}
	fmt.Fprintf(out, "[DRY RUN] colabgpu exec fleet (%d GPUs)\n  Cmd: %s\n", len(specs), o.cmdStr)
	for _, rw := range rows {
		dstNote := ""
		if rPath != "" {
			dstNote = fmt.Sprintf("  pull -> %s", rw.Pull)
		}
		fmt.Fprintf(out, "  %s  %-13s  rank %d/%d%s\n", rw.ID, catalog.ChipDisplayName(rw.GPU), rw.Rank, len(specs), dstNote)
	}
	return nil
}

func writeExecDryRun(o execJobOpts, asJSON bool, out io.Writer) error {
	if asJSON {
		return json.NewEncoder(out).Encode(map[string]any{
			"dry_run": true, "mode": "exec", "gpu_mode": o.gpuMode, "cmd": o.cmdStr,
			"sync": o.syncDir, "pull": o.pullSpec, "max_cu": o.maxCU, "port": o.ports.firstRemote(), "ports": o.ports.specs(),
			"keep": o.keep, "wait": o.wait, "new": o.forceNew, "no_alloc": o.noAlloc,
		})
	}
	fmt.Fprintf(out, "[DRY RUN] colabgpu exec\n  GPU: %s\n", o.gpuMode)
	if o.cmdStr != "" {
		fmt.Fprintf(out, "  Cmd: %s\n", o.cmdStr)
	}
	for _, m := range o.ports {
		fmt.Fprintf(out, "  Forward: :%d -> http://127.0.0.1:%d (HTTP loopback · upstream PQC TLS 1.3)\n", m.Remote, m.Local)
	}
	if o.wait {
		fmt.Fprintln(out, "  Wait: retry every 30s if busy")
	}
	if o.syncDir != "" {
		fmt.Fprintf(out, "  Sync: %s -> /content/work\n", o.syncDir)
	}
	if o.pullSpec != "" {
		rPath, lDst := parsePullSpec(o.pullSpec, "/content/work")
		fmt.Fprintf(out, "  Pull: %s -> %s (mid-run 2m delta + exit)\n", rPath, lDst)
	}
	if o.maxCU > 0 {
		fmt.Fprintf(out, "  Budget: max %.1f CU (60s poll -> SIGINT -> pull -> delete)\n", o.maxCU)
	}
	return nil
}
