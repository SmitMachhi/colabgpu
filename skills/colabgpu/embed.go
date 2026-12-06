// Package skill embeds SKILL.md and installs it into standard agent skill directories.
package skill

import (
	"bytes"
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
)

// Content holds the embedded colabgpu SKILL.md contract.
//
//go:embed SKILL.md
var Content string

// DefaultInstallPaths returns the target SKILL.md paths for Claude Code, Codex, OpenCode, and standard agents.
func DefaultInstallPaths() ([]string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("locate home dir: %w", err)
	}
	paths := []string{
		filepath.Join(home, ".claude", "skills", "colabgpu", "SKILL.md"),
		filepath.Join(home, ".agents", "skills", "colabgpu", "SKILL.md"),
	}
	if info, serr := os.Stat(filepath.Join(home, ".codex")); serr == nil && info.IsDir() {
		paths = append(paths, filepath.Join(home, ".codex", "skills", "colabgpu", "SKILL.md"))
	}
	opencodeDir := filepath.Join(home, ".config", "opencode")
	if info, serr := os.Stat(opencodeDir); serr == nil && info.IsDir() {
		paths = append(paths, filepath.Join(opencodeDir, "skills", "colabgpu", "SKILL.md"))
	}
	return paths, nil
}

// EnsureInstalled writes SKILL.md to detected agent paths when missing or outdated.
func EnsureInstalled() ([]string, error) {
	if os.Getenv("COLABGPU_NO_AUTO_SKILL") != "" {
		return nil, nil
	}
	targets, err := DefaultInstallPaths()
	if err != nil {
		return nil, err
	}
	want := []byte(Content)
	var updated []string
	for _, p := range targets {
		if existing, rerr := os.ReadFile(p); rerr == nil && bytes.Equal(existing, want) {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			return updated, fmt.Errorf("create skill dir %s: %w", p, err)
		}
		if err := os.WriteFile(p, want, 0644); err != nil {
			return updated, fmt.Errorf("write %s: %w", p, err)
		}
		updated = append(updated, p)
	}
	return updated, nil
}

// Install writes SKILL.md to customDir (if non-empty) or all DefaultInstallPaths.
func Install(customDir string) ([]string, error) {
	var targets []string
	if customDir != "" {
		targets = []string{filepath.Join(customDir, "colabgpu", "SKILL.md")}
	} else {
		var err error
		if targets, err = DefaultInstallPaths(); err != nil {
			return nil, err
		}
	}
	for _, p := range targets {
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			return nil, fmt.Errorf("create skill dir %s: %w", p, err)
		}
		if err := os.WriteFile(p, []byte(Content), 0644); err != nil {
			return nil, fmt.Errorf("write %s: %w", p, err)
		}
	}
	return targets, nil
}
