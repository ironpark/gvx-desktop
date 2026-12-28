package rungv

import (
	"os/exec"
	"strings"
	"testing"
)

func TestExcludeFromBackup(t *testing.T) {
	dir := t.TempDir()
	excludeFromBackup(dir)
	out, err := exec.Command("/usr/bin/xattr", "-p", excludeAttr, dir).Output()
	if err != nil || !strings.Contains(string(out), "com.apple.backupd") {
		t.Fatalf("attribute = %q, %v", out, err)
	}
	// What reads the property list agrees that it is one.
	cmd := exec.Command("/usr/bin/plutil", "-p", "-")
	cmd.Stdin = strings.NewReader(backupExcluded)
	if out, err := cmd.CombinedOutput(); err != nil || strings.TrimSpace(string(out)) != `"com.apple.backupd"` {
		t.Errorf("plutil: %q, %v", out, err)
	}
}
