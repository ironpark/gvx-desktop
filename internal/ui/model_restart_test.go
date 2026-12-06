package ui

import (
	"testing"
	"time"

	"github.com/ironpark/gvx-desktop/internal/sandbox"
)

func TestRestartDelayDoublesToAMinute(t *testing.T) {
	want := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second, 32 * time.Second, time.Minute, time.Minute}
	for tries, w := range want {
		if got := restartDelay(tries); got != w {
			t.Errorf("restartDelay(%d) = %s, want %s", tries, got, w)
		}
	}
	if got := restartDelay(1 << 20); got != time.Minute {
		t.Errorf("restartDelay of many tries = %s", got)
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
		if again, gaveUp := m.restartByPolicy(c.spec, ended(c.status, time.Second)); again != c.want || gaveUp {
			t.Errorf("%s after status %d: again %v, gave up %v", c.spec.Restart, c.status, again, gaveUp)
		}
	}

	waits = nil
	for i := range restartMaxTries {
		if again, _ := m.restartByPolicy(onFailure, ended(sandbox.Failed, time.Second)); !again {
			t.Fatalf("early end %d was not started again", i+1)
		}
	}
	if len(waits) != restartMaxTries || waits[0] != time.Second || waits[restartMaxTries-1] != restartDelay(restartMaxTries-1) {
		t.Errorf("waits = %v", waits)
	}
	if again, gaveUp := m.restartByPolicy(onFailure, ended(sandbox.Failed, time.Second)); again || !gaveUp {
		t.Errorf("after %d early ends: again %v, gave up %v", restartMaxTries, again, gaveUp)
	}

	// A run that lasted starts the count again, and so does the user.
	waits = nil
	m.restartByPolicy(onFailure, ended(sandbox.Failed, time.Second))
	m.restartByPolicy(onFailure, ended(sandbox.Failed, time.Minute))
	m.restartByPolicy(onFailure, ended(sandbox.Failed, time.Second))
	m.forgetRestart(onFailure.ID)
	m.restartByPolicy(onFailure, ended(sandbox.Failed, time.Second))
	if want := []time.Duration{time.Second, time.Second, 2 * time.Second, time.Second}; len(waits) != 4 || waits[0] != want[0] || waits[1] != want[1] || waits[2] != want[2] || waits[3] != want[3] {
		t.Errorf("waits = %v, want %v", waits, want)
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
