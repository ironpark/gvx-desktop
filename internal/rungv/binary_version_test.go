//go:build !windows

package rungv

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The version is asked of a binary once, and again when an update replaced it.
func TestBinaryVersionFollowsTheFile(t *testing.T) {
	dir := t.TempDir()
	path, runs := filepath.Join(dir, "rungvx"), filepath.Join(dir, "runs")
	write := func(version string) {
		t.Helper()
		if err := os.WriteFile(path, []byte("#!/bin/sh\necho x >> "+runs+"\necho 'rungvx "+version+"'\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	c := &Client{Path: path}
	if v := c.BinaryVersion(t.Context()); v != "" {
		t.Errorf("no binary says %q", v)
	}
	for _, want := range []string{"v0.42.0", "v0.43.10"} {
		write(want)
		for range 3 {
			if v := c.BinaryVersion(t.Context()); v != want {
				t.Errorf("version = %q, want %q", v, want)
			}
		}
	}
	if data, _ := os.ReadFile(runs); strings.Count(string(data), "x") != 2 {
		t.Errorf("ran %q", data)
	}
	if v := (*Client)(nil).BinaryVersion(t.Context()); v != "" {
		t.Errorf("no client says %q", v)
	}
}
