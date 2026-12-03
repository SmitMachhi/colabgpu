---
name: verify-colabllm
description: "Verify the colabllm CLI end-to-end as a real user via its built binary, isolated APPDATA/cache state, and scripted evidence capture. Use after UI, CLI, matching, or runtime changes."
---

# Verify `colabllm`

Drive the compiled `colabllm.exe` CLI in an isolated temporary workspace and capture reproducible evidence before shipping changes. Read [features/README.md](features/README.md) first, then follow the matching feature recipe.

## Launch

Build an isolated binary and empty config directory under `%TEMP%\colabllm-verify-<RunId>`:

```powershell
powershell -ExecutionPolicy Bypass -File .cursor\skills\verify-colabllm\scripts\drive.ps1 -Action launch -RunId verify1
```

Ready when stdout prints `READY  RunId=verify1  Bin=...  Version=colabllm v0.1.0`. Each `RunId` gets its own binary and `APPDATA`, so concurrent runs do not share caches.

## Doctor

Check that the built binary runs cleanly and inspect environment prerequisites (`COLAB CLI`, `ACCOUNT`, `SSH`, `PORT 18100`):

```powershell
powershell -ExecutionPolicy Bypass -File .cursor\skills\verify-colabllm\scripts\drive.ps1 -Action doctor -RunId verify1
```

## Drive

Execute literal CLI journeys through `drive.ps1 -Action run`, passing stdin for interactive flows (`pick`) and naming each proof file:

```powershell
powershell -ExecutionPolicy Bypass -File .cursor\skills\verify-colabllm\scripts\drive.ps1 -Action run -RunId verify1 -CmdLine "pick --gpu T4,L4,A100,G4 --cu 200 --plain" -Stdin "1`n" -EvidenceName pick-select
```

See [features/README.md](features/README.md) for all 5 feature recipes: [pick.md](features/pick.md), [status.md](features/status.md), [run-stop.md](features/run-stop.md), [login-doctor.md](features/login-doctor.md), and [snippet.md](features/snippet.md).

## Evidence

- Every `-Action run` and `-Action doctor` writes `<repo>\.verify-evidence\<RunId>\<EvidenceName>.txt` containing timestamp, literal command, exit code, stdout, and stderr.
- Verify the real compiled binary path; use `--dry-run` / `--gpu` when verifying without a live paid Google Colab session, and confirm `dry-run` makes zero live VM calls (proven in `cmd/colabllm/e2e_test.go`).
- Do not report a live `colab` cloud run as verified unless executed with an authenticated paid Colab CLI in a supported environment (macOS, Linux, or Windows WSL).

## Cleanup

Always remove only scratch binary/config state after a pass or failure; proof artifacts remain under `.verify-evidence\<RunId>\`:

```powershell
powershell -ExecutionPolicy Bypass -File .cursor\skills\verify-colabllm\scripts\drive.ps1 -Action cleanup -RunId verify1
```

## Helpers

- Harness script: [scripts/drive.ps1](scripts/drive.ps1) (`-Action launch|doctor|run|cleanup`).
- Automated subprocess E2E suite (with fake `colab.exe` / `ssh.exe` covering side-effect logs, probe caching, 0-CU blocking, fallback, and `colab stop` teardown): `go test -count=1 -v ./cmd/colabllm`.
- Use `/maintain-verification-skill` to keep the feature map in sync as commands or flags change.
