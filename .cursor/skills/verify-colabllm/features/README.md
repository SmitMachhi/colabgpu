# `colabllm` verification map

Maintained feature index for verifying user-facing CLI journeys in `colabllm`. Read this index first, launch an isolated run via `scripts/drive.ps1`, and follow each feature recipe.

## Baseline preconditions

- Launch with a unique `RunId` (`drive.ps1 -Action launch -RunId <id>`), giving an isolated `colabllm.exe` and empty `APPDATA`.
- Run `drive.ps1 -Action doctor -RunId <id>` before feature checks to verify build version and host tooling.
- Never reuse a user's real `%APPDATA%\colabllm` directory during automated verification.

## Driving conventions

- Run every CLI journey through `drive.ps1 -Action run -RunId <id> ... -EvidenceName <name>`.
- Treat flags and quoted arguments literally (`--plain` or `NO_COLOR=1` is set by the harness for clean log assertions).
- Clean up scratch state with `drive.ps1 -Action cleanup -RunId <id>` after completion or failure; evidence stays in `.verify-evidence\<RunId>\`.

## Proof and skip reporting

- Proof includes the exact command, exit code, full stdout/stderr, and any cache file side effect.
- Offline `--gpu` / `--dry-run` paths must be explicitly labeled as offline/dry-run proofs, never substituted for live cloud GPU allocation.
- If `colab` CLI or a live paid Google AI account is absent on the host, record live steps as blocked by precondition rather than weakening assertions.

## Features

- [Interactive picker (`colabllm` / `pick`)](./pick.md) covers ranked Best -> Worst models, `~tok/s`, `HOURS`, `Enter`/`1` selection, and `q` cancellation.
- [Status & GPU discovery (`status`)](./status.md) covers offline preview, clamped CU, unknown GPUs, `--all`, and `--hf` discovery.
- [Run & Stop (`run` / `stop`)](./run-stop.md) covers `--dry-run` launch plans, paid-CU guardrails, GPU fallback, and `colab stop` teardown.
- [Login & Setup check (`login` / `doctor`)](./login-doctor.md) covers missing-CLI guidance, unauthenticated prompts, and 4-row diagnostics.
- [Tool setup snippets (`snippet`)](./snippet.md) covers PowerShell vs shell output and Claude Code, Codex, and OpenCode targets.
