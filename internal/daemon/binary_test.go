package daemon

import (
	"os"
	"path/filepath"
	"testing"
)

func TestResolveBinaryAbsolutePathPassthrough(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "opencode-mem")
	writeExecutable(t, bin)

	got, err := resolveBinary(bin)
	if err != nil {
		t.Fatal(err)
	}
	if got != bin {
		t.Fatalf("got %q, want %q", got, bin)
	}
}

func TestResolveBinaryFindsBareNameInPATH(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "opencode-mem")
	writeExecutable(t, bin)
	t.Setenv("PATH", dir)

	got, err := resolveBinary("opencode-mem")
	if err != nil {
		t.Fatal(err)
	}
	if got != bin {
		t.Fatalf("got %q, want %q", got, bin)
	}
}

func TestResolveBinaryMissingNameErrors(t *testing.T) {
	t.Setenv("PATH", t.TempDir())

	if _, err := resolveBinary("opencode-mem"); err == nil {
		t.Fatal("expected an error for a binary that is not in PATH")
	}
}

func TestResolveBinarySkipsNonExecutableFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "opencode-mem"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)

	if _, err := resolveBinary("opencode-mem"); err == nil {
		t.Fatal("expected a non-executable file to be skipped")
	}
}

func TestExecutableResolvesBareOpenCodeMemBin(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "opencode-mem")
	writeExecutable(t, bin)
	t.Setenv("OPENCODE_MEM_BIN", "opencode-mem")
	t.Setenv("PATH", dir)

	got, err := executable()
	if err != nil {
		t.Fatal(err)
	}
	if got != bin {
		t.Fatalf("got %q, want %q", got, bin)
	}
}

func writeExecutable(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}
