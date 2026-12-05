// Package daemon manages the background opencode-mem memory server: it starts the
// serve process detached, tracks it with a pidfile, stops it, and reports its
// status.
package daemon

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/agentnex/opencode-mem/internal/config"
)

const (
	// maxLogSize is the size at which daemon.log is rotated to daemon.log.1.
	maxLogSize = 5 << 20
	// startTimeout bounds how long Start waits for the server to answer
	// /health.
	startTimeout = 5 * time.Second
	// stopTimeout bounds how long Stop waits for the process to exit.
	stopTimeout = 5 * time.Second
	// pollInterval is how often Start and Stop re-check.
	pollInterval = 50 * time.Millisecond
)

// Status describes the daemon. Uptime and DBSize are human-readable and empty
// when unknown.
type Status struct {
	Running bool   `json:"running"`
	PID     int    `json:"pid,omitempty"`
	URL     string `json:"url,omitempty"`
	Uptime  string `json:"uptime,omitempty"`
	DBSize  string `json:"db_size,omitempty"`
}

// serverInfo mirrors the discovery document serve writes to server.json.
type serverInfo struct {
	URL       string `json:"url"`
	PID       int    `json:"pid"`
	StartedAt string `json:"started_at"`
}

// Start launches the memory server detached and waits until it is healthy. If
// the daemon is already running it is a no-op that returns the current status.
func Start(cfg config.Config) (Status, error) {
	if st, err := StatusOf(cfg); err == nil && st.Running {
		return st, nil
	}
	if err := cfg.EnsureDir(); err != nil {
		return Status{}, err
	}
	if err := rotateLog(cfg.LogPath); err != nil {
		return Status{}, err
	}
	logFile, err := os.OpenFile(cfg.LogPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return Status{}, fmt.Errorf("open daemon log: %w", err)
	}
	defer logFile.Close()

	bin, err := executable()
	if err != nil {
		return Status{}, err
	}
	cmd := exec.Command(bin, "serve", "--foreground")
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	// The daemon must serve the same data directory as the caller, even when
	// the caller got it from --data-dir rather than the environment.
	cmd.Env = childEnv(cfg.DataDir)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return Status{}, fmt.Errorf("start daemon: %w", err)
	}
	pid := cmd.Process.Pid
	// Reap the child when it exits so a stopped daemon does not linger as a
	// zombie (which signal 0 would still report as alive).
	go func() { _ = cmd.Wait() }()

	if err := os.WriteFile(cfg.PIDPath, []byte(strconv.Itoa(pid)+"\n"), 0o600); err != nil {
		_ = cmd.Process.Kill()
		return Status{}, fmt.Errorf("write pidfile: %w", err)
	}

	st, err := waitHealthy(cfg, pid)
	if err != nil {
		_ = syscall.Kill(pid, syscall.SIGTERM)
		_ = os.Remove(cfg.PIDPath)
		return Status{}, fmt.Errorf("%w (log: %s)\n%s", err, cfg.LogPath, logTail(cfg.LogPath))
	}
	return st, nil
}

// Stop terminates the daemon and removes its pidfile. It is a no-op when no
// daemon is running.
func Stop(cfg config.Config) error {
	pid, err := readPID(cfg.PIDPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !pidLooksLikeDaemon(pid, serverJSONPID(cfg)) {
		// The pid is dead, or it was reused by an unrelated process: the
		// pidfile is stale. Never signal a stranger.
		_ = os.Remove(cfg.PIDPath)
		return nil
	}
	if err := syscall.Kill(pid, syscall.SIGTERM); err != nil && !errors.Is(err, syscall.ESRCH) {
		return fmt.Errorf("stop daemon pid %d: %w", pid, err)
	}
	deadline := time.Now().Add(stopTimeout)
	for processAlive(pid) {
		if time.Now().After(deadline) {
			return fmt.Errorf("daemon pid %d did not stop within %s", pid, stopTimeout)
		}
		time.Sleep(pollInterval)
	}
	if err := os.Remove(cfg.PIDPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove pidfile: %w", err)
	}
	return nil
}

// StatusOf reports whether the daemon is running. A pidfile whose process is
// gone is stale and is removed.
func StatusOf(cfg config.Config) (Status, error) {
	pid, err := readPID(cfg.PIDPath)
	if errors.Is(err, os.ErrNotExist) {
		return Status{}, nil
	}
	if err != nil {
		// An unreadable or malformed pidfile is stale by definition.
		_ = os.Remove(cfg.PIDPath)
		return Status{}, nil
	}
	if !processAlive(pid) {
		_ = os.Remove(cfg.PIDPath)
		return Status{}, nil
	}

	info, infoErr := readServerInfo(cfg.ServerInfoPath)
	serverPID := 0
	if infoErr == nil {
		serverPID = info.PID
	}
	// The pid may have been reused by an unrelated process; only report the
	// daemon when the pid and its command line still look like ours.
	if !pidLooksLikeDaemon(pid, serverPID) {
		_ = os.Remove(cfg.PIDPath)
		return Status{}, nil
	}

	st := Status{Running: true, PID: pid}
	if infoErr == nil && info.PID == pid {
		st.URL = info.URL
		if started, err := time.Parse(time.RFC3339, info.StartedAt); err == nil {
			st.Uptime = time.Since(started).Truncate(time.Second).String()
		}
	}
	if fi, err := os.Stat(cfg.DBPath); err == nil {
		st.DBSize = humanSize(fi.Size())
	}
	return st, nil
}

// waitHealthy polls server.json and /health until the daemon with pid answers
// or startTimeout expires.
func waitHealthy(cfg config.Config, pid int) (Status, error) {
	client := &http.Client{Timeout: time.Second}
	deadline := time.Now().Add(startTimeout)
	for {
		if !processAlive(pid) {
			return Status{}, fmt.Errorf("daemon pid %d exited before becoming healthy", pid)
		}
		if info, err := readServerInfo(cfg.ServerInfoPath); err == nil && info.PID == pid {
			if resp, err := client.Get(info.URL + "/health"); err == nil {
				_, _ = io.Copy(io.Discard, resp.Body)
				resp.Body.Close()
				if resp.StatusCode == http.StatusOK {
					return StatusOf(cfg)
				}
			}
		}
		if time.Now().After(deadline) {
			return Status{}, fmt.Errorf("daemon did not become healthy within %s", startTimeout)
		}
		time.Sleep(pollInterval)
	}
}

// executable returns the opencode-mem binary to re-exec: $OPENCODE_MEM_BIN when set, else
// the running executable.
func executable() (string, error) {
	bin := os.Getenv("OPENCODE_MEM_BIN")
	if bin == "" {
		path, err := os.Executable()
		if err != nil {
			return "", fmt.Errorf("locate opencode-mem binary: %w", err)
		}
		bin = path
	}
	return resolveBinary(bin)
}

// resolveBinary returns an absolute path to bin. A bare name is resolved by
// scanning $PATH with os.Stat rather than exec.LookPath: on GOOS=linux
// LookPath probes with faccessat2, which Android's seccomp filter kills with
// SIGSYS before the lookup can fail gracefully.
func resolveBinary(bin string) (string, error) {
	if bin == "" {
		return "", errors.New("empty opencode-mem binary path")
	}
	if filepath.IsAbs(bin) {
		return bin, nil
	}
	if strings.ContainsRune(bin, filepath.Separator) {
		// A relative path with a separator is resolved against the working
		// directory by exec, never through PATH.
		abs, err := filepath.Abs(bin)
		if err != nil {
			return "", fmt.Errorf("resolve opencode-mem binary %q: %w", bin, err)
		}
		return abs, nil
	}
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir == "" {
			dir = "."
		}
		candidate := filepath.Join(dir, bin)
		fi, err := os.Stat(candidate)
		if err != nil || fi.IsDir() || fi.Mode()&0o111 == 0 {
			continue
		}
		if abs, err := filepath.Abs(candidate); err == nil {
			return abs, nil
		}
		return candidate, nil
	}
	return "", fmt.Errorf("opencode-mem binary %q not found in PATH", bin)
}

