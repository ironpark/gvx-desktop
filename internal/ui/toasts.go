package ui

import (
	"slices"

	"github.com/ironpark/ggui"
	"github.com/ironpark/ggui/ui"
)

// toastLimit is how many notices show at once: a newer one takes the
// oldest's place.
const toastLimit = 3

// toaster shows the app's notices. The window hosts each one; this keeps
// those it showed that are still up, so that no more than toastLimit are.
type toaster struct {
	shown []*toast
}

// toast is a notice that was shown, to say more in as its work goes on.
type toast struct {
	notice ui.ToastHandle
}

// Push shows a notice.
func (t *toaster) Push(u ggui.UI, e ui.ToastEntry) *toast {
	n := &toast{notice: e.Show(u)}
	// Those that have gone since, closed or out of time, are forgotten.
	t.shown = append(slices.DeleteFunc(t.shown, func(o *toast) bool { return !o.notice.Active() }), n)
	for len(t.shown) > toastLimit {
		t.shown[0].notice.Dismiss()
		t.shown = slices.Delete(t.shown, 0, 1)
	}
	return n
}

// Update puts e in the place of a notice that was shown, where it stands:
// the progress of what it reports, or how it ended. A notice that has gone
// stays gone.
func (t *toaster) Update(u ggui.UI, n *toast, e ui.ToastEntry) {
	if n != nil {
		n.notice.Update(u, e)
	}
}

// Dismiss takes a notice away.
func (t *toaster) Dismiss(n *toast) {
	if n != nil {
		n.notice.Dismiss()
	}
}

// Close takes away every notice still up.
func (t *toaster) Close() {
	for _, n := range t.shown {
		n.notice.Dismiss()
	}
	t.shown = nil
}
