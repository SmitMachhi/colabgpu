---
name: verify-colabllm-invariants
description: "Formally verify colabllm's critical safety, billing, and matching invariants against Google's official Colab REST API (free-tier guardrail, zero leaked runtimes, loopback-only proxy & commands, official endpoints/specs, and VRAM fit bounds). Use before modifying internal/colab, internal/hf, internal/catalog, or cmd/colabllm."
---

# Verify `colabllm` Invariants

Checks exhaustive state combinations, randomized property checks (`testing/quick`, 500 cases each), and native Go fuzzing directly against the real Go implementation (`-tags=formal`, zero external dependencies).

## Run Check

```powershell
go test -tags=formal -count=1 -v ./internal/colab ./internal/hf
```

Optional fuzz checks (2s each):

```powershell
go test -tags=formal -fuzz=FuzzParseEligibleGPUs -fuzztime=2s ./internal/colab
go test -tags=formal -fuzz=FuzzMatchHardware -fuzztime=2s ./internal/hf
```

## Invariants Verified

| ID | Promise & Harm Guarded | Files & Functions Covered | Scope / Bounds |
|---|---|---|---|
| **P1** | `SUBSCRIPTION_TIER_FREE` variants normalize to `FREE`; every successful `CreateRuntime` is deleted (`len(active) == 0`) even on context cancel; `FallbackGPUs` strictly honors `minVRAM`. Prevents paid billing leaks. | [colab.go](../../../internal/colab/colab.go) (`CreateRuntime`, `DeleteRuntime`, `normalizeTier`), [serve.go](../../../internal/colab/serve.go) (`FallbackGPUs`) | Exhaustive across 4 free-tier strings × `2` cancel states × `32` GPU failure masks + `20` fallback cases |
| **P2** | Remote model server commands ALWAYS bind `--host 127.0.0.1 --port 8000` (never `0.0.0.0`) and `StartLocalProxy` binds strictly `127.0.0.1` injecting `X-Colab-Runtime-Proxy-Token`. Prevents public exposure. | [serve.go](../../../internal/colab/serve.go) (`BuildLaunchPlan`, `StartLocalProxy`) | 500 `testing/quick` tuples across all preset/HF patterns, GPUs, and ports |
| **P3** | `DefaultBaseURL` points solely to `https://colaboratory.googleapis.com`; `ParseEligibleGPUs` is total and never returns GPUs outside `eligible: true` `VARIANT_GPU` specs. | [colab.go](../../../internal/colab/colab.go) (`DefaultBaseURL`, `ParseEligibleGPUs`) | 500 randomized `RuntimeSpec` manifests + native `FuzzParseEligibleGPUs` |
| **P4** | `MatchHardware` never panics, excludes `mlx`/`coreml`/`onnx`/`openvino`, enforces `SizeGB*1.15 <= BestGPU.VRAMGB` for `"GPU"` fits, ranks `"GPU"` strictly ahead of `"GPU+RAM"`, sorts by `Score`, and keeps `EstimateTPS >= 1` monotonic. | [match.go](../../../internal/hf/match.go) (`MatchHardware`, `matchOne`, `betterFit`), [catalog.go](../../../internal/catalog/catalog.go) (`EstimateTPS`) | Exhaustive TPS grid (`5` GPUs × `2` fits × `7` sizes) + 500 `testing/quick` model fleets + `FuzzMatchHardware` |

## Interpreting Results

- **Counterexample printed (`counterexample: ...`):** Inspect the covered function before touching any property assertion. Do NOT weaken an invariant to force a pass.
- **What is NOT verified:** Live Google Cloud project IAM/enablement, real Colab runtime container boot, and OS signal delivery in `cmd/colabllm/run.go`.

## Coverage Record & Sync Commit

- Last verified against product code commit: updated at Step 5 of the official-REST migration
- Checked files: `internal/colab/{colab.go,serve.go}`, `internal/hf/match.go`, `internal/catalog/catalog.go`
- Tests live in: `internal/colab/formal_test.go`, `internal/hf/formal_test.go`
- If any checked file changes, re-run `go test -tags=formal -count=1 -v ./internal/colab ./internal/hf`, confirm invariants still match the code, or run `/maintain-formal-verification-skill`.
