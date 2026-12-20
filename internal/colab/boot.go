// boot.go builds remote runner commands and boots models over Colab terminals or kernels.
package colab

import (
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

//go:embed boot_fetch.py
var bootFetchPy []byte

//go:embed boot_llama.py
var bootLlamaPy []byte

//go:embed boot_ninfer.py
var bootNinferPy []byte

type BootConfig struct {
	HTTP         *http.Client
	PortConn     ConnectionInfo
	PollInterval time.Duration
	RemotePort   int
	WantModel    string
	Progress     io.Writer
	OnEvent      func(BootEvent)
}

// BuildBootCommand resolves a Hugging Face repo ID to a loopback-only LaunchPlan Colab command.
func BuildBootCommand(modelID, hfToken string, ctxLen int) (remoteModel, cmd string) {
	id := strings.TrimSpace(modelID)
	repo, _, _ := strings.Cut(id, ":")
	p, err := NewLaunchPlan(Artifact{Repo: id, Files: []string{repo + ".gguf"}}, "", ctxLen)
	if err != nil {
		return id, ""
	}
	rm, c, _ := BuildPlanCommand(p, hfToken)
	return rm, c
}

// BuildPlanCommand serializes a LaunchPlan into a single-concatenate Python command with zero shell quoting bugs.
func BuildPlanCommand(p LaunchPlan, hfToken string) (remoteModel, cmd string, err error) {
	src, err := bootSource(p)
	if err != nil {
		return "", "", err
	}
	b64 := base64.StdEncoding.EncodeToString([]byte(src))
	prefix := ""
	if tok := strings.TrimSpace(hfToken); tok != "" {
		escTok := strings.ReplaceAll(tok, "'", `'"'"'`)
		prefix = fmt.Sprintf("HF_TOKEN='%s' ", escTok)
	}
	c := fmt.Sprintf("%spython3 -u -c \"import base64; exec(base64.b64decode('%s'))\"", prefix, b64)
	return p.Repo, c, nil
}

func bootSource(p LaunchPlan) (string, error) {
	var engine []byte
	switch p.Engine {
	case EngineLlama:
		engine = bootLlamaPy
	case EngineNinfer:
		engine = bootNinferPy
	default:
		return "", fmt.Errorf("launch plan: unknown engine %q", p.Engine)
	}
	rawPlan, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	lit, err := json.Marshal(string(rawPlan))
	if err != nil {
		return "", err
	}
	return string(bootFetchPy) + "\n" + string(engine) + "\nboot(" + string(lit) + ")\n", nil
}

// Bootstrap launches remoteCmd in Colab (terminal or kernel fallback) and waits for /v1/models readiness.
func Bootstrap(ctx context.Context, conn ConnectionInfo, remoteCmd string, cfg BootConfig) (bool, error) {
	client := cfg.HTTP
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second, Transport: envTransport()}
	}
	poll := cfg.PollInterval
	if poll <= 0 {
		poll = time.Second
	}
	rport := cfg.RemotePort
	if rport <= 0 {
		rport = 8000
	}
	if err := launchRemoteCommand(ctx, client, conn, remoteCmd); err != nil {
		return false, err
	}
	return waitReadyAndTail(ctx, client, conn, cfg.PortConn, rport, poll, cfg.WantModel, cfg.Progress, cfg.OnEvent)
}

func launchRemoteCommand(ctx context.Context, client *http.Client, conn ConnectionInfo, remoteCmd string) error {
	payload, err := buildStdinPayload(remoteCmd)
	if err != nil {
		return err
	}
	termName, err := createTerminal(ctx, client, conn)
	if err == nil {
		if werr := sendTerminalFrame(ctx, conn, termName, payload); werr == nil {
			return nil
		}
	}
	return startViaKernel(ctx, client, conn, WrapBootShell(remoteCmd))
}

// WrapBootShell redirects remoteCmd logs to /tmp/colabgpu.log without corrupting shell quotes.
func WrapBootShell(remoteCmd string) string {
	trimmed := strings.TrimSpace(remoteCmd)
	return fmt.Sprintf("rm -f /tmp/colabgpu.log; touch /tmp/colabgpu.log; [ -d /content ] && ln -sf /tmp/colabgpu.log /content/.colabgpu.log; (%s) >>/tmp/colabgpu.log 2>&1; echo COLABGPU_EXIT:$? >>/tmp/colabgpu.log", trimmed)
}

func buildStdinPayload(remoteCmd string) ([]byte, error) {
	b64 := base64.StdEncoding.EncodeToString([]byte(WrapBootShell(remoteCmd)))
	line := fmt.Sprintf("nohup sh -c 'printf %%s %s | base64 -d | sh' >/dev/null 2>&1 &\n", b64)
	return json.Marshal([]string{"stdin", line})
}

func createTerminal(ctx context.Context, client *http.Client, conn ConnectionInfo) (string, error) {
	base := strings.TrimRight(strings.TrimSpace(conn.URL), "/")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/terminals?authuser=0", http.NoBody)
	if err != nil {
		return "", err
	}
	setProxyHeaders(req, conn.Token)
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("create terminal: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("POST /api/terminals HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var out struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || strings.TrimSpace(out.Name) == "" {
		return "", fmt.Errorf("decode terminal name from %q", string(raw))
	}
	return out.Name, nil
}

func waitReadyAndTail(ctx context.Context, client *http.Client, conn, portConn ConnectionInfo, rport int, poll time.Duration, wantModel string, progress io.Writer, onEvent func(BootEvent)) (bool, error) {
	portURL, err := portProxyURL(conn.URL, rport)
	if err != nil {
		return false, err
	}
	subpathURL := strings.TrimRight(strings.TrimSpace(conn.URL), "/") + fmt.Sprintf("/proxy/%d", rport)
	printed := 0
	for {
		if portConn.URL != "" && probeModelsOK(ctx, client, strings.TrimRight(portConn.URL, "/")+"/v1/models", portConn.Token, wantModel) {
			return false, nil
		}
		if probeModelsOK(ctx, client, strings.TrimRight(portURL, "/")+"/v1/models", conn.Token, wantModel) {
			return false, nil
		}
		if probeModelsOK(ctx, client, subpathURL+"/v1/models", conn.Token, wantModel) {
			return true, nil
		}
		var fatal error
		printed, fatal = tailRemoteLog(ctx, client, conn, printed, progress, onEvent)
		if fatal != nil {
			return false, fatal
		}
		select {
		case <-ctx.Done():
			return false, errors.New("cancelled waiting for remote model readiness")
		case <-time.After(poll):
		}
	}
}
