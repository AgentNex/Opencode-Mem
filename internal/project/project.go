// Package project resolves the identity of the project a memory belongs to.
package project

import (
	"context"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Resolve returns the normalized name of the project rooted at dir.
//
// It prefers the repository name from the git origin remote and falls back to
// the base name of dir when dir is not a git repository or has no origin.
func Resolve(dir string) (string, error) {
	if origin, ok := gitOrigin(dir); ok {
		return Normalize(origin), nil
	}
	return Normalize(filepath.Base(dir)), nil
}

// Normalize turns a project name, path or remote URL into its canonical form:
// lowercased and trimmed, reduced to its last path segment, without a .git
// suffix, and with spaces replaced by dashes.
func Normalize(name string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	if i := strings.LastIndex(name, "/"); i >= 0 {
		name = name[i+1:]
	}
	name = strings.TrimSuffix(name, ".git")
	return strings.ReplaceAll(name, " ", "-")
}

// gitOrigin returns the origin remote URL of the repository at dir.
func gitOrigin(dir string) (string, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	out, err := exec.CommandContext(ctx, "git", "-C", dir, "remote", "get-url", "origin").Output()
	if err != nil {
		return "", false
	}
	url := strings.TrimSpace(string(out))
	if url == "" {
		return "", false
	}
	return url, true
}
