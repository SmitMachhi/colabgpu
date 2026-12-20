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
		modelID := s.baseInfo.Model
		if s.mu.TryLock() {
			if s.phase == phaseWarm && s.target.Info.Model != "" {
				modelID = s.target.Info.Model
			}
			s.mu.Unlock()
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"object": "list",
			"data":   []map[string]string{{"id": modelID, "object": "model"}},
		})
		return
	}
	reqModel, touchIdle := peekModelFromBody(r), !isWarmupReq(r)
	if err := s.acquireWarm(r.Context(), reqModel, touchIdle); err != nil {
		http.Error(w, "lazy wake failed: "+err.Error(), http.StatusBadGateway)
		return
	}
	defer s.releaseWarm(touchIdle)
	rp.ServeHTTP(w, r)
}

func (s *lazyState) acquireWarm(ctx context.Context, wantModel string, touchIdle bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.phase == phaseClosed || s.rootCtx.Err() != nil {
		return context.Canceled
	}
	if wantModel == "" {
		wantModel = s.baseInfo.Model
		if s.phase == phaseWarm && s.target.Info.Model != "" {
			wantModel = s.target.Info.Model
		}
	}
	if s.phase == phaseWarm && strings.EqualFold(s.target.Info.Model, wantModel) {
		s.inFlight++
		if touchIdle {
			s.lastAct.Store(time.Now().UnixNano())
		}
		return nil
	}
	if s.cfg.OnStatus != nil {
		s.cfg.OnStatus("waking GPU for " + wantModel)
	}
	wctx, stop := context.WithCancel(ctx)
	defer stop()
	stopRoot := context.AfterFunc(s.rootCtx, stop)
	defer stopRoot()
	wt, err := s.cfg.Wake(wctx, wantModel)
	if err != nil {
		return err
	}
	if s.phase == phaseClosed || s.rootCtx.Err() != nil {
		if s.cfg.Sleep != nil {
			s.cfg.Sleep(wt)
		}
		return context.Canceled
	}
	return s.commitWakeLocked(wt)
}

func (s *lazyState) commitWakeLocked(wt WakeTarget) error {
	if s.wakeCancel != nil {
		s.wakeCancel()
	}
	wt.Info.LocalURL, wt.Info.BaseURL = s.baseInfo.LocalURL, s.baseInfo.BaseURL
	wt.Info.APIKey, wt.Info.CACertPath, wt.Info.PQCGroup = s.baseInfo.APIKey, s.baseInfo.CACertPath, s.baseInfo.PQCGroup
	s.target, s.phase, s.inFlight = wt, phaseWarm, s.inFlight+1
	pc := proxyConn{ConnectionInfo: wt.Conn, UseSubpath: wt.Info.UseSubpathProxy}
	s.connPtr.Store(&pc)
	wCtx, wCancel := context.WithCancel(s.rootCtx)
	s.wakeCancel = wCancel
	go refreshLoop(wCtx, wt.Client, wt.Info.RuntimeName, 8000, wt.Info.UseSubpathProxy, &s.connPtr, nil, true)
	saveSession(s.cfg.StateDir, wt.Info)
	s.lastAct.Store(time.Now().UnixNano())
	return nil
}

func (s *lazyState) releaseWarm(touchIdle bool) {
	s.mu.Lock()
	if s.inFlight > 0 {
		s.inFlight--
	}
	if touchIdle {
		s.lastAct.Store(time.Now().UnixNano())
	}
	s.mu.Unlock()
}

func (s *lazyState) sleepLocked() {
	wasWarm := s.phase == phaseWarm
	if s.phase != phaseClosed {
		s.phase = phaseSleeping
	}
	if !wasWarm {
		return
	}
	if s.wakeCancel != nil {
		s.wakeCancel()
		s.wakeCancel = nil
	}
	if s.cfg.Sleep != nil {
		s.cfg.Sleep(s.target)
	}
	s.target = WakeTarget{}
	s.connPtr.Store(nil)
	if s.phase != phaseClosed {
		saveSession(s.cfg.StateDir, s.baseInfo)
	}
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
			s.phase = phaseClosed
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
			if s.phase == phaseWarm && s.inFlight == 0 && time.Since(time.Unix(0, s.lastAct.Load())) >= s.cfg.Idle {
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
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return ""
	}
	for dec.More() {
		kTok, err := dec.Token()
		var val any
		if err != nil || dec.Decode(&val) != nil {
			return ""
		}
		if key, _ := kTok.(string); key == "model" {
			if s, _ := val.(string); strings.Contains(s, "/") {
				return strings.TrimSpace(s)
			}
			return ""
		}
	}
	return ""
}
