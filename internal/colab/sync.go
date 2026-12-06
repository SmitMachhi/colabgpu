// sync.go transfers workspace directories and artifact outputs via the remote exec agent.
package colab

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
)

// SyncDir packs localDir to a temp archive and uploads it to remoteDir with an exact Content-Length.
func (a *ExecAgent) SyncDir(ctx context.Context, localDir, remoteDir string) (int, error) {
	tmp, err := os.CreateTemp("", "colabgpu-sync-*.tar.gz")
	if err != nil {
		return 0, err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	count, err := PackDirTarGz(localDir, tmp)
	if err != nil {
		_ = tmp.Close()
		return 0, err
	}
	size, err := tmp.Seek(0, io.SeekEnd)
	if err == nil {
		_, err = tmp.Seek(0, io.SeekStart)
	}
	if err != nil {
		_ = tmp.Close()
		return 0, err
	}
	req, err := a.newRequest(ctx, http.MethodPut, "/sync?dir="+url.QueryEscape(remoteDir), tmp)
	if err != nil {
		_ = tmp.Close()
		return 0, err
	}
	req.ContentLength = size
	req.Header.Set("Content-Type", "application/gzip")
	streamClient := &http.Client{Transport: a.httpClient().Transport}
	resp, err := streamClient.Do(req)
	_ = tmp.Close()
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return 0, fmt.Errorf("sync HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	return count, nil
}

// PullPath downloads remotePath (or only files newer than remote sinceSec) into localDst.
func (a *ExecAgent) PullPath(ctx context.Context, remotePath, localDst string, sinceSec float64) (int, float64, error) {
	rel := "/pull?path=" + url.QueryEscape(remotePath)
	if sinceSec > 0 {
		rel += fmt.Sprintf("&since=%.3f", sinceSec)
	}
	req, err := a.newRequest(ctx, http.MethodGet, rel, nil)
	if err != nil {
		return 0, sinceSec, err
	}
	streamClient := &http.Client{Transport: a.httpClient().Transport}
	resp, err := streamClient.Do(req)
	if err != nil {
		return 0, sinceSec, err
	}
	defer resp.Body.Close()
	nextSince := sinceSec
	if rawNow := strings.TrimSpace(resp.Header.Get("X-Colabgpu-Now")); rawNow != "" {
		if v, perr := strconv.ParseFloat(rawNow, 64); perr == nil && v > 0 {
			nextSince = v
		}
	}
	if resp.StatusCode == http.StatusNoContent {
		return 0, nextSince, nil
	}
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return 0, sinceSec, fmt.Errorf("pull %s HTTP %d: %s", remotePath, resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	n, err := UnpackTarGz(resp.Body, localDst)
	return n, nextSince, err
}
