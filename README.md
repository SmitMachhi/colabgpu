# colabllm

Run open LLMs on the Colab GPUs included with your Google AI plan.

Single binary · Zero third-party dependencies ([Go stdlib only](go.mod)) · Verifiable GitHub Actions builds

![colabllm terminal preview](docs/preview.svg)

Google AI Pro and Ultra plans include Colab Compute Units (up to 96 GB RTX PRO 6000 Blackwell `G4` GPUs). `colabllm` checks your remaining hours, included GPUs, and matching built-in or Hugging Face models.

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

## Try it (no sign-in required)

```sh
colabllm status --gpu T4,L4,A100,G4 --cu 200
```

## Security & Privacy

- **Zero external dependencies:** check [go.mod](go.mod) — standard library only, zero `require` lines.
- **No pipe-to-shell scripts:** compiled reproducibly (`-trimpath`, `CGO_ENABLED=0`) in [.github/workflows/release.yml](.github/workflows/release.yml) with `checksums.txt` and GitHub Build Provenance Attestations.
- **Local-only credentials:** tokens are stored locally with `0600` file permissions and sent only to Google Colab / OAuth endpoints (plus the public Hugging Face API when `--hf` is passed).

## Commands

| Command | What it does |
|---|---|
| `colabllm status [--hf] [--gpu ...]` | Show your plan, GPUs, and matching models |
| `colabllm login [--oauth-config]` | Sign in with your Google account |
| `colabllm snippet <model> [--tool]` | Print setup for Claude Code, Codex, OpenCode |
| `colabllm doctor [--port 18100]` | Check login, connection, and local setup |
| `colabllm version` | Show version |

## Sign in (optional)

1. Sign in via Google Cloud CLI (`colabllm status` reads Application Default Credentials automatically):

```sh
gcloud auth application-default login --scopes=openid,https://www.googleapis.com/auth/cloud-platform,https://www.googleapis.com/auth/userinfo.email,https://www.googleapis.com/auth/colaboratory
```

2. Or save your own Google OAuth Desktop client JSON to `<UserConfigDir>/colabllm/oauth.json` (or pass `--oauth-config` / set `COLABLLM_OAUTH_CONFIG`), then run `colabllm login`. You can also pass `COLABLLM_ACCESS_TOKEN`.

## Project tree

```
colabllm/
├── .github/workflows/     Verified release builds & build attestations
├── cmd/colabllm/          CLI entrypoint & status flow
├── docs/                  Terminal preview SVG
├── internal/
│   ├── auth/              Google login and cached token (0600)
│   ├── catalog/           GPU and model matcher
│   ├── colab/             Google Colab API client
│   ├── hf/                Hugging Face discovery and fit check
│   ├── tools/             Setup checks and tool configs
│   └── ui/                Terminal layout and TrueColor theme
├── AGENTS.md
├── LICENSE
├── README.md
├── go.mod                 Go standard library only
└── skill-issues.md
```

## Current limits (v0.1.0)

- `v0.1` checks your plan, GPUs, built-in and Hugging Face model fits (`status`, `status --hf`), runs setup checks (`doctor`), signs in (`login`), and prints OS-matched tool configs (`snippet`). Launching and stopping Colab GPUs (`run`/`stop`) comes next.
- Google restricts the `colaboratory` login scope to approved OAuth clients or `gcloud` login.
- Memory requirements and token speeds in the built-in list are estimates.
