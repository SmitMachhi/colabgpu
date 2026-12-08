// journal.go persists active runtime leases so killed processes never orphan paid Colab GPUs.
package colab

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"
)

var journalMu sync.Mutex

type Lease struct {
	RuntimeName string    `json:"runtime_name"`
	GPU         string    `json:"gpu"`
	Model       string    `json:"model"`
	Port        int       `json:"port"`
	PID         int       `json:"pid,omitempty"`
	Detached    bool      `json:"detached,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
}

func DefaultJournalPath() string {
	base, err := os.UserConfigDir()
	if err != nil {
		return "journal.json"
	}
	return filepath.Join(base, "colabgpu", "journal.json")
}

func ReadLeases(path string) []Lease {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var out []Lease
	_ = json.Unmarshal(raw, &out)
	return out
}

func writeLeases(path string, leases []Lease) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(leases, "", "  ")
	if err != nil {
		return err
	}
	tmp := fmt.Sprintf("%s.tmp.%d", path, time.Now().UnixNano())
	if err := os.WriteFile(tmp, b, 0600); err == nil {
		if err := os.Rename(tmp, path); err == nil {
			return nil
		}
		_ = os.Remove(tmp)
	}
	return os.WriteFile(path, b, 0600)
}

// RecordLease writes a lease entry to journal.json before or upon provisioning.
func RecordLease(path string, lease Lease) error {
	journalMu.Lock()
	defer journalMu.Unlock()
	var next []Lease
	for _, l := range ReadLeases(path) {
		if l.RuntimeName != lease.RuntimeName {
			next = append(next, l)
		}
	}
	next = append(next, lease)
	return writeLeases(path, next)
}

// RemoveLease removes runtimeName from journal.json after confirmed teardown.
func RemoveLease(path, runtimeName string) error {
	journalMu.Lock()
	defer journalMu.Unlock()
	var next []Lease
	for _, l := range ReadLeases(path) {
		if l.RuntimeName != runtimeName {
			next = append(next, l)
		}
	}
	return writeLeases(path, next)
}

// MarkDetached marks a journaled lease as deliberately detached so future runs never reap it.
func MarkDetached(path, runtimeName string) error {
	journalMu.Lock()
	defer journalMu.Unlock()
	leases := ReadLeases(path)
	for i := range leases {
		if leases[i].RuntimeName == runtimeName {
			leases[i].Detached = true
		}
	}
	return writeLeases(path, leases)
}

// ActiveLeasePID returns the live owner PID of runtimeName if non-detached and alive, else 0.
func ActiveLeasePID(path, runtimeName string) int {
	journalMu.Lock()
	defer journalMu.Unlock()
	for _, l := range ReadLeases(path) {
		if l.RuntimeName == runtimeName && !l.Detached && ProcessAlive(l.PID) {
			return l.PID
		}
	}
	return 0
}

// ReapStale deletes non-detached journaled runtimes whose local port and owner process are inactive.
func ReapStale(ctx context.Context, client *Client, path string) ([]string, error) {
	journalMu.Lock()
	leases := ReadLeases(path)
	journalMu.Unlock()
	if len(leases) == 0 {
		return nil, nil
	}
	reapedSet := map[string]bool{}
	var reaped []string
	for _, l := range leases {
		if l.Detached || portListening(l.Port) || ProcessAlive(l.PID) {
			continue
		}
		if err := client.DeleteRuntime(ctx, l.RuntimeName); err == nil {
			reapedSet[l.RuntimeName] = true
			reaped = append(reaped, l.RuntimeName)
		}
	}
	if len(reapedSet) == 0 {
		return nil, nil
	}
	journalMu.Lock()
	defer journalMu.Unlock()
	var keep []Lease
	for _, l := range ReadLeases(path) {
		if !reapedSet[l.RuntimeName] {
			keep = append(keep, l)
		}
	}
	_ = writeLeases(path, keep)
	return reaped, nil
}

func portListening(port int) bool {
	if port <= 0 {
		return false
	}
	c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 150*time.Millisecond)
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}
