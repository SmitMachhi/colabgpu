// gcp_project.go discovers/creates a GCP project and enables colaboratory.googleapis.com via REST.
package auth

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const (
	defaultCRMBaseURL = "https://cloudresourcemanager.googleapis.com"
	defaultSUBaseURL  = "https://serviceusage.googleapis.com"
)

func ensureQuotaProjectREST(ctx context.Context, client *http.Client, token, crmBase, suBase string) (string, error) {
	if crmBase == "" {
		crmBase = defaultCRMBaseURL
	}
	if suBase == "" {
		suBase = defaultSUBaseURL
	}
	crmBase, suBase = strings.TrimRight(crmBase, "/"), strings.TrimRight(suBase, "/")
	projID, err := listActiveProjectREST(ctx, client, token, crmBase)
	if err != nil {
		return "", err
	}
	if projID == "" {
		if projID, err = createGCPProjectREST(ctx, client, token, crmBase); err != nil {
			return "", err
		}
	}
	if err := enableColabAPIREST(ctx, client, token, suBase, projID); err != nil {
		return projID, err
	}
	return projID, nil
}

func listActiveProjectREST(ctx context.Context, client *http.Client, token, crmBase string) (string, error) {
	raw, code, err := doGCPJSON(ctx, client, http.MethodGet, crmBase+"/v1/projects?filter=lifecycleState:ACTIVE", token, "", nil)
	if err != nil || code >= 400 {
		return "", fmt.Errorf("list GCP projects (HTTP %d): %v", code, err)
	}
	var res struct {
		Projects []struct {
			ProjectID string `json:"projectId"`
			Name      string `json:"name"`
		} `json:"projects"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return "", err
	}
	first := ""
	for _, p := range res.Projects {
		if p.ProjectID == "" {
			continue
		}
		if strings.HasPrefix(p.ProjectID, "colabgpu-") || p.Name == "colabgpu" {
			return p.ProjectID, nil
		}
		if first == "" {
			first = p.ProjectID
		}
	}
	return first, nil
}

func createGCPProjectREST(ctx context.Context, client *http.Client, token, crmBase string) (string, error) {
	var b [3]byte
	_, _ = rand.Read(b[:])
	projID := "colabgpu-" + hex.EncodeToString(b[:])
	raw, code, err := doGCPJSON(ctx, client, http.MethodPost, crmBase+"/v1/projects", token, "", map[string]string{
		"projectId": projID,
		"name":      "colabgpu",
	})
	if err != nil || code >= 400 {
		return "", fmt.Errorf("create GCP project %s (HTTP %d): %s %v", projID, code, string(raw), err)
	}
	var op struct {
		Name string `json:"name"`
		Done bool   `json:"done"`
	}
	if json.Unmarshal(raw, &op) == nil && op.Name != "" && !op.Done {
		deadline := time.Now().Add(15 * time.Second)
		for time.Now().Before(deadline) {
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-time.After(time.Second):
			}
			r2, c2, e2 := doGCPJSON(ctx, client, http.MethodGet, crmBase+"/v1/"+strings.TrimLeft(op.Name, "/"), token, "", nil)
			if e2 == nil && c2 < 400 && json.Unmarshal(r2, &op) == nil && op.Done {
				break
			}
		}
	}
	return projID, nil
}

func enableColabAPIREST(ctx context.Context, client *http.Client, token, suBase, projID string) error {
	endpoint := fmt.Sprintf("%s/v1/projects/%s/services/colaboratory.googleapis.com:enable", suBase, projID)
	raw, code, err := doGCPJSON(ctx, client, http.MethodPost, endpoint, token, projID, map[string]any{})
	if err != nil || code >= 400 {
		return fmt.Errorf("enable Colab API on %s (HTTP %d): %s %v", projID, code, string(raw), err)
	}
	return nil
}

func doGCPJSON(ctx context.Context, client *http.Client, method, urlStr, token, quotaProj string, body any) ([]byte, int, error) {
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, 0, err
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, urlStr, rdr)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if quotaProj != "" {
		req.Header.Set("x-goog-user-project", quotaProj)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return raw, resp.StatusCode, err
}
