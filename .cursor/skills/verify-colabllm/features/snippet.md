# Tool setup snippets (`snippet`)

Generates ready-to-paste environment variables and launch commands for Claude Code, Codex, and OpenCode, matching Windows PowerShell or POSIX shells.

## Sub-features

- `snippet-os-default` emits `$env:` variables on Windows and `export` variables on macOS/Linux.
- `snippet-shell-override` honors `--shell pwsh` and `--shell sh` even when flags come after the model name.
- `snippet-tools` supports `--tool claude`, `codex`, `opencode`, and `all`.

## How to get to it (user POV)

- Run `colabllm snippet <model> --tool claude` (or `--tool codex`, `--tool opencode`).

## Driving it with drive.ps1

Preconditions:

- Isolated binary built (`drive.ps1 -Action launch -RunId snip1`).

- **Claude Code default (Windows pwsh).** Run `drive.ps1 -Action run -RunId snip1 -CmdLine "snippet glm-5.3-flash-2.51bpw --tool claude --plain" -EvidenceName snippet-pwsh`. Exit code `0`; stdout contains `SETUP · CLAUDE CODE`, `$env:ANTHROPIC_BASE_URL="http://127.0.0.1:18100"`, and `claude`.
- **Explicit POSIX shell.** Run `drive.ps1 -Action run -RunId snip1 -CmdLine "snippet glm-5.3-flash-2.51bpw --tool claude --shell sh --plain" -EvidenceName snippet-sh`. Exit code `0`; stdout contains `export ANTHROPIC_BASE_URL=http://127.0.0.1:18100`.
- **Invalid tool error.** Run `drive.ps1 -Action run -RunId snip1 -CmdLine "snippet m --tool bogus" -EvidenceName snippet-bad`. Exit code `1`; stderr contains `unknown tool "bogus"`.

## Gotchas

- Ensure all snippets point strictly to `http://127.0.0.1:<port>` (never a public IP or `0.0.0.0`).
