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
Returns `plan`, `gpus[]` (`code`, `vram_gb`, `cu_per_hour`), `models[]` (`id`, `best_gpu`, `est_tps`, `measured`), `warm_proxy`, and `oauth_path`.

## 2. First-time setup (ONLY if exit code is `2`)
If `colabllm ls --json` exits `2` (`not signed in`), **ask the user's permission first** before touching their browser. Once approved:
1. Create a free GCP project at `https://console.cloud.google.com/projectcreate` (no billing card needed).
2. Enable `colaboratory.googleapis.com` at `https://console.cloud.google.com/apis/library/colaboratory.googleapis.com?project=<PROJECT_ID>`.
3. Under `auth/overview?project=<PROJECT_ID>`: set App name `colabllm`, User type **External**, add the user's Gmail under **Audience -> Test users**.
4. Under `auth/clients/create?project=<PROJECT_ID>`: create a **Desktop app** client and save its JSON to the exact `oauth_path` from `colabllm ls --json`.
5. Run `colabllm login` and ask the user to click **Allow** in their browser.

## 3. Recipes (`ffmpeg` style)
```sh
# One-shot prompt (auto-boots GPU if none is warm, cleans up on exit)
colabllm run -g smart "Explain this stack trace"
git diff | colabllm run -m deepseek-r1-32b "Find concurrency bugs"

# Batch JSONL (reuses 1 GPU across N parallel workers)
colabllm run -g cheap -j 4 --json < in.jsonl > out.jsonl

# Keep a warm GPU alive across multiple agent commands, then stop
colabllm up qwen3-coder-30b -g auto --ttl 30m --idle 15m --json
colabllm run "Second prompt reuses warm GPU in 0s"
colabllm stop
```

## 4. Routing flags (`-g`)
- `cheap`: lowest Compute Units/hr that fits the model (bulk classify/summarize/extract)
- `smart`: largest VRAM / fastest GPU (`G4` 96GB / `H100` / `A100`) for heavy coding & 70B reasoning
- `auto`: uses warm GPU if running, otherwise picks optimal fit

## 5. JSONL batch schema
- Input line: `{"id":"1","prompt":"..."}`
- Output line: `{"id":"1","text":"...","tokens":123,"ms":900,"error":""}`

## 6. Exit codes & credit safety
`0` ok | `1` runtime/API error | `2` not signed in (`colabllm login`) | `3` FREE tier or quota blocked | `4` GPU unavailable (retry `-g auto`)
- Never launch a second GPU if `warm_proxy` is already active; `colabllm` auto-attaches on the same `--port`.
- Always pass `--ttl` on `colabllm up` and call `colabllm stop` when finished so paid Compute Units never leak.
- Never send `.env`, OAuth credentials, or secrets in prompts.
