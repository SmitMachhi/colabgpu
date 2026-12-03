# colabllm

A simple CLI to run open LLMs on the Colab GPUs included with your Google AI plan.

Google AI Pro and Ultra plans include Colab compute units, up to 96 GB RTX PRO 6000 Blackwell (G4) GPUs. `colabllm` checks your remaining hours and available GPUs, then lists the open models that fit.

## Install

Windows (PowerShell):

```powershell
irm https://raw.githubusercontent.com/SmitMachhi/colabllm/master/install.ps1 | iex
```

macOS / Linux:

```sh
curl -fsSL https://raw.githubusercontent.com/SmitMachhi/colabllm/master/install.sh | sh
```

Or with Go:

```powershell
go install github.com/SmitMachhi/colabllm/cmd/colabllm@latest
```

## Quickstart

```powershell
# Preview offline without signing in
colabllm status --gpu T4,L4,A100,G4 --cu 200
colabllm status --hf --gpu T4,L4,A100,G4 --cu 200
colabllm status --all

# Check your setup and print tool configs
colabllm doctor
colabllm snippet glm-5.3-flash-2.51bpw --tool claude

# Sign in and check your Google AI account
colabllm login
colabllm status
```

## Project tree

```
colabllm/
├── .github/workflows/     Release builds for Windows, macOS, Linux
├── cmd/colabllm/          CLI entrypoint
├── internal/
│   ├── auth/              Google login and saved token
│   ├── catalog/           GPU and model matcher
│   ├── colab/             Google Colab client
│   ├── hf/                Hugging Face discovery and fit check
│   ├── tools/             Setup checks and tool configs
│   └── ui/                Terminal layout and graphics
├── AGENTS.md
├── LICENSE
├── README.md
├── go.mod                 Go standard library only
├── install.ps1
├── install.sh
└── skill-issues.md
```

## Authentication

`colabllm` signs in with Google using Go's standard library (no bundled third-party secrets):

1. Save a Google OAuth Desktop client JSON to `<UserConfigDir>\colabllm\oauth.json` (or pass `--oauth-config` / set `COLABLLM_OAUTH_CONFIG`), then run `colabllm login`.
2. Or run `gcloud auth application-default login --scopes=openid,https://www.googleapis.com/auth/cloud-platform,https://www.googleapis.com/auth/userinfo.email,https://www.googleapis.com/auth/colaboratory` (`colabllm status` reads it automatically).
3. Or set `COLABLLM_ACCESS_TOKEN`.

## Current limits (v0.1.0)

- `v0.1` checks your plan, GPUs, built-in and Hugging Face model fits (`status`, `status --hf`), runs setup checks (`doctor`), signs in (`login`), and prints OS-matched tool configs (`snippet`). Launching and stopping Colab GPUs (`run`/`stop`) comes next.
- Google restricts the `colaboratory` login scope to approved OAuth clients or `gcloud` login.
- Memory requirements and token speeds in the built-in list are estimates.
