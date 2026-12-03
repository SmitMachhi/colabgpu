# Status & GPU discovery (`status`)

Displays the user's Google AI plan tier, remaining Compute Units, per-user eligible GPUs, and matching open LLM models.

## Sub-features

- `status-preview` renders `[PREVIEW]` KPI tiles, GPU bars strongest-first (`G4` -> `T4`), and fitting catalog models.
- `status-edge-inputs` clamps negative `--cu` to `0.0 CU` and shows valid GPU codes when an unknown GPU code is passed.
- `status-all` lists all 9 built-in models with VRAM, total memory, context, speed, and runner.
- `status-hf` embeds Hugging Face matches inside the 75-col frame above `NEXT` (or 1-line fallback notice offline).

## How to get to it (user POV)

- Run `colabllm status` when signed in to Google's `colab` CLI.
- Run `colabllm status --gpu T4,L4,A100,G4 --cu 200` offline.

## Driving it with drive.ps1

Preconditions:

- Isolated binary built (`drive.ps1 -Action launch -RunId st1`).

- **Offline preview.** Run `drive.ps1 -Action run -RunId st1 -CmdLine "status --gpu T4,L4,A100,G4 --cu 200 --plain" -EvidenceName status-preview`. Exit code `0`; shows `Preview`, `200.0 CU`, `G4` before `T4`, and `NEXT  colabllm run`.
- **Negative CU and unknown GPU.** Run `drive.ps1 -Action run -RunId st1 -CmdLine "status --gpu RTX4090 --cu -5 --plain" -EvidenceName status-edge`. Exit code `0`; shows `0.0 CU` and `Unknown GPU (valid: T4, L4, A100, H100, G4)`.
- **Full catalog.** Run `drive.ps1 -Action run -RunId st1 -CmdLine "status --all --plain" -EvidenceName status-all`. Exit code `0`; shows `[9 TOTAL]` and `96 GB`.
- **In-frame HF section.** Run `drive.ps1 -Action run -RunId st1 -CmdLine "status --hf --gpu T4,L4,A100,G4 --cu 200 --plain" -EvidenceName status-hf`. Exit code `0`; `HUGGING FACE` appears before `NEXT`.

## Gotchas

- Live `colabllm status` without `--gpu` requires `colab` CLI installed and signed in (`go test -count=1 -v ./cmd/colabllm` proves the live 24h probe-cache flow end-to-end with an isolated fake `colab` binary).
