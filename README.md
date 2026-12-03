# colabllm

Run open-weight LLMs on the Colab GPUs included with your Google AI Pro / Ultra plan — single Go binary, zero dependencies ([go.mod](go.mod)), native on Windows, macOS, and Linux.

- **For humans (`colabllm`):** One-screen arrow-key terminal UI showing your exact GPUs (`G4 96GB`, `H100`, `A100`, `L4`, `T4`), fitting models, speed (`~tok/s`), and direct chat.
- **For AI agents (`ffmpeg`-style CLI + [SKILL.md](skills/colabllm/SKILL.md)):** Scriptable JSON/pipe execution (`ls`, `up`, `run`, `stop`) that keeps warm GPUs reusable across commands and deletes runtimes cleanly on exit.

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
# 1. Inspect what your Google AI subscription gives you (and check sign-in status)
colabllm ls

# 2. Sign in with your Google OAuth Desktop JSON
colabllm login

# 3. Interactive TUI (human) OR ffmpeg-style CLI (agent)
colabllm
colabllm run -g smart "Explain this function"
git diff | colabllm run -m deepseek-r1-32b "Review for bugs"
colabllm run -g cheap -j 4 --json < tasks.jsonl > results.jsonl

# Keep GPU warm across multiple commands, then shut down
colabllm up qwen3-coder-30b --ttl 30m --idle 15m
colabllm stop
```

## Safety & Architecture

- **Official Google Colab API only:** Uses `https://colaboratory.googleapis.com/v1beta`, loopback PKCE OAuth2 (scope `colaboratory` only), and zero creator OAuth keys in source code or binaries.
- **Crash-safe credit protection:** Journals active runtime leases before boot (`ReapStale`), binds local proxy strictly to `127.0.0.1` (`atomic.Pointer` token refresh before ~1h expiry), blocks `FREE` tier execution, and tears down runtimes on Ctrl+C / TTL / idle / `colabllm stop`.
- **Single stdlib codebase:** Zero external Go modules (`go.mod` empty), MIT licensed ([LICENSE](LICENSE)), verifiable builds ([release.yml](.github/workflows/release.yml)).
