# colabgpu

```sh
uv tool install colabgpu
# or run once without installing:
uvx colabgpu
```

Run Hugging Face models, batch evals, RL loops, and fine-tuning scripts on the RTX PRO 6000 (96GB), H100 (80GB), A100 (80GB), L4 (24GB), and T4 (16GB) GPUs already in your Google AI Pro or Ultra subscription. Single zero-dependency Go binary for Windows, macOS, and Linux ([MIT](LICENSE)).

![colabgpu live demo](https://raw.githubusercontent.com/SmitMachhi/colabgpu/master/assets/demo.gif)

## Other install options

```sh
go install github.com/SmitMachhi/colabgpu/cmd/colabgpu@latest # build from source
gh attestation verify colabgpu_*.exe --repo SmitMachhi/colabgpu # verify release binary
```

## Auth

First run (`colabgpu`, `colabgpu status`, or `colabgpu login`) sets up Google sign-in once (~1 min):

1. Installs Google Cloud CLI (`gcloud`) if needed.
2. Signs you in with Google.
3. Sets up the Colab API automatically.

Other auth options:

- **Own OAuth JSON:** pass `--oauth-config <path>`, place `oauth.json` in the config dir, or reuse `~/.colab-cli-oauth-config.json`.
- **Token env var:** set `COLABGPU_ACCESS_TOKEN`.
- **Diagnostics & sign-out:**
  ```sh
  colabgpu doctor [--json]   # check auth, Colab API, gcloud, local CA, port, and active GPUs
  colabgpu logout            # sign out and clear tokens
  colabgpu logout --reset    # also remove oauth.json, local CA certs, cache, and sessions
  ```

## Interactive TUI

```sh
colabgpu
```

1. **Step 1 (Compute):** live Compute Units balance and unlocked GPUs (`RTX PRO 6000 96GB`, `H100 80GB`, `A100 80GB`, `L4 24GB`, `T4 16GB`), or resume a running session.
2. **Step 2 (Model):** browse live Hugging Face GGUF models (`Popular`, `Coding`, `Reasoning`, `Small`) with Q4 sizes and fit badges (`● VRAM`, `◐ offload`, `○ heavy`), or paste any HF repo/URL (supports `:quant` like `repo:Q4_K_M`, and gated models via `HF_TOKEN`).
3. **Step 3 (Use):** local HTTPS endpoint, client setup, and multi-turn chat (`/bench`, `/stats`, `/system`, `/clear`, `/help`, `/quit`).

## Remote exec, shell & init

Run your own Python/`uv` repo on a Colab GPU without browser notebooks:

```sh
colabgpu init grpo                                                                      # writes train_grpo.py (also: sft, eval)
colabgpu exec -g A100 --sync . --pull ./out --max-cu 15 --wait -- uv run train_grpo.py  # train, mirror checkpoints, auto-delete
colabgpu exec -g A100 --keep -- uv run eval_model.py                                    # keep GPU warm for ~2s reruns
colabgpu shell -g A100 --sync . --port 6006                                             # interactive shell + local HTTPS port forward
```

### Flags

- `-g, --gpu <code|auto>`: pick `T4`, `L4`, `A100`, `H100`, `G4`, or `auto` (`exec`/`shell` try cheapest available first: `T4 -> L4 -> A100 -> H100 -> G4`).
- `--sync <dir>`: uploads `<dir>` to `/content/work` (skips `.git`, virtualenvs, `node_modules`, caches).
- `--pull <dir|remote:local>`: copies changed files back every 2 min and on exit or `Ctrl+C`.
- `--max-cu <N>`: checks live CU balance every 60s; stops your script cleanly, pulls `--pull`, and deletes the GPU at `N` CU spent.
- `--wait`: retries every 30s if Google's GPUs are full (`Ctrl+C` cancels).
- `--keep`: keeps the GPU warm after exit for fast re-runs (stop later with `colabgpu stop`).
- `--port <N>`: forwards remote port `N` (TensorBoard `6006`, vLLM `8000`, Marimo) to a private local HTTPS URL.
- `-e KEY=VAL` or `-e KEY`: sets a remote env var or forwards one local env var (repeatable).
- `--dry-run [--json]`: prints the resolved plan without touching Colab.

During `exec`:
- Live VRAM and GPU utilization print to `stderr` (`stdout` stays clean for pipes).
- `uv` installs automatically when your command uses it.
- First `Ctrl+C` lets your script save checkpoints and pull outputs (10s grace); second `Ctrl+C` exits immediately.
- Starter scripts from `colabgpu init <grpo|sft|eval>` are self-contained `uv run` files with built-in interrupt checkpoint saving (`--out`, `--force`).

## Models, batch evals & daemon

```sh
colabgpu status [query] [--json]                                         # live CU balance, GPUs, and HF fit table
colabgpu unsloth/Qwen3.8-27B-GGUF "Explain this stack trace"             # one-shot prompt (auto-boots and deletes GPU)
git diff | colabgpu unsloth/Qwen3.8-27B-GGUF "Find bugs"                 # stdin pipe
colabgpu unsloth/Qwen3.8-27B-GGUF -j 4 --json < tasks.jsonl > out.jsonl  # parallel JSONL batch on 1 GPU
colabgpu unsloth/Qwen3.8-27B-GGUF --serve --pi --keep --ttl 30m     # OpenAI + Anthropic local API + pi setup
colabgpu daemon [hf-repo] --pi --idle 15m                            # always-on proxy sleeping at 0 CU/hr
colabgpu stop [--all]                                                    # stop local proxy & delete managed GPUs (--all deletes every Colab runtime)
```

- **OpenAI + Anthropic compatible:** serves `/v1/chat/completions` (`Authorization: Bearer`) and `/v1/messages` (`x-api-key`) via `llama.cpp` (up to 131K context with Flash Attention + Q8_0 KV cache, parallel GGUF downloads, Drive cache when mounted).
- **Lazy daemon (`colabgpu daemon`):** answers `GET /v1/models` at `0 CU/hr`, wakes a GPU on first prompt, hot-swaps models on demand, and shuts down after `--idle`.
- **pi agent integration (`--pi` or Step 3 menu):** writes `~/.pi/agent/models.json`, persists `NODE_EXTRA_CA_CERTS`, launches `pi` directly on your Colab model, or installs `pi` on demand if missing.

## Agents & tooling

- **Agent skill sync:** first run (or `colabgpu skill install`) writes `SKILL.md` into `~/.pi/agent/skills/colabgpu` (`PI_CODING_AGENT_DIR`) and `~/.agents/skills/colabgpu` (`colabgpu skill print` prints it).
- **Shell completions:** `colabgpu completion bash | zsh | powershell`.
- **Exit codes:** `0` ok, `1` error, `2` not signed in, `3` FREE tier blocked, `4` GPU at capacity (`exec` returns your script's exact exit code).
- **Structured errors:** pass `--json` or set `COLABGPU_DIAG_JSON=1` for machine-readable `error[E0xxx]` output.

## Security

- **Post-quantum local HTTPS:** `127.0.0.1` only, TLS 1.3 with `X25519MLKEM768`, local ECDSA P-384 CA, per-session 256-bit Bearer/`x-api-key` auth, and strict loopback `Host`/`Origin` checks.
- **Credit protection:** cleans up orphaned GPUs after crashes, deletes new runtimes on exit or failed boot, and blocks `FREE` tier.
- **Zero external dependencies:** Go standard library only ([go.mod](go.mod)), official Google Colab and Hugging Face endpoints only, zero third-party tunnel servers.

## Limitations

- Paid Google AI Pro, Google AI Ultra, or Colab Pro/Pro+ account required (`FREE` tier is blocked).
- Colab GPU availability fluctuates during peak hours (use `-g auto --wait`).
- `--max-cu` checks your live balance every 60 seconds (~1 minute accuracy).
- Headless Colab runtimes do not auto-mount Google Drive (use `--pull ./out` to mirror checkpoints locally).
- Built for burst training, RL, evals, and dev serving, not 24/7 production hosting.

## License

[MIT](LICENSE)
