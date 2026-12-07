# colabgpu

```sh
uv tool install colabgpu
# or run once without installing:
uvx colabgpu
```

Run Hugging Face models, RL loops, and fine-tuning scripts on the A100, G4, H100, L4, and T4 GPUs already in your Google AI Pro or Ultra subscription. Single zero-dependency Go binary (Windows, macOS, Linux, [MIT](LICENSE)).

![colabgpu live demo](https://raw.githubusercontent.com/SmitMachhi/colabgpu/master/assets/demo.gif)

## Start in 3 steps (~2 min)

1. **Check your credits and unlocked GPUs (~10 sec):**
   ```sh
   colabgpu status
   ```
   First run guides you through verified Google Cloud CLI sign-in once, enables the Colab API, and installs `SKILL.md` for Claude Code, Codex, OpenCode, and Antigravity.

2. **Pick one workflow:**
   - **Run your own Python / RL / fine-tuning repo (auto-deletes GPU when done):**
     ```sh
     colabgpu init grpo
     colabgpu exec -g A100 --sync . --pull ./out --max-cu 15 --wait -- uv run train_grpo.py
     ```
   - **Open a live GPU shell + forward a port (TensorBoard, vLLM, Marimo):**
     ```sh
     colabgpu shell -g A100 --sync . --port 6006
     ```
   - **Run or serve any Hugging Face model (3-step picker, prompt pipe, batch JSONL, or 0 CU daemon):**
     ```sh
     colabgpu
     colabgpu unsloth/Qwen3.8-27B-GGUF "Explain this"
     colabgpu unsloth/Qwen3.8-27B-GGUF -j 4 --json < tasks.jsonl > results.jsonl
     colabgpu daemon --connect all --idle 15m
     ```

3. **Stop everything and verify 0 idle burn (~5 sec):**
   ```sh
   colabgpu stop
   ```

## Flags that protect your credits

1. `--sync .` uploads your folder to `/content/work` (skips `.git`, `.venv`, `__pycache__`).
2. `--pull ./out` copies changed checkpoints to your machine every 2 min and on exit or `Ctrl+C`.
3. `--max-cu 15` polls your live balance every 60 sec, sends `SIGINT` so your script saves, pulls `./out`, and deletes the GPU.
4. `--wait` retries every 30 sec if Google's GPUs are full.
5. `--keep` holds the GPU warm so your next run starts in seconds.

## Facts & limits

1. **Paid tier required:** Needs Google AI Pro, Google AI Ultra, or Colab Pro/Pro+ (`FREE` tier is blocked).
2. **Private local API:** Binds only to `127.0.0.1` with TLS 1.3 (`X25519MLKEM768`), a local ECDSA P-384 CA, and a per-session 256-bit Bearer key.
3. **Zero dependencies:** Pure Go standard library ([go.mod](go.mod)). Build from source with `go install github.com/SmitMachhi/colabgpu/cmd/colabgpu@latest`.
4. **Headless Drive:** Colab API runtimes do not auto-mount Google Drive; use `--pull ./out` for local checkpoint mirroring.
5. **Release verification:** `gh attestation verify colabgpu_*.exe --repo SmitMachhi/colabgpu`.

## License

[MIT](LICENSE)
