package ui

import (
	"slices"
	"strings"
	"testing"

	"github.com/ironpark/ggui"
)

// kinds reads a text's tokens as "text=kind" pairs, for comparing.
func yamlRead(text string) []string {
	names := map[yamlKind]string{
		yamlComment: "comment", yamlKey: "key", yamlString: "string", yamlNumber: "number",
		yamlKeyword: "keyword", yamlPunct: "punct", yamlAnchor: "anchor", yamlMarker: "marker",
	}
	var out []string
	for _, t := range yamlTokens(text) {
		out = append(out, text[t.start:t.end]+"="+names[t.kind])
	}
	return out
}

func TestYAMLTokens(t *testing.T) {
	for _, c := range []struct {
		name, text string
		want       []string
	}{
		{"a key and a plain value", "name: web", []string{"name=key", ":=punct"}},
		{"what a scalar is", "a: 3\nb: -0.5\nc: true\nd: null\ne: 1.2.3\nf: ~", []string{
			"a=key", ":=punct", "3=number", "b=key", ":=punct", "-0.5=number", "c=key", ":=punct", "true=keyword",
			"d=key", ":=punct", "null=keyword", "e=key", ":=punct", "f=key", ":=punct", "~=keyword"}},
		{"quotes and a comment", `image: "nginx:1.27" # the web server`, []string{
			"image=key", ":=punct", `"nginx:1.27"=string`, "# the web server=comment"}},
		{"a colon that ends no key", "url: http://a.example:80/x#y", []string{"url=key", ":=punct"}},
		{"items", "- name: a\n  port: 80\n- b", []string{
			"-=punct", "name=key", ":=punct", "port=key", ":=punct", "80=number", "-=punct"}},
		{"a document's start", "---\nkind: Pod\n...", []string{"---=marker", "kind=key", ":=punct", "...=marker"}},
		{"a block scalar is text", "script: |-\n  echo: 1 # not a comment\n\n  done\nnext: 2", []string{
			"script=key", ":=punct", "|-=punct", "echo: 1 # not a comment=string", "done=string",
			"next=key", ":=punct", "2=number"}},
		{"a block scalar in an item ends at the item's next key", "- run: >\n    a: b\n  name: x", []string{
			"-=punct", "run=key", ":=punct", ">=punct", "a: b=string", "name=key", ":=punct"}},
		{"a flow", "ports: [80, 443]\nsel: {app: web, tier: 'x'}", []string{
			"ports=key", ":=punct", "[=punct", "80=number", ",=punct", "443=number", "]=punct",
			"sel=key", ":=punct", "{=punct", "app=key", ":=punct", ",=punct", "tier=key", ":=punct", "'x'=string", "}=punct"}},
		{"anchors and tags", "base: &b\n  a: 1\nuse: *b\nt: !!str 3", []string{
			"base=key", ":=punct", "&b=anchor", "a=key", ":=punct", "1=number",
			"use=key", ":=punct", "*b=anchor", "t=key", ":=punct", "!!str=anchor", "3=number"}},
		{"a quoted key", `"a b": 1`, []string{`"a b"=key`, ":=punct", "1=number"}},
		{"a comment alone, and nothing", "# top\n\n  # in", []string{"# top=comment", "# in=comment"}},
	} {
		if got := yamlRead(c.text); !slices.Equal(got, c.want) {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
	}
	// Whatever is typed, reading it ends, in order, inside the text.
	for _, text := range []string{"", ":", "-", "- ", "a:", "\"", "'x", "[", "#", "|", "a: |", "a: >+2 # c", "- - a: [{", "\r\n", "a:  \t", "*", "!", "&"} {
		at := 0
		for _, tok := range yamlTokens(text) {
			if tok.start < at || tok.end <= tok.start || tok.end > len(text) {
				t.Fatalf("%q: a token out of order or bounds: %+v", text, tok)
			}
			at = tok.end
		}
	}
	// A line of the view has its own tokens, counted from its start.
	lines := yamlLines("a: 1\n  b: \"x\"\n")
	if len(lines) != 2 || lines[1].text != `  b: "x"` || len(lines[1].toks) != 3 || lines[1].toks[0] != (yamlToken{2, 3, yamlKey}) {
		t.Errorf("the view's lines: %+v", lines)
	}
}

func TestYAMLCursor(t *testing.T) {
	// | is the caret.
	at := func(text string) (yamlCursor, bool) {
		i := strings.Index(text, "|")
		return yamlCursorAt(text[:i]+text[i+1:], i)
	}
	deploy := "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: web\nspec:\n  replicas: 2\n  template:\n    spec:\n      containers:\n      - name: web\n        image: nginx\n        "
	for _, c := range []struct {
		name, text string
		ok         bool
		value      bool
		key        string
		prefix     string
		path       string
		siblings   string
	}{
		{"a key at the top", "kind: Pod\nme|", true, false, "", "me", "", "kind"},
		{"a key under keys and an item", deploy + "im|", true, false, "", "im", "spec template spec containers", "image name"},
		{"a new item's key", deploy[:len(deploy)-2] + "- na|", true, false, "", "na", "spec template spec containers", ""},
		{"a value", "kind: Service\nspec:\n  type: No|", true, true, "type", "No", "spec", ""},
		{"a value not started", "kind: |", true, true, "kind", "", "", ""},
		{"no space after the colon yet", "kind:|", false, false, "", "", "", ""},
		{"an empty line", "spec:\n  |", false, false, "", "", "", ""},
		{"inside a line", "ki|nd: Pod", false, false, "", "", "", ""},
		{"a second word of a value", "a: b c|", false, false, "", "", "", ""},
		{"a comment", "# ki|", false, false, "", "", "", ""},
		{"the document the caret is in", "kind: Pod\n---\nkind: Service\nspec:\n  ty|\n---\nkind: Job", true, false, "", "ty", "spec", ""},
	} {
		got, ok := at(c.text)
		if ok != c.ok {
			t.Errorf("%s: ok %v, want %v", c.name, ok, c.ok)
			continue
		}
		if !ok {
			continue
		}
		if got.value != c.value || got.key != c.key || got.prefix != c.prefix ||
			strings.Join(got.path, " ") != c.path || strings.Join(got.siblings, " ") != c.siblings {
			t.Errorf("%s: got %+v", c.name, got)
		}
	}
	if got, _ := at("kind: Pod\n---\nkind: Service\nspec:\n  ty|\n---\nkind: Job"); yamlTopValue(got.doc, "kind") != "Service" {
		t.Errorf("the caret's document: %q", got.doc)
	}
}

func TestKubeYAMLChoices(t *testing.T) {
	choose := kubeYAMLChoices(func() []string { return []string{"default", "shop"} })
	labels := func(text string) string {
		i := strings.Index(text, "|")
		cur, ok := yamlCursorAt(text[:i]+text[i+1:], i)
		if !ok {
			return "-"
		}
		var out []string
		for _, c := range choose(cur) {
			out = append(out, c.insert)
		}
		return strings.Join(out, ",")
	}
	deploy := "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: web\nspec:\n  template:\n    spec:\n      containers:\n      - name: web\n        "
	for _, c := range []struct{ name, text, want string }{
		{"a key at the top, with what is there left out", "kind: Pod\nme|", "metadata:"},
		{"a kind", "kind: Dep|", "Deployment"},
		{"the kind's version first", "kind: Deployment\napiVersion: |", "apps/v1,v1,networking.k8s.io/v1,batch/v1,rbac.authorization.k8s.io/v1,autoscaling/v2,policy/v1"},
		{"a container's keys, without the one it has", deploy + "im|", "image: ,imagePullPolicy: "},
		{"a key with something under it ends at its colon", deploy + "res|", "resources:"},
		{"a key's few values", deploy + "imagePullPolicy: |", "IfNotPresent,Always,Never"},
		{"a shared node", deploy + "livenessProbe:\n          htt|", "httpGet:"},
		{"the cluster's namespaces", "kind: Pod\nmetadata:\n  namespace: sh|", "shop"},
		{"a key of the kind alone", "kind: Service\nspec:\n  ty|", "type: "},
		{"what is part of a key, after what starts with it", "kind: Service\nspec:\n  pol|", "externalTrafficPolicy: ,internalTrafficPolicy: ,ipFamilyPolicy: "},
		{"too short to be part of one", "kind: Service\nspec:\n  ip|", "ipFamilyPolicy: "},
		{"a kind not known here", "kind: Widget\nsp|", "spec:"},
		{"nothing known under it", "kind: ConfigMap\ndata:\n  ke|", ""},
		{"typed in full", "kind: Pod|", ""},
	} {
		if got := labels(c.text); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
	// Every shared node the schema names is one it has.
	var walk func(path string, n *yamlNode)
	walk = func(path string, n *yamlNode) {
		if n.ref != "" && kubeSchema.defs[n.ref] == nil {
			t.Errorf("%s names @%s, which is not there", path, n.ref)
		}
		for key, c := range n.keys {
			walk(path+"."+key, c)
		}
	}
	for name, n := range kubeSchema.defs {
		walk("@"+name, n)
	}
	for _, kind := range kubeSchema.names {
		walk(kind, kubeSchema.roots[kind])
		if kubeVersions[kind] == "" {
			t.Errorf("%s has no apiVersion", kind)
		}
	}
}

func TestTreeYAMLChoices(t *testing.T) {
	// A chart's own values: what its user's values may set.
	tree := yamlKeyTree("replicaCount: 1\nimage:\n  repository: nginx\n  tag: \"\" # the chart's\n  pullPolicy: IfNotPresent\nservice:\n  enabled: true\n  ports:\n    - name: http\n      port: 80\nnotes: |\n  not: a key\nresources: {}\n")
	choose := treeYAMLChoices(func() *yamlNode { return tree })
	labels := func(text string) string {
		i := strings.Index(text, "|")
		cur, ok := yamlCursorAt(text[:i]+text[i+1:], i)
		if !ok {
			return "-"
		}
		var out []string
		for _, c := range choose(cur) {
			out = append(out, c.insert)
		}
		return strings.Join(out, ",")
	}
	for _, c := range []struct{ name, text, want string }{
		{"at the top", "re|", "replicaCount: ,resources: "},
		{"under a key", "image:\n  t|", "tag: "},
		{"an item's keys", "service:\n  ports:\n    - p|", "port: "},
		{"either of a switch's values", "service:\n  enabled: |", "true,false"},
		{"a key with keys under it", "se|", "service:"},
		{"a block scalar's text is no key", "no|", "notes: "},
	} {
		if got := labels(c.text); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
	if none := treeYAMLChoices(func() *yamlNode { return nil }); none(yamlCursor{prefix: "a"}) != nil {
		t.Error("no tree should complete nothing")
	}
}

func TestYAMLIndentAfter(t *testing.T) {
	for _, c := range []struct{ before, want string }{
		{"kind: Pod", ""},
		{"spec:", "  "},
		{"spec:\n  containers:", "    "},
		{"  - name: web", "    "},
		{"  - env:", "      "},
		{"  run: |", "    "},
		{"  a: b # c:", "  "},
		{"  key: # why", "    "},
		{"    ", "    "},
		{"  - ", "  "},
		{"---", ""},
		{"", ""},
	} {
		if got := yamlIndentAfter(c.before); got != c.want {
			t.Errorf("after %q: indent %q, want %q", c.before, got, c.want)
		}
	}
}

// The Apply YAML dialog's editor completes what is typed with Tab, keeps
// Tab and Escape to itself only while it offers something, and indents a
// new line.
func TestTheYAMLEditorCompletes(t *testing.T) {
	m, p := bulkTestModel(t, nil, nil)
	ggui.RunAction(func(u ggui.UI) { m.OpenApplyYAML(u) })
	frames(p)
	field, ok := p.Semantics().Find(ggui.RoleTextField, "YAML manifest")
	if !ok {
		t.Fatalf("no editor:\n%s", p.Semantics())
	}
	p.Click(ggui.Pt(field.Rect.Origin.X+20, field.Rect.Origin.Y+20))
	text := func() string { return snapshot(m.ApplyYAMLText) }
	typed := func(s string) {
		t.Helper()
		p.Text(s)
		frames(p)
	}

	typed("ki")
	if !shows(p, "kind") {
		t.Fatalf("typing ki should offer kind:\n%s", p.Semantics())
	}
	p.Key("tab")
	frames(p)
	if text() != "kind: " {
		t.Fatalf("Tab should complete the key: %q", text())
	}
	// A value is offered at once; typing narrows it.
	if !shows(p, "Deployment") || !shows(p, "Service") {
		t.Errorf("the kinds should be offered after kind:\n%s", p.Semantics())
	}
	typed("Dep")
	p.Key("tab")
	frames(p)
	if text() != "kind: Deployment" {
		t.Fatalf("Tab should complete the value: %q", text())
	}
	// Enter keeps the indent, and goes a step in after a key with nothing
	// after its colon.
	p.Key("enter")
	typed("sp")
	p.Key("tab")
	p.Key("enter")
	typed("rep")
	p.Key("tab")
	frames(p)
	if want := "kind: Deployment\nspec:\n  replicas: "; text() != want {
		t.Fatalf("got %q, want %q", text(), want)
	}
	// Escape puts away what is offered, and only then closes the dialog.
	typed("2")
	p.Key("enter")
	typed("st")
	if !shows(p, "strategy") {
		t.Fatalf("typing st should offer strategy:\n%s", p.Semantics())
	}
	p.Key("escape")
	frames(p)
	if shows(p, "strategy") || !snapshot(m.ApplyYAMLOpen) {
		t.Errorf("Escape should put the offer away and keep the dialog: open %v", snapshot(m.ApplyYAMLOpen))
	}
	p.Key("escape")
	frames(p)
	if snapshot(m.ApplyYAMLOpen) {
		t.Error("Escape with nothing offered should close the dialog")
	}
}
