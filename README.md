# colabgpu

Use the A100, G4, H100, L4, and T4 GPUs already included in your Google AI Pro or Ultra subscription straight from your terminal.

Run any Hugging Face model, batch eval, RL loop, or fine-tuning script with one zero-dependency Go binary on Windows, macOS, and Linux. MIT licensed.

![colabgpu live demo](assets/demo.gif)

## Install

```sh
uv tool install colabgpu
```

Or run once without installing:

```sh
uvx colabgpu
```

Or build from source ([go.mod](go.mod) has zero external dependencies):

```sh
go install github.com/SmitMachhi/colabgpu/cmd/colabgpu@latest
```

On first run, `colabgpu` guides you through Google Cloud CLI sign-in once, enables the Colab API automatically, and installs `SKILL.md` for Claude Code, Codex, OpenCode, and Antigravity.

## Quickstart

### 1. Check the GPUs and credits already in your account

```sh
colabgpu status
```

### 2. Run your own Python, RL, or fine-tuning code on a Colab GPU

```sh
colabgpu init grpo
colabgpu exec -g A100 --sync . --pull ./out --max-cu 15 --wait -- uv run train_grpo.py
```

- `--sync .` uploads your local folder to `/content/work` (skips `.git`, `.venv`, `__pycache__`).
- `--pull ./out` copies new checkpoints back to your machine every 2 minutes and on exit or `Ctrl+C`.
- `--max-cu 15` checks your live balance every 60 seconds, sends `SIGINT` so your script saves a checkpoint, pulls `./out`, and deletes the GPU.
- `--wait` retries every 30 seconds if Google's GPUs are temporarily full.
- `--keep` holds the GPU warm after exit so your next run starts in seconds.

### 3. Open an interactive GPU terminal (with local port forwarding)

```sh
colabgpu shell -g A100 --sync . --port 6006
```

Drops you into a live shell on the GPU and forwards port `6006` (TensorBoard, vLLM, Marimo) to a private local HTTPS URL.

### 4. Run or serve any Hugging Face model

```sh
colabgpu                                           # 3-step interactive GPU + model picker + chat
colabgpu unsloth/Qwen3.8-27B-GGUF "Explain this"   # one-shot prompt or stdin pipe
git diff | colabgpu unsloth/Qwen3.8-27B-GGUF "Find bugs"
colabgpu unsloth/Qwen3.8-27B-GGUF -j 4 --json < tasks.jsonl > results.jsonl
colabgpu daemon --connect all --idle 15m           # local OpenAI + Anthropic API, sleeps at 0 CU/hr
colabgpu stop                                      # stop local proxy and delete active GPU
```

## Credit Safety & Security

- **Deletes GPUs when done:** `exec` and `shell` delete the runtime on exit unless `--keep` is set; `daemon` sleeps at `0 CU/hr` after `--idle`; lease journaling cleans up after crashes.
- **Private local HTTPS:** Local endpoints bind strictly to `127.0.0.1` over TLS 1.3 (`X25519MLKEM768`) with a local ECDSA P-384 CA and a per-session 256-bit Bearer key.
- **Live endpoints only:** Queries Google Colab (`colaboratory.googleapis.com/v1beta`, `/tun/m/ccu-info`) and Hugging Face live on every run.
- **Verified releases:** Verify GitHub Release binaries with `gh attestation verify colabgpu_*.exe --repo SmitMachhi/colabgpu`.

## Limits

- Requires a paid Google AI Pro, Google AI Ultra, or Colab Pro/Pro+ account (`FREE` tier is blocked).
- `--max-cu` polls your live balance every 60 seconds (~1 minute accuracy).
- Headless Colab runtimes do not auto-mount Google Drive; use `--pull ./out` to mirror checkpoints locally.

## License

[MIT](LICENSE)
