package main

import (
	"errors"
	"io"
	"os"
	"testing"
)

func TestDataDirFlagOverridesEnv(t *testing.T) {
	t.Setenv("OPENCODE_MEM_DATA_DIR", "/tmp/from-env")
	c := newRootCmd()
	c.SetArgs([]string{"--data-dir", "/tmp/from-flag"})
	c.SetOut(io.Discard)
	c.SetErr(io.Discard)
	if err := c.Execute(); err != nil {
		t.Fatal(err)
	}
	if got := os.Getenv("OPENCODE_MEM_DATA_DIR"); got != "/tmp/from-flag" {
		t.Fatalf("OPENCODE_MEM_DATA_DIR = %q, want %q", got, "/tmp/from-flag")
	}
}

func TestUnknownCommandIsUsageError(t *testing.T) {
	c := newRootCmd()
	c.SetArgs([]string{"nope"})
	c.SetOut(io.Discard)
	c.SetErr(io.Discard)
	err := c.Execute()
	var ue usageError
	if !errors.As(err, &ue) {
		t.Fatalf("want usage error, got %v", err)
	}
}

func TestUnknownFlagIsUsageError(t *testing.T) {
	c := newRootCmd()
	c.SetArgs([]string{"--bogus"})
	c.SetOut(io.Discard)
	c.SetErr(io.Discard)
	err := c.Execute()
	var ue usageError
	if !errors.As(err, &ue) {
		t.Fatalf("want usage error, got %v", err)
	}
}
