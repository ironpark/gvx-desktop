package ui

import (
	"time"

	"github.com/ironpark/ggui/ui"

	"github.com/ironpark/gvx-desktop/internal/sandbox"
)

// How a sandbox with a restart policy is started again: after a wait that
// doubles from restartFirstDelay to restartMaxDelay with each run in a row
// that ended before restartSettled, and no more after restartMaxTries of
// them, which is a sandbox that cannot start rather than one that fell over.
const (
	restartFirstDelay = time.Second
	restartMaxDelay   = time.Minute
	restartSettled    = 10 * time.Second
	restartMaxTries   = 5
)

// restartState is where a sandbox with a restart policy stands.
type restartState struct {
	tries int // runs in a row that ended before restartSettled
	gen   int // changes when a waiting restart is given up
}

// restartDelay is the wait before a sandbox is started again that ended
// early tries times in a row before this one.
func restartDelay(tries int) time.Duration {
	return min(restartFirstDelay<<min(tries, 16), restartMaxDelay)
}

// restartByPolicy starts spec's sandbox again after a wait when its policy
// says so of a run that ended as st, and says so in a toast with the way to
// call it off. again reports a restart that waits; gaveUp one the policy
// asks for and the app no longer makes, after restartMaxTries early ends.
func (m *Model) restartByPolicy(spec sandbox.Spec, st sandbox.State) (again, gaveUp bool) {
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
		rs.tries = 0
	}
	if rs.tries >= restartMaxTries {
		rs.tries = 0
		return false, true
	}
	delay := restartDelay(rs.tries)
	rs.tries++
	rs.gen++
	id, gen := spec.ID, rs.gen
	m.afterDelay(delay, func() {
		if rs := m.restarts[id]; rs == nil || rs.gen != gen || m.quitting {
			return
		}
		if spec, ok := m.spec(id); ok && spec.RestartsAfter(sandbox.Failed) {
			m.startSandbox(id, true)
		}
	})
	title := tr("%s exited", spec.Name)
	if st.Status == sandbox.Failed {
		title = tr("%s failed (exit %d)", spec.Name, st.ExitCode)
	}
	m.Toasts.Push(ui.Toast(title, tr("Starting it again in %d s, as its restart policy says.", int(delay/time.Second))).Warning().Duration(8*time.Second).
		Action(tr("Don't restart"), func() { m.forgetRestart(id) }))
	return true, false
}

// forgetRestart calls off the restart a sandbox waits for, and starts its
// count of early ends again: what a start or a stop by the user does.
func (m *Model) forgetRestart(id string) {
	if rs := m.restarts[id]; rs != nil {
		rs.tries = 0
		rs.gen++
	}
}

// afterDelay runs fn on the UI thread after d.
func (m *Model) afterDelay(d time.Duration, fn func()) {
	if m.after != nil {
		m.after(d, fn)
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
