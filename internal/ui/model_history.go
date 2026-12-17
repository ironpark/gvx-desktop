package ui

import (
	"slices"
	"time"

	"github.com/ironpark/ggui"

	"github.com/ironpark/gvx-desktop/internal/sandbox"
)

// UsagePoint is what something used at a moment: the share of a CPU, its
// memory, and the bytes a second it received and sent.
type UsagePoint struct {
	At     time.Time
	CPU    float64
	Memory int64
	Rx, Tx float64
}

// usageHistoryLen is how many points are kept of each series: ten minutes
// of them at usageInterval.
const usageHistoryLen = int(10 * time.Minute / usageInterval)

// The series of the usage history are kept by these keys: all that runs,
// each source's, and each sandbox's and container's by its ID.
const (
	HistoryAll       = "all"
	historyScope     = "scope:"
	historySandbox   = "sb:"
	historyContainer = "ctr:"
)

// UsageHistory is what ran used over the last minutes, a series a key,
// oldest first. Every series has a point of every time one was taken
// while it ran, so two of them lie over each other in a chart.
type UsageHistory map[string][]UsagePoint

// usageHistoryNext is the history with what is used at now added to it. A
// series of what no longer runs is dropped, and the whole history is,
// when the last points are too old to be drawn next to these: nothing was
// sampled while no page showed it.
func usageHistoryNext(prev UsageHistory, now time.Time, sandboxes, containers map[string]Usage, scopeOf func(sandboxID string) string) UsageHistory {
	if all := prev[HistoryAll]; len(all) > 0 && now.Sub(all[len(all)-1].At) > 4*usageInterval {
		prev = nil
	}
	next := UsageHistory{}
	add := func(key string, p UsagePoint) {
		old := prev[key]
		if len(old) >= usageHistoryLen {
			old = old[len(old)-usageHistoryLen+1:]
		}
		next[key] = append(slices.Clip(old), p)
	}
	totals := map[string]*UsagePoint{}
	sum := func(key string, u Usage) {
		t := totals[key]
		if t == nil {
			t = &UsagePoint{At: now}
			totals[key] = t
		}
		if u.HasCPU {
			t.CPU += u.CPU
		}
		t.Memory += u.Memory
		if u.HasNet {
			t.Rx += u.Rx
			t.Tx += u.Tx
		}
	}
	one := func(key, scope string, u Usage) {
		p := UsagePoint{At: now, Memory: u.Memory}
		if u.HasCPU {
			p.CPU = u.CPU
		}
		if u.HasNet {
			p.Rx, p.Tx = u.Rx, u.Tx
		}
		add(key, p)
		sum(HistoryAll, u)
		sum(historyScope+scope, u)
	}
	for id, u := range sandboxes {
		one(historySandbox+id, scopeOf(id), u)
	}
	for id, u := range containers {
		one(historyContainer+id, ScopeDocker, u)
	}
	if len(totals) == 0 {
		return nil
	}
	for key, t := range totals {
		add(key, *t)
	}
	return next
}

// recordUsage adds what runs uses now to the history, while a page shows
// what is used.
func (m *Model) recordUsage(u ggui.UI) {
	if m.Offline || m.UsageHistory == nil {
		return
	}
	if !compute(m.sandboxUsageShown) && !compute(m.containerUsageShown) {
		return
	}
	u.Set(m.UsageHistory, usageHistoryNext(u.Peek(m.UsageHistory), time.Now(),
		u.Peek(m.SandboxUsage), u.Peek(m.ContainerUsage), m.usageScopeOf(u)))
}

// usageScopeOf tells the source a sandbox's usage is counted under.
func (m *Model) usageScopeOf(u ggui.UI) func(sandboxID string) string {
	scopes := map[string]string{}
	for _, r := range u.Peek(m.Rows) {
		scopes[r.Spec.ID] = sandboxScope(r.Spec)
	}
	return func(id string) string {
		if s, ok := scopes[id]; ok {
			return s
		}
		// What is sampled and is not the user's own is an extension's.
		return ScopeSystem
	}
}

// SetUsageHistory makes the usage history what sampling n times, the
// sampling interval apart and the last of them at end, would have: used
// says what the sandboxes and the containers used at the i-th. It is for
// the pictures, which have no engine to sample.
func (m *Model) SetUsageHistory(u ggui.UI, end time.Time, n int, used func(i int) (sandboxes, containers map[string]Usage)) {
	scopeOf := m.usageScopeOf(u)
	var h UsageHistory
	for i := range n {
		sandboxes, containers := used(i)
		h = usageHistoryNext(h, end.Add(-time.Duration(n-1-i)*usageInterval), sandboxes, containers, scopeOf)
	}
	u.Set(m.UsageHistory, h)
}

// followUsageHistory keeps the history while a page shows what is used.
// Call it from Start.
func (m *Model) followUsageHistory() {
	if m.Offline {
		return
	}
	every := ggui.Derived(func(r ggui.Read) time.Duration {
		if m.sandboxUsageShown(r) || m.containerUsageShown(r) {
			return usageInterval
		}
		return 0
	})
	m.poll(every, func(ggui.UI) {}, m.recordUsage)
}

// PortConflict is a port a sandbox could not have on this computer,
// because something else had it.
type PortConflict struct {
	At      time.Time
	Sandbox string // its ID
	Name    string
	Port    string // the host's address
}

// portConflictsKept is how many of the last conflicts are kept.
const portConflictsKept = 20

// notePortBusy keeps a port conflict, newest first. One of the same port of
// the same sandbox is told once, at its latest time.
func (m *Model) notePortBusy(u ggui.UI, e sandbox.Event) {
	if m.PortConflicts == nil || e.Port == "" {
		return
	}
	c := PortConflict{At: time.Now(), Sandbox: e.ID, Name: e.ID, Port: e.Port}
	if spec, ok := m.spec(e.ID); ok {
		c.Name = spec.Name
	}
	list := []PortConflict{c}
	for _, old := range u.Peek(m.PortConflicts) {
		if old.Sandbox == c.Sandbox && old.Port == c.Port {
			continue
		}
		if len(list) == portConflictsKept {
			break
		}
		list = append(list, old)
	}
	u.Set(m.PortConflicts, list)
}
