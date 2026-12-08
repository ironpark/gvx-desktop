package rungv

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// What v0.35 brought is read from the usage text: the host user and the
// overlay's scratch from run's, and the user a restore takes from its own.
func TestFeaturesV035(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script stub")
	}
	stub := func(t *testing.T, mount, user, restoreUser string) Features {
		t.Helper()
		bin := filepath.Join(t.TempDir(), "rungvx")
		t.Cleanup(func() { ForgetFeatures(bin) })
		script := `#!/bin/sh
if [ "$1" = "run" ] && [ "$2" = "-help" ]; then
cat <<'EOF'
Usage: rungvx run [flags] IMAGE
  -control-token-file string
  -keep-blobs
  -mount value
    	` + mount + `
  -user string
    	` + user + `
EOF
exit 2
fi
if [ "$1" = "restore" ] && [ "$2" = "-help" ]; then
cat <<'EOF'
Usage: rungvx restore [flags]
  -attach-bind value
  -serve value
` + restoreUser + `
EOF
exit 2
fi
exit 0
`
		if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		return (&Client{Path: bin}).Features(context.Background())
	}
	// The texts of v0.34 and of v0.36, as the binaries print them.
	old := stub(t,
		"Mount with Docker syntax: type=bind|volume|tmpfs|overlay,src=...,dst=...[,upper=...][,size=...][,ephemeral][,tmpfs-size=...][,readonly][,driver=ext4lite|hostfs][,symlinks=virtual|contained][,perms=virtual|host][,meta-dir=...]",
		"Run as user[:group], by name or number", "")
	if old.HostUser || old.OverlayOptions || old.RestoreUser {
		t.Errorf("v0.34: HostUser %v, OverlayOptions %v, RestoreUser %v, want none", old.HostUser, old.OverlayOptions, old.RestoreUser)
	}
	if !old.HostPerms || !old.RestoreLiveMounts {
		t.Errorf("v0.34: HostPerms %v, RestoreLiveMounts %v, want both", old.HostPerms, old.RestoreLiveMounts)
	}
	cur := stub(t,
		"Mount with Docker syntax: type=bind|volume|tmpfs|overlay,src=...,dst=...[,upper=...][,size=...][,ephemeral][,tmpfs-size=...][,readonly][,driver=ext4lite|hostfs][,symlinks=virtual|contained|host][,perms=virtual|host][,meta-dir=...][,scratch]",
		`Run as user[:group] by name or ID, or "host" on Unix hosts for the host user and groups`,
		"  -user string\n    \tRun as user[:group] by name or ID")
	if !cur.HostUser || !cur.OverlayOptions || !cur.RestoreUser {
		t.Errorf("v0.36: HostUser %v, OverlayOptions %v, RestoreUser %v, want all", cur.HostUser, cur.OverlayOptions, cur.RestoreUser)
	}
}
