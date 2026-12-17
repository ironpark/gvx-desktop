package ui

import (
	"strings"
	"testing"

	"github.com/ironpark/ggui"
	"github.com/ironpark/ggui/widget"
)

// What the YAML field offers for the word being typed is listed at the
// caret: the arrows go through it, Tab writes the one they are at, and
// Escape puts the list away.
func TestYAMLFieldListsWhatItOffersAtTheCaret(t *testing.T) {
	value := ggui.State("")
	names := []string{"replicas", "resources", "revisionHistoryLimit"}
	choose := func(cur yamlCursor) []yamlChoice {
		var out []yamlChoice
		for _, n := range names {
			if cur.prefix != "" && strings.HasPrefix(n, cur.prefix) && n != cur.prefix {
				out = append(out, yamlChoice{label: n, insert: n + ": "})
			}
		}
		return out
	}
	p := extUINewBlockProbe(t, func() ggui.Widget {
		return widget.Padding(yamlEditor(value, 6, "key: value", "Values", choose, nil), 40)
	}, ggui.Sz(640, 360))
	defer p.Close()
	p.Frame()
	field, ok := p.FindRole(ggui.RoleTextField, "Values")
	if !ok {
		t.Fatalf("no field:\n%s", p.Semantics())
	}
	p.Click(ggui.Pt(field.Rect.Origin.X+20, field.Rect.Origin.Y+14))
	p.Text("spec:\n  re")
	p.Frame()
	p.Frame()

	listed := func(name string) (ggui.Rect, bool) {
		for _, n := range p.Semantics().All() {
			if n.Name == name && n.Role != ggui.RoleTextField {
				return n.Rect, true
			}
		}
		return ggui.Rect{}, false
	}
	first, ok := listed("replicas")
	if _, second := listed("resources"); !ok || !second {
		t.Fatalf("what is offered is not listed:\n%s", p.Semantics())
	}
	// Under the second line of the text, where the caret is, and not
	// under the field.
	top := field.Rect.Origin.Y
	if first.Origin.Y < top+2*yamlLineHeight || first.Origin.Y > top+4*yamlLineHeight {
		t.Errorf("the list is at y=%v, the field's top at %v: it is not at the caret", first.Origin.Y, top)
	}

	p.Key("down")
	p.Key("tab")
	p.Frame()
	if got := snapshot(value); got != "spec:\n  resources: " {
		t.Fatalf("the arrow and Tab wrote %q", got)
	}
	if _, still := listed("replicas"); still {
		t.Errorf("the list stays after Tab:\n%s", p.Semantics())
	}

	p.Text("\n  rev")
	p.Frame()
	if _, ok := listed("revisionHistoryLimit"); !ok {
		t.Fatalf("nothing is offered for the next word:\n%s", p.Semantics())
	}
	p.Key("escape")
	p.Frame()
	if _, still := listed("revisionHistoryLimit"); still {
		t.Errorf("Escape leaves the list:\n%s", p.Semantics())
	}
}
