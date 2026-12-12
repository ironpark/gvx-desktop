package rungv

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// v0.38's noatime and v0.39's structured -net are read from run's usage.
func TestFeaturesV039(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script stub")
	}
	stub := func(t *testing.T, mount, net string) Features {
		t.Helper()
		bin := filepath.Join(t.TempDir(), "rungvx")
		t.Cleanup(func() { ForgetFeatures(bin) })
		script := `#!/bin/sh
if [ "$1" = "run" ] && [ "$2" = "-help" ]; then
cat <<'EOF'
Usage: rungvx run [flags] IMAGE
  -mount value
    	` + mount + `
  -net string
    	` + net + `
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
	// The texts of v0.37 and of v0.39, as the binaries print them.
	old := stub(t,
		"Mount with Docker syntax: type=bind|volume|tmpfs|overlay,src=...,dst=...[,upper=...][,size=...][,ephemeral][,tmpfs-size=...][,readonly][,driver=ext4lite|hostfs][,symlinks=virtual|contained|host][,perms=virtual|host][,meta-dir=...][,scratch]",
		"Network backend: nat (or bridge), wg, or none")
	if old.NetSpec || old.NoAtime {
		t.Errorf("v0.37: NetSpec %v, NoAtime %v, want neither", old.NetSpec, old.NoAtime)
	}
	cur := stub(t,
		"Mount with Docker syntax: type=bind|volume|tmpfs|overlay,src=...,dst=...[,upper=...][,size=...][,ephemeral][,noatime][,tmpfs-size=...][,readonly][,driver=ext4lite|hostfs][,symlinks=virtual|contained|host][,perms=virtual|host][,meta-dir=...][,scratch]",
		`Network backend: nat[,isolate-lan,policy=FILE,tx-bps=N,rx-bps=N] (or bridge), wg[,conf=FILE], none, or link,layer=l3,socket=PATH (default "nat")`)
	if !cur.NetSpec || !cur.NoAtime {
		t.Errorf("v0.39: NetSpec %v, NoAtime %v, want both", cur.NetSpec, cur.NoAtime)
	}
}
