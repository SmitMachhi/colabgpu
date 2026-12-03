# colabllm

A simple CLI to run open LLMs on the Colab GPUs included with your Google AI plan.

Google AI Pro and Ultra plans come with Colab Compute Units, up to 96 GB RTX PRO 6000 Blackwell (G4) GPUs. `colabllm` checks your remaining hours and eligible GPUs, then lists the open models that fit.

## Install and build

```powershell
go install github.com/SmitMachhi/colabllm/cmd/colabllm@latest
```

Or build from source:

```powershell
go build -o colabllm.exe ./cmd/colabllm
```

## Quickstart

```powershell
# Preview offline without signing in
.\colabllm.exe status --gpu T4,L4,A100,G4 --cu 200
.\colabllm.exe models --gpu T4

# Sign in and check your live Google AI / Colab account
.\colabllm.exe login
.\colabllm.exe status
.\colabllm.exe status --raw
```

## Project tree

```
colabllm/
├── cmd/
│   └── colabllm/          CLI entrypoint
├── internal/
│   ├── auth/              Loopback PKCE OAuth2 + token/ADC cache
│   ├── catalog/           Pure GPU & open-weight LLM matcher
│   └── colab/             Colab control-plane API client
├── AGENTS.md
├── LICENSE
├── README.md
├── go.mod                 Go standard library, zero external packages
└── skill-issues.md
```

## Authentication

`colabllm` signs in through Google OAuth2 using Go's standard library (no bundled third-party secrets):

1. Save a Google OAuth Desktop client JSON to `<UserConfigDir>\colabllm\oauth.json` (or pass `--oauth-config` / set `COLABLLM_OAUTH_CONFIG`), then run `colabllm login`.
2. Or run `gcloud auth application-default login --scopes=openid,https://www.googleapis.com/auth/cloud-platform,https://www.googleapis.com/auth/userinfo.email,https://www.googleapis.com/auth/colaboratory` (`colabllm status` reads ADC).
3. Or set `COLABLLM_ACCESS_TOKEN`.

## Current limits (v0.1.0)

- v0.1 checks your account, GPU access, and matching models. Remote launch and teardown come next.
- Google restricts the `colaboratory` OAuth scope to approved OAuth clients or `gcloud` ADC.
- VRAM requirements and decode speeds in the built-in catalog are estimates.
