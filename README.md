# colabllm

Run open LLMs on the Colab GPUs included with your Google AI plan.

Single binary · Zero third-party dependencies ([Go stdlib only](go.mod)) · Verifiable GitHub Actions builds

![colabllm terminal preview](docs/preview.svg)

Google AI Pro and Ultra plans include Colab Compute Units (up to 96 GB RTX PRO 6000 Blackwell `G4` GPUs). Run `colabllm` to check your account's exact GPUs, rank the best fitting Hugging Face models with estimated `~tok/s` speed and remaining hours, pick `[1-10]`, and launch over Google's official [`google-colab-cli`](https://github.com/googlecolab/google-colab-cli) to `127.0.0.1` for Claude Code, Codex, and OpenCode.

## Install

### Option 1: Build from source with Go 1.24+ (recommended)

Compiles directly on your machine from this repository:

```sh
go install github.com/SmitMachhi/colabllm/cmd/colabllm@latest
```

### Option 2: Download a single binary

Download the executable for your OS from [GitHub Releases](https://github.com/SmitMachhi/colabllm/releases/latest) (`colabllm_windows_amd64.exe`, `colabllm_darwin_arm64`, `colabllm_linux_amd64`, etc.).

Verify any downloaded binary against its GitHub Build Attestation (and SHA-256 `checksums.txt`):

```sh
gh attestation verify colabllm_windows_amd64.exe --repo SmitMachhi/colabllm
```

## Run it

1. Install Google's official Colab CLI (`macOS` / `Linux`, or inside `WSL` on Windows — `colabllm` auto-bridges WSL from PowerShell):

```sh
uv tool install google-colab-cli
```

2. Run `colabllm` (zero flags — signs you in, checks your real GPUs & credits, ranks best-to-worst models with `~tok/s`, and launches your pick):

```sh
colabllm
```

*(Optional offline test without signing in: `colabllm pick --gpu T4,L4,A100,G4 --cu 200`.)*

## Security & Privacy

- **Official Google seam only:** Zero undocumented Google endpoints or bundled OAuth client secrets; all Google login, quota, VM, and SSH actions run through Google's official [`google-colab-cli`](https://github.com/googlecolab/google-colab-cli).
- **Paid Compute Units & single-user loopback:** `colabllm run` requires a positive paid Compute Unit balance (free tier disallows remote servers) and forwards only to `127.0.0.1`.
- **Zero external dependencies:** check [go.mod](go.mod) — standard library only, compiled reproducibly (`-trimpath`, `CGO_ENABLED=0`) in [.github/workflows/release.yml](.github/workflows/release.yml) with GitHub Build Provenance Attestations.

## Commands

| Command | What it does |
|---|---|
| `colabllm` / `colabllm pick` | Check your GPUs, rank Best → Worst models (`~tok/s`), pick & launch |
| `colabllm status [--hf] [--gpu ...]` | Show your plan, GPUs, and matching models |
| `colabllm run <model> [--gpu ...]` | Start a Colab GPU and serve a model locally |
| `colabllm stop [--session name]` | Stop a running Colab GPU session |
| `colabllm login` | Sign in with Google's official Colab CLI |
| `colabllm snippet <model> [--tool]` | Print setup for Claude Code, Codex, OpenCode |
| `colabllm doctor [--port 18100]` | Check Colab CLI, login, ssh, and local port |

## Live Colab setup (optional)

1. Install Google's official Colab CLI (macOS, Linux, or Windows via WSL):

```sh
uv tool install google-colab-cli
```

2. Launch in one flow (signs in, checks your exact GPUs, lets you pick `1-10`, and serves locally):

```sh
colabllm
```

*(On Windows, offline `--gpu` preview, `--hf` discovery, `--dry-run`, and `snippet` work natively; live GPU sessions require WSL because `google-colab-cli` supports macOS/Linux.)*

## Project tree

```
colabllm/
├── .github/workflows/     Verified release builds & build attestations
├── cmd/colabllm/          CLI entrypoint, picker, status, run, and stop
├── docs/                  Terminal preview SVG
├── internal/
│   ├── catalog/           GPU bandwidth/TPS physics and built-in matcher
│   ├── colab/             Official google-colab-cli wrapper, GPU probe, launch planner
│   ├── hf/                2-slice Hugging Face discovery and Best -> Worst ranking
│   ├── tools/             Setup checks and tool configs
│   └── ui/                Terminal layout and TrueColor theme
├── AGENTS.md
├── LICENSE
├── README.md
├── go.mod                 Go standard library only
└── skill-issues.md
```

## Current limits (v0.1.0)

- Live `login`, `status`, `run`, and `stop` delegate to Google's official `colab` CLI (requires macOS, Linux, or Windows WSL and paid Compute Units).
- Offline `--gpu` preview, Hugging Face fit checks (`--hf`), `--dry-run` planning, and `snippet` generation work natively on every OS.
- Memory requirements and token speeds in the built-in catalog are estimates.
