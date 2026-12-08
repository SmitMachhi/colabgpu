// exec_sessions.go stores per-runtime exec agent tokens safely across concurrent sessions.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

var execSessionsMu sync.Mutex

type execSession struct {
	RuntimeName string    `json:"runtime_name"`
	GPU         string    `json:"gpu"`
	Shape       string    `json:"shape,omitempty"`
	AgentToken  string    `json:"agent_token"`
	AgentPort   int       `json:"agent_port"`
	UseSubpath  bool      `json:"use_subpath,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
}

func execSessionsPath(dir string) string { return filepath.Join(dir, "exec_sessions.json") }
func legacyExecPath(dir string) string   { return filepath.Join(dir, "exec_session.json") }

func readExecSessionMap(dir string) map[string]execSession {
	if dir == "" {
		return nil
	}
	out := map[string]execSession{}
	if raw, err := os.ReadFile(execSessionsPath(dir)); err == nil && json.Unmarshal(raw, &out) == nil {
		return out
	}
	var legacy execSession
	if raw, err := os.ReadFile(legacyExecPath(dir)); err == nil && json.Unmarshal(raw, &legacy) == nil && legacy.RuntimeName != "" {
		out[legacy.RuntimeName] = legacy
	}
	return out
}

func writeExecSessionMap(dir string, m map[string]execSession) {
	if dir == "" {
		return
	}
	_ = os.MkdirAll(dir, 0700)
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return
	}
	dst := execSessionsPath(dir)
	tmp := fmt.Sprintf("%s.tmp.%d", dst, time.Now().UnixNano())
	if os.WriteFile(tmp, b, 0600) == nil {
		if os.Rename(tmp, dst) == nil {
			return
		}
		_ = os.Remove(tmp)
	}
	_ = os.WriteFile(dst, b, 0600)
}

func saveExecSession(dir string, s execSession) {
	if dir == "" || s.RuntimeName == "" {
		return
	}
	execSessionsMu.Lock()
	defer execSessionsMu.Unlock()
	m := readExecSessionMap(dir)
	if m == nil {
		m = map[string]execSession{}
	}
	m[s.RuntimeName] = s
	writeExecSessionMap(dir, m)
}

func loadExecSessionFor(dir, runtimeName string) (execSession, bool) {
	if dir == "" || runtimeName == "" {
		return execSession{}, false
	}
	execSessionsMu.Lock()
	defer execSessionsMu.Unlock()
	s, ok := readExecSessionMap(dir)[runtimeName]
	return s, ok && s.RuntimeName != ""
}

func loadLatestExecSession(dir string) (execSession, bool) {
	execSessionsMu.Lock()
	defer execSessionsMu.Unlock()
	var latest execSession
	var found bool
	for _, s := range readExecSessionMap(dir) {
		if s.RuntimeName != "" && (!found || s.CreatedAt.After(latest.CreatedAt)) {
			latest, found = s, true
		}
	}
	return latest, found
}

func removeExecSessionFor(dir, runtimeName string) {
	if dir == "" || runtimeName == "" {
		return
	}
	execSessionsMu.Lock()
	defer execSessionsMu.Unlock()
	m := readExecSessionMap(dir)
	delete(m, runtimeName)
	writeExecSessionMap(dir, m)
}

func clearExecSessions(dir string) {
	if dir == "" {
		return
	}
	execSessionsMu.Lock()
	defer execSessionsMu.Unlock()
	_ = os.Remove(execSessionsPath(dir))
	_ = os.Remove(legacyExecPath(dir))
}
