# colabgpu

```sh
uv tool install colabgpu
# or run without installing:
uvx colabgpu
```

Run Hugging Face GGUF models, vanilla [`pi`](https://pi.dev), batch evals, and Python training scripts on the RTX PRO 6000 (96GB), H100 (80GB), A100 (80GB), L4 (24GB), and T4 (16GB) GPUs in your Google AI Pro or Ultra plan. One Go binary for Windows, macOS, and Linux ([MIT](LICENSE)).

![Interactive TUI to vanilla pi agent demo](https://raw.githubusercontent.com/SmitMachhi/colabgpu/master/assets/demo-tui-pi.gif)

## How it compares to google-colab-cli

| Feature | `colabgpu` | [`google-colab-cli`](https://github.com/googlecolab/google-colab-cli) |
|---|---|---|
| Hugging Face GGUF to local OpenAI / Anthropic API | Yes (live quant + VRAM fit) | No |
| Vanilla `pi` coding agent with live context sync | Yes (installs `pi` if missing) | No |
| `0 CU/hr` lazy daemon (wakes on first prompt) | Yes | No |
| Remote Python / `uv` scripts with `--pull` and `--max-cu` | Yes | Yes (`colab run` / `exec`) |
| `.ipynb` notebooks, TPUs (`v5e1` / `v6e1`), Drive mount | No | Yes |
| OS support | Windows, macOS, Linux (Go binary) | Linux, macOS (Python) |

## Run a model with pi

```sh
colabgpu
```

1. **Pick compute.** Check your live Compute Units balance and unlocked GPUs (RTX PRO 6000 96GB, H100 80GB, A100 80GB, L4 24GB, T4 16GB), or resume a running GPU.
2. **Pick a model.** Browse live Hugging Face tabs (`Trending`, `Coding`, `Reasoning`, `Vision`, `Chat`) or paste any repo or URL (`repo:Q4_K_M`; set `HF_TOKEN` for gated repos). A Hardware fit card shows exact quant size and VRAM usage before you boot.
3. **Launch `pi` or chat.** Pick `Connect & launch pi agent (vanilla)` to write `~/.pi/agent/models.json` with the live context window, save `NODE_EXTRA_CA_CERTS` for future shells, and start `pi --no-extensions --no-skills --no-prompt-templates --thinking off`. If `pi` is missing, press Enter again to install it from `pi.dev`. You can also chat in the terminal (`/bench`, `/stats`, `/system`, `/clear`, `/quit`).

## Prompts, pipes, and 0 CU/hr daemon

```sh
colabgpu status [query] [--json]                                         # live CU balance, GPUs, and HF fit table
colabgpu unsloth/Qwen3.8-27B-GGUF "Explain this stack trace"             # one-shot prompt, then deletes GPU
git diff | colabgpu unsloth/Qwen3.8-27B-GGUF "Find bugs"                 # stdin pipe
colabgpu unsloth/Qwen3.8-27B-GGUF -j 4 --json < tasks.jsonl > out.jsonl  # parallel JSONL batch on 1 GPU
colabgpu unsloth/Qwen3.8-27B-GGUF --serve --pi --keep --ttl 30m          # local OpenAI + Anthropic API + pi setup
colabgpu daemon [hf-repo] --pi --idle 15m                                # proxy sleeping at 0 CU/hr
colabgpu stop [--all]                                                    # stop proxy and delete GPUs
```

![Chat, Unix pipes, and 0 CU/hr lazy daemon demo](https://raw.githubusercontent.com/SmitMachhi/colabgpu/master/assets/demo-chat.gif)

`llama.cpp` boots single-slot (`-np 1`) at each model's native context size (`-c 0`) with Flash Attention and Q8_0 KV cache, stepping down (`131072 -> 65536 -> 32768 -> 8192`) if VRAM runs tight. The gateway serves `/v1/chat/completions` (`Authorization: Bearer`) and `/v1/messages` (`x-api-key`).

With `colabgpu daemon --pi`, the proxy answers `GET /v1/models` at `0 CU/hr`, boots a GPU on your first prompt, hot-swaps models on demand, and deletes the VM after `--idle`.

## Run remote scripts and shells

```sh
colabgpu init grpo                                                                      # writes train_grpo.py (also: sft, eval)
colabgpu exec -g A100 --sync . --pull ./out --max-cu 15 --wait -- uv run train_grpo.py  # sync, mirror checkpoints, auto-delete
colabgpu exec -g A100 --keep -- uv run eval_model.py                                    # keep GPU warm for ~2s reruns
colabgpu shell -g A100 --sync . --port 6006                                             # interactive shell + HTTPS port forward
```

![Live status and remote GPU exec demo](https://raw.githubusercontent.com/SmitMachhi/colabgpu/master/assets/demo.gif)

| Flag | What it does |
|---|---|
| `-g, --gpu <name>` | Pick `rtx6000` (`G4`), `H100`, `A100`, `L4`, `T4`, or `auto` (`exec`/`shell` try cheapest first) |
| `--sync <dir>` | Upload `<dir>` to `/content/work` (skips `.git`, venvs, `node_modules`, caches) |
| `--pull <dir\|remote:local>` | Mirror changed files back every 2 min and on exit or `Ctrl+C` |
| `--max-cu <N>` | Poll CU balance every 60s; stop your script, pull files, and delete the GPU at `N` CU |
| `--wait` / `--keep` | Retry every 30s when GPUs are full / leave the GPU warm after exit |
| `--port <N>` / `-e KEY[=VAL]` | Forward remote port `N` to local HTTPS / pass env vars |

During `exec`, live VRAM and GPU utilization stream to `stderr` so `stdout` stays clean for pipes. First `Ctrl+C` gives your script 10s to save checkpoints before pulling `--pull`.

## Sign in

First run takes ~1 min:

1. Run `colabgpu` or `colabgpu login`.
2. Approve installing Google Cloud CLI (`gcloud`) if you do not have it.
3. Finish Google sign-in in your browser. `colabgpu` enables the Colab API on your project.

You can also pass `--oauth-config <path>`, set `COLABGPU_ACCESS_TOKEN`, run `colabgpu doctor [--json]`, or sign out with `colabgpu logout [--reset]`.

## Other install options and tooling

```sh
go install github.com/SmitMachhi/colabgpu/cmd/colabgpu@latest # build from source
gh attestation verify colabgpu_*.exe --repo SmitMachhi/colabgpu # verify release binary
```

- First run (or `colabgpu skill install`) writes `SKILL.md` into `~/.pi/agent/skills/colabgpu` and `~/.agents/skills/colabgpu`.
- Generate shell completions with `colabgpu completion bash | zsh | powershell`.
- Exit codes: `0` ok, `1` error, `2` signed out, `3` FREE tier blocked, `4` GPU busy. Pass `--json` for structured `error[E0xxx]` output.

## Security and limits

- Binds `127.0.0.1` with TLS 1.3 (`X25519MLKEM768`), a local ECDSA P-384 CA, and per-session 256-bit Bearer / `x-api-key` auth.
- Zero external Go dependencies ([go.mod](go.mod)). Connects to Google Colab and Hugging Face only.
- Deletes newly created GPUs on exit or boot failure, reaps crashed leases, and blocks `FREE` accounts.
- Needs a paid Google AI Pro, Google AI Ultra, or Colab Pro/Pro+ plan.
- Headless Colab VMs do not mount Google Drive; use `--pull ./out` to save artifacts.

## License

[MIT](LICENSE)
