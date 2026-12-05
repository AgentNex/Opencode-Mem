// Package config resolves where opencode-mem keeps its data and the paths of the
// files inside it.
package config

import (
	"fmt"
	"os"
	"path/filepath"
)

// Config holds the data directory and every file path derived from it.
type Config struct {
	DataDir        string
	DBPath         string
	TokenPath      string
	ServerInfoPath string
	PIDPath        string
	LogPath        string
	RemotesPath    string
}

// Load resolves the data directory and fills in every path.
//
// Resolution order: $OPENCODE_MEM_DATA_DIR, then $XDG_DATA_HOME/opencode-mem, then
// ~/.local/share/opencode-mem.
func Load() (Config, error) {
	dir, err := dataDir()
	if err != nil {
		return Config{}, err
	}
	return Config{
		DataDir:        dir,
		DBPath:         filepath.Join(dir, "opencode-mem.db"),
		TokenPath:      filepath.Join(dir, "token"),
		ServerInfoPath: filepath.Join(dir, "server.json"),
		PIDPath:        filepath.Join(dir, "daemon.pid"),
		LogPath:        filepath.Join(dir, "daemon.log"),
		RemotesPath:    filepath.Join(dir, "remotes.json"),
	}, nil
}

// dataDir resolves the data directory without deriving the file paths.
func dataDir() (string, error) {
	if dir := os.Getenv("OPENCODE_MEM_DATA_DIR"); dir != "" {
		return dir, nil
	}
	if dir := os.Getenv("XDG_DATA_HOME"); dir != "" {
		return filepath.Join(dir, "opencode-mem"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	return filepath.Join(home, ".local", "share", "opencode-mem"), nil
}

// EnsureDir creates the data directory if it does not exist yet.
func (c Config) EnsureDir() error {
	if err := os.MkdirAll(c.DataDir, 0o755); err != nil {
		return fmt.Errorf("create data directory %s: %w", c.DataDir, err)
	}
	return nil
}
