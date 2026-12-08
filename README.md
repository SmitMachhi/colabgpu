# colabgpu

```sh
uv tool install colabgpu
# or run without installing:
uvx colabgpu
```

Turn your Google AI Pro or Ultra subscription into a private local OpenAI and Anthropic endpoint, a **Claude Code**, **Codex**, or **Pi** session, or a remote training shell on RTX PRO 6000 (96GB), H100 (80GB), A100 (80GB), L4 (24GB), and T4 (16GB) GPUs. One Go binary runs on Windows, macOS, and Linux ([MIT](LICENSE)).

![Interactive TUI, 512K NInfer Turbo preview, live warmup, and Claude Code launch](https://raw.githubusercontent.com/SmitMachhi/colabgpu/master/assets/demo-tui-pi.gif)

## Comparison with google-colab-cli

| Capability | `colabgpu` | [`google-colab-cli`](https://github.com/googlecolab/google-colab-cli) |
|---|---|---|
| Hugging Face `.ninfer` & `.gguf` weights to local LLM API | Yes (live quant, vision, & VRAM fit) | No |
| One-click Claude Code, Codex, & Pi handoff | Yes (zero global Claude/Codex edits) | No |
| `0 CU/hr` daemon waking on first prompt | Yes | No |
| Remote Python and `uv` runs with `--pull` and `--max-cu` | Yes | Yes (`colab run` / `exec`) |
| `.ipynb` notebooks, TPUs (`v5e1` / `v6e1`), Drive mount | No | Yes |
| Desktop platforms | Windows, macOS, Linux (Go) | Linux, macOS (Python) |

## Start in 60 seconds

```sh
colabgpu
```

1. Check your live Compute Units balance, resume a running GPU, or pick `Auto` / a specific GPU.
2. Browse live Hugging Face `Trending` models (`.ninfer` models marked `⚡ Turbo` appear automatically when RTX PRO 6000 is eligible) or tab across model families, or press `/` to search or paste any HF repo (`repo:Q4_K_M`, with `HF_TOKEN` for gated repos). Hovering prefetches metadata in the background so previews open right away.
3. Review the Hardware fit card (`vision`, parallel slot count, free KV VRAM) and pick a context size: `64K`–`512K` on NInfer Turbo (G4) or `8K`–`128K` on GGUF. Picking a `.ninfer` model on a non-G4 GPU opens a 3-row menu to switch to RTX PRO 6000, search the GGUF build, or go back.
4. Once live, a quiet 64-token warmup measures real `tok/s` while keys stay responsive. Pick `Launch agent >` for **Pi**, **Claude Code**, or **Codex**, or chat right inside the terminal (`/bench`, `/stats`, `/system`, `/clear`, `/quit`).

## Auto-retry when GPUs fill up

![Optimistic GPU retry loop, live pause countdown, NInfer deploy stages, and non-G4 sheet](https://raw.githubusercontent.com/SmitMachhi/colabgpu/master/assets/demo-selfheal.gif)

- Selecting `Auto` loops across eligible GPUs on 8s, 15s, 25s, and 30s pauses until Colab grants a VM; selecting a `.ninfer` model on `Auto` routes directly to RTX PRO 6000 (`G4`).
- Each busy line names the next hardware target, a spinner tracks the active attempt, and pause frames show a live second countdown toward the next round.
- `colabgpu` writes recent busy streaks and successes to `gpu_health.json`, rotating away from full tiers and cooling penalties after 15 minutes.
- Picking a specific GPU (`T4`, `L4`, `A100`, `H100`, or `rtx6000`) tries once, then asks whether to keep trying that GPU until available, switch to `Auto`, or pick another card.

## Prompts, agents, and 0 CU/hr daemon

```sh
colabgpu status [query] [--json]
colabgpu neroued/Qwen4-35B-A3B-NInfer -g rtx6000 --serve --claude
colabgpu unsloth/Qwen4-35B-A3B-GGUF -g L4 --serve --codex
colabgpu unsloth/Qwen3.8-27B-GGUF "Explain this stack trace"
git diff | colabgpu unsloth/Qwen3.8-27B-GGUF --ctx 32768 "Find bugs"
colabgpu unsloth/Qwen3.8-27B-GGUF -j 4 --json < tasks.jsonl > out.jsonl
colabgpu daemon [hf-repo] --claude --idle 15m
colabgpu stop [--all]
```

![Agent CLI launch, Unix pipe review, and 0 CU/hr lazy daemon](https://raw.githubusercontent.com/SmitMachhi/colabgpu/master/assets/demo-chat.gif)

Two remote engines cover every GPU automatically:

- **NInfer Turbo (`.ninfer` on RTX PRO 6000):** downloads a SHA-256 verified CUDA 13 `ninfer-serve` binary and wires `nvfp4` KV cache, `fp8` SWA KV, `fp32` linear state, DFlash2 speculative decoding (`artifact-manifest.json`), vision, prefix reuse, up to 512K context, and 12 parallel slots.
- **`llama.cpp` (`.gguf` on T4, L4, A100, H100, G4):** auto-wires companion `--mmproj` vision projectors, enables `--cache-reuse`, and scales concurrency (`-np 1` on T4, `2` on L4/A100/H100, `4` on G4) with Flash Attention and quantized KV cache.

Both `--claude` and `--codex` pass endpoints and additive CA trust (`NODE_EXTRA_CA_CERTS`, `CODEX_CA_CERTIFICATE`) strictly via child process environment and flags — leaving `~/.claude/settings.json`, `~/.codex/config.toml`, and your system `SSL_CERT_FILE` untouched, while scrubbing OAuth and `ANTHROPIC_API_KEY`. Run `colabgpu daemon` to keep `/v1/models` responsive at `0 CU/hr`, boot a GPU on the first request, hot-swap models on demand, and sleep the VM after `--idle`.

## Remote scripts and GPU shell

```sh
colabgpu init grpo
colabgpu exec -g A100 --sync . --pull ./out --max-cu 15 --wait -- uv run train_grpo.py
colabgpu exec -g 2xrtx6000,1xA100 --sync . --pull ./out --max-cu 40 --wait -- uv run train_grpo.py
colabgpu exec -g A100 --keep -- uv run eval_model.py
colabgpu shell -g A100 --sync . --port 6006
```

![Live status with Turbo models and remote exec workflow](https://raw.githubusercontent.com/SmitMachhi/colabgpu/master/assets/demo.gif)

| Flag | Effect |
|---|---|
| `-g, --gpu <spec>` | Pick `rtx6000` (`G4`), `H100`, `A100`, `L4`, `T4`, `auto`, or fleet (`2xrtx6000,1xA100`) |
| `-n <N>` / `--new` | Run across `N` concurrent fresh GPUs (with `COLABGPU_RANK` & Fleet Cockpit) / force fresh VM |
| `--sync <dir>` | Upload `<dir>` to `/content/work` without `.git`, venvs, `node_modules`, or caches |
| `--pull <dir\|remote:local>` | Mirror updated outputs back on a 2-minute interval and on exit |
| `--max-cu <N>` | Poll CU balance on a 60s timer, stop the script, pull outputs, and delete the GPU at `N` CU |
| `--wait` / `--keep` / `--port` | Retry full GPUs on a 30s timer / leave VM warm / forward remote port to local HTTPS |

During `exec`, live VRAM and GPU utilization print to `stderr` so `stdout` stays clean for pipes. Pressing `Ctrl+C` gives your script 10s to flush checkpoints before pulling `--pull` files.

## What you can run

**1. Evaluate LLM engines and benchmarks**

```sh
# Fast parallel JSONL eval on a single GPU
colabgpu unsloth/Qwen3.8-27B-GGUF -j 4 --json < prompts.jsonl > results.jsonl

# Multi-GPU rank-sharded eval (splits prompts via COLABGPU_RANK / COLABGPU_WORLD_SIZE)
colabgpu init eval
colabgpu exec -g 2xrtx6000,1xA100 --sync . --pull ./out --wait -- uv run eval_model.py

# Plug lm-eval, inspect-ai, or promptfoo into a live OpenAI/Anthropic endpoint
colabgpu neroued/Qwen4-35B-A3B-NInfer -g rtx6000 --serve --keep --ctx 131072
```

**2. Train chess engines, RL agents, and self-play sweeps**

```sh
# Run 3 independent GPU workers; outputs mirror locally into ./out/w1, ./out/w2, ./out/w3
colabgpu exec -g 2xrtx6000,1xA100 --sync . --pull ./out --max-cu 40 --wait -- uv run train_chess.py
```

Seed each worker from `COLABGPU_RANK` to run parallel self-play games, NNUE/AlphaZero sweeps, or hyperparameter grids with live logs, VRAM telemetry, and automatic checkpoint pulling every 2 minutes.

**3. Fine-tune open models (GRPO, SFT, QLoRA)**

```sh
colabgpu init grpo
colabgpu exec -g rtx6000 --sync . --pull ./out --max-cu 20 --wait -- uv run train_grpo.py
```

**4. Synthetic data generation and private code audits**

```sh
git diff origin/master | colabgpu unsloth/Qwen3.8-27B-GGUF --ctx 32768 "Find bugs and edge cases"
colabgpu unsloth/Qwen3.8-27B-GGUF -j 4 --json < raw_docs.jsonl > labeled.jsonl
```

**5. Interactive GPU lab and 0 CU/hr coding agent**

```sh
# 0 CU/hr background daemon: boots a GPU on first prompt, tears down after 15m idle
colabgpu daemon --claude --idle 15m

# Interactive bash shell on a 96GB RTX PRO 6000 with TensorBoard forwarded over local HTTPS
colabgpu shell -g rtx6000 --sync . --port 6006
```

## Security and limits

- Binds to `127.0.0.1` over TLS 1.3 (`X25519MLKEM768`), a local ECDSA P-384 CA, and per-session 256-bit Bearer and `x-api-key` tokens.
- Uses zero third-party Go dependencies ([go.mod](go.mod)) and talks only to Google Colab, Hugging Face, and GitHub Releases (NInfer binary checksum verification).
- Streams request bodies larger than 1MB end-to-end and tracks atomic in-flight request counts so idle timeouts never cut an active response or count background probes/warmups.
- Verified with `go run ./cmd/check`: formatting, AST size limits, Python bytecode check, TLA+/TLC formal specs ([Lifecycle](spec/Lifecycle.tla) and [IdleSleep](spec/IdleSleep.tla)), and end-to-end tests.
- Deletes fresh GPUs on exit or failed boots, cleans stale leases, blocks `FREE` accounts, and needs a paid Google AI Pro, Google AI Ultra, or Colab Pro/Pro+ plan.
- Headless Colab VMs omit Google Drive mounts, so pass `--pull ./out` to save training outputs to disk.

<details>
<summary>Sign-in, Go source install, completions, and exit codes</summary>

First-time sign-in takes ~1 min:

1. Run `colabgpu` or `colabgpu login`.
2. Approve installing Google Cloud CLI (`gcloud`) if absent (`brew install --cask gcloud-cli` on macOS, official installer on Windows and Linux).
3. Finish browser OAuth. `colabgpu` enables the Colab API on your project (`--oauth-config <path>` and `COLABGPU_ACCESS_TOKEN` work headless).

```sh
go install github.com/SmitMachhi/colabgpu/cmd/colabgpu@latest
gh attestation verify colabgpu_*.exe --repo SmitMachhi/colabgpu
colabgpu doctor [--json]
colabgpu logout [--reset]
colabgpu completion bash | zsh | powershell
```

- First run (or `colabgpu skill install`) writes `SKILL.md` into `~/.pi/agent/skills/colabgpu` and `~/.agents/skills/colabgpu`.
- Exit codes: `0` ok, `1` error, `2` signed out, `3` FREE tier blocked, `4` GPU busy. Add `--json` for structured `error[E0xxx]` output.

</details>

## License

[MIT](LICENSE)
