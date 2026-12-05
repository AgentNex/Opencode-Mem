package project

import (
	"os"
	"path/filepath"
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

func TestNormalizeTrailingSlash(t *testing.T) {
	if got := Normalize("https://github.com/AgentNex/Opencode-Mem/"); got != "opencode-mem" {
		t.Fatalf("got %q", got)
	}
}

func TestResolveUsesHTTPSOrigin(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, ".git", "config"), `[core]
	repositoryformatversion = 0
[remote "origin"]
	url = https://github.com/AgentNex/Opencode-Mem.git
	fetch = +refs/heads/*:refs/remotes/origin/*
`)
	if got := mustResolve(t, dir); got != "opencode-mem" {
		t.Fatalf("got %q", got)
	}
}

func TestResolveUsesSSHOriginWithoutGitSuffix(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, ".git", "config"), `[remote "origin"]
	url = git@github.com:AgentNex/Opencode-Mem
`)
	if got := mustResolve(t, dir); got != "opencode-mem" {
		t.Fatalf("got %q", got)
	}
}

func TestResolveHandlesSectionCaseQuotesAndWhitespace(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, ".git", "config"), `[REMOTE "origin"]
   url   =   "https://github.com/AgentNex/Opencode-Mem.git"
`)
	if got := mustResolve(t, dir); got != "opencode-mem" {
		t.Fatalf("got %q", got)
	}
}

func TestResolveWalksUpFromSubdirectory(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, ".git", "config"), `[remote "origin"]
	url = https://github.com/AgentNex/Opencode-Mem.git
`)
	sub := filepath.Join(dir, "a", "b")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := mustResolve(t, sub); got != "opencode-mem" {
		t.Fatalf("got %q", got)
	}
}

func TestResolveFollowsWorktreeGitdirAndCommonDir(t *testing.T) {
	main := t.TempDir()
	writeFile(t, filepath.Join(main, ".git", "config"), `[remote "origin"]
	url = https://github.com/AgentNex/Opencode-Mem.git
`)
	gitDir := filepath.Join(main, ".git", "worktrees", "wt")
	writeFile(t, filepath.Join(gitDir, "commondir"), "../..\n")

	worktree := t.TempDir()
	writeFile(t, filepath.Join(worktree, ".git"), "gitdir: "+gitDir+"\n")
	if got := mustResolve(t, worktree); got != "opencode-mem" {
		t.Fatalf("got %q", got)
	}
}

func TestResolveUsesGitdirConfigWithoutCommonDir(t *testing.T) {
	// A submodule's .git file points straight at a git dir that holds its
	// own config; there is no commondir to follow.
	sub := t.TempDir()
	gitDir := filepath.Join(sub, "modules", "dep")
	writeFile(t, filepath.Join(gitDir, "config"), `[remote "origin"]
	url = git@github.com:AgentNex/Opencode-Mem.git
`)
	worktree := t.TempDir()
	writeFile(t, filepath.Join(worktree, ".git"), "gitdir: "+gitDir+"\n")
	if got := mustResolve(t, worktree); got != "opencode-mem" {
		t.Fatalf("got %q", got)
	}
}

func TestResolveFallsBackWhenNoOrigin(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, ".git", "config"), `[core]
	bare = false
[remote "upstream"]
	url = https://github.com/AgentNex/Opencode-Mem.git
`)
	if got, want := mustResolve(t, dir), Normalize(filepath.Base(dir)); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestResolveFallsBackWhenConfigUnparseable(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, ".git", "config"), "this is not git config\n")
	if got, want := mustResolve(t, dir), Normalize(filepath.Base(dir)); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestResolveFallsBackWhenGitFileUnparseable(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, ".git"), "not a gitdir pointer\n")
	if got, want := mustResolve(t, dir), Normalize(filepath.Base(dir)); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestResolveTrailingSlashOrigin(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, ".git", "config"), `[remote "origin"]
	url = https://github.com/AgentNex/Opencode-Mem/
`)
	if got := mustResolve(t, dir); got != "opencode-mem" {
		t.Fatalf("got %q", got)
	}
}

func mustResolve(t *testing.T, dir string) string {
	t.Helper()
	got, err := Resolve(dir)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