// childEnv returns the current environment with OPENCODE_MEM_DATA_DIR replaced by
// dataDir. Any existing entry is dropped first: os.Getenv in the child would
// otherwise return the earlier duplicate, not the value appended last.
func childEnv(dataDir string) []string {
	env := os.Environ()
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if strings.HasPrefix(kv, "OPENCODE_MEM_DATA_DIR=") {
			continue
		}
		out = append(out, kv)
	}
	return append(out, "OPENCODE_MEM_DATA_DIR="+dataDir)
}

// readPID reads the pid from a pidfile.
func readPID(path string) (int, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid <= 0 {
		return 0, fmt.Errorf("invalid pidfile %s", path)
	}
	return pid, nil
}

// readServerInfo reads the discovery document written by serve.
func readServerInfo(path string) (serverInfo, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return serverInfo{}, err
	}
	var info serverInfo
	if err := json.Unmarshal(data, &info); err != nil {
		return serverInfo{}, fmt.Errorf("decode %s: %w", path, err)
	}
	return info, nil
}

// processAlive reports whether pid names a live process.
func processAlive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// pidLooksLikeDaemon reports whether pid belongs to our daemon rather than an
// unrelated process that reused the pid. serverJSONPID is the pid recorded in
// server.json, or 0 when unknown. On systems without /proc the command line
// cannot be read, so liveness and the server.json pid are the only evidence.
func pidLooksLikeDaemon(pid int, serverJSONPID int) bool {
	if !processAlive(pid) {
		return false
	}
	if serverJSONPID != 0 && serverJSONPID != pid {
		return false
	}
	if cmdline := readCmdline(pid); cmdline != "" && !strings.Contains(cmdline, "opencode-mem") {
		return false
	}
	return true
}

// serverJSONPID returns the pid recorded in server.json, or 0 when the file is
// missing or unreadable.
func serverJSONPID(cfg config.Config) int {
	info, err := readServerInfo(cfg.ServerInfoPath)
	if err != nil {
		return 0
	}
	return info.PID
}

// readCmdline returns the command line of pid with NUL separators turned into
// spaces, or "" when it cannot be read (no /proc, permission, or a process
// that has just exited).
func readCmdline(pid int) string {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
	if err != nil {
		return ""
	}
	return strings.ReplaceAll(strings.TrimRight(string(data), "\x00"), "\x00", " ")
}

// rotateLog moves daemon.log to daemon.log.1 once it reaches maxLogSize,
// keeping a single backup.
func rotateLog(path string) error {
	fi, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("stat daemon log: %w", err)
	}
	if fi.Size() < maxLogSize {
		return nil
	}
	backup := path + ".1"
	if err := os.Remove(backup); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove old daemon log backup: %w", err)
	}
	if err := os.Rename(path, backup); err != nil {
		return fmt.Errorf("rotate daemon log: %w", err)
	}
	return nil
}

// logTail returns the last few lines of the daemon log for error messages.
func logTail(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	const max = 2048
	if len(data) > max {
		data = data[len(data)-max:]
	}
	return strings.TrimSpace(string(data))
}

// humanSize formats a byte count with binary units.
func humanSize(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}
