# colabgpu

```sh
uv tool install colabgpu
# or run once without installing:
uvx colabgpu
```

Run open-source Hugging Face LLMs, vanilla [`pi` coding agent](https://pi.dev), batch evals, and Python training jobs on the **RTX PRO 6000 (96GB)**, **H100 (80GB)**, **A100 (80GB)**, **L4 (24GB)**, and **T4 (16GB)** GPUs included in your Google AI Pro or Ultra subscription. Single zero-dependency Go binary for Windows, macOS, and Linux ([MIT](LICENSE)).

![Interactive TUI to vanilla pi agent demo](https://raw.githubusercontent.com/SmitMachhi/colabgpu/master/assets/demo-tui-pi.gif)

- **Compared to [google-colab-cli](https://github.com/googlecolab/google-colab-cli):** use Google's official CLI for `.ipynb` notebooks and TPUs; use `colabgpu` to turn Colab GPUs into a private local LLM API with vanilla `pi` agent integration, a `0 CU/hr` lazy daemon, and native Windows support.

## Interactive TUI & `pi` agent

```sh
colabgpu
```

1. **Step 1 (Pick Compute):** see your live Compute Units balance and unlocked GPUs (`RTX PRO 6000 96GB`, `H100 80GB`, `A100 80GB`, `L4 24GB`, `T4 16GB`), or resume a running session.
2. **Step 2 (Pick Model + Hardware Fit):** browse live Hugging Face tabs (`Trending`, `Coding`, `Reasoning`, `Vision`, `Chat`) or paste any HF repo/URL (`repo:Q4_K_M`, gated repos via `HF_TOKEN`). Every selection opens a live **Hardware fit** preview card showing exact file size and VRAM fit before booting.
3. **Step 3 (Use & Launch `pi`):** deploys a private `127.0.0.1` HTTPS endpoint, probes live context size (`Context: ... tokens (auto-adjusted)`), and offers one-key options:
   - **`Connect & launch pi agent (vanilla)`:** writes `~/.pi/agent/models.json` with live `contextWindow`, saves `NODE_EXTRA_CA_CERTS` for future terminals, and launches `pi --no-extensions --no-skills --no-prompt-templates` (or runs the official `pi.dev` installer first if `pi` is missing).
   - **Multi-turn terminal chat:** built-in streaming chat with `/bench`, `/stats`, `/system`, `/clear`, `/help`, `/quit`.

## Prompts, pipes, batch & `0 CU/hr` daemon

```sh
colabgpu status [query] [--json]                                         # live CU balance, GPUs, and HF fit table
colabgpu unsloth/Qwen3.8-27B-GGUF "Explain this stack trace"             # one-shot prompt (auto-boots and deletes GPU)
git diff | colabgpu unsloth/Qwen3.8-27B-GGUF "Find bugs"                 # stdin pipe
colabgpu unsloth/Qwen3.8-27B-GGUF -j 4 --json < tasks.jsonl > out.jsonl  # parallel JSONL batch on 1 GPU
colabgpu unsloth/Qwen3.8-27B-GGUF --serve --pi --keep --ttl 30m          # local OpenAI + Anthropic API + pi setup
colabgpu daemon [hf-repo] --pi --idle 15m                                # always-on proxy sleeping at 0 CU/hr
colabgpu stop [--all]                                                    # stop local proxy & delete managed GPUs
```

![Chat, Unix pipes, and 0 CU/hr lazy daemon demo](https://raw.githubusercontent.com/SmitMachhi/colabgpu/master/assets/demo-chat.gif)

- **Native auto-adjusted context:** boots `llama.cpp` single-slot (`-np 1`) at each model's native `-c 0` with Flash Attention and Q8_0 KV cache (cascading `131072 -> 65536 -> 32768 -> 8192` if needed) so prompts do not hit `8192` token overflows.
- **Zero-cost idle daemon (`colabgpu daemon`):** serves `GET /v1/models` at `0 CU/hr`, boots a GPU on your first prompt, hot-swaps models on demand, and deletes the VM after `--idle`.
- **OpenAI + Anthropic endpoints:** serves `/v1/chat/completions` (`Authorization: Bearer`) and `/v1/messages` (`x-api-key`) with parallel GGUF downloads and Google Drive cache when mounted.

## Remote exec, shell & starter scripts

Run your own Python/`uv` training, RL, or eval repo on a Colab GPU without browser notebooks:

```sh
colabgpu init grpo                                                                      # writes train_grpo.py (also: sft, eval)
colabgpu exec -g A100 --sync . --pull ./out --max-cu 15 --wait -- uv run train_grpo.py  # train, mirror checkpoints, auto-delete
colabgpu exec -g A100 --keep -- uv run eval_model.py                                    # keep GPU warm for ~2s reruns
colabgpu shell -g A100 --sync . --port 6006                                             # interactive shell + local HTTPS port forward
```

![Live status and remote GPU exec demo](https://raw.githubusercontent.com/SmitMachhi/colabgpu/master/assets/demo.gif)

### Flags

- `-g, --gpu <code|auto>`: pick `rtx6000` (`G4`), `H100`, `A100`, `L4`, `T4`, or `auto` (`exec`/`shell` try cheapest available first: `T4 -> L4 -> A100 -> H100 -> G4`).
- `--sync <dir>`: uploads `<dir>` to `/content/work` (skips `.git`, virtualenvs, `node_modules`, caches).
- `--pull <dir|remote:local>`: copies changed files back every 2 min and on exit or `Ctrl+C`.
- `--max-cu <N>`: checks live CU balance every 60s; stops your script cleanly, pulls `--pull`, and deletes the GPU at `N` CU spent.
- `--wait`: retries every 30s if Google's GPUs are full (`Ctrl+C` cancels).
- `--keep`: keeps the GPU warm after exit for fast re-runs (stop later with `colabgpu stop`).
- `--port <N>`: forwards remote port `N` (TensorBoard `6006`, vLLM `8000`, Marimo) to a private local HTTPS URL.
- `-e KEY=VAL` or `-e KEY`: sets a remote env var or forwards one local env var (repeatable).
- `--dry-run [--json]`: prints the resolved plan without touching Colab.

During `exec`, live VRAM and GPU utilization stream to `stderr` (`stdout` stays clean for pipes), `uv` installs automatically when used, first `Ctrl+C` gives 10s to save checkpoints and pull `--pull`, and `colabgpu init <grpo|sft|eval>` writes ready-to-run PEP 723 scripts with checkpoint saving on interrupt.

## Auth

First run (`colabgpu`, `colabgpu status`, or `colabgpu login`) sets up Google sign-in once (~1 min):

1. Installs Google Cloud CLI (`gcloud`) if needed.
2. Signs you in with Google.
3. Sets up the Colab API automatically.

Other auth options: pass `--oauth-config <path>`, set `COLABGPU_ACCESS_TOKEN`, run `colabgpu doctor [--json]` to check setup health, or `colabgpu logout [--reset]` to sign out.

## Other install options & tooling

```sh
go install github.com/SmitMachhi/colabgpu/cmd/colabgpu@latest # build from source
gh attestation verify colabgpu_*.exe --repo SmitMachhi/colabgpu # verify release binary
```

- **Agent skill sync:** first run (or `colabgpu skill install`) writes `SKILL.md` into `~/.pi/agent/skills/colabgpu` (`PI_CODING_AGENT_DIR`) and `~/.agents/skills/colabgpu`.
- **Shell completions & exit codes:** `colabgpu completion bash | zsh | powershell`; exits `0` ok, `1` error, `2` not signed in, `3` FREE tier blocked, `4` GPU busy (`--json` emits structured `error[E0xxx]`).

## Security & limitations

- **Post-quantum local HTTPS:** `127.0.0.1` only, TLS 1.3 with `X25519MLKEM768`, local ECDSA P-384 CA, 256-bit Bearer/`x-api-key` auth, zero third-party tunnel servers, Go stdlib only ([go.mod](go.mod)).
- **Credit protection:** blocks `FREE` accounts, cleans up crashed leases, and deletes newly provisioned runtimes on exit or boot failure.
- **Limits:** requires paid Google AI Pro / Ultra or Colab Pro/Pro+; Colab GPU availability fluctuates at peak hours (`--wait`); `--max-cu` polls every 60s; headless VMs do not auto-mount Google Drive (`--pull ./out`).

## License

[MIT](LICENSE)
