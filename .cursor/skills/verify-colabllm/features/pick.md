# Interactive picker (`colabllm` / `pick`)

Lets a user inspect ranked best-to-worst models matching their GPUs with estimated decode speed (`~tok/s`) and remaining hours, pick a number, and launch immediately.

## Sub-features

- `pick-ranked` lists `01`..`10` models ranked Best -> Worst with `GPU`, `SIZE`, `EST SPEED` (`~tok/s`), and `HOURS`.
- `pick-select` accepts `1` (or `Enter`) and advances directly to the launch plan (`[DRY RUN]` in preview mode).
- `pick-quit` accepts `q` (or EOF) and exits cleanly with exit code `0` and zero VM launches.
- `pick-non-tty-default` ensures running `colabllm` with no args on closed/non-TTY stdin prints Help rather than auto-launching a GPU.

## How to get to it (user POV)

- Run bare `colabllm` in an interactive terminal.
- Run `colabllm pick` (or offline `colabllm pick --gpu T4,L4,A100,G4 --cu 200`).

## Driving it with drive.ps1

Preconditions:

- Isolated binary built (`drive.ps1 -Action launch -RunId pick1`).

- **Ranked select 1.** Run `drive.ps1 -Action run -RunId pick1 -CmdLine "pick --gpu T4,L4,A100,G4 --cu 200 --plain" -Stdin "1`n" -EvidenceName pick-select`. Exit code `0`; stdout contains `[PREVIEW]`, `PICK A MODEL (BEST -> WORST FOR YOUR GPUS)`, numbered row `01`, `tok/s`, `Pick [1-`, and `COLABLLM · RUN` `[DRY RUN]`.
- **Quit cleanly.** Run `drive.ps1 -Action run -RunId pick1 -CmdLine "pick --gpu T4 --cu 100 --plain" -Stdin "q`n" -EvidenceName pick-quit`. Exit code `0`; stdout contains `Pick [1-` and does NOT contain `[DRY RUN]`.
- **Closed stdin safety.** Run `drive.ps1 -Action run -RunId pick1 -CmdLine "pick --gpu T4 --cu 100 --plain" -Stdin "" -EvidenceName pick-eof`. Exit code `0`; does NOT contain `[DRY RUN]` even without `q`.
- **Non-TTY bare command.** Run `drive.ps1 -Action run -RunId pick1 -CmdLine "" -Stdin "" -EvidenceName bare-help`. Exit code `0`; prints `COLABLLM v0.1.0` help screen instead of prompting.

## Gotchas

- Sending bare `""` EOF to `pick` must exit safely without selecting `1`, whereas sending `"`n"` simulates pressing Enter.
- On offline preview hosts behind a TLS proxy, `Showing built-in models (Hugging Face unavailable).` appears as a clean fallback note.
