package ui

import "github.com/ironpark/ggui"

// A watch, an effect and a cleanup belong to a mount: ggui makes them through
// the ggui.Build it hands a component as it mounts, and at no other time. The
// model is made, and started, before anything is mounted, so it keeps what it
// wants followed, and mount makes it all when the app's tree is built.

// watch runs fn with src's value once the model is mounted, and again each
// time it changes.
func (m *Model) watch[T any](src ggui.Source[T], fn func(u ggui.UI, v T) ggui.Cleanup) {
	m.wire(func(b ggui.Build) { b.Watch(src, fn) })
}

// effect runs fn once the model is mounted, and again when what it read
// changes.
func (m *Model) effect(fn func(r ggui.Read) ggui.Cleanup) {
	m.wire(func(b ggui.Build) { b.Effect(fn) })
}

// onCleanup runs fn when the model's mount ends.
func (m *Model) onCleanup(fn func()) {
	m.wire(func(b ggui.Build) { b.OnCleanup(fn) })
}

// wire keeps fn for mount. Everything the model follows is asked for before
// it is mounted: what came after would follow nothing, so it is refused.
func (m *Model) wire(fn func(b ggui.Build)) {
	if m.mounted {
		panic("ui: the model was asked to follow something after it was mounted")
	}
	m.wiring = append(m.wiring, fn)
}

// mount makes what the model follows, under b: the mount of the app's tree,
// which lasts as long as the window does.
func (m *Model) mount(b ggui.Build) {
	m.mounted = true
	for _, fn := range m.wiring {
		fn(b)
	}
}

// Mounted is child under a mount that the model's watches and effects
// belong to. Build is one; a tree that shows a part of the app is put in
// this to have the model follow what it does in the app.
func Mounted(m *Model, child ggui.Widget) ggui.Widget {
	return ggui.Component(func(b ggui.Build) ggui.Widget {
		m.mount(b)
		return child
	})
}
