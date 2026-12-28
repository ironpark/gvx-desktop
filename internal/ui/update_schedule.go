package ui

import (
	"time"

	"github.com/ironpark/ggui"

	"github.com/ironpark/gvx-desktop/internal/appupdate"
)

// The app looks for a newer rungvx as it starts, and for a newer version
// of itself a while after, out of the way of what starting does. After
// that it looks for both again when the user comes back to its window, or
// is in it, and it has not looked for eight hours; and for the app, which
// the tray tells of too, once a day whether the window is used or not.
// All of it goes by the wall clock, which goes on while the computer
// sleeps.
const (
	updateCheckDelay = 30 * time.Second
	updateCheckEvery = 8 * time.Hour
	updateCheckAway  = 24 * time.Hour
	// updateCheckRetry is how soon a check that failed is made again: the
	// window has the focus before the network is back when a computer wakes.
	updateCheckRetry = 10 * time.Minute
)

// checkClock is when releases were last asked for, and whether that failed.
type checkClock struct {
	at     time.Time
	failed bool
}

// start notes a check that begins now.
func (c *checkClock) start() { *c = checkClock{at: time.Now().Round(0)} } // the wall clock alone

// due reports whether the last check is every ago or longer, or was never
// made. A clock that was set back since does not keep the next one away.
func (c checkClock) due(every time.Duration) bool {
	if c.failed {
		every = updateCheckRetry
	}
	since := time.Now().Round(0).Sub(c.at)
	return c.at.IsZero() || since < 0 || since >= every
}

// FollowFocus looks for updates that are due as focused, whether the app's
// window has the focus, turns true: as the window opens, comes back from
// the tray or is clicked.
func (m *Model) FollowFocus(focused ggui.Readable[bool]) {
	m.windowFocused = focused
	m.watch(focused, func(u ggui.UI, on bool) ggui.Cleanup {
		if on {
			m.post(m.checkUpdatesDue)
		}
		return nil
	})
}

// startUpdateChecks starts looking for updates after the one of rungvx the
// app starts with.
func (m *Model) startUpdateChecks() {
	stop := make(chan struct{})
	m.onCleanup(func() { close(stop) })
	go func() {
		delay := time.NewTimer(updateCheckDelay)
		select {
		case <-stop:
			delay.Stop()
			return
		case <-delay.C:
		}
		m.post(func(ggui.UI) { m.updateChecks = true })
		// A window that keeps the focus for hours has no moment of getting it.
		t := time.NewTicker(time.Hour)
		defer t.Stop()
		for {
			m.post(m.checkUpdatesDue)
			select {
			case <-stop:
				return
			case <-t.C:
			}
		}
	}()
}

// checkUpdatesDue looks for what is due, and the settings let it look for,
// without a word or a sign of it unless there is something newer.
func (m *Model) checkUpdatesDue(u ggui.UI) {
	if m.Offline || !m.updateChecks {
		return
	}
	every := updateCheckAway
	if m.windowFocused != nil && u.Peek(m.windowFocused) {
		every = updateCheckEvery
		if !u.Peek(m.Settings).NoUpdateCheck && m.rungvxChecked.due(every) {
			m.checkUpdate(u, true, true)
		}
	}
	if !u.Peek(m.Settings).NoAppUpdateCheck && appupdate.Comparable(AppVersion) && m.appChecked.due(every) {
		m.CheckAppUpdate(u, true)
	}
}
