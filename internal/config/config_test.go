package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadUsesEnvDataDir(t *testing.T) {
	t.Setenv("OPENCODE_MEM_DATA_DIR", "/tmp/opencode-mem-test")
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.DataDir != "/tmp/opencode-mem-test" {
		t.Fatalf("got %q", c.DataDir)
	}
	if c.DBPath != "/tmp/opencode-mem-test/opencode-mem.db" {
		t.Fatalf("got %q", c.DBPath)
	}
}

func TestLoadUsesXDGDataHome(t *testing.T) {
	t.Setenv("OPENCODE_MEM_DATA_DIR", "")
	t.Setenv("XDG_DATA_HOME", "/tmp/xdg-test")
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join("/tmp/xdg-test", "opencode-mem"); c.DataDir != want {
		t.Fatalf("DataDir = %q, want %q", c.DataDir, want)
	}
}

func TestLoadDefaultsToHome(t *testing.T) {
	t.Setenv("OPENCODE_MEM_DATA_DIR", "")
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("HOME", "/tmp/home-test")
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join("/tmp/home-test", ".local", "share", "opencode-mem"); c.DataDir != want {
		t.Fatalf("DataDir = %q, want %q", c.DataDir, want)
	}
}

func TestLoadFillsEveryPath(t *testing.T) {
	t.Setenv("OPENCODE_MEM_DATA_DIR", "/tmp/opencode-mem-paths")
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"DataDir":        "/tmp/opencode-mem-paths",
		"DBPath":         "/tmp/opencode-mem-paths/opencode-mem.db",
		"TokenPath":      "/tmp/opencode-mem-paths/token",
		"ServerInfoPath": "/tmp/opencode-mem-paths/server.json",
		"PIDPath":        "/tmp/opencode-mem-paths/daemon.pid",
		"LogPath":        "/tmp/opencode-mem-paths/daemon.log",
		"RemotesPath":    "/tmp/opencode-mem-paths/remotes.json",
	}
	got := map[string]string{
		"DataDir":        c.DataDir,
		"DBPath":         c.DBPath,
		"TokenPath":      c.TokenPath,
		"ServerInfoPath": c.ServerInfoPath,
		"PIDPath":        c.PIDPath,
		"LogPath":        c.LogPath,
		"RemotesPath":    c.RemotesPath,
	}
	for field, w := range want {
		if got[field] != w {
			t.Errorf("%s = %q, want %q", field, got[field], w)
		}
	}
}

func TestEnsureDirCreatesDataDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "nested", "opencode-mem")
	c := Config{DataDir: dir}
	if err := c.EnsureDir(); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !info.IsDir() {
		t.Fatalf("%q is not a directory", dir)
	}
	if err := c.EnsureDir(); err != nil {
		t.Fatalf("EnsureDir is not idempotent: %v", err)
	}
}
