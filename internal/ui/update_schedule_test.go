package ui

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ironpark/ggui"

	"github.com/ironpark/gvx-desktop/internal/appupdate"
	"github.com/ironpark/gvx-desktop/internal/rungv"
	"github.com/ironpark/gvx-desktop/internal/store"
)

func TestCheckClock(t *testing.T) {
	ago := func(d time.Duration, failed bool) checkClock {
		return checkClock{at: time.Now().Round(0).Add(-d), failed: failed}
	}
	for what, c := range map[string]struct {
		clock checkClock
		due   bool
	}{
		"never":                  {checkClock{}, true},
		"an hour ago":            {ago(time.Hour, false), false},
		"nine hours ago":         {ago(9*time.Hour, false), true},
		"failed a minute ago":    {ago(time.Minute, true), false},
		"failed an hour ago":     {ago(time.Hour, true), true},
		"the clock was set back": {ago(-time.Hour, false), true},
	} {
		if got := c.clock.due(updateCheckEvery); got != c.due {
			t.Errorf("%s: due = %v", what, got)
		}
	}
}

// Coming back to the window looks for what was not looked for in eight
// hours, and shows nothing of it until it knows; a day without the window
// looks for the app alone.
func TestUpdatesAreLookedForAsTheWindowGetsTheFocus(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	oldVersion, oldApp, oldReleases := AppVersion, fetchLatestRelease, fetchRungvReleases
	AppVersion = "0.8.0"
	var app, gvx atomic.Int32
	var fail atomic.Bool
	hold := make(chan struct{}, 1)
	fetchLatestRelease = func(context.Context) (appupdate.Release, error) {
		app.Add(1)
		return appupdate.Release{Tag: "v0.8.5"}, nil
	}
	fetchRungvReleases = func(context.Context) ([]rungv.Release, error) {
		gvx.Add(1)
		<-hold
		if fail.Load() {
			return nil, errors.New("no network")
		}
		return []rungv.Release{{Tag: "v0.43.1"}}, nil
	}
	oldLatest := fetchRungvLatest
	fetchRungvLatest = func(context.Context) (rungv.Release, error) { return rungv.Release{}, errors.New("no network") }
	t.Cleanup(func() {
		AppVersion, fetchLatestRelease, fetchRungvReleases, fetchRungvLatest = oldVersion, oldApp, oldReleases, oldLatest
	})

	dir := t.TempDir()
	st := store.Store{Dir: dir}
	focused := ggui.State(false)
	var m *Model
	p := ggui.ProbeBuilder(func() ggui.Widget { return Build(m) }, ggui.Sz(1100, 760))
	p.Setup(func() {
		m = NewModel(st, dir)
		m.UpdateCtrl = nil
		m.Attach(p)
		m.FollowFocus(focused)
	})
	defer p.Close()
	p.Frame()
	focus := func(on bool) {
		t.Helper()
		ggui.RunAction(func(u ggui.UI) { u.Set(focused, on) })
		for range 3 {
			p.Frame()
		}
	}
	calls := func(what string, wantApp, wantGvx int32) {
		t.Helper()
		until(t, p, what, func() bool { return app.Load() == wantApp && gvx.Load() == wantGvx && !m.appAsking })
	}

	// Nothing before the app has started.
	focus(true)
	calls("no check at the start", 0, 0)
	focus(false)
	m.updateChecks = true

	focus(true)
	calls("both checks", 1, 1)
	if u := snapshot(m.Update); u.Checking {
		t.Error("a check nobody asked for shows, and keeps an update from starting")
	}
	hold <- struct{}{}
	until(t, p, "the newest rungvx", func() bool { return snapshot(m.Update).Tag == "v0.43.1" })
	if u := snapshot(m.AppUpdate); u.Tag != "v0.8.5" || u.Checking {
		t.Errorf("the app's update = %+v", u)
	}

	// Again soon after: nothing. After eight hours: both.
	focus(false)
	focus(true)
	calls("no second check", 1, 1)
	past := func(d time.Duration) {
		at := time.Now().Round(0).Add(-d)
		m.appChecked, m.rungvxChecked = checkClock{at: at}, checkClock{at: at}
	}
	focus(false)
	past(9 * time.Hour)
	ggui.RunAction(m.checkUpdatesDue)
	calls("none while the window is away", 1, 1)
	fail.Store(true)
	focus(true)
	hold <- struct{}{}
	calls("both checks after eight hours", 2, 2)
	until(t, p, "the failed check to end", func() bool { return !m.rungvxAsking })
	if u := snapshot(m.Update); u.Tag != "v0.43.1" || u.Err != "" || !m.rungvxChecked.failed {
		t.Errorf("a check that failed left %+v, failed %v", u, m.rungvxChecked.failed)
	}

	// A day away: the app alone.
	focus(false)
	past(25 * time.Hour)
	ggui.RunAction(m.checkUpdatesDue)
	calls("the app's check of the day", 3, 2)

	// What the user started meanwhile is not undone by the answer.
	fail.Store(false)
	focus(true)
	calls("a check of rungvx", 3, 3)
	ggui.RunAction(func(u ggui.UI) { u.Update(m.Update, func(x Update) Update { x.Installing = true; return x }) })
	hold <- struct{}{}
	until(t, p, "the check to end", func() bool { return !m.rungvxAsking })
	if !snapshot(m.Update).Installing {
		t.Error("the answer of a check undid an install")
	}

	// Neither with the settings off.
	focus(false)
	past(25 * time.Hour)
	ggui.RunAction(func(u ggui.UI) {
		u.Update(m.Update, func(x Update) Update { x.Installing = false; return x })
		m.UpdateSettings(u, func(s *store.Settings) { s.NoUpdateCheck, s.NoAppUpdateCheck = true, true })
	})
	focus(true)
	calls("no check with the settings off", 3, 3)
}
