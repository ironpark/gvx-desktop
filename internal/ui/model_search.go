package ui

import (
	"context"
	"runtime"
	"strings"
	"time"

	"github.com/ironpark/ggui"

	"github.com/ironpark/gvx-desktop/internal/registry"
)

// Searching a registry as the user types: a search waits until the typing
// pauses, a newer one calls off the one before it, and an answer that
// comes after its question was replaced is dropped.
const (
	searchDelay   = 300 * time.Millisecond
	searchTimeout = 10 * time.Second
	searchLimit   = 25
	tagLimit      = 24
	searchKept    = 64 // answers remembered, so that going back asks nothing
)

type searchKey struct {
	source registry.Source
	query  string
}

// search is the state of the pull dialog's search that the screen does not
// show; the model's Search signals are what it does.
type search struct {
	waiting  *ggui.StateValue[*searchAsk] // the search to ask once the typing pauses; see searchWaiting
	cancel   context.CancelFunc           // calls off the search being asked
	picked   string                       // the repository chosen from the results, which typing a tag after keeps
	tagsGen  int
	tagsStop context.CancelFunc
	kept     map[searchKey][]registry.Result
	order    []searchKey
}

// searchAsk is a search waiting for the typing to pause. Each is made anew,
// so that waiting again for the same words is a change all the same.
type searchAsk struct {
	key   searchKey
	typed string
}

// searchWaiting is the search waiting for the typing to pause, or nil. The
// pull dialog follows it searchDelay late and asks it with searchPaused.
func (m *Model) searchWaiting() *ggui.StateValue[*searchAsk] {
	if m.search.waiting == nil {
		m.search.waiting = ggui.State[*searchAsk](nil)
	}
	return m.search.waiting
}

// SearchSource is the registry the pull dialog searches.
func (m *Model) SearchSource(r ggui.Read) registry.Source {
	if registry.Source(r.Get(m.Settings).SearchRegistry) == registry.Quay {
		return registry.Quay
	}
	return registry.DockerHub
}

// repoOf is a reference without its tag or digest.
func repoOf(ref string) string {
	ref = strings.TrimSpace(ref)
	if i := strings.Index(ref, "@"); i >= 0 {
		ref = ref[:i]
	}
	if i := strings.LastIndex(ref, ":"); i > strings.LastIndex(ref, "/") {
		ref = ref[:i]
	}
	return ref
}

// SearchTyped follows what the pull dialog's field holds: it has it
// searched for once the typing has paused, or clears the results when it is
// a reference to pull as it stands. It runs on the UI thread.
func (m *Model) SearchTyped(u ggui.UI) {
	if m.Offline {
		return
	}
	s := &m.search
	typed := strings.TrimSpace(u.Peek(m.PullRef))
	// A tag typed or chosen after the picked repository leaves the list be.
	if s.picked != "" && repoOf(typed) == s.picked && u.Peek(m.PullOpen) {
		return
	}
	s.picked = ""
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
	m.clearTags(u)
	if !u.Peek(m.PullOpen) || u.Peek(m.Pulling) || !registry.Searchable(typed) {
		u.Set(m.searchWaiting(), nil)
		u.Set(m.SearchResults, nil)
		u.Set(m.SearchFor, "")
		u.Set(m.SearchBusy, false)
		u.Set(m.SearchErr, "")
		return
	}
	key := searchKey{compute(func(r ggui.Read) registry.Source { return m.SearchSource(r) }), strings.ToLower(typed)}
	if kept, ok := s.kept[key]; ok {
		u.Set(m.searchWaiting(), nil)
		u.Set(m.SearchResults, kept)
		u.Set(m.SearchFor, typed)
		u.Set(m.SearchBusy, false)
		u.Set(m.SearchErr, "")
		return
	}
	// What was found stays on the screen until the next answer replaces it.
	u.Set(m.SearchBusy, true)
	u.Set(m.searchWaiting(), &searchAsk{key, typed})
}

// searchPaused asks the registry the search that waited for the typing to
// pause, if it is still the one waiting. An answer that comes after a newer
// search called this one off is dropped.
func (m *Model) searchPaused(u ggui.UI, a *searchAsk) {
	s := &m.search
	if a == nil || a != u.Peek(s.waiting) {
		return
	}
	u.Set(s.waiting, nil)
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	go func() {
		timed, stop := context.WithTimeout(ctx, searchTimeout)
		found, err := registry.Search(timed, a.key.source, a.typed, searchLimit)
		stop()
		m.post(func(u ggui.UI) {
			if ctx.Err() != nil { // called off by a newer search
				return
			}
			cancel()
			s.cancel = nil
			u.Set(m.SearchBusy, false)
			if err != nil {
				u.Set(m.SearchErr, err.Error())
				return
			}
			m.keep(a.key, found)
			u.Set(m.SearchErr, "")
			u.Set(m.SearchResults, found)
			u.Set(m.SearchFor, a.typed)
		})
	}()
}

func (m *Model) keep(key searchKey, found []registry.Result) {
	s := &m.search
	if s.kept == nil {
		s.kept = map[searchKey][]registry.Result{}
	}
	if _, ok := s.kept[key]; !ok {
		s.order = append(s.order, key)
		if len(s.order) > searchKept {
			delete(s.kept, s.order[0])
			s.order = s.order[1:]
		}
	}
	s.kept[key] = found
}

func (m *Model) clearTags(u ggui.UI) {
	s := &m.search
	s.tagsGen++
	if s.tagsStop != nil {
		s.tagsStop()
		s.tagsStop = nil
	}
	u.Set(m.SearchTags, nil)
	u.Set(m.SearchTagsOf, "")
	u.Set(m.SearchTagsBusy, false)
}

// PickResult puts a repository the search found in the field, and lists
// its tags to choose from.
func (m *Model) PickResult(u ggui.UI, r registry.Result) {
	s := &m.search
	ref := r.Ref()
	m.clearTags(u)
	s.picked = ref
	u.Set(m.PullRef, ref)
	u.Set(m.SearchTagsOf, ref)
	u.Set(m.SearchTagsBusy, true)
	gen := s.tagsGen
	ctx, cancel := context.WithTimeout(context.Background(), searchTimeout)
	s.tagsStop = cancel
	go func() {
		defer cancel()
		tags, err := registry.Tags(ctx, r, runtime.GOARCH, tagLimit)
		m.post(func(u ggui.UI) {
			if gen != s.tagsGen {
				return
			}
			s.tagsStop = nil
			u.Set(m.SearchTagsBusy, false)
			if err == nil {
				u.Set(m.SearchTags, tags)
			}
		})
	}()
}

// PickTag completes the picked repository with one of its tags.
func (m *Model) PickTag(u ggui.UI, tag string) {
	if ref := u.Peek(m.SearchTagsOf); ref != "" {
		u.Set(m.PullRef, ref+":"+tag)
	}
}
