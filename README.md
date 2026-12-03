# colabllm

Zero-dependency Go CLI that inspects your Google AI / Colab subscription, Compute Units (CU), eligible GPUs, and open-weight LLMs that fit on them.

## Install & Build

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

## Project Tree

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
├── go.mod                 Zero external dependencies (stdlib only)
└── skill-issues.md
```

## Authentication

`colabllm` uses Google OAuth2 via Go's standard library (zero third-party secrets bundled):

1. Save a Google OAuth Desktop client JSON to `<UserConfigDir>\colabllm\oauth.json` (or pass `--oauth-config` / set `COLABLLM_OAUTH_CONFIG`), then run `colabllm login`.
2. Or run `gcloud auth application-default login --scopes=openid,https://www.googleapis.com/auth/cloud-platform,https://www.googleapis.com/auth/userinfo.email,https://www.googleapis.com/auth/colaboratory` (`colabllm status` reads ADC automatically).
3. Or set `COLABLLM_ACCESS_TOKEN`.

## Honest Limits (v0.1.0)

- **Discovery only**: v0.1 inspects your plan, CU balance, eligible GPUs, and matching models.
- **Restricted OAuth scope**: Google restricts `https://www.googleapis.com/auth/colaboratory` to approved OAuth clients or `gcloud` ADC.
- **Estimated speeds**: Model VRAM/RAM requirements and decode speeds in the built-in catalog are curated approximations.
