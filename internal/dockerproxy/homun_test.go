package dockerproxy

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ironpark/homun"
	"github.com/ironpark/homun/gen"
)

func TestHomunChangedDebounceSyncTest(t *testing.T) {
	type reqEvent struct {
		delayMs int
		method  string
		path    string
		status  int
	}
	eventGen := homun.Custom(func(s *homun.Source) reqEvent {
		kind := s.Draw(gen.IntRange(0, 4))
		delay := s.Draw(gen.IntRange(0, 120))
		switch kind {
		case 0:
			return reqEvent{delayMs: delay, method: http.MethodPost, path: "/v1.47/containers/c1/start", status: http.StatusNoContent}
		case 1:
			return reqEvent{delayMs: delay, method: http.MethodDelete, path: "/v1.47/containers/c1", status: http.StatusNoContent}
		case 2:
			return reqEvent{delayMs: delay, method: http.MethodGet, path: "/v1.47/containers/json", status: http.StatusOK}
		case 3:
			// /wait is a non-mutating POST in Docker API.
			return reqEvent{delayMs: delay, method: http.MethodPost, path: "/v1.47/containers/c1/wait", status: http.StatusOK}
		default:
			// Failed mutating POST must not trigger Changed.
			return reqEvent{delayMs: delay, method: http.MethodPost, path: "/v1.47/containers/c1/start", status: http.StatusInternalServerError}
		}
	})

	homun.Check(t, func(t *homun.T) {
		debounceMs := t.Draw("debounce_ms", gen.IntRange(40, 150))
		events := t.Draw("events", gen.SliceOf(eventGen, 1, 12))
		debounce := time.Duration(debounceMs) * time.Millisecond

		homun.SyncTest(t, func(t *homun.T) {
			var changedCalls atomic.Int32
			var nextStatus atomic.Int32

			p := New(func(context.Context) (net.Conn, error) {
				return nil, net.ErrClosed
			})
			p.ChangedDebounce = debounce
			p.Changed = func() { changedCalls.Add(1) }
			p.SetLocal(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(int(nextStatus.Load()))
			}))
			defer func() { _ = p.Close() }()

			// Track expected coalesced Changed firings using exact debounce semantics:
			// Each qualifying mutating request resets a single debounce timer; a firing
			// occurs once a full debounce window elapses after the last qualifying request.
			pending := false
			lastMutate := time.Duration(0)
			now := time.Duration(0)
			expectedFires := int32(0)
			totalMutating := 0

			for _, ev := range events {
				if ev.delayMs > 0 {
					step := time.Duration(ev.delayMs) * time.Millisecond
					if pending && now+step >= lastMutate+debounce {
						expectedFires++
						pending = false
					}
					homun.Advance(step)
					now += step
				}

				nextStatus.Store(int32(ev.status))
				req := httptest.NewRequest(ev.method, "http://docker"+ev.path, nil)
				rec := httptest.NewRecorder()
				p.ServeHTTP(rec, req)
				homun.Settle()

				isMutating := (ev.method == http.MethodPost || ev.method == http.MethodDelete) &&
					ev.path != "/v1.47/containers/c1/wait" &&
					ev.status >= 200 && ev.status < 400
				if isMutating {
					totalMutating++
					pending = true
					lastMutate = now
				}
			}

			// Advance past any pending debounce window so the final burst fires.
			if pending {
				expectedFires++
				pending = false
			}
			homun.Advance(debounce + time.Millisecond)

			got := changedCalls.Load()
			if got != expectedFires {
				t.Fatalf("Changed fired %d times, want %d (debounce=%v, mutating=%d, events=%+v)",
					got, expectedFires, debounce, totalMutating, events)
			}
			t.Always("never_exceeds_mutating", int(got) <= totalMutating)
			t.Sometimes("burst_coalesced", totalMutating >= 2 && int(got) < totalMutating)
			t.CoverBool("had_mutating", 50, 5, totalMutating > 0)
		})
	}, homun.WithChecks(100))
}
