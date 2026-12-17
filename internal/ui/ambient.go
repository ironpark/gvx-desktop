package ui

import (
	"context"
	"slices"

	"github.com/ironpark/ggui"
)

// Code that runs outside an action and outside a calculation has no
// ggui.UI and no ggui.Read of its own: a builder as it builds, the model as
// it is made, a test's body. These run it as an action of its own.

// snapshot reads src once and follows nothing: what a builder shows of it
// does not change when it does.
func snapshot[T any](src ggui.Source[T]) (v T) {
	ggui.RunAction(func(u ggui.UI) { v = u.Peek(src) })
	return v
}

// call runs fn as an action of its own, for its value.
func call[T any](fn func(u ggui.UI) T) (v T) {
	ggui.RunAction(func(u ggui.UI) { v = fn(u) })
	return v
}

// call2 is call for a function of two results.
func call2[A, B any](fn func(u ggui.UI) (A, B)) (a A, b B) {
	ggui.RunAction(func(u ggui.UI) { a, b = fn(u) })
	return a, b
}

// compute runs a calculation once, for where its answer is wanted and
// nothing is to follow it.
func compute[T any](fn func(r ggui.Read) T) T {
	return snapshot(ggui.Derived(fn))
}

// compute2 is compute for a calculation of two results.
func compute2[A, B any](fn func(r ggui.Read) (A, B)) (A, B) {
	type pair struct {
		a A
		b B
	}
	p := snapshot(ggui.Derived(func(r ggui.Read) pair {
		a, b := fn(r)
		return pair{a, b}
	}))
	return p.a, p.b
}

// setKeys puts keys in a set held in a state when on, and takes them out
// otherwise. The map is copied, so the change is noticed, and a key taken
// out is deleted, so the set's length is its count. Nothing is set, so
// nothing is rebuilt, when the set has them already, or none of them.
func setKeys[M ~map[K]bool, K comparable](u ggui.UI, s *ggui.StateValue[M], on bool, keys ...K) {
	cur := u.Peek(s)
	if !slices.ContainsFunc(keys, func(k K) bool { return cur[k] != on }) {
		return
	}
	size := len(cur)
	if on {
		size += len(keys)
	}
	next := make(M, size)
	for k, v := range cur {
		if v {
			next[k] = true
		}
	}
	for _, k := range keys {
		if on {
			next[k] = true
		} else {
			delete(next, k)
		}
	}
	u.Set(s, next)
}

// act makes the callback of something ggui calls with no capability, as a
// native menu's item, out of an action.
func act(fn ggui.Action) func() {
	return func() { ggui.RunAction(fn) }
}

// act1 is act for a callback that is handed a value, as a field's is.
func act1[T any](fn func(ggui.UI, T)) func(T) {
	return func(v T) { ggui.RunAction(func(u ggui.UI) { fn(u, v) }) }
}

// ask shows a file dialog, which waits for its answer, off the UI thread,
// and hands the answer to done on it.
func ask(u ggui.UI, dialog func() (string, error), done func(u ggui.UI, path string, err error)) {
	u.Async(struct{}{}, func(context.Context, struct{}) (string, error) { return dialog() }, done)
}

// get is the calculation that reads src: the getter of a binding whose
// setter does more than set it.
func get[T any](src ggui.Source[T]) func(ggui.Read) T {
	return func(r ggui.Read) T { return r.Get(src) }
}

// set is the action that sets dst to the value it is handed, as a control
// tells a state what it holds: whether the pointer is over it, say.
func set[T any](dst ggui.Binding[T]) func(ggui.UI, T) {
	return func(u ggui.UI, v T) { u.Set(dst, v) }
}
