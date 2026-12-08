// diag.go renders Rust-style diagnostics for humans and structured JSON recovery plans for agents.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"

	"github.com/SmitMachhi/colabgpu/internal/auth"
)

type Diagnostic struct {
	Code        string `json:"error_code"`
	Category    string `json:"category"`
	Message     string `json:"message"`
	Location    string `json:"location,omitempty"`
	Cause       string `json:"cause,omitempty"`
	Note        string `json:"note,omitempty"`
	Help        string `json:"help,omitempty"`
	NextCommand string `json:"next_command,omitempty"`
	Retryable   bool   `json:"retryable"`
	ExitCode    int    `json:"exit_code"`
}

var (
	missingKeyRe  = regexp.MustCompile(`key not found in model:\s*([^\r\n]+)`)
	modelPathRe   = regexp.MustCompile(`failed to load model,\s*'([^']+)'`)
	unknownArchRe = regexp.MustCompile(`unknown model architecture:\s*'([^']+)'`)
)

func wantsDiagJSON(args []string) bool {
	if os.Getenv("COLABGPU_DIAG_JSON") == "1" || os.Getenv("COLABLLM_DIAG_JSON") == "1" {
		return true
	}
	for _, a := range args {
		if a == "--json" {
			return true
		}
	}
	return false
}

func diagnoseError(err error, args []string) Diagnostic {
	raw, low := err.Error(), strings.ToLower(err.Error())
	repo, code := extractRepoArg(args), 1
	var ex exitError
	if errors.As(err, &ex) && ex.code > 0 {
		code = ex.code
	}
	var noOAuth *auth.NoOAuthConfigError
	switch {
	case errors.As(err, &noOAuth) || errors.Is(err, auth.ErrNotAuthenticated) || strings.Contains(low, "not signed in") || strings.Contains(low, "gcloud") || strings.Contains(low, "application-default"):
		help := "run `colabgpu login` once and approve OAuth access"
		nextCmd := "colabgpu login"
		if noOAuth != nil {
			help, nextCmd = "install gcloud or save oauth.json, then run `colabgpu login`", ""
		}
		return Diagnostic{
			Code: "E0101", Category: "auth_required", ExitCode: 2, Retryable: false,
			Message: "not signed in to Google Colab", Cause: raw,
			Help: help, NextCommand: nextCmd,
		}
	case code == 3 || strings.Contains(low, "paid google ai pro"):
		return Diagnostic{
			Code: "E0202", Category: "tier_blocked", ExitCode: 3, Retryable: false,
			Message: "paid Google Colab Pro subscription required", Cause: raw,
			Help: "upgrade the signed-in Google account to Colab Pro or Pro+",
		}
	case errors.Is(err, errGPUBusy) || strings.Contains(low, "at capacity") || strings.Contains(low, "resource_exhausted"):
		nextCmd := serveCmd(repo, "-g auto --serve --json")
		if len(args) > 0 && (args[0] == "exec" || args[0] == "shell") {
			nextCmd = "colabgpu " + args[0] + " -g auto"
		}
		return Diagnostic{
			Code: "E0201", Category: "gpu_capacity", ExitCode: 4, Retryable: true,
			Message: "requested Colab GPU is at capacity", Cause: raw,
			Help:        "retry with `-g auto` or pass `--wait` to retry every 30s until a GPU opens",
			NextCommand: nextCmd,
		}
	case strings.Contains(low, "gated") || strings.Contains(low, "hf_token") || (strings.Contains(low, "huggingface") && (strings.Contains(low, "401") || strings.Contains(low, "403"))):
		return Diagnostic{
			Code: "E0301", Category: "hf_gated", ExitCode: 1, Retryable: false,
			Message: "Hugging Face repo requires access token", Cause: raw,
			Help: "accept the model license on huggingface.co and set HF_TOKEN",
		}
	default:
		return classifyRuntimeFailure(raw, low, repo, code)
	}
}

