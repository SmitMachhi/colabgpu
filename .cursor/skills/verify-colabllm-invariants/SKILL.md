---
name: verify-colabllm-invariants
description: "Formally verify colabllm's critical safety, billing, and matching invariants (paid-CU guardrail, zero leaked probe sessions, loopback-only forwarding, total parser safety, and VRAM fit bounds). Use before modifying internal/colab, internal/hf, internal/catalog, or cmd/colabllm."
---

# Verify `colabllm` Invariants

Checks exhaustive state combinations, randomized property checks (`testing/quick`, 500 cases each), and native Go fuzzing directly against the real Go implementation (no TLA+ or SMT tool installed; runs directly on the Go source via `-tags=formal`).

## Run Check

```powershell
go test -tags=formal -count=1 -v ./internal/colab ./internal/hf
```

Optional fuzz checks (2s each):

```powershell
go test -tags=formal -fuzz=FuzzParseUsage -fuzztime=2s ./internal/colab
go test -tags=formal -fuzz=FuzzMatchHardware -fuzztime=2s ./internal/hf
```

## Invariants Verified

| ID | Promise & Harm Guarded | Files & Functions Covered | Scope / Bounds |
|---|---|---|---|
| **P1** | Free/0-CU accounts never trigger `colab new`, and every successful probe `NewSession` stops cleanly (`len(active) == 0`), even if the parent context cancels mid-probe. Prevents billing leaks. | [probe.go](../../../internal/colab/probe.go) (`DiscoverGPUs`, `probeOneGPU`), [serve.go](../../../internal/colab/serve.go) (`FallbackGPUs`) | Exhaustive over `3` balances (`-5, 0, 200`) × `2` cancel states × `32` GPU subsets (`192` states) + `20` fallback cases |
| **P2** | Remote model servers and SSH tunnels bind strictly to `127.0.0.1` (never `0.0.0.0`) and always route via `ProxyCommand=colab ssh --proxy-mode`. Prevents public exposure. | [serve.go](../../../internal/colab/serve.go) (`BuildLaunchPlan`), [colab.go](../../../internal/colab/colab.go) (`TunnelArgs`) | 500 `testing/quick` tuples across all preset/HF patterns, ports, GPU overrides, and sessions |
| **P3** | `ParseUsage` is total (never panics), never outputs negative metrics, preserves `RawUsage`, and never invents GPUs absent from `colab usage` output. | [usage.go](../../../internal/colab/usage.go) (`ParseUsage`) | 500 `testing/quick` inputs + native `FuzzParseUsage` |
| **P4** | `MatchHardware` never panics, never admits `mlx`/`coreml`/`onnx`/`openvino`, enforces `SizeGB*1.15 <= BestGPU.VRAMGB` for `"GPU"` fits, sorts strictly by `Score`, and guarantees monotonic `EstimateTPS >= 1`. | [match.go](../../../internal/hf/match.go) (`MatchHardware`, `matchOne`, `betterFit`), [catalog.go](../../../internal/catalog/catalog.go) (`EstimateTPS`) | Exhaustive TPS grid (`5` GPUs × `2` fits × `7` sizes) + 500 `testing/quick` model fleets + `FuzzMatchHardware` |

## Interpreting Results

- **Counterexample printed (`counterexample: ...`):** Read the printed state tuple (`bal`, `cancelMid`, `mask`, `RemoteCmd`, or `SizeGB`/`VRAMGB`). Do NOT weaken the invariant; inspect the covered function first.
- **Modeling error vs. product bug:** These checks invoke the real Go functions directly (no separate abstraction layer), so a failure on valid inputs is a real bug in the covered Go code (or an invalid test generator assumption in `formal_test.go`).
- **What is NOT verified:** Real Google Colab cloud API capacity/quotas, remote `vllm` / `llama-server` process startup inside a remote container, and `launchLive` signal delivery against a live OS OpenSSH subprocess (covered by mocked subprocess E2E tests in `cmd/colabllm/e2e_test.go`).

## Coverage Record & Sync Commit

- Last verified against product code commit: `94af17b`
- Checked files: `internal/colab/{colab.go,probe.go,serve.go,usage.go}`, `internal/hf/match.go`, `internal/catalog/catalog.go`
- Tests live in: `internal/colab/formal_test.go`, `internal/hf/formal_test.go`
- If a change modifies any checked file above, re-run `go test -tags=formal -count=1 -v ./internal/colab ./internal/hf`, confirm invariants still match the code's promises, and update the sync commit hash (or run `/maintain-formal-verification-skill`).
