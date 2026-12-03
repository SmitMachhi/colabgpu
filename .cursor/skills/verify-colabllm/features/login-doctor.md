# Login & Setup check (`login` / `doctor`)

Guides users cleanly through enabling Google's official `colaboratory.googleapis.com` API (`gcloud` ADC or custom OAuth Desktop JSON) and checks local prerequisites (`LOGIN`, `QUOTA PROJ`, `COLAB API`, `PORT 18100`).

## Sub-features

- `doctor-report` inspects login credentials, Google Cloud quota project, `HEAD https://colaboratory.googleapis.com` reachability, and `127.0.0.1:18100`.
- `login-setup-guide` shows `gcloud services enable colaboratory.googleapis.com` + ADC login + `oauth.json` path when no OAuth client or `gcloud` exists.
- `unauth-hint` shows `colabllm login` plus offline `--gpu` preview fallback when unauthenticated.

## How to get to it (user POV)

- Run `colabllm doctor` anytime.
- Run `colabllm login [--project YOUR_PROJECT_ID]` to sign in natively.

## Driving it with drive.ps1

Preconditions:

- Isolated binary built (`drive.ps1 -Action launch -RunId doc1`).

- **Setup check.** Run `drive.ps1 -Action doctor -RunId doc1`. Inspect stdout and `.verify-evidence\doc1\doctor.txt`; all 4 rows (`LOGIN`, `QUOTA PROJ`, `COLAB API`, `PORT 18100`) render inside 75 columns.
- **Unauthenticated guide (subprocess E2E).** Run `go test -count=1 -v ./cmd/colabllm -run TestE2EUnauthenticatedRequiresRealLogin`. Exit code `0`; verifies `status`, `run`, `stop`, `login`, and zero-flag `pick` never fake `[PREVIEW]` and direct users to `SIGN IN` / `SIGN IN SETUP`.

## Gotchas

- `doctor` exits `0` even when checks report `WARN` or `FAIL`, so assert on row statuses and `FIX:` text rather than exit code.
