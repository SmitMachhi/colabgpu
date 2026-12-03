# How code in colabllm is styled and refactored.

# Read it before you write or refactor anything here, human or model.

# Objective

Reduce source code length without golfing while preserving behavior, instant startup, and small static binary size; measure before optimizing. AGENTS.md sets the size limits: source files under 200 lines, functions under 50. Where this guide and AGENTS.md disagree, AGENTS.md wins.

# The Refactoring Algorithm

1. Inline every function that is only used once and tighten former call sites, unless the caller would pass 50 lines
2. Eliminate defensive checks on internal state. Replace impossible-state checks with direct assumptions or panic.
3. Reduce deeply nested code by merging and inverting conditionals
4. Co-optimize multi-consumer functions with their callers
5. Apply syntax and style guide as a final pass

# What step 2 does not touch

colabllm delegates Colab auth/sessions to Google's official `colab` CLI and manages paid Compute Unit sessions. These boundary checks are the product, not defense. Never remove them:

- Delegate all Google Colab auth, usage, VM lifecycle, and SSH proxy calls to official `google-colab-cli` (`colab`); never call undocumented Google URLs or hardcode OAuth secrets
- Enforce positive paid Compute Units (`Balance > 0`) before starting remote SSH/model sessions, and bind tunnels strictly to `127.0.0.1`
- HTTP response size limits (`io.LimitReader`) and request timeouts for public Hugging Face API calls
- Clean user-facing errors on bad flags, missing `colab` CLI, or unauthenticated state; never panic on user or external CLI output
- Explicit `colab stop` runtime teardown on exit or Ctrl+C so paid Compute Units never leak

# Syntax & Style (General)

- One idea, one file. Split only when a file would pass 200 lines, and split by idea, not by size.
- No implicit state machines. If code has states, name them in one typed enum and switch on it in one place.
- Soft 80-col / hard 100-col limit
- Do not one-line loops or conditionals
- Apply semantic vertical spacing between blocks sparingly
- Tests are important, and their length is not counted against source limits
- Do not add source complexity or shims just for testing
- Do not block off comments with --- or ### etc.
- Zero third-party Go modules for what stdlib or a few lines can do

# Go CLI (cmd/, internal/, go.mod)

- Keep CLI wiring in cmd/colabllm/ and self-contained packages in internal/ (colab, catalog, hf, tools, ui)
- Pass `context.Context`, config structs, `*http.Client`, and `io.Writer` explicitly; no global mutable state or `init()`
- Plain structs and functions over interfaces, wrappers, or builders with one implementation
- Define helpers close to first use; keep symbols unexported unless used across files
- Keep pure logic (hardware/model catalog, matching) free of I/O
- Few commands, few flags; every flag is a promise kept forever

# Docs & rules (AGENTS.md, skill-issues.md)

- Every line an agent reads costs tokens on every run. Cut any line that does not change how code is written.
- If gofmt, go vet, or go test can enforce a rule, enforce it there and delete the sentence.
