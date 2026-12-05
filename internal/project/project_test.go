package project

import (
	"os/exec"
	"testing"
)

func TestResolveFallsBackToBasename(t *testing.T) {
	got, err := Resolve(t.TempDir() + "/MyRepo")
	if err != nil {
		t.Fatal(err)
	}
	if got != "myrepo" {
		t.Fatalf("got %q", got)
	}
}

func TestNormalize(t *testing.T) {
	if Normalize("  Gentleman-Programming/Opencode-Mem ") != "opencode-mem" {
		t.Fatal(Normalize("  Gentleman-Programming/Opencode-Mem "))
	}
}

func TestNormalizeStripsGitSuffixAndSpaces(t *testing.T) {
	if got := Normalize(" My Project.GIT "); got != "my-project" {
		t.Fatalf("got %q", got)
	}
}

func TestResolveUsesGitOrigin(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	dir := t.TempDir()
	run(t, dir, "git", "init")
	run(t, dir, "git", "remote", "add", "origin", "https://github.com/Gentleman-Programming/Opencode-Mem.git")

	got, err := Resolve(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got != "opencode-mem" {
		t.Fatalf("got %q", got)
	}
}

func TestResolveUsesSSHOriginWithoutGitSuffix(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	dir := t.TempDir()
	run(t, dir, "git", "init")
	run(t, dir, "git", "remote", "add", "origin", "git@github.com:gentleman-programming/opencode-mem")

	got, err := Resolve(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got != "opencode-mem" {
		t.Fatalf("got %q", got)
	}
}

func run(t *testing.T, dir, name string, args ...string) {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s %v: %v\n%s", name, args, err, out)
	}
}
