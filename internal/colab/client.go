// client.go calls Google's official Colab REST API (https://colaboratory.googleapis.com/v1beta).
package colab

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const DefaultBaseURL = "https://colaboratory.googleapis.com"

type Client struct {
	BaseURL, Token, QuotaProject string
	HTTP                         *http.Client
}

// FetchAccountStatus queries subscription tier, eligible GPUs, and active runtimes.
func (c *Client) FetchAccountStatus(ctx context.Context) (AccountStatus, error) {
	subRaw, err := c.doJSON(ctx, http.MethodGet, "/v1beta/subscription", nil)
	if err != nil {
		return AccountStatus{}, err
	}
	var sub Subscription
	if err := json.Unmarshal(subRaw, &sub); err != nil {
		return AccountStatus{}, fmt.Errorf("decode subscription: %w", err)
	}
	specRaw, err := c.doJSON(ctx, http.MethodGet, "/v1beta/runtimespecs", nil)
	if err != nil {
		return AccountStatus{}, err
	}
	gpus, shapes, tpus, err := ParseRuntimeSpecs(specRaw)
	if err != nil {
		return AccountStatus{}, err
	}
	active, _ := c.ListRuntimes(ctx)
	return AccountStatus{
		Tier:           normalizeTier(sub.Tier),
		RawTier:        sub.Tier,
		EligibleGPUs:   gpus,
		GPUShapes:      shapes,
		EligibleTPUs:   tpus,
		ActiveRuntimes: active,
	}, nil
}

// GetRuntime fetches fresh runtime metadata and ConnectionInfo via GET /v1beta/{name}.
func (c *Client) GetRuntime(ctx context.Context, runtimeName string) (Runtime, error) {
	raw, err := c.doJSON(ctx, http.MethodGet, "/v1beta/"+strings.TrimPrefix(runtimeName, "/"), nil)
	if err != nil {
		return Runtime{}, err
	}
	var rt Runtime
	if err := json.Unmarshal(raw, &rt); err != nil {
		return Runtime{}, fmt.Errorf("decode runtime: %w", err)
	}
	return rt, nil
}

// ListRuntimes returns active Colab runtimes from GET /v1beta/runtimes.
func (c *Client) ListRuntimes(ctx context.Context) ([]Runtime, error) {
	raw, err := c.doJSON(ctx, http.MethodGet, "/v1beta/runtimes", nil)
	if err != nil {
		return nil, err
	}
	var resp struct {
		Runtimes []Runtime `json:"runtimes"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, fmt.Errorf("decode runtimes: %w", err)
	}
	return resp.Runtimes, nil
}

// CreateRuntime provisions a GPU runtime via POST /v1beta/runtimes and polls long-running operations.
func (c *Client) CreateRuntime(ctx context.Context, gpu string) (Runtime, error) {
	spec := RuntimeSpecKey{Variant: "VARIANT_GPU", Accelerator: strings.ToUpper(gpu), Shape: "SHAPE_STANDARD"}
	body := map[string]any{"runtime": map[string]any{"runtimeSpec": spec}, "requestId": newUUID()}
	raw, err := c.doJSON(ctx, http.MethodPost, "/v1beta/runtimes", body)
	if err != nil {
		return Runtime{}, err
	}
	return c.resolveRuntimeOrOp(ctx, raw)
}

func (c *Client) resolveRuntimeOrOp(ctx context.Context, raw []byte) (Runtime, error) {
	var op struct {
		Name     string                    `json:"name"`
		Done     bool                      `json:"done"`
		Response json.RawMessage           `json:"response"`
		Error    *struct{ Message string } `json:"error"`
	}
	if json.Unmarshal(raw, &op) == nil && (op.Done || len(op.Response) > 0 || op.Error != nil || strings.Contains(op.Name, "operations/")) {
		for !op.Done {
			select {
			case <-ctx.Done():
				return Runtime{}, ctx.Err()
			case <-time.After(2 * time.Second):
			}
			next, err := c.doJSON(ctx, http.MethodGet, "/v1beta/"+strings.TrimPrefix(op.Name, "/"), nil)
			if err != nil {
				return Runtime{}, err
			}
			if err := json.Unmarshal(next, &op); err != nil {
				return Runtime{}, fmt.Errorf("decode operation: %w", err)
			}
		}
		if op.Error != nil {
			return Runtime{}, errors.New(op.Error.Message)
		}
		raw = op.Response
	}
	var rt Runtime
	if err := json.Unmarshal(raw, &rt); err != nil {
		return Runtime{}, fmt.Errorf("decode runtime: %w", err)
	}
	return rt, nil
}

// DeleteRuntime deletes a runtime via DELETE /v1beta/{name}?allowMissing=true.
func (c *Client) DeleteRuntime(ctx context.Context, runtimeName string) error {
	_, err := c.doJSON(ctx, http.MethodDelete, "/v1beta/"+strings.TrimPrefix(runtimeName, "/")+"?allowMissing=true", nil)
	return err
}

func (c *Client) doJSON(ctx context.Context, method, path string, payload any) ([]byte, error) {
	base := strings.TrimRight(c.BaseURL, "/")
	if base == "" {
		base = DefaultBaseURL
	}
	client := c.HTTP
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	var bodyReader io.Reader
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		bodyReader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, base+path, bodyReader)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Accept", "application/json")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if qp := strings.TrimSpace(c.QuotaProject); qp != "" {
		req.Header.Set("x-goog-user-project", qp)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return raw, nil
	}
	return nil, formatAPIError(resp.StatusCode, path, raw)
}

func formatAPIError(code int, path string, raw []byte) error {
	msg := strings.TrimSpace(string(raw))
	if len(msg) > 160 {
		msg = msg[:160] + "..."
	}
	if code == http.StatusUnauthorized || code == http.StatusForbidden {
		return fmt.Errorf("HTTP %d from %s: %s (check login, colaboratory API, and --project)", code, path, msg)
	}
	return fmt.Errorf("HTTP %d from %s: %s", code, path, msg)
}
