---
name: colabgpu
description: Deploy Hugging Face GGUF LLMs on paid Google Colab GPUs and use them via stdin/stdout or a post-quantum TLS 1.3 OpenAI API (`colabgpu`).
---

# colabgpu

Single Go binary (`stdin` in, `stdout` results, `stderr` progress). Install via `uv tool install colabgpu` (or run zero-install `uvx colabgpu`). Always pass `--json` when parsing structured output.

## 1. Check live compute & models first
```sh
colabgpu status --json
```
Returns live `raw_tier`, `ccu` (`currentBalance`, `consumptionRateHourly`), `ccu_error`, `specs[]`, `eligible_gpus[]`, `models[]` (live GGUF LLMs with `q4_bytes`, `params`, `downloads`), `warm_proxy`, and `oauth_path`.

## 2. First-time setup (ONLY if exit code is `2`)
If `colabgpu status --json` exits `2` (`not signed in`), **ask the user's permission first** before touching their browser:
- **Recommended (zero GCP Console clicking):** Run `colabgpu login` — if `gcloud` is missing, `colabgpu` prompts to install Google Cloud CLI once (`winget`/`brew`/`snap`), signs in via verified Google ADC, and auto-enables `colaboratory.googleapis.com` (`colabgpu logout` signs out; `~/.colab-cli-oauth-config.json` is also auto-detected).
- **Fallback (no `gcloud`):** Create a GCP project (`console.cloud.google.com/projectcreate`), enable `colaboratory.googleapis.com`, create a Desktop OAuth client JSON at `oauth_path`, and run `colabgpu login`.

## 3. Recipes
```sh
# One-shot prompt or piped diff (auto-boots GPU if cold, pure stdout)
colabgpu unsloth/Qwen3.8-27B-GGUF "Explain this stack trace"
git diff | colabgpu unsloth/Qwen3.8-27B-GGUF "Find concurrency bugs"

# Batch JSONL (reuses 1 GPU across N parallel workers)
colabgpu unsloth/Qwen3.8-27B-GGUF -j 4 --json < in.jsonl > out.jsonl

# Deploy PQC TLS 1.3 HTTPS endpoint, always-on lazy-wake daemon, configure OpenCode/Codex/Cursor/Claude, or keep warm (--keep)
colabgpu unsloth/Qwen3.8-27B-GGUF --serve --connect all --keep --ttl 30m --idle 15m --json
colabgpu daemon --connect all --idle 15m --json
# Remote RL / fine-tuning / interactive GPU shell
colabgpu init grpo
colabgpu exec -g A100 --sync . --pull ./out --max-cu 15 -- uv run train_grpo.py
colabgpu shell -g A100 --sync . --port 6006
colabgpu stop
```

## 4. Exit codes & safety
`0` ok | `1` runtime/API error | `2` not signed in (`colabgpu login`) | `3` FREE tier or quota blocked | `4` GPU unavailable (retry `-g auto`)
- Local OpenAI + Anthropic (`/v1/messages`) gateway uses `https://127.0.0.1:<port>/v1` (or root for `ANTHROPIC_BASE_URL`) with `TLS 1.3 X25519MLKEM768`, ECDSA P-384 CA (`ca_cert_path`), and `Authorization: Bearer <api_key>` or `x-api-key: <api_key>`.
- Run `colabgpu doctor --json` to inspect auth, Colab API, gcloud, PQC CA, port, and leases; always call `# Remote RL / fine-tuning / interactive GPU shell
colabgpu init grpo
colabgpu exec -g A100 --sync . --pull ./out --max-cu 15 -- uv run train_grpo.py
colabgpu shell -g A100 --sync . --port 6006
colabgpu stop` when done so paid Compute Units never leak. Never send `.env`, OAuth tokens, or API keys in prompts.

- **Remote exec limits:** `--max-cu` polls every 60s (~1 min accuracy) before sending `SIGINT` + pulling `--pull` + deleting the runtime; headless Colab runtimes do not auto-mount Google Drive, so pass `--pull ./out` to mirror checkpoints safely.
- **5. Self-healing error loop (`error[E0xxx]`)**
On failure, `stderr` emits a Rust-style diagnostic (or compact JSON with `error_code`, `category`, `cause`, `help`, `next_command`, `retryable` when `--json` or `COLABGPU_DIAG_JSON=1` is set):
- `retryable == true` (`E0201` GPU busy, `E0302` bad/adapter GGUF, `E0303` unsupported arch, `E0304` VRAM/disk fit, `E0401` runtime): **do not stop** — inspect `cause` and `help`, run `next_command` (or adjust `:quant` / `-g auto` / `# Remote RL / fine-tuning / interactive GPU shell
colabgpu init grpo
colabgpu exec -g A100 --sync . --pull ./out --max-cu 15 -- uv run train_grpo.py
colabgpu shell -g A100 --sync . --port 6006
colabgpu stop`), and iterate until the user's goal succeeds.
- `retryable == false` (`E0101` auth required, `E0202` tier blocked, `E0301` HF gated license): stop and prompt the user with the exact `help` instruction.
