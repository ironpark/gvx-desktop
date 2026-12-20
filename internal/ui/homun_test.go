package ui

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/ironpark/homun"
	"github.com/ironpark/homun/gen"
	sigsyaml "sigs.k8s.io/yaml"
)

func TestHomunYamlWithPathsInvariants(t *testing.T) {
	keys := []string{"app", "db", "image", "tag", "host", "port", "env", "tls"}
	vals := []string{"alpha", "beta", "8080", "true"}

	pathGen := gen.SliceOf(gen.ElementOf(keys), 1, 3).Map(func(segs []string) string {
		return strings.Join(segs, ".")
	})

	homun.Check(t, func(t *homun.T) {
		rawDoc := t.Draw("doc", homun.Custom(func(s *homun.Source) struct {
			text     string
			existing map[string]map[string]string
		} {
			topKeys := s.Draw(gen.Subset([]string{"app", "db", "env"}))
			existing := map[string]map[string]string{}
			var b strings.Builder
			if s.Draw(gen.BoolP(0.4)) {
				b.WriteString("# values.yaml\n")
			}
			for _, tk := range topKeys {
				existing[tk] = map[string]string{}
				b.WriteString(tk + ":\n")
				subKeys := s.Draw(gen.Subset([]string{"image", "tag", "host", "port"}))
				if len(subKeys) == 0 {
					subKeys = []string{"host"}
				}
				for _, sk := range subKeys {
					v := s.Draw(gen.ElementOf(vals))
					existing[tk][sk] = v
					b.WriteString("  " + sk + ": \"" + v + "\"\n")
				}
			}
			return struct {
				text     string
				existing map[string]map[string]string
			}{b.String(), existing}
		}))

		paths := t.Draw("paths", gen.SliceOf(pathGen, 0, 5))

		out := yamlWithPaths(rawDoc.text, paths)

		// 1. Output MUST remain valid YAML.
		js, err := sigsyaml.YAMLToJSON([]byte(out))
		if err != nil {
			t.Fatalf("yamlWithPaths produced invalid YAML: %v\ninput:\n%s\npaths=%v\noutput:\n%s", err, rawDoc.text, paths, out)
		}

		// 2. All original key/value pairs must be preserved unmodified.
		if len(rawDoc.existing) > 0 {
			var parsed map[string]any
			if err := json.Unmarshal(js, &parsed); err != nil {
				t.Fatalf("unmarshal YAML JSON: %v", err)
			}
			for tk, sub := range rawDoc.existing {
				m, ok := parsed[tk].(map[string]any)
				if !ok {
					t.Fatalf("existing top key %q lost or corrupted in %s", tk, js)
				}
				for sk, want := range sub {
					if got, ok := m[sk].(string); !ok || got != want {
						t.Fatalf("existing %s.%s = %#v, want %q", tk, sk, m[sk], want)
					}
				}
			}
		}

		// 3. Idempotence: applying the same paths twice must yield identical output,
		// even when a path falls back to a "# key.path: \"\"" comment beside a scalar.
		out2 := yamlWithPaths(out, paths)
		t.Always("yaml_with_paths_idempotent", out == out2, "not idempotent:\nfirst:\n%s\nsecond:\n%s", out, out2)
		t.CoverBool("non_empty_paths", 50, 5, len(paths) > 0)
	}, homun.WithChecks(250))
}
