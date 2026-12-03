---
name: colabllm
description: Run LLM inference and batch jobs on the user's paid Google Colab GPUs (T4..G4 96GB) using the ffmpeg-style colabllm CLI.
---

# colabllm

Single Go binary (`stdin` in, `stdout` results, `stderr` progress). Always pass `--json` when parsing output.

## 1. Check state first
```sh
colabllm ls --json
```
Returns live `raw_tier`, `ccu` (`currentBalance`, `consumptionRateHourly`), `specs[]`, `eligible_gpus[]`, `models[]` (`id`, `params`, `downloads`, `best_gpu`, `measured_tps`), `warm_proxy`, and `oauth_path`.

## 2. First-time setup (ONLY if exit code is `2`)
If `colabllm ls --json` exits `2` (`not signed in`), **ask the user's permission first** before touching their browser. Once approved:
1. Create a free GCP project at `https://console.cloud.google.com/projectcreate` (no billing card needed).
2. Enable `colaboratory.googleapis.com` at `https://console.cloud.google.com/apis/library/colaboratory.googleapis.com?project=<PROJECT_ID>`.
3. Under `auth/overview?project=<PROJECT_ID>`: set App name `colabllm`, User type **External**, add the user's Gmail under **Audience -> Test users**.
4. Under `auth/clients/create?project=<PROJECT_ID>`: create a **Desktop app** client and save its JSON to the exact `oauth_path` from `colabllm ls --json`.
5. Run `colabllm login` and ask the user to click **Allow** in their browser.

## 3. Recipes (`ffmpeg` style)
```sh
# One-shot prompt (auto-boots GPU with top live HF model if none is warm, cleans up on exit)
colabllm run "Explain this stack trace"
git diff | colabllm run -m unsloth/Qwen3-Coder-30B-A3B-Instruct-GGUF "Find concurrency bugs"

# Batch JSONL (reuses 1 GPU across N parallel workers)
colabllm run -g auto -j 4 --json < in.jsonl > out.jsonl

# Keep a warm GPU alive across multiple agent commands, then stop
colabllm up unsloth/Qwen3-Coder-30B-A3B-Instruct-GGUF -g auto --ttl 30m --idle 15m --json
colabllm run "Second prompt reuses warm GPU in 0s"
colabllm stop
```

## 4. Routing flags (`-g`)
- `auto`: uses warm GPU if running, otherwise tries live `eligible_gpus` in order
- `<GPU>`: exact live eligible accelerator code from `colabllm ls --json` (e.g. `G4`, `H100`, `A100`, `L4`, `T4`)

## 5. JSONL batch schema
- Input line: `{"id":"1","prompt":"..."}`
- Output line: `{"id":"1","text":"...","tokens":123,"ms":900,"error":""}`

## 6. Exit codes & credit safety
`0` ok | `1` runtime/API error | `2` not signed in (`colabllm login`) | `3` FREE tier or quota blocked | `4` GPU unavailable (retry `-g auto`)
- Never launch a second GPU if `warm_proxy` is already active; `colabllm` auto-attaches on the same `--port`.
- Always pass `--ttl` on `colabllm up` and call `colabllm stop` when finished so paid Compute Units never leak.
- Never send `.env`, OAuth credentials, or secrets in prompts.
