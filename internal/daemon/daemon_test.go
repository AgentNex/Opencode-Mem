package daemon

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gentleman-programming/opencode-mem/internal/config"
)

// TestMain builds the real CLI once, because Start re-execs the opencode-mem binary
// and under `go test` os.Executable() is the test binary. OPENCODE_MEM_BIN points
// Start at the CLI instead.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "opencode-mem-daemon-test")
	if err != nil {
		fmt.Fprintf(os.Stderr, "create temp dir: %v\n", err)
		os.Exit(1)
	}
	bin := filepath.Join(dir, "opencode-mem")
	cmd := exec.Command("go", "build", "-o", bin, "github.com/gentleman-programming/opencode-mem/cmd/opencode-mem")
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "build opencode-mem: %v\n%s", err, out)
		os.RemoveAll(dir)
		os.Exit(1)
	}
	if err := os.Setenv("OPENCODE_MEM_BIN", bin); err != nil {
		fmt.Fprintf(os.Stderr, "set OPENCODE_MEM_BIN: %v\n", err)
		os.RemoveAll(dir)
		os.Exit(1)
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// daemonTestConfig builds a Config rooted in a fresh temporary directory.
func daemonTestConfig(t *testing.T) config.Config {
	t.Helper()
	dir := t.TempDir()
	return config.Config{
		DataDir:        dir,
		DBPath:         filepath.Join(dir, "opencode-mem.db"),
		TokenPath:      filepath.Join(dir, "token"),
		ServerInfoPath: filepath.Join(dir, "server.json"),
		PIDPath:        filepath.Join(dir, "daemon.pid"),
		LogPath:        filepath.Join(dir, "daemon.log"),
		RemotesPath:    filepath.Join(dir, "remotes.json"),
	}
}

func TestDaemonStartStatusStop(t *testing.T) {
	cfg := daemonTestConfig(t)
	st, err := Start(cfg)
	if err != nil || !st.Running {
		t.Fatalf("%+v %v", st, err)
	}
	defer Stop(cfg)
	if again, _ := Start(cfg); again.PID != st.PID {
		t.Fatal("double start must be a no-op")
	}
	if err := Stop(cfg); err != nil {
		t.Fatal(err)
	}
	if s, _ := StatusOf(cfg); s.Running {
		t.Fatal("still running")
	}
}

func TestDaemonRotatesLog(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "daemon.log")

	// A log under the limit is left alone.
	small := []byte("small log")
	if err := os.WriteFile(path, small, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := rotateLog(path); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(path); err != nil || fi.Size() != int64(len(small)) {
		t.Fatalf("small log was rotated: %v %v", fi, err)
	}

	// A log at the limit moves to one backup and the live log starts empty.
	big := bytes.Repeat([]byte("x"), maxLogSize)
	if err := os.WriteFile(path, big, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := rotateLog(path); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("log not rotated: %v", err)
	}
	fi, err := os.Stat(path + ".1")
	if err != nil || fi.Size() != int64(len(big)) {
		t.Fatalf("backup: %v %v", fi, err)
	}

	// Only one backup is kept: rotating again replaces it.
	if err := os.WriteFile(path, big, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := rotateLog(path); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(path + ".1"); err != nil || fi.Size() != int64(len(big)) {
		t.Fatalf("backup after second rotation: %v %v", fi, err)
	}
}

func TestDaemonChildEnvOverridesDataDir(t *testing.T) {
	t.Setenv("OPENCODE_MEM_DATA_DIR", "/old")
	env := childEnv("/new")
	seen := 0
	for _, kv := range env {
		if strings.HasPrefix(kv, "OPENCODE_MEM_DATA_DIR=") {
			seen++
			if kv != "OPENCODE_MEM_DATA_DIR=/new" {
				t.Fatalf("child env: %q", kv)
			}
		}
	}
	if seen != 1 {
		t.Fatalf("OPENCODE_MEM_DATA_DIR appears %d times, want 1", seen)
	}
}

func TestDaemonStatusRemovesStalePIDFile(t *testing.T) {
	cfg := daemonTestConfig(t)
	// A pid above the kernel's pid_max can never be alive.
	if err := os.WriteFile(cfg.PIDPath, []byte("1073741824\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := StatusOf(cfg)
	if err != nil || st.Running {
		t.Fatalf("%+v %v", st, err)
	}
	if _, err := os.Stat(cfg.PIDPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stale pidfile not removed: %v", err)
	}
}

func TestDaemonStopWithoutPIDFile(t *testing.T) {
	cfg := daemonTestConfig(t)
	if err := Stop(cfg); err != nil {
		t.Fatalf("stop without pidfile: %v", err)
	}
}
