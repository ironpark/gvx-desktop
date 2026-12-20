package uiblock

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ironpark/homun"
	"github.com/ironpark/homun/gen"
)

func genDiffNodeTree(rootID string, maxDepth int) homun.Gen[*Node] {
	kinds := []string{KindColumn, KindRow, KindCard, KindText, KindButton, KindPill, KindCheckbox, KindProgress}
	childKeys := []string{"a", "b", "c", "d", "e"}
	tones := Tones
	texts := []string{"", "alpha", "beta", "gamma", "delta"}

	var build func(s *homun.Source, id string, depth int) *Node
	build = func(s *homun.Source, id string, depth int) *Node {
		kind := s.Draw(gen.ElementOf(kinds))
		n := &Node{
			ID:       id,
			Kind:     kind,
			Text:     s.Draw(gen.ElementOf(texts)),
			Tone:     s.Draw(gen.ElementOf(tones)),
			Disabled: s.Draw(gen.Bool()),
			Checked:  s.Draw(gen.Bool()),
		}
		if s.Draw(gen.BoolP(0.25)) {
			n.Options = s.Draw(gen.SliceOf(gen.ElementOf([]string{"x", "y", "z"}), 0, 3))
		}
		if s.Draw(gen.BoolP(0.25)) {
			n.Badges = []*Badge{{
				Text:    s.Draw(gen.ElementOf([]string{"ok", "new", "warn"})),
				Tone:    s.Draw(gen.ElementOf(tones)),
				Variant: s.Draw(gen.ElementOf(BadgeVariants)),
			}}
		}
		if s.Draw(gen.BoolP(0.2)) {
			n.Series = []*Series{{
				Name:   s.Draw(gen.ElementOf([]string{"cpu", "mem"})),
				Tone:   s.Draw(gen.ElementOf(tones)),
				Values: s.Draw(gen.SliceOf(gen.FloatRange(0.0, 100.0), 0, 3)),
			}}
		}
		if depth < maxDepth && (kind == KindColumn || kind == KindRow || kind == KindCard) {
			picked := s.Draw(gen.Subset(childKeys))
			ordered := s.Draw(gen.Permutation(picked))
			if len(ordered) > 0 {
				n.Children = make([]*Node, len(ordered))
				for i, k := range ordered {
					n.Children[i] = build(s, id+"/"+k, depth+1)
				}
			}
		}
		return n
	}

	return homun.Custom(func(s *homun.Source) *Node {
		return build(s, rootID, 0)
	})
}

func TestHomunDiffApplyRoundTrip(t *testing.T) {
	treeGen := genDiffNodeTree("0", 2)

	homun.Check(t, func(t *homun.T) {
		oldTree := t.Draw("old", treeGen)
		var nextTree *Node
		if t.Draw("same_tree", gen.BoolP(0.1)) {
			nextTree = cloneNode(oldTree)
		} else {
			nextTree = t.Draw("next", treeGen)
			if t.Draw("keep_root_kind", gen.BoolP(0.75)) {
				// Keep root kind identical so Diff exercises deep child insert/remove/move/update ops.
				nextTree.Kind = oldTree.Kind
			}
		}

		oldSnap := cloneNode(oldTree)
		nextSnap := cloneNode(nextTree)

		ops := Diff(oldTree, nextTree)
		t.Always("old_unmodified_after_diff", oldTree.Equal(oldSnap), "Diff mutated old tree")
		t.Always("next_unmodified_after_diff", nextTree.Equal(nextSnap), "Diff mutated next tree")

		got, err := Apply(oldTree, ops)
		if err != nil {
			t.Fatalf("Apply(old, Diff(old, next)) failed: %v (ops=%d)", err, len(ops))
		}
		t.Always("old_unmodified_after_apply", oldTree.Equal(oldSnap), "Apply mutated old tree")
		if !got.Equal(nextTree) {
			t.Fatalf("Apply(old, Diff(old, next)) mismatch")
		}

		// No-op property: diffing identical trees yields zero ops.
		selfOps := Diff(nextTree, cloneNode(nextTree))
		t.Always("self_diff_empty", len(selfOps) == 0, "Diff(x, x) returned %d ops", len(selfOps))

		var sawReplace, sawUpdate, sawInsert, sawRemove, sawMove bool
		for _, op := range ops {
			switch op.Op {
			case OpReplace:
				sawReplace = true
			case OpUpdate:
				sawUpdate = true
			case OpInsert:
				sawInsert = true
			case OpRemove:
				sawRemove = true
			case OpMove:
				sawMove = true
			}
		}
		t.Sometimes("op:replace", sawReplace)
		t.Sometimes("op:update", sawUpdate)
		t.Sometimes("op:insert", sawInsert)
		t.Sometimes("op:remove", sawRemove)
		t.Sometimes("op:move", sawMove)
		t.CoverBool("has_ops", 50, 1, len(ops) > 0)
	}, homun.WithChecks(300))
}

