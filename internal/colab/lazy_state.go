// lazy_state.go manages wake/hot-swap/idle-sleep transitions for the lazy PQC proxy.
package colab

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httputil"
	"strings"
	"time"
)

func (s *lazyState) handleProxy(rp *httputil.ReverseProxy, w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/models") {
		s.mu.Lock()
		warm := s.warm
		s.mu.Unlock()
		if !warm {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"object": "list",
				"data":   []map[string]string{{"id": s.baseInfo.Model, "object": "model"}},
			})
			return
		}
	}
	reqModel := peekModelFromBody(r)
	if err := s.ensureWarm(r.Context(), reqModel); err != nil {
		http.Error(w, "lazy wake failed: "+err.Error(), http.StatusBadGateway)
		return
	}
	s.lastAct.Store(time.Now().UnixNano())
	rp.ServeHTTP(w, r)
}

func (s *lazyState) ensureWarm(ctx context.Context, wantModel string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if wantModel == "" {
		wantModel = s.baseInfo.Model
	}
	if s.warm && strings.EqualFold(s.target.Info.Model, wantModel) {
		return nil
	}
	if s.cfg.OnStatus != nil {
		s.cfg.OnStatus("waking GPU for " + wantModel)
	}
	wt, err := s.cfg.Wake(ctx, wantModel)
	if err != nil {
		return err
	}
	if s.wakeCancel != nil {
		s.wakeCancel()
	}
	wt.Info.LocalURL, wt.Info.BaseURL = s.baseInfo.LocalURL, s.baseInfo.BaseURL
	wt.Info.APIKey, wt.Info.CACertPath, wt.Info.PQCGroup = s.baseInfo.APIKey, s.baseInfo.CACertPath, s.baseInfo.PQCGroup
	s.target, s.warm = wt, true
	s.connPtr.Store(&wt.Conn)
	wCtx, wCancel := context.WithCancel(s.rootCtx)
	s.wakeCancel = wCancel
	go refreshLoop(wCtx, wt.Client, wt.Info.RuntimeName, 8000, wt.Info.UseSubpathProxy, &s.connPtr)
	saveSession(s.cfg.StateDir, wt.Info)
	s.lastAct.Store(time.Now().UnixNano())
	return nil
}

func (s *lazyState) sleepLocked() {
	if !s.warm {
		return
	}
	if s.wakeCancel != nil {
		s.wakeCancel()
		s.wakeCancel = nil
	}
	if s.cfg.Sleep != nil {
		s.cfg.Sleep(s.target)
	}
	s.warm, s.target = false, WakeTarget{}
	s.connPtr.Store(nil)
	saveSession(s.cfg.StateDir, s.baseInfo)
	if s.cfg.OnStatus != nil {
		s.cfg.OnStatus("idle sleep — GPU freed (0 CU/hr)")
	}
}

func (s *lazyState) reapLoop(ctx context.Context, srv *http.Server) {
	interval := s.cfg.IdleTick
	if interval <= 0 {
		interval = 5 * time.Second
	}
	tick := time.NewTicker(interval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			s.mu.Lock()
			s.sleepLocked()
			s.mu.Unlock()
			removeSession(s.cfg.StateDir)
			sCtx, c := context.WithTimeout(context.Background(), 2*time.Second)
			_ = srv.Shutdown(sCtx)
			c()
			return
		case <-tick.C:
			if s.cfg.Idle <= 0 {
				continue
			}
			s.mu.Lock()
			if s.warm && time.Since(time.Unix(0, s.lastAct.Load())) >= s.cfg.Idle {
				s.sleepLocked()
			}
			s.mu.Unlock()
		}
	}
}

func peekModelFromBody(r *http.Request) string {
	if r.Body == nil || r.Method != http.MethodPost {
		return ""
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 16<<20))
	_ = r.Body.Close()
	r.Body = io.NopCloser(bytes.NewReader(raw))
	if err != nil || len(raw) == 0 {
		return ""
	}
	var payload struct {
		Model string `json:"model"`
	}
	if json.Unmarshal(raw, &payload) == nil && strings.Contains(payload.Model, "/") {
		return strings.TrimSpace(payload.Model)
	}
	return ""
}
