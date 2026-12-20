package ui

import (
	"slices"
	"strings"
)

// yamlWithPaths returns a YAML text of block mappings with each of paths
// in it: a path of keys with dots between, as helm's --set names a value.
// One that the text has stays as it is. One that it lacks is added with
// an empty string for its value, under the deepest of its keys that is
// there, or at the text's end.
func yamlWithPaths(text string, paths []string) string {
	for _, p := range paths {
		if p = strings.Trim(strings.TrimSpace(p), "."); p != "" {
			text = yamlWithPath(text, strings.Split(p, "."))
		}
	}
	return text
}

// yamlPathLine is a line of a YAML text as yamlWithPath reads it: how far
// in it is, where its own content starts past the dashes of a list, and
// where the colon of its key is, -1 with no key.
type yamlPathLine struct {
	indent, col, colon int
	dash               bool
}

func yamlWithPath(text string, keys []string) string {
	var lines []string
	if strings.TrimSpace(text) != "" {
		lines = strings.Split(strings.TrimRight(text, "\n"), "\n")
	}
	read := func(i int) (yamlPathLine, bool) {
		l := strings.TrimRight(lines[i], "\r")
		if t := strings.TrimSpace(l); t == "" || t[0] == '#' {
			return yamlPathLine{}, false
		}
		col, dash, marker := yamlLead(l)
		if marker {
			return yamlPathLine{}, false
		}
		e := yamlPathLine{indent: col, col: col, colon: yamlKeyEnd(l, col)}
		if dash >= 0 {
			e.dash, e.indent = true, len(l)-len(strings.TrimLeft(l, " "))
		}
		return e, true
	}
	join := func(ls []string) string { return strings.Join(ls, "\n") + "\n" }
	// A key of the path that holds something other than a mapping cannot
	// have the rest under it: the text stays, and says what to set.
	beside := func() string {
		comment := "# " + strings.Join(keys, ".") + `: ""`
		if slices.ContainsFunc(lines, func(l string) bool { return strings.TrimSpace(l) == comment }) {
			return text
		}
		return join(append(lines, comment))
	}

	// Each key of the path is looked for among the keys right under the
	// one before it: from and to are the lines under that one.
	from, to := 0, len(lines)
	parent, parentCol := -1, -1
	for depth := 0; ; depth++ {
		childCol, found, colon := -1, -1, -1
		for i := from; i < to; i++ {
			e, ok := read(i)
			if !ok {
				continue
			}
			if childCol < 0 {
				if e.dash {
					return beside()
				}
				childCol = e.col
			}
			if e.dash || e.col != childCol || e.colon < 0 {
				continue
			}
			if yamlUnquote(strings.TrimSpace(lines[i][e.col:e.colon])) == keys[depth] {
				found, colon = i, e.colon
				break
			}
		}
		if found < 0 {
			indent, at := 0, len(lines)
			if childCol >= 0 {
				indent = childCol
			}
			if parent >= 0 {
				at = parent + 1
				if childCol < 0 {
					indent = parentCol + 2
				}
			}
			rest := keys[depth:]
			add := make([]string, len(rest))
			for i, k := range rest {
				add[i] = strings.Repeat(" ", indent+2*i) + k + ":"
			}
			add[len(add)-1] += ` ""`
			out := append([]string{}, lines[:at]...)
			out = append(out, add...)
			return join(append(out, lines[at:]...))
		}
		if depth == len(keys)-1 {
			return text
		}
		v := strings.TrimSpace(strings.TrimRight(lines[found], "\r")[colon+1:])
		if i := strings.Index(v, " #"); i >= 0 {
			v = strings.TrimSpace(v[:i])
		}
		// An anchor names the mapping under the key: it holds no value.
		if v != "" && v[0] != '#' && (v[0] != '&' || strings.Contains(v, " ")) {
			return beside()
		}
		end := to
		for i := found + 1; i < to; i++ {
			if e, ok := read(i); ok && (e.indent < childCol || (e.indent == childCol && !e.dash)) {
				end = i
				break
			}
		}
		parent, parentCol, from, to = found, childCol, found+1, end
	}
}