func classifyRuntimeFailure(raw, low, repo string, code int) Diagnostic {
	if m := unknownArchRe.FindStringSubmatch(raw); len(m) == 2 || strings.Contains(low, "unknown model architecture") {
		arch := "this architecture"
		if len(m) == 2 {
			arch = m[1]
		}
		return Diagnostic{
			Code: "E0303", Category: "unsupported_arch", ExitCode: code, Retryable: true,
			Message: fmt.Sprintf("installed llama.cpp does not support `%s` yet", arch),
			Cause:   raw, Note: "Colab runtime cached an older llama.cpp binary or model uses an unreleased arch",
			Help:        "pick a supported model via `colabgpu status --json` or reset VM cache with `colabgpu stop`",
			NextCommand: "colabgpu status --json",
		}
	}
	if strings.Contains(low, "key not found in model") || strings.Contains(low, "failed to load model") || strings.Contains(low, "not a runnable llm gguf") {
		loc, cause := firstSubmatch(modelPathRe, raw), firstSubmatch(missingKeyRe, raw)
		if cause != "" {
			cause = "missing GGUF key `" + cause + "`"
		} else {
			cause = "selected .gguf is likely a LoRA/adapter/auxiliary file, not standalone model weights"
		}
		return Diagnostic{
			Code: "E0302", Category: "invalid_gguf", ExitCode: code, Retryable: true,
			Message: "GGUF file is not a standalone LLM weight file", Location: loc, Cause: cause,
			Help:        "pin an explicit model quant like `:Q4_K_M` or update colabgpu",
			NextCommand: serveCmd(repo+":Q4_K_M", "-g auto --serve --json"),
		}
	}
	if strings.Contains(low, "exceeds vm limits") || strings.Contains(low, "exceeds vm disk") || strings.Contains(low, "exceeds vram") || strings.Contains(low, "out of memory") || strings.Contains(low, "cudamalloc") {
		return Diagnostic{
			Code: "E0304", Category: "oom_or_disk", ExitCode: code, Retryable: true,
			Message: "model exceeds GPU VRAM or Colab VM memory/disk", Cause: raw,
			Help:        "pin a smaller quant (`:Q3_K_M` or `:IQ2_XS`) or target `-g rtx6000`",
			NextCommand: serveCmd(repo+":Q3_K_M", "-g auto --serve --json"),
		}
	}
	return Diagnostic{
		Code: "E0401", Category: "runtime_error", ExitCode: code, Retryable: true,
		Message: firstLine(raw), Cause: raw,
		Help: "clean up active leases with `colabgpu stop` and retry", NextCommand: "colabgpu stop",
	}
}

func writeDiagnostic(w io.Writer, d Diagnostic, asJSON bool) {
	if asJSON {
		_ = json.NewEncoder(w).Encode(d)
		return
	}
	fmt.Fprintf(w, "\x1b[31merror[%s]\x1b[0m: %s\n", d.Code, d.Message)
	if d.Location != "" {
		fmt.Fprintf(w, "  --> %s\n", d.Location)
	}
	if d.Cause != "" && d.Cause != d.Message {
		fmt.Fprintf(w, "   | cause: %s\n", d.Cause)
	}
	if d.Note != "" {
		fmt.Fprintf(w, "   = note:  %s\n", d.Note)
	}
	if d.Help != "" {
		fmt.Fprintf(w, "   = help:  %s\n", d.Help)
	}
	if d.NextCommand != "" {
		fmt.Fprintf(w, "   = fix:   %s\n", d.NextCommand)
	}
}

func extractRepoArg(args []string) string {
	for _, a := range args {
		if strings.Contains(a, "/") && !strings.HasPrefix(a, "-") {
			base, _, _ := strings.Cut(strings.TrimSpace(a), ":")
			return base
		}
	}
	return "<hf-repo>"
}

func serveCmd(repo, flags string) string {
	if strings.HasPrefix(repo, ":") {
		repo = "<hf-repo>" + repo
	}
	return "colabgpu " + repo + " " + flags
}

func firstSubmatch(re *regexp.Regexp, s string) string {
	if m := re.FindStringSubmatch(s); len(m) >= 2 {
		return strings.TrimSpace(m[1])
	}
	return ""
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	if strings.TrimSpace(line) == "" {
		return "command failed"
	}
	return line
}
