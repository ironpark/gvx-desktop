package ui

import (
	"slices"
	"testing"
	"time"

	"github.com/ironpark/ggui"
	"github.com/ironpark/gvx-desktop/internal/sandbox"
)

func TestRestartDelayDoubles(t *testing.T) {
	want := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second}
	for early, w := range want {
		if got := restartDelay(early); got != w {
			t.Errorf("restartDelay(%d) = %s, want %s", early, got, w)
		}
	}
	if got := restartDelay(-1); got != time.Second {
		t.Errorf("restartDelay after a run that lasted = %s", got)
	}
	if got := restartDelay(1 << 20); got <= 0 {
		t.Errorf("restartDelay of many early ends = %s", got)
	}
}

// A sandbox with a restart policy is started again after a wait that grows
// with each early end, is left alone after too many of them, and starts
// its count again after a run that lasted or a start by the user.
func TestRestartByPolicy(t *testing.T) {
	m, p, _ := kubeModel(t, true)
	frames(p)
	var waits []time.Duration
	var pending []func()
	m.after = func(d time.Duration, fn func()) { waits = append(waits, d); pending = append(pending, fn) }
	start := time.Now()
	ended := func(status sandbox.Status, lasted time.Duration) sandbox.State {
		return sandbox.State{Status: status, StartedAt: start, ExitedAt: start.Add(lasted), ExitCode: 1}
	}
	onFailure := sandbox.Spec{ID: "a", Name: "a", Image: "alpine", Restart: sandbox.RestartOnFailure}
	always := sandbox.Spec{ID: "b", Name: "b", Image: "alpine", Restart: sandbox.RestartAlways}
	none := sandbox.Spec{ID: "c", Name: "c", Image: "alpine"}

	for _, c := range []struct {
		spec   sandbox.Spec
		status sandbox.Status
		want   bool
	}{
		{none, sandbox.Failed, false},
		{onFailure, sandbox.Exited, false},
		{onFailure, sandbox.Stopped, false},
		{always, sandbox.Stopped, false},
		{always, sandbox.Exited, true},
	} {
		if again, gaveUp := call2(func(u ggui.UI) (bool, bool) { return m.restartByPolicy(u, c.spec, ended(c.status, time.Second)) }); again != c.want || gaveUp {
			t.Errorf("%s after status %d: again %v, gave up %v", c.spec.Restart, c.status, again, gaveUp)
		}
	}

	// The fifth early end in a row is the one it gives up at, as the toast
	// and the help say, after waits of 1, 2, 4 and 8 seconds.
	waits = nil
	for i := range restartMaxTries - 1 {
		if again, _ := call2(func(u ggui.UI) (bool, bool) {
			return m.restartByPolicy(u, onFailure, ended(sandbox.Failed, time.Second))
		}); !again {
			t.Fatalf("early end %d was not started again", i+1)
		}
	}
	if want := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second}; !slices.Equal(waits, want) {
		t.Errorf("waits = %v, want %v", waits, want)
	}
	if again, gaveUp := call2(func(u ggui.UI) (bool, bool) {
		return m.restartByPolicy(u, onFailure, ended(sandbox.Failed, time.Second))
	}); again || !gaveUp {
		t.Errorf("at early end %d: again %v, gave up %v", restartMaxTries, again, gaveUp)
	}

	// A run that lasted starts the count again, and so does the user.
	waits = nil
	ggui.RunAction(func(u ggui.UI) { m.restartByPolicy(u, onFailure, ended(sandbox.Failed, time.Second)) })
	ggui.RunAction(func(u ggui.UI) { m.restartByPolicy(u, onFailure, ended(sandbox.Failed, time.Minute)) })
	ggui.RunAction(func(u ggui.UI) { m.restartByPolicy(u, onFailure, ended(sandbox.Failed, time.Second)) })
	m.forgetRestart(onFailure.ID)
	ggui.RunAction(func(u ggui.UI) { m.restartByPolicy(u, onFailure, ended(sandbox.Failed, time.Second)) })
	if want := []time.Duration{time.Second, time.Second, time.Second, time.Second}; !slices.Equal(waits, want) {
		t.Errorf("waits = %v, want %v", waits, want)
	}

	// Stopping every sandbox calls off the restarts that wait, which are
	// of sandboxes that do not run and so are none it stops.
	ggui.RunAction(func(u ggui.UI) { m.restartByPolicy(u, always, ended(sandbox.Exited, time.Second)) })
	gen := m.restarts[always.ID].gen
	m.forgetRestarts()
	if m.restarts[always.ID].gen == gen {
		t.Error("stopping all left a restart waiting")
	}

	// A restart the user called off, or of a sandbox that is gone, starts
	// nothing: neither reaches the supervisor.
	for _, fn := range pending {
		fn()
	}
}

func TestRestartPolicyOfASpec(t *testing.T) {
	s := sandbox.Spec{Name: "a", Image: "alpine", Restart: "sometimes"}
	if err := s.Validate(); err == nil {
		t.Error("an unknown restart policy passed validation")
	}
	d := DraftFrom(sandbox.Spec{Name: "a", Image: "alpine"})
	if d.Restart != sandbox.RestartNo {
		t.Errorf("draft of no policy = %q", d.Restart)
	}
	if got, err := d.Spec(); err != nil || got.Restart != "" {
		t.Errorf("spec of no policy = %q, %v", got.Restart, err)
	}
	d.Restart = sandbox.RestartAlways
	if got, err := d.Spec(); err != nil || got.Restart != sandbox.RestartAlways || DraftFrom(got).Restart != sandbox.RestartAlways {
		t.Errorf("round trip of always = %q, %v", got.Restart, err)
	}
}
