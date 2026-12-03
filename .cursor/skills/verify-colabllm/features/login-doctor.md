# Login & Setup check (`login` / `doctor`)

Guides users cleanly when Google's `colab` CLI or login is missing and checks local prerequisites (`COLAB CLI`, `ACCOUNT`, `SSH`, `PORT 18100`).

## Sub-features

- `doctor-report` inspects `colab`, signed-in CU balance, `ssh`, and `127.0.0.1:18100`.
- `missing-cli-setup` shows `uv tool install google-colab-cli` (and the Windows WSL note) when `colab` is absent.
- `unauth-hint` shows `colabllm login` plus offline preview fallback when `colab` is present but logged out.

## How to get to it (user POV)

- Run `colabllm doctor` anytime.
- Run `colabllm login` to sign in via Google's official `colab` CLI.

## Driving it with drive.ps1

Preconditions:

- Isolated binary built (`drive.ps1 -Action launch -RunId doc1`).

- **Setup check.** Run `drive.ps1 -Action doctor -RunId doc1`. Inspect stdout and `.verify-evidence\doc1\doctor.txt`; all 4 rows (`COLAB CLI`, `ACCOUNT`, `SSH`, `PORT 18100`) render inside 75 columns with `[● OK  ]` / `[· INFO]` / `[▲ WARN]` / `[× FAIL]`.
- **Missing CLI setup guide.** On a host without `colab` on `PATH`, run `drive.ps1 -Action run -RunId doc1 -CmdLine "login --plain" -EvidenceName login-no-cli`. Exit code `1`; output renders `INSTALL COLAB CLI`, `uv tool install google-colab-cli`, and `Windows note:` on Windows.
- **Unauthenticated guide (subprocess E2E).** Run `go test -count=1 -v ./cmd/colabllm -run TestE2EMissingAndUnauthColabCLI`. Exit code `0`.

## Gotchas

- `doctor` exits `0` even when checks report `WARN` or `FAIL`, so assert on row statuses and `FIX:` text rather than exit code.
