# Run & Stop (`run` / `stop`)

Creates a remote Colab GPU runtime via official `POST /v1beta/runtimes`, runs a strict `127.0.0.1` reverse proxy injecting `X-Colab-Runtime-Proxy-Token`, and deletes active runtimes via `DELETE /v1beta/{name}?allowMissing=true`.

## Sub-features

- `run-dry` prints the 4 official API steps (`POST /v1beta/runtimes`, remote serve cmd, `127.0.0.1` proxy, `DELETE /v1beta/runtimes/<id>`) without calling Google.
- `run-paid-guardrail` blocks remote runtime creation on `FREE` tier (`SUBSCRIPTION_TIER_FREE`).
- `run-gpu-fallback` falls back via `FallbackGPUs` to the next eligible fitting GPU when a GPU spec fails allocation.
- `run-teardown` always executes `DeleteRuntime` when the context ends or receives `Ctrl+C`.

## How to get to it (user POV)

- Run `colabllm run qwen3-coder-70b-q4 --dry-run` to preview official API steps.
- Run `colabllm run qwen3-coder-70b-q4` (with paid subscription & quota project) and `colabllm stop`.

## Driving it with drive.ps1

Preconditions:

- Isolated binary built (`drive.ps1 -Action launch -RunId run1`).

- **Preset vLLM dry-run.** Run `drive.ps1 -Action run -RunId run1 -CmdLine "run qwen3-coder-70b-q4 --dry-run --plain" -EvidenceName run-vllm-dry`. Exit code `0`; shows `GPU: G4`, `Runner: vLLM`, `http://127.0.0.1:18100`, `--host 127.0.0.1 --port 8000`, `POST /v1beta/runtimes`, and `DELETE /v1beta/runtimes/<id>`.
- **Preset T4 llama.cpp dry-run.** Run `drive.ps1 -Action run -RunId run1 -CmdLine "run qwen2.5-coder-14b-q4 --dry-run --plain" -EvidenceName run-t4-dry`. Exit code `0`; shows `GPU: T4` and `llama-server -hf Qwen/Qwen2.5-Coder-14B-Instruct-GGUF`.
- **Invalid GPU override.** Run `drive.ps1 -Action run -RunId run1 -CmdLine "run qwen3-coder-70b-q4 --gpu RTX4090 --dry-run --plain" -EvidenceName run-bad-gpu`. Exit code `1`; stderr contains `unknown GPU "RTX4090"`.
- **Official REST & local proxy checks.** Run `go test -count=1 -v ./internal/colab`. Exit code `0`.

## Gotchas

- Never bind `0.0.0.0` in remote serve commands or `StartLocalProxy` (`net.Listen` binds strictly `127.0.0.1`).
- Unauthenticated `run` / `stop` exit `1` cleanly with `SIGN IN`.
