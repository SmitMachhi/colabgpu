# colabllm

Run open LLMs on the Colab GPUs included with your Google AI plan — **100% native single binary** on Windows, macOS, and Linux (no WSL, no Python, zero third-party Go dependencies).

Single binary · Go stdlib only ([go.mod](go.mod)) · Official Google Colab API ([`colaboratory.googleapis.com`](https://colaboratory.googleapis.com)) · Verifiable GitHub Actions builds

![colabllm terminal preview](docs/preview.svg)

Google AI Pro and Ultra plans include Colab Compute Units (up to 96 GB RTX PRO 6000 Blackwell `G4` GPUs). `colabllm` signs in natively, checks your exact per-account GPUs via Google's official Colab REST API, ranks the best fitting Hugging Face models with estimated `~tok/s` speed, and proxies your chosen model strictly on `127.0.0.1` for Claude Code, Codex, and OpenCode.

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

## Setup & Run (1-time Google Cloud enable)

1. Enable Google's official Colab API on a Google Cloud project you own and sign in:

```sh
gcloud services enable colaboratory.googleapis.com --project YOUR_PROJECT_ID
gcloud auth application-default login --scopes=openid,https://www.googleapis.com/auth/userinfo.email,https://www.googleapis.com/auth/colaboratory
gcloud auth application-default set-quota-project YOUR_PROJECT_ID
```

*(Prefer your own OAuth Desktop JSON instead of `gcloud`? Save it to `<UserConfigDir>/colabllm/oauth.json` and run `colabllm login --project YOUR_PROJECT_ID`.)*

2. Run `colabllm`:

```sh
colabllm
```

It detects your account's exact GPUs from `/v1beta/runtimespecs`, ranks matching Hugging Face models Best → Worst with estimated `~tok/s`, and launches whichever number you pick (`Ctrl+C` deletes the runtime automatically).

*(Optional offline test without signing in: `colabllm pick --gpu T4,L4,A100,G4 --cu 200`.)*

## Security & Privacy

- **Official Google REST API only:** Talks exclusively to `https://colaboratory.googleapis.com/v1beta` (`subscription`, `runtimespecs`, `runtimes`), Google OAuth2, and public Hugging Face `/api/models`. Zero undocumented endpoints or bundled client secrets.
- **Paid tier & single-user loopback:** `colabllm run` blocks `SUBSCRIPTION_TIER_FREE` accounts and binds its reverse proxy strictly to `127.0.0.1` (`X-Colab-Runtime-Proxy-Token` injected locally).
- **Zero external dependencies:** check [go.mod](go.mod) — Go standard library only, compiled reproducibly (`-trimpath`, `CGO_ENABLED=0`) in [.github/workflows/release.yml](.github/workflows/release.yml) with GitHub Build Provenance Attestations.

## Commands

| Command | What it does |
|---|---|
| `colabllm` / `colabllm pick` | Check your GPUs, rank Best → Worst models (`~tok/s`), pick & launch |
| `colabllm status [--hf] [--gpu ...]` | Show your plan, GPUs, and matching models |
| `colabllm run <model> [--gpu ...]` | Create a Colab runtime and proxy locally on `127.0.0.1` |
| `colabllm stop [--runtime name]` | Delete active Colab GPU runtimes |
| `colabllm login [--project id]` | Sign in with Google and set quota project |
| `colabllm snippet <model> [--tool]` | Print setup for Claude Code, Codex, OpenCode |
| `colabllm doctor [--port 18100]` | Check login, quota project, Colab API, and port |

## Project tree

```
colabllm/
├── .github/workflows/     Verified release builds & build attestations
├── cmd/colabllm/          CLI entrypoint, picker, status, run, stop, E2E tests
├── docs/                  Terminal preview SVG
├── internal/
│   ├── auth/              Native Google OAuth2 PKCE + ADC & quota project
│   ├── catalog/           GPU bandwidth/TPS physics and built-in matcher
│   ├── colab/             Official colaboratory.googleapis.com/v1beta REST client & loopback proxy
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

- Live account checks require a Google Cloud project with `colaboratory.googleapis.com` enabled (`--project` or `COLAB_QUOTA_PROJECT`) and OAuth scope `https://www.googleapis.com/auth/colaboratory`.
- `colabllm run` handles official runtime creation (`POST /v1beta/runtimes`), `127.0.0.1` proxy forwarding, and `DeleteRuntime` cleanup; Jupyter kernel auto-bootstrapping (`vllm`/`llama-server` startup inside the runtime) is printed in the launch plan steps.
- Memory requirements and token speeds in the built-in catalog are estimates.
