# colabgpu

```sh
uv tool install colabgpu
# or run without installing:
uvx colabgpu
```

Run Hugging Face models, batch evals, RL loops, and fine-tuning scripts on the A100, G4, H100, L4, and T4 GPUs already in your Google AI Pro or Ultra subscription. Single zero-dependency Go binary for Windows, macOS, and Linux ([MIT](LICENSE)).

![colabgpu live demo](https://raw.githubusercontent.com/SmitMachhi/colabgpu/master/assets/demo.gif)

## Install

```sh
uv tool install colabgpu                                      # PyPI wheel (puts native Go binary on PATH)
uvx colabgpu                                                  # run once with zero install
go install github.com/SmitMachhi/colabgpu/cmd/colabgpu@latest # build from source (Go stdlib only)
```

Verify GitHub Release binaries with Sigstore provenance:

```sh
gh attestation verify colabgpu_*.exe --repo SmitMachhi/colabgpu
```

## Auth

First run (`colabgpu`, `colabgpu status`, or `colabgpu login`) sets up Google sign-in once (~1 min):

1. Prompts `[Y/n]` to install Google Cloud CLI (`gcloud`) via `winget`, `brew`, or `snap` if missing.
2. Runs verified Google ADC browser login (avoids unverified OAuth app warnings).
3. Discovers or creates a GCP project and enables `colaboratory.googleapis.com` automatically.

Other auth options:

- **Bring your own OAuth JSON:** pass `--oauth-config <path>`, save `oauth.json` in the config dir, or reuse `~/.colab-cli-oauth-config.json` (auto-detected).
- **Token env var:** set `COLABGPU_ACCESS_TOKEN`.
- **Diagnostics & sign-out:**
  ```sh
  colabgpu doctor [--json]   # checks auth, Colab API, gcloud, PQC CA, port, and leases
  colabgpu logout            # clears session tokens and user gcloud ADC
  colabgpu logout --reset    # also removes oauth.json, local CA certs, cache, and sessions
  ```

## Interactive TUI

```sh
colabgpu
```

1. **Step 1 (Compute):** live Compute Units balance + unlocked GPUs (`G4 96GB`, `H100 80GB`, `A100 80GB`, `L4 24GB`, `T4 16GB`), or reattach to a running session.
2. **Step 2 (Model):** browse live Hugging Face GGUF models (`Popular`, `Coding`, `Reasoning`, `Small`) with real Q4 sizes and fit badges (`● VRAM`, `◐ offload`, `○ heavy`), or paste any HF repo/URL (supports `:quant` such as `repo:Q4_K_M`, and gated models via `HF_TOKEN`).
3. **Step 3 (Use):** local HTTPS endpoint, client auto-config, and multi-turn chat (`/bench`, `/stats`, `/system`, `/clear`, `/help`, `/quit`).

## Remote exec, shell & init

Run your own Python/`uv` repo on a Colab GPU without browser notebooks:

```sh
colabgpu init grpo                                                                      # writes train_grpo.py (also: sft, eval)
colabgpu exec -g A100 --sync . --pull ./out --max-cu 15 --wait -- uv run train_grpo.py  # train, mirror checkpoints, auto-delete
colabgpu exec -g A100 --keep -- uv run eval_model.py                                    # keep GPU warm for ~2s reruns
colabgpu shell -g A100 --sync . --port 6006                                             # interactive PTY + local HTTPS port forward
```

### Key flags

- `-g, --gpu <code|auto>`: pick `T4`, `L4`, `A100`, `H100`, `G4`, or `auto` (`exec`/`shell` try cheapest available first: `T4 -> L4 -> A100 -> H100 -> G4`).
- `--sync <dir>`: packs and streams `<dir>` to `/content/work` as `tar.gz` (skips `.git`, `.venv`, `venv`, `node_modules`, `__pycache__`, `*.pyc`).
- `--pull <dir|remote:local>`: pulls changed files every 2 min (`?since=` skips unchanged files with `204`) plus a final pull on exit or `Ctrl+C`.
- `--max-cu <N>`: polls live CU balance every 60s; when spend reaches `N`, sends `SIGINT` so your script saves, pulls `--pull`, and deletes the GPU.
- `--wait`: retries every 30s if Google's GPUs are full (`Ctrl+C` cancels).
- `--keep`: keeps the GPU and remote agent warm after exit for fast re-runs (shut down later with `colabgpu stop`).
- `--port <N>`: forwards remote port `N` (TensorBoard `6006`, vLLM `8000`, Marimo) to a private local PQC HTTPS URL.
- `-e KEY=VAL` or `-e KEY`: sets a remote env var or explicitly forwards one local env var (repeatable).
- `--dry-run [--json]`: prints the resolved plan without touching Colab.

During `exec`:
- Live `nvidia-smi` VRAM and GPU utilization print on a single TTY `stderr` line (`stdout` stays clean for pipes).
- `uv` is installed automatically on the remote VM only when your command uses `uv` or `pyproject.toml` is present.
- First `Ctrl+C` sends `SIGINT` to the remote process group (10s grace window to save checkpoints + pull); second `Ctrl+C` forces exit.
- Starter scripts from `colabgpu init <grpo|sft|eval>` are self-contained PEP 723 (`uv run`) files with built-in `SIGINT` checkpoint handlers (`--out`, `--force`).

## Models, batch evals & daemon

```sh
colabgpu status [query] [--json]                                         # live CU balance, GPUs, and HF fit table
colabgpu unsloth/Qwen3.8-27B-GGUF "Explain this stack trace"             # one-shot prompt (auto-boots and deletes GPU)
git diff | colabgpu unsloth/Qwen3.8-27B-GGUF "Find bugs"                 # stdin pipe
colabgpu unsloth/Qwen3.8-27B-GGUF -j 4 --json < tasks.jsonl > out.jsonl  # parallel JSONL batch on 1 GPU
colabgpu unsloth/Qwen3.8-27B-GGUF --serve --connect all --keep --ttl 30m # OpenAI + Anthropic local API
colabgpu daemon [hf-repo] --connect all --idle 15m                       # always-on proxy sleeping at 0 CU/hr
colabgpu stop [--all]                                                    # stop local proxy & delete managed GPUs (--all deletes every Colab runtime)
```

- **OpenAI + Anthropic compatible:** serves `/v1/chat/completions` (`Authorization: Bearer`) and `/v1/messages` (`x-api-key`) via `llama.cpp` (32K context, 12-connection parallel GGUF downloads, automatic Drive cache hit if `/content/drive/MyDrive` is mounted).
- **Lazy daemon (`colabgpu daemon`):** answers `GET /v1/models` at `0 CU/hr`, wakes a GPU on first prompt (coalescing concurrent requests), hot-swaps models on demand, and deletes the GPU back to sleep after `--idle`.
- **Client auto-config (`--connect`):** configures `opencode`, `codex`, `cursor`, `claude`, `detected`, or `all`.

## Agents & tooling

- **Agent skill sync:** first run (or `colabgpu skill install`) writes `SKILL.md` into detected `~/.claude/skills`, `~/.agents/skills`, `~/.codex/skills`, and `~/.config/opencode/skills` directories (`colabgpu skill print` prints it).
- **Shell completions:** `colabgpu completion bash | zsh | powershell`.
- **Exit codes:** `0` ok, `1` runtime/API error, `2` not signed in, `3` FREE tier blocked, `4` GPU at capacity (plus `remoteExitError` passes through your script's exact exit code on `exec`).
- **Structured errors:** pass `--json` or set `COLABGPU_DIAG_JSON=1` for machine-readable `error[E0xxx]` diagnostics (`error_code`, `category`, `cause`, `help`, `next_command`, `retryable`).

## Security

- **Post-quantum local HTTPS:** `127.0.0.1` endpoints and upstream calls require TLS 1.3 with hybrid `X25519MLKEM768` (`0x11ec`), CNSA 1.0 ECDSA P-384 + SHA-384 local Root CA (`ca.pem`) + 24h leaf certs, 256-bit constant-time Bearer/`x-api-key` auth, and strict loopback `Host`/`Origin` checks.
- **Credit protection:** lease journaling (`journal.json` + `ReapStale`) cleans up orphaned GPUs after crashes; `exec`/`shell` delete brand-new GPUs on exit or boot failure; `FREE` tier is blocked before provisioning.
- **Zero external dependencies:** Go standard library only ([go.mod](go.mod)), official Google Colab and Hugging Face endpoints only, zero third-party tunnel servers.

## Limitations

- Requires a paid Google AI Pro, Google AI Ultra, or Colab Pro/Pro+ subscription (`FREE` tier is blocked).
- Colab GPU availability fluctuates during peak hours (use `-g auto --wait`).
- `--max-cu` checks your live balance every 60 seconds (~1 minute accuracy).
- Headless Colab API runtimes do not auto-mount Google Drive (use `--pull ./out` to mirror checkpoints locally).
- Designed for burst training, RL, evals, and dev serving, not 24/7 production hosting.

## License

[MIT](LICENSE)
