# colabllm

Run any Hugging Face GGUF LLM on your Google Colab GPUs (`A100`, `G4`, `H100`, `L4`, `T4`) behind a **post-quantum HTTPS** OpenAI API (`127.0.0.1` + `TLS 1.3 X25519MLKEM768`) — single Go binary, zero dependencies ([go.mod](go.mod)).

- **For humans (`colabllm`):** 2-screen Spotlight TUI — Screen 1 shows live Compute Units balance, Tab-switchable GPUs + `High-RAM`, and color-coded LLM fit (`● VRAM` / `◐ offload` / `○ heavy`); paste any HF URL or pick from top LLMs to deploy. Screen 2 displays your local PQC HTTPS endpoint + one-key `o` OpenCode setup.
- **For AI agents & harnesses (`opencode`, scripts):** 3-verb CLI (`<repo>`, `status`, `stop`) returning clean stdout or JSON `{base_url, api_key, ca_cert_path, pqc_group}`.

## Install

```sh
go install github.com/SmitMachhi/colabllm/cmd/colabllm@latest
```

Or download a binary from [GitHub Releases](https://github.com/SmitMachhi/colabllm/releases/latest) and install the agent skill:

```sh
colabllm skill install
```

## Quickstart

```sh
# 1. Interactive 2-screen TUI (guides OAuth login on first run)
colabllm

# 2. Deploy a PQC HTTPS OpenAI API and configure OpenCode in one command
colabllm unsloth/Qwen3.8-27B-GGUF --serve --opencode

# 3. Direct prompt / stdin pipe / JSONL batch
colabllm status
colabllm unsloth/Qwen3.8-27B-GGUF "Explain this stack trace"
git diff | colabllm unsloth/Qwen3.8-27B-GGUF "Review for bugs"
colabllm unsloth/Qwen3.8-27B-GGUF -j 4 --json < tasks.jsonl > results.jsonl
colabllm stop
```

## Security & Architecture

- **Post-Quantum Safe API:** `https://127.0.0.1:<port>/v1` and upstream Google/HF requests enforce **TLS 1.3 + `X25519MLKEM768`**, CNSA-aligned **ECDSA P-384 + SHA-384** local Root CA (`ca.pem`) + 24h leaf certs, a per-session 256-bit `sk-colabllm-...` Bearer key (`subtle.ConstantTimeCompare`), and strict loopback `Host`/`Origin` validation.
- **100% live endpoints, zero prebaked data:** Queries `colaboratory.googleapis.com/v1beta`, `colab.research.google.com/tun/m/ccu-info`, and `huggingface.co/api/models` live on every run.
- **Crash-safe credit protection:** Journals leases (`ReapStale`), blocks `FREE` tier, and tears down Colab runtimes cleanly on `s`, `Ctrl+C`, TTL, idle, or `colabllm stop`.
