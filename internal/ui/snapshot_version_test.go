//go:build !windows

package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ironpark/ggui"

	"github.com/ironpark/gvx-desktop/internal/sandbox"
	"github.com/ironpark/gvx-desktop/internal/store"
)

// A snapshot of another rungvx restores only once the user said so; one of
// this rungvx, or of one not known, restores at once.
func TestRestoreAsksAboutAnotherRungvx(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := t.TempDir()
	path, restores := filepath.Join(root, "rungvx"), filepath.Join(root, "restores")
	script := "#!/bin/sh\ncase \"$1\" in\nversion) echo 'rungvx v0.43.10042026122500' ;;\nrestore) case \"$*\" in *-help*) exit 2 ;; esac; echo x >> '" + restores + "' ;;\n*) exit 2 ;;\nesac\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	spec := sandbox.Spec{ID: sandbox.NewID(), Name: "db", Image: "alpine"}
	st := store.Store{Dir: filepath.Join(root, "app")}
	if err := st.SaveSandboxes([]sandbox.Spec{spec}); err != nil {
		t.Fatal(err)
	}
	m, p := launch(t, st, path)
	SetLanguage(LangEnglish)
	t.Cleanup(func() { SetLanguage(LangEnglish) })
	ran := func() int { data, _ := os.ReadFile(restores); return strings.Count(string(data), "x") }
	want := 0
	for _, c := range []struct {
		by   string
		asks bool
	}{{"", false}, {"v0.43.10042026122500", false}, {"v0.42.10012026121400", true}} {
		snap := sandbox.Snapshot{SandboxID: spec.ID, Dir: t.TempDir(), Name: "s", Time: time.Now(), Rungvx: c.by}
		ggui.RunAction(func(u ggui.UI) { m.Restore(u, snap) })
		if open := snapshot(m.ConfirmOpen); open != c.asks {
			t.Fatalf("taken by %q: asked %v", c.by, open)
		}
		if c.asks {
			if text := snapshot(m.ConfirmText); !strings.Contains(text, "v0.42.1001,") || !strings.Contains(text, "v0.43.1004 now") || !snapshot(m.ConfirmSafe) {
				t.Errorf("asked %q", text)
			}
			if ran() != want {
				t.Error("restored before the answer")
			}
			ggui.RunAction(m.RunConfirmed)
		}
		want++
		until(t, p, "the restore to run and end", func() bool { return ran() == want && !m.sup.State(spec.ID).Status.Active() })
	}
}