func TestHomunPrintableAndSpoofing(t *testing.T) {
	// Mix normal runes with control / bidi / zero-width spoofing runes.
	spoofRunes := []rune{'\x00', '\x07', '\x1b', '\u200b', '\u202e', '\u2066', '\ufeff', '\n', '\t', 'a', 'Z', '0', '한', ' '}
	strGen := gen.OneOfGen(
		gen.StringAlphaNum(0, 32),
		gen.StringUTF8Edge(0, 64),
		gen.StringOf(gen.ElementOf(spoofRunes), 0, 48),
	)

	homun.Check(t, func(t *homun.T) {
		s := t.Draw("s", strGen)
		p := Printable(s)

		for _, r := range p {
			if spoofingInline(r) {
				t.Fatalf("Printable(%q) still contains spoofingInline rune %U", s, r)
			}
		}
		// Idempotence.
		p2 := Printable(p)
		t.Always("printable_idempotent", p == p2, "Printable not idempotent: %q vs %q", p, p2)

		hasSpoof := strings.ContainsFunc(s, spoofingInline)
		t.CoverBool("input_has_spoof", 20, 20, hasSpoof)
		if !hasSpoof {
			t.Always("clean_string_preserved", p == s, "clean string modified: %q -> %q", s, p)
		}
	}, homun.WithChecks(300))
}

func genUntrustedTreeJSON() homun.Gen[[]byte] {
	validLeaf := homun.Custom(func(s *homun.Source) map[string]any {
		kind := s.Draw(gen.ElementOf([]string{KindText, KindPill, KindButton, KindProgress, KindDivider, KindEmpty}))
		m := map[string]any{"kind": kind}
		if s.Draw(gen.Bool()) {
			m["key"] = s.Draw(gen.StringAlphaNum(1, 10))
		}
		if kind == KindText || kind == KindPill || kind == KindButton {
			m["text"] = s.Draw(gen.StringAlphaNum(1, 20))
		}
		if kind == KindProgress {
			m["progress"] = s.Draw(gen.FloatRange(0.0, 1.0))
		}
		if s.Draw(gen.BoolP(0.2)) {
			m["tone"] = s.Draw(gen.ElementOf(append(slices.Clone(Tones), "invalid-tone")))
		}
		return m
	})

	structured := homun.Custom(func(s *homun.Source) []byte {
		children := s.Draw(gen.SliceOf(validLeaf, 0, 5))
		root := map[string]any{
			"kind":     s.Draw(gen.ElementOf([]string{KindColumn, KindRow, KindCard, "unknown_kind"})),
			"children": children,
		}
		if s.Draw(gen.BoolP(0.15)) {
			root["unknownField"] = 123
		}
		b, _ := json.Marshal(root)
		return b
	})

	return gen.Weighted(
		gen.Weight(3, structured),
		gen.Weight(1, gen.JSONRawMessage(3).Map(func(r json.RawMessage) []byte { return []byte(r) })),
		gen.Weight(1, gen.Bytes(0, 128)),
	)
}

func checkReadTreeInvariants(t *homun.T, raw []byte) {
	tree, err := Read(raw)
	if err != nil {
		return
	}
	if tree == nil || tree.Root == nil {
		t.Fatalf("Read succeeded with nil root")
	}
	// Every node in the validated tree must be discoverable by NodeOf and have empty self-diff.
	var walk func(n *Node)
	walk = func(n *Node) {
		if NodeOf(tree.Root, n.ID) != n {
			t.Fatalf("NodeOf(%q) did not locate node in tree", n.ID)
		}
		for _, c := range n.Children {
			walk(c)
		}
	}
	walk(tree.Root)
	if ops := Diff(tree.Root, cloneNode(tree.Root)); len(ops) != 0 {
		t.Fatalf("Read tree self-diff returned %d ops", len(ops))
	}
}

func TestHomunReadTreeInvariants(t *testing.T) {
	rawGen := genUntrustedTreeJSON()
	homun.Check(t, func(t *homun.T) {
		raw := t.Draw("raw", rawGen)
		tree, err := Read(raw)
		t.CoverBool("accepted", 10, 10, err == nil)
		if err == nil {
			checkReadTreeInvariants(t, raw)
			_ = tree
		}
	}, homun.WithChecks(300))
}

func FuzzHomunRead(f *testing.F) {
	f.Add([]byte(`{"kind":"text","text":"hello"}`))
	f.Add([]byte(`{"kind":"column","children":[{"kind":"button","text":"ok","onTap":{"type":"go"}}]}`))
	homun.Fuzz(f, func(t *homun.T) {
		raw := t.Draw("raw", genUntrustedTreeJSON())
		checkReadTreeInvariants(t, raw)
	}, homun.WithPropID("uiblock_read_fuzz"))
}

