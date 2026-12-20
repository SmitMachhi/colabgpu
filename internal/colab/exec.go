// exec.go embeds and manages the remote Colab execution agent lifecycle.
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
	"sync"
	"time"
)

//go:embed exec_agent.py
var execAgentPy []byte

const DefaultAgentPort = 8123

type ExecAgent struct {
	BaseURL           string
	Token             string
	ProxyToken        string
	UseSubpath        bool
	Port              int
	HTTP              *http.Client
	Client            *Client
	Runtime           Runtime
	StreamIdleTimeout time.Duration
	mu                sync.RWMutex
}

type AgentHealth struct {
	OK    bool   `json:"ok"`
	UV    bool   `json:"uv"`
	Drive bool   `json:"drive"`
	CWD   string `json:"cwd"`
}

type ExecRequest struct {
	ID  string            `json:"id"`
	Cmd string            `json:"cmd"`
	CWD string            `json:"cwd,omitempty"`
	Env map[string]string `json:"env,omitempty"`
}

type GPUStat struct {
	Name        string `json:"name"`
	VRAMUsedMB  int    `json:"vram_used_mb"`
	VRAMTotalMB int    `json:"vram_total_mb"`
	Util        int    `json:"util"`
}

// NewJobID generates a unique remote execution job ID for kill/signal targeting.
func NewJobID() string { return newUUID() }

// BuildAgentCommand returns the single-line launcher for the remote Colab exec agent.
func BuildAgentCommand(port int, token string) string {
	if port <= 0 {
		port = DefaultAgentPort
	}
	b64 := base64.StdEncoding.EncodeToString(execAgentPy)
	escTok := strings.ReplaceAll(strings.TrimSpace(token), "'", `'"'"'`)
	return fmt.Sprintf("COLABGPU_AGENT_TOKEN='%s' python3 -u -c \"import base64; exec(base64.b64decode('%s'))\" %d", escTok, b64, port)
}

// ProbeExecAgent checks whether the remote exec agent is listening on the port proxy or /proxy subpath.
func ProbeExecAgent(ctx context.Context, cl *Client, rt Runtime, port int, token string) (*ExecAgent, AgentHealth, error) {
	if port <= 0 {
		port = DefaultAgentPort
	}
	hc := clientOrDefault(cl)
	if pc, err := fetchOptionalPortConn(ctx, cl, rt, port); err == nil && pc.URL != "" {
		ag := &ExecAgent{BaseURL: strings.TrimRight(pc.URL, "/"), Token: token, ProxyToken: pc.Token, Port: port, HTTP: hc, Client: cl, Runtime: rt}
		if h, err := ag.Health(ctx); err == nil && h.OK {
			return ag, h, nil
		}
	}
	sub := strings.TrimRight(strings.TrimSpace(rt.ConnectionInfo.URL), "/") + fmt.Sprintf("/proxy/%d", port)
	ag := &ExecAgent{BaseURL: sub, Token: token, ProxyToken: rt.ConnectionInfo.Token, UseSubpath: true, Port: port, HTTP: hc, Client: cl, Runtime: rt}
	h, err := ag.Health(ctx)
	if err != nil {
		return nil, AgentHealth{}, err
	}
	return ag, h, nil
}

// EnsureExecAgent reuses or starts the remote exec agent on rt and waits until /health responds.
func EnsureExecAgent(ctx context.Context, cl *Client, rt Runtime, port int, token string, progress io.Writer) (*ExecAgent, AgentHealth, error) {
	if port <= 0 {
		port = DefaultAgentPort
	}
	if ag, h, err := ProbeExecAgent(ctx, cl, rt, port, token); err == nil {
		return ag, h, nil
	}
	hc := clientOrDefault(cl)
	if err := launchRemoteCommand(ctx, hc, rt.ConnectionInfo, BuildAgentCommand(port, token)); err != nil {
		return nil, AgentHealth{}, err
	}
	deadline := time.Now().Add(45 * time.Second)
	printed := 0
	for {
		if ag, h, err := ProbeExecAgent(ctx, cl, rt, port, token); err == nil {
			return ag, h, nil
		}
		var fatal error
		printed, fatal = tailRemoteLog(ctx, hc, rt.ConnectionInfo, printed, progress, nil)
		if fatal != nil {
			return nil, AgentHealth{}, fatal
		}
		if time.Now().After(deadline) {
			return nil, AgentHealth{}, errors.New("timed out waiting for remote exec agent")
		}
		select {
		case <-ctx.Done():
			return nil, AgentHealth{}, ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// Refresh updates the runtime proxy token so long jobs can still kill or pull checkpoints after expiry.
func (a *ExecAgent) Refresh(ctx context.Context, cl *Client, rt Runtime, port int) {
	if a == nil || cl == nil || rt.Name == "" {
		return
	}
	if port <= 0 {
		port = a.Port
	}
	if !a.UseSubpath {
		if pc, err := cl.FetchPortProxyToken(ctx, rt, port); err == nil && pc.Token != "" {
			a.mu.Lock()
			a.BaseURL, a.ProxyToken = strings.TrimRight(pc.URL, "/"), pc.Token
			a.mu.Unlock()
			return
		}
		if fresh, err := cl.getRuntime(ctx, rt.Name); err == nil && fresh.ConnectionInfo.URL != "" {
			if pc, perr := cl.FetchPortProxyToken(ctx, fresh, port); perr == nil && pc.Token != "" {
				a.mu.Lock()
				a.BaseURL, a.ProxyToken, a.Runtime = strings.TrimRight(pc.URL, "/"), pc.Token, fresh
				a.mu.Unlock()
				return
			}
		}
		return
	}
	if fresh, err := cl.getRuntime(ctx, rt.Name); err == nil && fresh.ConnectionInfo.Token != "" {
		a.mu.Lock()
		a.BaseURL = strings.TrimRight(strings.TrimSpace(fresh.ConnectionInfo.URL), "/") + fmt.Sprintf("/proxy/%d", port)
		a.ProxyToken, a.Runtime = fresh.ConnectionInfo.Token, fresh
		a.mu.Unlock()
	}
}

func (a *ExecAgent) runtimeSnapshot() Runtime {
	a.mu.RLock()
	rt := a.Runtime
	a.mu.RUnlock()
	return rt
}

// Health fetches remote agent readiness, uv availability, and Google Drive mount status.
func (a *ExecAgent) Health(ctx context.Context) (AgentHealth, error) {
	req, err := a.newRequest(ctx, http.MethodGet, "/health", nil)
	if err != nil {
		return AgentHealth{}, err
	}
	resp, err := a.httpClient().Do(req)
	if err != nil {
		return AgentHealth{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return AgentHealth{}, fmt.Errorf("agent /health HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var h AgentHealth
	if err := json.NewDecoder(resp.Body).Decode(&h); err != nil {
		return AgentHealth{}, err
	}
	return h, nil
}
