---
name: colabllm
description: Deploy Hugging Face GGUF LLMs on paid Google Colab GPUs and use them via stdin/stdout or a post-quantum TLS 1.3 OpenAI API (`colabllm`).
---

# colabllm

Single Go binary (`stdin` in, `stdout` results, `stderr` progress). Install via `uv tool install colabllm` (or run zero-install `uvx colabllm`). Always pass `--json` when parsing structured output.

## 1. Check live compute & models first
```sh
colabllm status --json
```
Returns live `raw_tier`, `ccu` (`currentBalance`, `consumptionRateHourly`), `ccu_error`, `specs[]`, `eligible_gpus[]`, `models[]` (live GGUF LLMs with `q4_bytes`, `params`, `downloads`), `warm_proxy`, and `oauth_path`.

## 2. First-time setup (ONLY if exit code is `2`)
If `colabllm status --json` exits `2` (`not signed in`), **ask the user's permission first** before touching their browser:
1. Create a free GCP project at `https://console.cloud.google.com/projectcreate`.
2. Enable `colaboratory.googleapis.com` at `https://console.cloud.google.com/apis/library/colaboratory.googleapis.com?project=<PROJECT_ID>`.
3. Under `auth/overview?project=<PROJECT_ID>`: set App name `colabllm`, User type **External**, add Gmail under **Audience -> Test users**.
4. Under `auth/clients/create?project=<PROJECT_ID>`: create a **Desktop app** client and save its JSON to `oauth_path`.
5. Run `colabllm login` and ask the user to click **Allow**.

## 3. Recipes
```sh
# One-shot prompt or piped diff (auto-boots GPU if cold, pure stdout)
colabllm unsloth/Qwen3.8-27B-GGUF "Explain this stack trace"
git diff | colabllm unsloth/Qwen3.8-27B-GGUF "Find concurrency bugs"

# Batch JSONL (reuses 1 GPU across N parallel workers)
colabllm unsloth/Qwen3.8-27B-GGUF -j 4 --json < in.jsonl > out.jsonl

# Deploy PQC TLS 1.3 HTTPS endpoint, configure OpenCode, or keep GPU warm across runs (--keep)
colabllm unsloth/Qwen3.8-27B-GGUF --serve --opencode --keep --ttl 30m --idle 15m --json
colabllm stop
```

## 4. Exit codes & safety
`0` ok | `1` runtime/API error | `2` not signed in (`colabllm login`) | `3` FREE tier or quota blocked | `4` GPU unavailable (retry `-g auto`)
- Local OpenAI gateway uses `https://127.0.0.1:<port>/v1` with `TLS 1.3 X25519MLKEM768`, ECDSA P-384 CA (`ca_cert_path`), and `Authorization: Bearer <api_key>`.
- Always call `colabllm stop` when done so paid Compute Units never leak (deletes `colabllm`-managed leases only; pass `--all` to wipe every runtime). Never send `.env`, OAuth tokens, or API keys in prompts.

## 5. Self-healing error loop (`error[E0xxx]`)
On failure, `stderr` emits a Rust-style diagnostic (or compact JSON with `error_code`, `category`, `cause`, `help`, `next_command`, `retryable` when `--json` or `COLABLLM_DIAG_JSON=1` is set):
- `retryable == true` (`E0201` GPU busy, `E0302` bad/adapter GGUF, `E0303` unsupported arch, `E0304` VRAM/disk fit, `E0401` runtime): **do not stop** — inspect `cause` and `help`, run `next_command` (or adjust `:quant` / `-g auto` / `colabllm stop`), and iterate until the user's goal succeeds.
- `retryable == false` (`E0101` auth required, `E0202` tier blocked, `E0301` HF gated license): stop and prompt the user with the exact `help` instruction.
