// exec_stream.go streams remote command NDJSON output with idle-read detection and auto-reattach.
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

const defaultExecStreamIdle = 90 * time.Second

// Run executes req on the remote runtime, reattaching across transient network drops or token expiry.
func (a *ExecAgent) Run(ctx context.Context, req ExecRequest, stdout, stderr io.Writer, onGPU func(GPUStat)) (int, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return 1, err
	}
	var lastSeq int64
	rc, done, _, err := a.streamEndpoint(ctx, http.MethodPost, "/exec", body, &lastSeq, stdout, stderr, onGPU)
	if !done && isAuthExecErr(err) && ctx.Err() == nil {
		rctx, rcancel := context.WithTimeout(ctx, 15*time.Second)
		a.Refresh(rctx, a.Client, a.Runtime, a.Port)
		rcancel()
		rc, done, _, err = a.streamEndpoint(ctx, http.MethodPost, "/exec", body, &lastSeq, stdout, stderr, onGPU)
	}
	if done || ctx.Err() != nil || strings.TrimSpace(req.ID) == "" || isPermanentExecErr(err) || isAuthExecErr(err) {
		return rc, err
	}
	return a.reattachLoop(ctx, req.ID, &lastSeq, err, stdout, stderr, onGPU)
}

func (a *ExecAgent) reattachLoop(ctx context.Context, jobID string, lastSeq *int64, lastErr error, stdout, stderr io.Writer, onGPU func(GPUStat)) (int, error) {
	const maxFails = 12
	for fails := 0; fails < maxFails && ctx.Err() == nil; {
		if !waitAttachBackoff(ctx, a.streamIdle(), fails) {
			return 1, ctx.Err()
		}
		rctx, rcancel := context.WithTimeout(ctx, 15*time.Second)
		a.Refresh(rctx, a.Client, a.Runtime, a.Port)
		rcancel()
		path := fmt.Sprintf("/attach?id=%s&after=%d", url.QueryEscape(jobID), *lastSeq)
		rc, done, sawData, err := a.streamEndpoint(ctx, http.MethodGet, path, nil, lastSeq, stdout, stderr, onGPU)
		if done {
			return rc, nil
		}
		lastErr = err
		if isAttachNotFound(err) || a.runtimeGone(ctx) {
			return 1, err
		}
		if sawData {
			fails = 0
		} else {
			fails++
		}
	}
	if ctx.Err() != nil {
		return 1, ctx.Err()
	}
	return 1, lastErr
}

func (a *ExecAgent) streamEndpoint(ctx context.Context, method, relPath string, body []byte, lastSeq *int64, stdout, stderr io.Writer, onGPU func(GPUStat)) (int, bool, bool, error) {
	var rdr io.Reader
	if body != nil {
		rdr = bytes.NewReader(body)
	}
	httpReq, err := a.newRequest(ctx, method, relPath, rdr)
	if err != nil {
		return 1, false, false, err
	}
	if body != nil {
		httpReq.Header.Set("Content-Type", "application/json")
	}
	streamClient := &http.Client{Transport: a.httpClient().Transport}
	resp, err := streamClient.Do(httpReq)
	if err != nil {
		return 1, false, false, err
	}
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		resp.Body.Close()
		return 1, false, false, &execHTTPError{status: resp.StatusCode, body: strings.TrimSpace(string(raw))}
	}
	watched := newIdleReadCloser(resp.Body, a.streamIdle())
	defer watched.Close()
	rc, sawData, err := scanExecStream(watched, lastSeq, stdout, stderr, onGPU)
	return rc, err == nil, sawData, err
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

func scanExecStream(r io.Reader, lastSeq *int64, stdout, stderr io.Writer, onGPU func(GPUStat)) (int, bool, error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 4096), 1<<20)
	exitCode, sawData := -1, false
	for sc.Scan() {
		var ev struct {
			Seq    int64    `json:"seq"`
			Stream string   `json:"stream"`
			Data   string   `json:"data"`
			GPU    *GPUStat `json:"gpu"`
			Ping   int      `json:"ping"`
			Exit   *int     `json:"exit"`
		}
		if json.Unmarshal(sc.Bytes(), &ev) != nil {
			continue
		}
		sawData = true
		if ev.Seq > *lastSeq {
			*lastSeq = ev.Seq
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
		return 1, sawData, err
	}
	if exitCode < 0 {
		return 1, sawData, errors.New("remote exec stream ended before reporting exit code")
	}
	return exitCode, sawData, nil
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
