# colabgpu

Run any Hugging Face model, RL job, or fine-tuning script on the A100, G4, and H100 GPUs bundled in your Google AI subscription. Single Go binary with zero dependencies ([go.mod](go.mod)).

- **Interactive TUI (`colabgpu`):** 3-step flow (`Step 1` live GPU & VRAM picker -> `Step 2` top-5 GGUF models with real Q4 GB sizes + color fit `● VRAM` / `◐ offload` / `○ heavy` or any Hugging Face URL -> `Step 3` PQC HTTPS endpoint, client config, and built-in chat).
- **Remote training & RL (`exec`, `shell`, `init`):** Run local Python/`uv` repos on Colab GPUs with tar.gz sync, mid-run delta checkpoint `--pull`, `--max-cu` budget guard, live VRAM/util cockpit, interactive PTY `shell`, and `--port` PQC forwarding.
- **CLI & batch evals:** Composable commands (`<repo>`, `daemon`, `exec`, `shell`, `init`, `status`, `doctor`, `stop`) with stdin/stdout piping, parallel JSONL batching (`-j`), and `--json` output.

## Install

```sh
# Recommended: verified PyPI wheel (puts native Go binary on PATH, zero Python deps)
uv tool install colabgpu

# Or run directly with zero install:
uvx colabgpu
```

First run (`colabgpu` or `colabgpu login`) automatically syncs the agent `SKILL.md` into detected agent skill directories (`~/.claude/skills`, `~/.agents/skills`, `~/.codex/skills`, `~/.config/opencode/skills`).

Other install & verification options:

```sh
# Build from source (Go stdlib only, zero dependencies)
go install github.com/SmitMachhi/colabgpu/cmd/colabgpu@latest

# Verify cryptographic Sigstore provenance of GitHub Release artifacts
gh attestation verify colabgpu_*.exe --repo SmitMachhi/colabgpu
```

## Quickstart

```sh
# 1. Interactive 3-step TUI (guides OAuth login on first run)
colabgpu

# 2. Deploy a PQC HTTPS OpenAI + Anthropic API or always-on lazy-wake daemon (0 CU/hr until first prompt)
colabgpu unsloth/Qwen3.8-27B-GGUF --serve --connect all --keep
colabgpu daemon --connect all --idle 15m

# 3. Direct prompt / stdin pipe / JSONL batch / health check / chat (/bench, /stats, /system, /clear)
colabgpu doctor
colabgpu status
colabgpu unsloth/Qwen3.8-27B-GGUF "Explain this stack trace"
git diff | colabgpu unsloth/Qwen3.8-27B-GGUF "Review for bugs"
colabgpu unsloth/Qwen3.8-27B-GGUF -j 4 --json < tasks.jsonl > results.jsonl
# 4. Remote RL / fine-tuning / interactive shell (sync local repo, mid-run delta pull, budget guard, peak queue retry)
colabgpu init grpo
colabgpu exec -g A100 --sync . --pull ./out --max-cu 15 --wait -- uv run train_grpo.py
colabgpu exec -g A100 --keep -- uv run eval_model.py   # keeps GPU warm for ~2s iteration
colabgpu shell -g A100 --sync . --port 6006           # interactive PTY + PQC TensorBoard forward
```

## Limits & Crash Safety

- **`--max-cu` granularity:** Polls live Colab `/tun/m/ccu-info` every 60s (~1 min accuracy), sends `SIGINT` so scripts save checkpoints, pulls `--pull`, then deletes the runtime.
- **Headless Drive behavior:** Colab's headless REST runtimes do not auto-mount Google Drive; use `--pull ./out` for automatic 2-minute mid-run delta checkpoint mirroring and exit/`Ctrl+C` pulls (`/content/drive/MyDrive` cache is still used automatically if already mounted).

## Security & Architecture

- **Post-Quantum Safe API:** `https://127.0.0.1:<port>/v1` and upstream Google/HF requests enforce **TLS 1.3 + `X25519MLKEM768`**, CNSA-aligned **ECDSA P-384 + SHA-384** local Root CA (`ca.pem`) + 24h leaf certs, a per-session 256-bit `sk-colabgpu-...` Bearer key (`subtle.ConstantTimeCompare`), and strict loopback `Host`/`Origin` validation.
- **Fast cold boots + Drive cache:** Downloads GGUFs using 12-connection parallel HTTP range requests and automatically hits/populates `/content/drive/MyDrive/colabgpu_cache` (or `COLABGPU_CACHE_DIR`) when Google Drive is mounted.
- **Guided 1-click Google sign-in:** `colabgpu` prompts `[Y/n]` on first run to install Google Cloud CLI (`gcloud`), runs verified `gcloud` ADC login (no unverified-app warnings), and auto-enables `colaboratory.googleapis.com` — or auto-detects `~/.colab-cli-oauth-config.json` / `oauth.json` (`colabgpu logout [--all]`).
- **100% live endpoints, zero prebaked data:** Queries `colaboratory.googleapis.com/v1beta`, `colab.research.google.com/tun/m/ccu-info`, and `huggingface.co/api/models` live on every run.
- **Crash-safe credit protection:** Journals leases (`ReapStale`), blocks `FREE` tier, and tears down Colab runtimes cleanly on `s`, `Ctrl+C`, TTL, idle, or `colabgpu stop`.
