package daemon

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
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

// daemonSpawnNamedSleeper starts a long-lived process whose command line
// contains "opencode-mem" (a symlink to sleep), so the /proc check can recognise it.
func daemonSpawnNamedSleeper(t *testing.T) *exec.Cmd {
	t.Helper()
	sleep, err := exec.LookPath("sleep")
	if err != nil {
		t.Skipf("sleep not available: %v", err)
	}
	link := filepath.Join(t.TempDir(), "opencode-mem-sleeper")
	if err := os.Symlink(sleep, link); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(link, "30")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	return cmd
}

// daemonWritePIDFiles records pid in the pidfile and serverPID in server.json.
func daemonWritePIDFiles(t *testing.T, cfg config.Config, pid, serverPID int) {
	t.Helper()
	if err := os.WriteFile(cfg.PIDPath, []byte(strconv.Itoa(pid)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if serverPID != 0 {
		info := fmt.Sprintf(`{"url":"http://127.0.0.1:1","pid":%d,"started_at":"2020-01-01T00:00:00Z"}`, serverPID)
		if err := os.WriteFile(cfg.ServerInfoPath, []byte(info), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestDaemonPIDLooksLikeDaemon(t *testing.T) {
	if pidLooksLikeDaemon(1<<30, 0) {
		t.Fatal("dead pid reported as daemon")
	}

	sleeper := daemonSpawnNamedSleeper(t)
	pid := sleeper.Process.Pid
	if !pidLooksLikeDaemon(pid, 0) {
		t.Fatal("opencode-mem-named process not recognised")
	}
	if !pidLooksLikeDaemon(pid, pid) {
		t.Fatal("matching server.json pid rejected")
	}
	if pidLooksLikeDaemon(pid, pid+1) {
		t.Fatal("mismatched server.json pid accepted")
	}
}

func TestDaemonPIDLooksLikeDaemonRejectsUnrelatedProcess(t *testing.T) {
	if _, err := os.Stat("/proc/self/cmdline"); err != nil {
		t.Skip("no /proc: command line cannot be checked")
	}
	cmd := exec.Command("sleep", "30")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	if pidLooksLikeDaemon(cmd.Process.Pid, 0) {
		t.Fatal("unrelated process accepted as daemon")
	}
}

func TestDaemonStopDoesNotSignalOnPIDMismatch(t *testing.T) {
	cfg := daemonTestConfig(t)
	sleeper := daemonSpawnNamedSleeper(t)
	pid := sleeper.Process.Pid
	daemonWritePIDFiles(t, cfg, pid, pid+1)

	if err := Stop(cfg); err != nil {
		t.Fatal(err)
	}
	if err := sleeper.Process.Signal(syscall.Signal(0)); err != nil {
		t.Fatalf("unrelated process was signaled: %v", err)
	}
	if _, err := os.Stat(cfg.PIDPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stale pidfile not removed: %v", err)
	}
}

func TestDaemonStatusRejectsPIDMismatch(t *testing.T) {
	cfg := daemonTestConfig(t)
	sleeper := daemonSpawnNamedSleeper(t)
	pid := sleeper.Process.Pid
	daemonWritePIDFiles(t, cfg, pid, pid+1)

	st, err := StatusOf(cfg)
	if err != nil || st.Running {
		t.Fatalf("%+v %v", st, err)
	}
	if _, err := os.Stat(cfg.PIDPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stale pidfile not removed: %v", err)
	}
}