func TestHomunFollowCoalescingSyncTest(t *testing.T) {
	type changeEvent struct {
		delayMs int
		kind    int // 0=tree text update, 1=tree nil, 2=title change, 3=no-op ping
		val     string
	}
	eventGen := homun.Custom(func(s *homun.Source) changeEvent {
		return changeEvent{
			delayMs: s.Draw(gen.IntRange(0, 150)),
			kind:    s.Draw(gen.IntRange(0, 3)),
			val:     s.Draw(gen.StringAlphaNum(1, 8)),
		}
	})

	homun.Check(t, func(t *homun.T) {
		intervalMs := t.Draw("interval_ms", gen.IntRange(20, 120))
		events := t.Draw("events", gen.SliceOf(eventGen, 1, 10))
		every := time.Duration(intervalMs) * time.Millisecond

		homun.SyncTest(t, func(t *homun.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			var mu sync.Mutex
			ch := make(chan struct{})
			cur := View{
				Tree:    &Node{ID: "0", Kind: KindText, Text: "init"},
				Title:   "T0",
				State:   "running",
				Changed: ch,
			}
			viewFn := func() View {
				mu.Lock()
				defer mu.Unlock()
				return cur
			}
			bump := func(fn func(v *View)) {
				mu.Lock()
				fn(&cur)
				close(ch)
				ch = make(chan struct{})
				cur.Changed = ch
				mu.Unlock()
			}

			var updMu sync.Mutex
			var updates []Update
			sendFn := func(u Update) error {
				updMu.Lock()
				updates = append(updates, u)
				updMu.Unlock()
				return nil
			}

			done := make(chan error, 1)
			go func() {
				done <- Follow(ctx, every, viewFn, sendFn)
			}()

			homun.Settle()

			for i, ev := range events {
				if ev.delayMs > 0 {
					homun.Advance(time.Duration(ev.delayMs) * time.Millisecond)
				}
				switch ev.kind {
				case 0:
					txt := fmt.Sprintf("v%d-%s", i, ev.val)
					bump(func(v *View) {
						v.Tree = &Node{ID: "0", Kind: KindText, Text: txt}
					})
				case 1:
					bump(func(v *View) { v.Tree = nil })
				case 2:
					title := fmt.Sprintf("T-%d-%s", i, ev.val)
					bump(func(v *View) { v.Title = title })
				case 3:
					bump(func(v *View) {})
				}
				homun.Settle()
			}

			// Mark Gone and advance past any remaining coalesce window.
			bump(func(v *View) { v.Gone = true })
			homun.Advance(every + time.Millisecond)

			err := <-done
			if !errors.Is(err, ErrGone) {
				t.Fatalf("Follow returned %v, want ErrGone", err)
			}

			// Reconstruct final state by replaying all updates in order.
			updMu.Lock()
			gotUpdates := slices.Clone(updates)
			updMu.Unlock()

			if len(gotUpdates) == 0 {
				t.Fatalf("expected at least 1 update")
			}

			var reconstructed *Node
			for idx, u := range gotUpdates {
				wantSeq := uint64(idx + 1)
				if u.Seq != wantSeq {
					t.Fatalf("update[%d].Seq = %d, want %d", idx, u.Seq, wantSeq)
				}
				switch {
				case u.Tree != nil:
					reconstructed = cloneNode(u.Tree)
				case len(u.Ops) > 0:
					if reconstructed == nil {
						t.Fatalf("update[%d] sent ops while reconstructed tree is nil", idx)
					}
					var aerr error
					reconstructed, aerr = Apply(reconstructed, u.Ops)
					if aerr != nil {
						t.Fatalf("Apply(update[%d].Ops) failed: %v", idx, aerr)
					}
				case u.Tree == nil && !u.Gone && idx > 0 && gotUpdates[idx-1].Title == u.Title && gotUpdates[idx-1].State == u.State && gotUpdates[idx-1].Error == u.Error && gotUpdates[idx-1].Chrome == u.Chrome && gotUpdates[idx-1].Stale == u.Stale:
					// Tree became nil.
					reconstructed = nil
				}
			}

			finalView := viewFn()
			last := gotUpdates[len(gotUpdates)-1]
			t.Always("last_update_is_gone", last.Gone, "final update must have Gone=true")
			t.Always("final_title_matches", last.Title == finalView.Title, "final title %q != %q", last.Title, finalView.Title)
			if finalView.Tree != nil {
				if !reconstructed.Equal(finalView.Tree) {
					t.Fatalf("reconstructed tree %+v != final view tree %+v", reconstructed, finalView.Tree)
				}
			}
			t.Sometimes("coalesced", len(gotUpdates) < len(events)+2)
		})
	}, homun.WithChecks(100))
}
