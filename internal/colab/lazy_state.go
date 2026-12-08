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
	if err := s.acquireWarm(r.Context(), reqModel); err != nil {
		http.Error(w, "lazy wake failed: "+err.Error(), http.StatusBadGateway)
		return
	}
	defer s.releaseWarm()
	rp.ServeHTTP(w, r)
}

func (s *lazyState) acquireWarm(ctx context.Context, wantModel string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if wantModel == "" {
		wantModel = s.baseInfo.Model
	}
	if s.warm && strings.EqualFold(s.target.Info.Model, wantModel) {
		s.inFlight++
		s.lastAct.Store(time.Now().UnixNano())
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
	s.inFlight++
	s.connPtr.Store(&wt.Conn)
	wCtx, wCancel := context.WithCancel(s.rootCtx)
	s.wakeCancel = wCancel
	go refreshLoop(wCtx, wt.Client, wt.Info.RuntimeName, 8000, wt.Info.UseSubpathProxy, &s.connPtr)
	saveSession(s.cfg.StateDir, wt.Info)
	s.lastAct.Store(time.Now().UnixNano())
	return nil
}

func (s *lazyState) releaseWarm() {
	s.mu.Lock()
	if s.inFlight > 0 {
		s.inFlight--
	}
	s.lastAct.Store(time.Now().UnixNano())
	s.mu.Unlock()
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
			if s.warm && s.inFlight == 0 && time.Since(time.Unix(0, s.lastAct.Load())) >= s.cfg.Idle {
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
	body := r.Body
	head, err := io.ReadAll(io.LimitReader(body, 1<<20))
	r.Body = struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(head), body), body}
	if err != nil || len(head) == 0 {
		return ""
	}
	return extractModelKey(head)
}

func extractModelKey(head []byte) string {
	dec := json.NewDecoder(bytes.NewReader(head))
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('{') {
		return ""
	}
	for dec.More() {
		kTok, err := dec.Token()
		if err != nil {
			return ""
		}
		key, ok := kTok.(string)
		if !ok {
			return ""
		}
		var val any
		if dec.Decode(&val) != nil {
			return ""
		}
		if key == "model" {
			if s, ok := val.(string); ok && strings.Contains(s, "/") {
				return strings.TrimSpace(s)
			}
			return ""
		}
	}
	return ""
}
