//go:build !windows

package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ironpark/ggui"

	"github.com/ironpark/gvx-desktop/internal/rungv"
	"github.com/ironpark/gvx-desktop/internal/sandbox"
	"github.com/ironpark/gvx-desktop/internal/store"
)

// A sandbox set to start again after a failure is started again when its
// guest ends with an error, and stays stopped once the user stops it.
func TestSandboxStartsAgainAfterAFailure(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	path, runs := filepath.Join(dir, "rungv"), filepath.Join(dir, "runs")
	t.Cleanup(func() { rungv.ForgetFeatures(path) })
	// The first two runs end with an error; the third stays up.
	script := `#!/bin/sh
[ "$1" = "run" ] && [ "$2" = "-help" ] && exit 2
[ "$1" = "run" ] || exit 0
echo run >> "` + runs + `"
[ "$(wc -l < "` + runs + `")" -lt 3 ] && exit 1
echo 'up' >&2
trap 'exit 0' INT TERM
while true; do sleep 0.05; done
`
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	st := store.Store{Dir: t.TempDir()}
	m, p := launch(t, st, path)
	m.sup.StopGrace = nil // the stand-in ends at its interrupt
	var waits []time.Duration
	m.after = func(d time.Duration, fn func()) { waits = append(waits, d); m.host.Post(fn) }

	ggui.RunAction(func(u ggui.UI) { m.NewSandbox(u, "alpine") })
	d := snapshot(m.Draft)
	d.Name, d.Image, d.ReadyPattern, d.Restart = "worker", "alpine", "up", sandbox.RestartOnFailure
	ggui.RunAction(func(u ggui.UI) { u.Set(m.Draft, d) })
	if !call(func(u ggui.UI) bool { return m.SaveDraft(u, true) }) {
		t.Fatalf("the draft was not saved: %s", snapshot(m.DraftError))
	}
	var id string
	for _, s := range snapshot(m.Specs) {
		if s.Name == "worker" {
			id = s.ID
		}
	}
	count := func() int {
		b, _ := os.ReadFile(runs)
		return strings.Count(string(b), "run")
	}
	until(t, p, "the third run to be up", func() bool { return count() == 3 && m.sup.State(id).Status == sandbox.Running })
	if len(waits) != 2 || waits[0] != time.Second || waits[1] != 2*time.Second {
		t.Errorf("waits before the restarts = %v, want 1s and 2s", waits)
	}

	ggui.RunAction(func(u ggui.UI) { m.StopSandbox(u, id) })
	until(t, p, "the sandbox to stop", func() bool { return !m.sup.State(id).Status.Active() })
	for range 5 {
		p.Frame()
	}
	if st := m.sup.State(id); st.Status.Active() || count() != 3 || len(waits) != 2 {
		t.Errorf("a sandbox the user stopped was started again: status %v, %d runs, waits %v", st.Status, count(), waits)
	}
}
