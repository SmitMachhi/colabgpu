# Run & Stop (`run` / `stop`)

Starts an eligible Colab GPU runtime, launches `vLLM` or `llama.cpp` bound strictly to `127.0.0.1:8000`, forwards `127.0.0.1:18100` over official `colab ssh --proxy-mode`, and tears down the session cleanly.

## Sub-features

- `run-dry` prints the 4-step launch plan (`colab new`, `colab ssh`, `ssh -L 127.0.0.1:...`, `colab stop`) with zero remote calls.
- `run-paid-guardrail` blocks live remote execution when Compute Units `<= 0`.
- `run-gpu-fallback` falls back to the next eligible fitting GPU if the primary GPU is refused.
- `run-teardown` always executes `colab stop -s <session>` when the tunnel stops or receives `Ctrl+C`.

## How to get to it (user POV)

- Run `colabllm run qwen3-coder-70b-q4 --dry-run` to preview exact commands.
- Run `colabllm run qwen3-coder-70b-q4` (macOS/Linux/WSL with paid Compute Units) and `colabllm stop`.

## Driving it with drive.ps1

Preconditions:

- Isolated binary built (`drive.ps1 -Action launch -RunId run1`).

- **Preset vLLM dry-run.** Run `drive.ps1 -Action run -RunId run1 -CmdLine "run qwen3-coder-70b-q4 --dry-run --plain" -EvidenceName run-vllm-dry`. Exit code `0`; shows `GPU: G4`, `Runner: vLLM`, `http://127.0.0.1:18100`, `--host 127.0.0.1 --port 8000`, and `colab stop -s colabllm`.
- **Preset T4 llama.cpp dry-run.** Run `drive.ps1 -Action run -RunId run1 -CmdLine "run qwen2.5-coder-14b-q4 --dry-run --plain" -EvidenceName run-t4-dry`. Exit code `0`; shows `GPU: T4` and `llama-server -hf Qwen/Qwen2.5-Coder-14B-Instruct-GGUF`.
- **Invalid GPU override.** Run `drive.ps1 -Action run -RunId run1 -CmdLine "run qwen3-coder-70b-q4 --gpu RTX4090 --dry-run --plain" -EvidenceName run-bad-gpu`. Exit code `1`; stderr contains `unknown GPU "RTX4090"`.
- **Paid guardrail, fallback & teardown (subprocess E2E).** Run `go test -count=1 -v ./cmd/colabllm -run TestE2ERunPaidGuardrailFallbackAndTeardown`. Exit code `0`.

## Gotchas

- Never bind `0.0.0.0` in remote serve commands or tunnel `-L` arguments.
- Live cloud GPU creation fails on hosts without `colab` CLI (Windows native requires WSL).
