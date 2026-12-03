// bench.go persists measured tokens/sec results in bench.json.
package catalog

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// LoadBench reads measured tokens/sec results from bench.json.
func LoadBench(path string) map[string]float64 {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var m map[string]float64
	_ = json.Unmarshal(raw, &m)
	return m
}

// SaveBench persists a measured tokens/sec benchmark for modelID@gpu.
func SaveBench(path, modelID, gpu string, tps float64) {
	if path == "" || tps <= 0 {
		return
	}
	m := LoadBench(path)
	if m == nil {
		m = make(map[string]float64)
	}
	m[modelID+"@"+gpu] = tps
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return
	}
	if b, err := json.MarshalIndent(m, "", "  "); err == nil {
		_ = os.WriteFile(path, b, 0600)
	}
}
