package ui

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/ironpark/ggui"

	"github.com/ironpark/gvx-desktop/internal/registry"
	"github.com/ironpark/gvx-desktop/internal/store"
)

// A search waits for the typing to pause, so that a word typed asks the
// registry once; a reference clears the results; a search called off is
// asked again when its words come back; and a question asked before is
// answered from memory. The pause is measured on the probe's clock, which
// moves only when the test advances it.
func TestSearchAsksOnceTheTypingPauses(t *testing.T) {
	var mu sync.Mutex
	var asked []string
	var held bool // the first search for "slow" answers only once it is called off
	calledOff := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query().Get("query")
		mu.Lock()
		asked = append(asked, q)
		hold := q == "slow" && !held
		held = held || hold
		mu.Unlock()
		if hold {
			<-r.Context().Done()
			close(calledOff)
			return
		}
		w.Write([]byte(`{"results":[{"repo_name":"` + r.URL.Query().Get("query") + `","is_official":true}]}`))
	}))
	defer srv.Close()
	defer registry.Endpoints(srv.URL, srv.URL)()
	questions := func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), asked...)
	}

	dir := t.TempDir()
	var m *Model
	p := ggui.ProbeBuilder(func() ggui.Widget { return Build(m) }, ggui.Sz(900, 700))
	p.Setup(func() {
		m = NewModel(store.Store{Dir: dir}, dir)
		m.Attach(p)
	})
	defer p.Close()
	p.Frame()
	settle := func(done func() bool) {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
			p.Frame()
			if done() {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("did not settle; asked %v, results %v, busy %v, err %q",
			questions(), snapshot(m.SearchResults), snapshot(m.SearchBusy), snapshot(m.SearchErr))
	}

	p.Advance(0) // from here the clock moves only when the test moves it
	ggui.RunAction(func(u ggui.UI) { m.OpenPull(u, "") })
	p.Frame()
	for _, typed := range []string{"n", "ng", "ngi", "ngin", "nginx"} {
		ggui.RunAction(func(u ggui.UI) { u.Set(m.PullRef, typed) })
		p.Frame()
		p.Advance(searchDelay / 3)
	}
	if !snapshot(m.SearchBusy) {
		t.Error("not busy while the search waits")
	}
	p.Advance(searchDelay - searchDelay/3 - time.Millisecond)
	if got := questions(); len(got) != 0 || m.search.cancel != nil {
		t.Errorf("asked %v before the typing paused", got)
	}
	p.Advance(time.Millisecond)
	settle(func() bool { return snapshot(m.SearchFor) == "nginx" })
	if got := questions(); len(got) != 1 || got[0] != "nginx" {
		t.Errorf("asked %v, want nginx once", got)
	}
	if rs := snapshot(m.SearchResults); len(rs) != 1 || rs[0].Name != "nginx" || snapshot(m.SearchBusy) {
		t.Errorf("results %v, busy %v", rs, snapshot(m.SearchBusy))
	}

	// A reference is pulled as it stands, not searched for.
	ggui.RunAction(func(u ggui.UI) { u.Set(m.PullRef, "ghcr.io/org/app:1.0") })
	p.Frame()
	if rs := snapshot(m.SearchResults); rs != nil || snapshot(m.SearchFor) != "" {
		t.Errorf("a reference left results %v", rs)
	}

	// A search still waiting for its answer is called off by a newer one, and
	// asked again when the field comes back to its words, though the words
	// the pause ended on are the same as before.
	ggui.RunAction(func(u ggui.UI) { u.Set(m.PullRef, "slow") })
	p.Frame()
	p.Advance(searchDelay)
	settle(func() bool { return len(questions()) == 2 })
	ggui.RunAction(func(u ggui.UI) { u.Set(m.PullRef, "slowe") })
	p.Frame()
	if m.search.cancel != nil || !snapshot(m.SearchBusy) {
		t.Errorf("a newer search left the old one asking (busy %v)", snapshot(m.SearchBusy))
	}
	select {
	case <-calledOff:
	case <-time.After(5 * time.Second):
		t.Fatal("the search called off was not stopped")
	}
	for until := time.Now().Add(100 * time.Millisecond); time.Now().Before(until); time.Sleep(5 * time.Millisecond) {
		p.Frame() // the answer it failed with comes, and must change nothing
		if !snapshot(m.SearchBusy) || snapshot(m.SearchErr) != "" {
			t.Fatalf("the search called off answered: busy %v, err %q", snapshot(m.SearchBusy), snapshot(m.SearchErr))
		}
	}
	ggui.RunAction(func(u ggui.UI) { u.Set(m.PullRef, "slow") })
	p.Frame()
	p.Advance(searchDelay)
	settle(func() bool { return snapshot(m.SearchFor) == "slow" && !snapshot(m.SearchBusy) })
	if got := questions(); len(got) != 3 || got[1] != "slow" || got[2] != "slow" {
		t.Errorf("asked %v, want nginx, then slow twice", got)
	}
	if e := snapshot(m.SearchErr); e != "" {
		t.Errorf("the answer of the search called off was shown: %q", e)
	}

	// A search replaced before it was asked is never asked.
	ggui.RunAction(func(u ggui.UI) { u.Set(m.PullRef, "redis") })
	p.Frame()
	ggui.RunAction(func(u ggui.UI) { u.Set(m.PullRef, "nginx") }) // answered from memory, at once
	p.Frame()
	if snapshot(m.SearchFor) != "nginx" || snapshot(m.SearchBusy) {
		t.Errorf("remembered answer: for %q, busy %v", snapshot(m.SearchFor), snapshot(m.SearchBusy))
	}
	p.Advance(2 * searchDelay)
	if got := questions(); len(got) != 3 || m.search.cancel != nil || snapshot(m.SearchBusy) {
		t.Errorf("asked %v after going back, want nothing more", got)
	}

	// Choosing a result keeps the list while a tag is added to it.
	ggui.RunAction(func(u ggui.UI) { m.PickResult(u, snapshot(m.SearchResults)[0]) })
	p.Frame()
	ggui.RunAction(func(u ggui.UI) { u.Set(m.PullRef, "nginx:alpine") })
	p.Frame()
	if rs := snapshot(m.SearchResults); len(rs) != 1 {
		t.Errorf("a tag after the picked repository cleared the results: %v", rs)
	}

	// Closing the dialog forgets what it showed.
	ggui.RunAction(func(u ggui.UI) { u.Set(m.PullOpen, false) })
	p.Frame()
	if rs := snapshot(m.SearchResults); rs != nil || m.search.cancel != nil || snapshot(m.search.waiting) != nil {
		t.Errorf("results after closing: %v", rs)
	}
}
