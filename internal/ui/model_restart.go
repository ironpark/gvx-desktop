package ui

import (
	"time"

	"github.com/ironpark/ggui"
	"github.com/ironpark/ggui/ui"

	"github.com/ironpark/gvx-desktop/internal/sandbox"
)

// How a sandbox with a restart policy is started again: after a wait that
// doubles from restartFirstDelay with each run in a row that ended before
// restartSettled, and no more at the restartMaxTries-th of them, which is
// a sandbox that cannot start rather than one that fell over.
const (
	restartFirstDelay = time.Second
	restartSettled    = 10 * time.Second
	restartMaxTries   = 5
)

// restartState is where a sandbox with a restart policy stands.
type restartState struct {
	early int // runs in a row that ended before restartSettled
	gen   int // changes when a waiting restart is given up
}

// restartDelay is the wait before a sandbox is started again that ended
// early times in a row before its last run.
func restartDelay(early int) time.Duration {
	return restartFirstDelay << min(max(early, 0), restartMaxTries)
}

// restartByPolicy starts spec's sandbox again after a wait when its policy
// says so of a run that ended as st, and says so in a toast with the way to
// call it off. again reports a restart that waits; gaveUp one the policy
// asks for and the app no longer makes, after restartMaxTries early ends.
func (m *Model) restartByPolicy(u ggui.UI, spec sandbox.Spec, st sandbox.State) (again, gaveUp bool) {
	if !spec.RestartsAfter(st.Status) {
		return false, false
	}
	if m.restarts == nil {
		m.restarts = map[string]*restartState{}
	}
	rs := m.restarts[spec.ID]
	if rs == nil {
		rs = &restartState{}
		m.restarts[spec.ID] = rs
	}
	if !st.StartedAt.IsZero() && st.ExitedAt.Sub(st.StartedAt) >= restartSettled {
		rs.early = 0
	} else {
		rs.early++
	}
	rs.gen++ // a restart that waited is this one's now, or no one's
	if rs.early >= restartMaxTries {
		rs.early = 0
		return false, true
	}
	delay := restartDelay(rs.early - 1)
	id, gen, ended := spec.ID, rs.gen, st.Status
	m.afterDelay(delay, func(u ggui.UI) {
		if rs := m.restarts[id]; rs == nil || rs.gen != gen || m.quitting {
			return
		}
		// The policy as it is by now, of the end there was: the user may
		// have changed it while the restart waited.
		if spec, ok := m.spec(id); ok && spec.RestartsAfter(ended) && !m.sup.State(id).Status.Active() {
			m.startSandbox(u, id, true)
		}
	})
	title := tr("%s exited", spec.Name)
	if st.Status == sandbox.Failed {
		title = tr("%s failed (exit %d)", spec.Name, st.ExitCode)
	}
	m.Toasts.Push(u, ui.Toast(title, tr("Starting it again in %d s, as its restart policy says.", int(delay/time.Second))).Warning().Duration(8*time.Second).
		Action(tr("Don't restart"), func(ggui.UI) { m.forgetRestart(id) }))
	return true, false
}

// forgetRestart calls off the restart a sandbox waits for, and starts its
// count of early ends again: what a start, a stop, a restore or a delete
// by the user does.
func (m *Model) forgetRestart(id string) {
	if rs := m.restarts[id]; rs != nil {
		rs.early = 0
		rs.gen++
	}
}

// forgetRestarts calls off every restart that waits: what stopping all
// the sandboxes does, which the ones that wait are not among.
func (m *Model) forgetRestarts() {
	for id := range m.restarts {
		m.forgetRestart(id)
	}
}

// afterDelay runs fn on the UI thread after d.
func (m *Model) afterDelay(d time.Duration, fn func(ggui.UI)) {
	if m.after != nil {
		m.after(d, act(fn))
		return
	}
	time.AfterFunc(d, func() { m.post(fn) })
}

// restartPolicyLabel is a restart policy in words.
func restartPolicyLabel(policy string) string {
	switch policy {
	case sandbox.RestartOnFailure:
		return tr("When it fails")
	case sandbox.RestartAlways:
		return tr("Whenever it ends")
	}
	return tr("Never")
}
