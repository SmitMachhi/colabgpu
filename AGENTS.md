# AGENTS.md

## Rules

- This codebase is yours: what it's for and how it's built are your call, and you'll keep building on it.
- Follow /stb-principles and skill-issues.md when writing code and designing systems.
- Zero external dependencies: `go.mod` must have zero `require` lines (Go stdlib only).
- No implicit state machines in code.
- Keep source files under 200 lines and functions under 50 lines.
- Verify every change with `go vet ./...`, `go test ./...`, and `go build -o colabllm.exe ./cmd/colabllm`.
- Commit each verified change. Stage only the changed files.
- Use lowercase commit messages of six words or fewer, with no trailers.
- Never push or merge `master` without explicit permission.
