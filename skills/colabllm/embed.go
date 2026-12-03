// Package skill embeds SKILL.md and installs it into standard agent skill directories.
package skill

import (
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
)

// Content holds the embedded colabllm SKILL.md contract.
//
//go:embed SKILL.md
var Content string

// DefaultInstallPaths returns the target SKILL.md paths for Claude Code and standard agents.
func DefaultInstallPaths() ([]string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("locate home dir: %w", err)
	}
	return []string{
		filepath.Join(home, ".claude", "skills", "colabllm", "SKILL.md"),
		filepath.Join(home, ".agents", "skills", "colabllm", "SKILL.md"),
	}, nil
}

// Install writes SKILL.md to customDir (if non-empty) or all DefaultInstallPaths.
func Install(customDir string) ([]string, error) {
	var targets []string
	if customDir != "" {
		targets = []string{filepath.Join(customDir, "colabllm", "SKILL.md")}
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
