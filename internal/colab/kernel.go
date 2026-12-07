// kernel.go provides Jupyter kernel fallback launching, log tailing, and /v1/models probing.
package colab

import (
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

func startViaKernel(ctx context.Context, client *http.Client, conn ConnectionInfo, shellCmd string) error {
	base := strings.TrimRight(strings.TrimSpace(conn.URL), "/")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/kernels?authuser=0", strings.NewReader(`{"name":"python3"}`))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Colab-Client-Agent", "colab-cli")
	if conn.Token != "" {
		req.Header.Set("X-Colab-Runtime-Proxy-Token", conn.Token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("create kernel: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("POST /api/kernels HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var k struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(raw, &k); err != nil || k.ID == "" {
		return fmt.Errorf("decode kernel id from %q", string(raw))
	}
	py := fmt.Sprintf("import subprocess; subprocess.Popen(['nohup','sh','-c',%q], start_new_session=True)", shellCmd)
	msg, _ := json.Marshal(map[string]any{
		"header":        map[string]any{"msg_id": newUUID(), "username": "colabgpu", "session": newUUID(), "msg_type": "execute_request", "version": "5.3"},
		"parent_header": map[string]any{},
		"metadata":      map[string]any{},
		"content":       map[string]any{"code": py, "silent": true, "store_history": false, "user_expressions": map[string]any{}, "allow_stdin": false},
		"channel":       "shell",
	})
	return sendWSFrame(ctx, conn, "/api/kernels/"+url.PathEscape(k.ID)+"/channels", msg)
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

func probeModelsOK(ctx context.Context, client *http.Client, readyURL, token, wantModel string) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, readyURL, nil)
	if err != nil {
		return false
	}
	req.Header.Set("X-Colab-Client-Agent", "colab-cli")
	if token != "" {
		req.Header.Set("X-Colab-Runtime-Proxy-Token", token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return false
	}
	want := strings.TrimSpace(wantModel)
	if want == "" {
		return true
	}
	wantBase := want
	if i := strings.Index(wantBase, ":"); i > 0 {
		wantBase = wantBase[:i]
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	if err != nil {
		return false
	}
	var out struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if json.Unmarshal(raw, &out) != nil {
		return false
	}
	for _, m := range out.Data {
		if strings.EqualFold(m.ID, want) || strings.EqualFold(m.ID, wantBase) {
			return true
		}
	}
	return false
}

func tailRemoteLog(ctx context.Context, client *http.Client, conn ConnectionInfo, printed int, progress io.Writer, onEvent func(BootEvent)) (int, error) {
	txt := readRemoteContents(ctx, client, conn, "/api/contents/tmp/colabgpu.log?content=1&authuser=0")
	if txt == "" {
		txt = readRemoteContents(ctx, client, conn, "/api/contents/.colabgpu.log?content=1&authuser=0")
	}
	if txt == "" {
		return printed, nil
	}
	lines := strings.Split(strings.TrimRight(txt, "\n"), "\n")
	for i := printed; i < len(lines); i++ {
		if ev, ok := ParseProgressLine(lines[i]); ok {
			if onEvent != nil {
				onEvent(ev)
			} else if progress != nil {
				if msg := FormatEventLine(ev); msg != "" {
					fmt.Fprintln(progress, "  "+msg)
				}
			}
		} else if progress != nil && strings.Contains(lines[i], "[colabgpu]") {
			fmt.Fprintln(progress, "  "+lines[i])
		}
		if strings.Contains(lines[i], "COLABGPU_FATAL:") || (strings.HasPrefix(lines[i], "COLABGPU_EXIT:") && lines[i] != "COLABGPU_EXIT:0") {
			return len(lines), fmt.Errorf("remote boot failed: %s", cleanBootError(lines))
		}
	}
	return len(lines), nil
}

func cleanBootError(lines []string) string {
	var clean []string
	for _, l := range lines {
		if s := strings.TrimSpace(l); s != "" && !strings.HasPrefix(s, "[colabgpu:progress]") && !strings.HasPrefix(s, "COLABGPU_EXIT:") {
			clean = append(clean, strings.TrimPrefix(s, "COLABGPU_FATAL: "))
		}
	}
	if len(clean) == 0 {
		return "remote process exited with error"
	}
	return strings.Join(clean[max(0, len(clean)-10):], "\n")
}

func readRemoteContents(ctx context.Context, client *http.Client, conn ConnectionInfo, relPath string) string {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(conn.URL, "/")+relPath, nil)
	if err != nil {
		return ""
	}
	req.Header.Set("X-Colab-Client-Agent", "colab-cli")
	if conn.Token != "" {
		req.Header.Set("X-Colab-Runtime-Proxy-Token", conn.Token)
	}
	resp, err := client.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		if resp != nil {
			resp.Body.Close()
		}
		return ""
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return ""
	}
	var obj struct {
		Content string `json:"content"`
	}
	if json.Unmarshal(raw, &obj) != nil {
		return ""
	}
	return obj.Content
}
