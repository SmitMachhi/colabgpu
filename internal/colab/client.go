// client.go calls Google's official Colab REST API (colaboratory.googleapis.com/v1beta & /tun/m/ccu-info).
package colab

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	DefaultBaseURL   = "https://colaboratory.googleapis.com"
	DefaultTunnelURL = "https://colab.research.google.com"
)

type Client struct {
	BaseURL, TunnelURL, Token, QuotaProject string
	HTTP                                    *http.Client
	TokenFunc                               func(context.Context) (string, error)
}

// FetchAccountStatus concurrently queries live subscription, specs, active runtimes, and CU balance.
func (c *Client) FetchAccountStatus(ctx context.Context) (AccountStatus, error) {
	var (
		subRaw, specRaw []byte
		active          []Runtime
		ccu             *CCUInfo
		subErr, spErr   error
		actErr, ccuErr  error
		wg              sync.WaitGroup
	)
	wg.Add(4)
	go func() { defer wg.Done(); subRaw, subErr = c.doJSON(ctx, http.MethodGet, "/v1beta/subscription", nil) }()
	go func() { defer wg.Done(); specRaw, spErr = c.doJSON(ctx, http.MethodGet, "/v1beta/runtimespecs", nil) }()
	go func() { defer wg.Done(); active, actErr = c.ListRuntimes(ctx) }()
	go func() { defer wg.Done(); ccu, ccuErr = c.FetchCCUInfo(ctx) }()
	wg.Wait()

	for _, err := range []error{subErr, spErr, actErr} {
		if err != nil {
			return AccountStatus{}, err
		}
	}
	var sub Subscription
	if err := json.Unmarshal(subRaw, &sub); err != nil {
		return AccountStatus{}, fmt.Errorf("decode subscription: %w", err)
	}
	specs, gpus, tpus, err := parseRuntimeSpecs(specRaw)
	if err != nil {
		return AccountStatus{}, err
	}
	st := AccountStatus{
		Tier: normalizeTier(sub.Tier), RawTier: sub.Tier, Specs: specs,
		EligibleGPUs: gpus, EligibleTPUs: tpus, ActiveRuntimes: active, CCU: ccu,
	}
	if ccuErr != nil {
		st.CCUError = ccuErr.Error()
	}
	return st, nil
}

// FetchCCUInfo fetches live Compute Units balance and burn rate from Colab's /tun/m/ccu-info endpoint.
func (c *Client) FetchCCUInfo(ctx context.Context) (*CCUInfo, error) {
	base := strings.TrimRight(c.TunnelURL, "/")
	if base == "" {
		base = DefaultTunnelURL
	}
	hdrs := map[string]string{"X-Colab-Client-Agent": "colab-cli"}
	raw, err := c.doURL(ctx, http.MethodGet, base+"/tun/m/ccu-info?authuser=0", hdrs, nil, false)
	if err != nil {
		return nil, err
	}
	info, err := parseCCUInfo(raw)
	if err != nil {
		return nil, err
	}
	return &info, nil
}

// GetRuntime fetches fresh runtime metadata and ConnectionInfo via GET /v1beta/{name}.
func (c *Client) getRuntime(ctx context.Context, runtimeName string) (Runtime, error) {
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
func (c *Client) CreateRuntime(ctx context.Context, gpu, shape string) (Runtime, error) {
	if strings.TrimSpace(shape) == "" {
		shape = "SHAPE_STANDARD"
	}
	spec := RuntimeSpecKey{Variant: "VARIANT_GPU", Accelerator: strings.ToUpper(gpu), Shape: shape}
	body := map[string]any{"runtimeSpec": spec}
	raw, err := c.doJSON(ctx, http.MethodPost, "/v1beta/runtimes?requestId="+newUUID(), body)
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
			next, err := c.doJSON(ctx, http.MethodGet, "/v1/"+strings.TrimPrefix(op.Name, "/"), nil)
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
