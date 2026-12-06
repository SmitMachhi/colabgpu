// journal.go persists active runtime leases so killed processes never orphan paid Colab GPUs.
package colab

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"time"
)

type Lease struct {
	RuntimeName string    `json:"runtime_name"`
	GPU         string    `json:"gpu"`
	Model       string    `json:"model"`
	Port        int       `json:"port"`
	Detached    bool      `json:"detached,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
}

func DefaultJournalPath() string {
	base, err := os.UserConfigDir()
	if err != nil {
		return "journal.json"
	}
	return filepath.Join(base, "colabllm", "journal.json")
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
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(leases, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0600)
}

// RecordLease writes a lease entry to journal.json before or upon provisioning.
func RecordLease(path string, lease Lease) error {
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
	leases := ReadLeases(path)
	for i := range leases {
		if leases[i].RuntimeName == runtimeName {
			leases[i].Detached = true
		}
	}
	return writeLeases(path, leases)
}

// ReapStale deletes non-detached journaled runtimes whose local loopback port is no longer listening.
func ReapStale(ctx context.Context, client *Client, path string) ([]string, error) {
	leases := ReadLeases(path)
	if len(leases) == 0 {
		return nil, nil
	}
	var keep []Lease
	var reaped []string
	for _, l := range leases {
		if l.Detached || portListening(l.Port) {
			keep = append(keep, l)
			continue
		}
		if err := client.DeleteRuntime(ctx, l.RuntimeName); err == nil {
			reaped = append(reaped, l.RuntimeName)
		} else {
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
