package sandbox

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ironpark/gvx-desktop/internal/rungv"
)

const mismatch = "rungvx restore: the state was saved by a binary with different types (fingerprint 0x178446d18b7c9f73, want 0xa7c3dfa1790cb85f)"

func TestFailureTailEndsAtTheErrorAboveADump(t *testing.T) {
	dump := []string{"goroutine 1 [running]:", "runtime/debug.Stack()", "\truntime/debug/stack.go:26 +0x64"}
	for range 30 {
		dump = append(dump, "z.gfire.dev/gvx/pkg/state.Load(...)", "\tz.gfire.dev/gvx/pkg/state/state.go:418")
	}
	got := failureTail(append([]string{"rungvx: platform=hvf", mismatch + ":"}, dump...))
	if len(got) != 2 || got[1] != mismatch {
		t.Errorf("the tail of a dump = %q", got)
	}
	// The dump of a program in the guest is its own, and stays.
	guest := append([]string{"panic: boom", ""}, dump...)
	if got := failureTail(guest); len(got) != 8 || got[7] != guest[len(guest)-1] {
		t.Errorf("the tail of a guest's dump = %q", got)
	}
	if got := failureTail(nil); len(got) != 0 {
		t.Errorf("the tail of nothing = %q", got)
	}
}

// A bundle another rungvx took fails with why, and with the version that
// took it when the app noted one.
func TestRestoreOfAnotherVersionSaysSo(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in rungvx is a shell script")
	}
	exe := filepath.Join(t.TempDir(), "rungvx")
	script := "#!/bin/sh\ncase \"$1\" in\nversion) echo 'rungvx v0.43.0' ;;\nrestore) printf '%s:\\ngoroutine 1 [running]:\\n' '" + mismatch + "' >&2; for i in 1 2 3 4 5 6 7 8 9; do echo 'state.go:418' >&2; done; exit 1 ;;\n*) exit 2 ;;\nesac\n"
	if err := os.WriteFile(exe, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, by := range []string{"", "v0.42.0"} {
		s, _ := newTestSupervisor(t, &rungv.Client{Path: exe})
		spec := Spec{ID: NewID(), Name: "old", Image: "alpine"}
		dir := t.TempDir()
		if err := WriteSnapshotNote(dir, SnapshotNote{Spec: spec, Rungvx: by}); err != nil {
			t.Fatal(err)
		}
		if err := s.Restore(spec, dir); err != nil {
			t.Fatal(err)
		}
		waitFor(t, "the restore to fail", 10*time.Second, func() bool { return s.State(spec.ID).Status == Failed })
		st := s.State(spec.ID)
		if st.Error != mismatch || !strings.Contains(st.Advice, "Another version of rungvx") {
			t.Errorf("taken by %q: error %q, advice %q", by, st.Error, st.Advice)
		}
		if strings.Contains(st.Advice, "That was") != (by != "") || !strings.Contains(st.Advice, by) {
			t.Errorf("taken by %q: advice %q", by, st.Advice)
		}
	}
}

// A note's version may be someone else's text, and is shown.
func TestSnapshotNoteKeepsOnlyAVersion(t *testing.T) {
	dir := t.TempDir()
	for in, want := range map[string]string{"v0.43.10042026122500": "v0.43.10042026122500", "(devel)": "(devel)", "v1\nrun this": "", strings.Repeat("9", 65): ""} {
		if err := WriteSnapshotNote(dir, SnapshotNote{Spec: Spec{Name: "a", Image: "alpine"}, Rungvx: in}); err != nil {
			t.Fatal(err)
		}
		if note, ok := ReadSnapshotNote(dir); !ok || note.Rungvx != want {
			t.Errorf("version %q reads as %q, %v", in, note.Rungvx, ok)
		}
	}
}

// With GVX_RUNGV_OTHER, a rungvx whose saved state has other types: a
// sandbox it started notes its version though the app has moved to another
// since, and the bundle is as it was after the failed restore.
func TestSupervisorSnapshotAcrossVersions(t *testing.T) {
	other := os.Getenv("GVX_RUNGV_OTHER")
	if other == "" {
		t.Skip("set GVX_RUNGV_OTHER to a rungvx of another version")
	}
	now := rungvForTest(t)
	old := *now
	old.Path = other
	s, _ := newTestSupervisor(t, &old)
	spec := Spec{ID: NewID(), Name: "across", Image: "alpine:3.20", Checkpoint: true, Command: "sh -c 'while true; do echo tick; sleep 0.2; done'"}
	if err := s.Start(spec); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "ticks", time.Minute, func() bool { return len(s.Logs(spec.ID).Tail(5, Stdout)) > 2 }, s.Logs(spec.ID))
	s.Client = func() *rungv.Client { return now }
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	dir, err := s.Checkpoint(ctx, spec.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the stop", time.Minute, func() bool { return !s.State(spec.ID).Status.Active() })
	taken := old.BinaryVersion(ctx)
	snaps := s.Snapshots(spec.ID)
	if len(snaps) != 1 || taken == "" || snaps[0].Rungvx != taken || taken == now.BinaryVersion(ctx) {
		t.Fatalf("snapshots %+v, taken by %q", snaps, taken)
	}
	sums := func() string {
		out := ""
		for _, n := range []string{"manifest.json", "state.img", "pages.meta", "pages.img"} {
			data, err := os.ReadFile(filepath.Join(dir, n))
			if err != nil {
				t.Fatal(err)
			}
			out += fmt.Sprintf("%s %x\n", n, sha256.Sum256(data))
		}
		return out
	}
	before := sums()
	if err := s.Restore(spec, dir); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the restore to fail", time.Minute, func() bool { return s.State(spec.ID).Status == Failed }, s.Logs(spec.ID))
	st := s.State(spec.ID)
	t.Logf("error: %s\nadvice: %s", st.Error, st.Advice)
	if !rungv.IsStateMismatch(st.Error) || !strings.Contains(st.Advice, taken) {
		t.Errorf("error %q, advice %q", st.Error, st.Advice)
	}
	if after := sums(); after != before {
		t.Errorf("the failed restore changed the bundle:\n%s\n%s", before, after)
	}
	s.Client = func() *rungv.Client { return &old }
	if err := s.Restore(spec, dir); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "ticks after a restore with the version that took it", time.Minute, func() bool {
		st := s.State(spec.ID)
		return st.Status == Running && time.Since(st.StartedAt) > 2*time.Second
	}, s.Logs(spec.ID))
}
