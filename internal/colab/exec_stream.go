// exec_stream.go streams remote command NDJSON output and delivers process-group signals.
package colab

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Run executes req on the remote runtime, streaming stdout/stderr/gpu telemetry until completion.
func (a *ExecAgent) Run(ctx context.Context, req ExecRequest, stdout, stderr io.Writer, onGPU func(GPUStat)) (int, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return 1, err
	}
	httpReq, err := a.newRequest(ctx, http.MethodPost, "/exec", bytes.NewReader(body))
	if err != nil {
		return 1, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	streamClient := &http.Client{Transport: a.httpClient().Transport}
	resp, err := streamClient.Do(httpReq)
	if err != nil {
		return 1, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return 1, fmt.Errorf("remote exec HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	return scanExecStream(resp.Body, stdout, stderr, onGPU)
}

// Kill delivers sig (INT, TERM, or KILL) to the running remote process group id.
func (a *ExecAgent) Kill(ctx context.Context, jobID, sig string) error {
	path := fmt.Sprintf("/kill?id=%s&sig=%s", url.QueryEscape(jobID), url.QueryEscape(sig))
	req, err := a.newRequest(ctx, http.MethodPost, path, http.NoBody)
	if err != nil {
		return err
	}
	resp, err := a.httpClient().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("kill HTTP %d", resp.StatusCode)
	}
	return nil
}

func scanExecStream(r io.Reader, stdout, stderr io.Writer, onGPU func(GPUStat)) (int, error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 4096), 1<<20)
	exitCode := -1
	for sc.Scan() {
		var ev struct {
			Stream string   `json:"stream"`
			Data   string   `json:"data"`
			GPU    *GPUStat `json:"gpu"`
			Exit   *int     `json:"exit"`
		}
		if json.Unmarshal(sc.Bytes(), &ev) != nil {
			continue
		}
		switch {
		case ev.Stream == "stdout" && stdout != nil:
			_, _ = io.WriteString(stdout, ev.Data)
		case ev.Stream == "stderr" && stderr != nil:
			_, _ = io.WriteString(stderr, ev.Data)
		case ev.GPU != nil && onGPU != nil:
			onGPU(*ev.GPU)
		case ev.Exit != nil:
			exitCode = *ev.Exit
		}
	}
	if err := sc.Err(); err != nil {
		return 1, err
	}
	if exitCode < 0 {
		return 1, errors.New("remote exec stream ended before reporting exit code")
	}
	return exitCode, nil
}

func (a *ExecAgent) newRequest(ctx context.Context, method, relPath string, body io.Reader) (*http.Request, error) {
	a.mu.RLock()
	base, proxyTok := a.BaseURL, a.ProxyToken
	a.mu.RUnlock()
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(base, "/")+relPath, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Colab-Client-Agent", "colab-cli")
	if proxyTok != "" {
		req.Header.Set("X-Colab-Runtime-Proxy-Token", proxyTok)
	}
	if a.Token != "" {
		req.Header.Set("X-Colabgpu-Token", a.Token)
	}
	return req, nil
}

func (a *ExecAgent) httpClient() *http.Client {
	if a.HTTP != nil {
		return a.HTTP
	}
	return &http.Client{Timeout: 30 * time.Second, Transport: envTransport()}
}

func clientOrDefault(cl *Client) *http.Client {
	if cl != nil && cl.HTTP != nil {
		return cl.HTTP
	}
	return &http.Client{Timeout: 15 * time.Second, Transport: envTransport()}
}

func fetchOptionalPortConn(ctx context.Context, cl *Client, rt Runtime, port int) (ConnectionInfo, error) {
	if cl == nil || cl.Token == "" {
		return ConnectionInfo{}, errors.New("no client token")
	}
	return cl.FetchPortProxyToken(ctx, rt, port)
}
