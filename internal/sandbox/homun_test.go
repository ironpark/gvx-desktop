package sandbox

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ironpark/homun"
	"github.com/ironpark/homun/gen"
	"github.com/ironpark/homun/stateful"
)

// logBufModel mirrors LogBuffer's exact semantics for linearizability checking.
type logBufModel struct {
	max   int
	seq   int64
	lines []logModelLine
}

type logModelLine struct {
	seq    int64
	stream Stream
	text   string
}

func cloneLogBufModel(m logBufModel) logBufModel {
	return logBufModel{
		max:   m.max,
		seq:   m.seq,
		lines: slices.Clone(m.lines),
	}
}

func equalLogBufModel(a, b logBufModel) bool {
	return a.max == b.max && a.seq == b.seq && slices.Equal(a.lines, b.lines)
}

func hashLogBufModel(m logBufModel) uint64 {
	h := stateful.NewModelHasher()
	h.WriteInt(m.max)
	h.WriteInt64(m.seq)
	stateful.HashSlice(h, m.lines, func(h *stateful.ModelHasher, l logModelLine) {
		h.WriteInt64(l.seq)
		h.WriteInt(int(l.stream))
		h.WriteString(l.text)
	})
	return h.Sum64()
}

func TestHomunLogBufferLinearizable(t *testing.T) {
	type addArgs struct {
		stream Stream
		text   string
	}
	addGen := homun.Custom(func(s *homun.Source) addArgs {
		return addArgs{
			stream: s.Draw(gen.ElementOf([]Stream{Stdout, Stderr, System})),
			text:   s.Draw(gen.StringAlphaNum(0, 12)),
		}
	})
	type tailArgs struct {
		n      int
		stream Stream
	}
	tailGen := homun.Custom(func(s *homun.Source) tailArgs {
		return tailArgs{
			n:      s.Draw(gen.IntRange(0, 12)),
			stream: s.Draw(gen.ElementOf([]Stream{Stdout, Stderr, System, 255})),
		}
	})

	addRule := stateful.StaticRule("Add", 5, addGen,
		func(b *LogBuffer, a addArgs) int64 { return b.Add(a.stream, a.text) },
		func(m *logBufModel, a addArgs, got int64) error {
			m.seq++
			if got != m.seq {
				return fmt.Errorf("Add seq=%d, want %d", got, m.seq)
			}
			m.lines = append(m.lines, logModelLine{seq: m.seq, stream: a.stream, text: a.text})
			if over := len(m.lines) - m.max; over > 0 {
				drop := max(over, m.max/10)
				m.lines = append([]logModelLine(nil), m.lines[drop:]...)
			}
			return nil
		},
	)

	seqRule := stateful.NoArgRule("Seq", 2,
		func(b *LogBuffer) int64 { return b.Seq() },
		func(m *logBufModel, got int64) error {
			if got != m.seq {
				return fmt.Errorf("Seq=%d, want %d", got, m.seq)
			}
			return nil
		},
	)

	snapshotRule := stateful.NoArgRule("Snapshot", 2,
		func(b *LogBuffer) []LogLine { return b.Snapshot() },
		func(m *logBufModel, got []LogLine) error {
			if len(got) != len(m.lines) {
				return fmt.Errorf("Snapshot len=%d, want %d", len(got), len(m.lines))
			}
			for i, l := range got {
				w := m.lines[i]
				if l.Seq != w.seq || l.Stream != w.stream || l.Text != w.text {
					return fmt.Errorf("Snapshot[%d]=%+v, want %+v", i, l, w)
				}
			}
			return nil
		},
	)

	sinceRule := stateful.StaticRule("Since", 3, gen.IntRange[int64](-1, 20),
		func(b *LogBuffer, seq int64) []LogLine { return b.Since(seq) },
		func(m *logBufModel, seq int64, got []LogLine) error {
			var want []logModelLine
			for _, l := range m.lines {
				if l.seq > seq {
					want = append(want, l)
				}
			}
			if len(got) != len(want) {
				return fmt.Errorf("Since(%d) len=%d, want %d", seq, len(got), len(want))
			}
			for i, l := range got {
				if l.Seq != want[i].seq || l.Stream != want[i].stream || l.Text != want[i].text {
					return fmt.Errorf("Since(%d)[%d]=%+v, want %+v", seq, i, l, want[i])
				}
			}
			return nil
		},
	)

	clearRule := stateful.NoArgRule("Clear", 2,
		func(b *LogBuffer) struct{} { b.Clear(); return struct{}{} },
		func(m *logBufModel, _ struct{}) error {
			m.lines = nil
			return nil
		},
	)

	tailRule := stateful.StaticRule("Tail", 3, tailGen,
		func(b *LogBuffer, a tailArgs) []string { return b.Tail(a.n, a.stream) },
		func(m *logBufModel, a tailArgs, got []string) error {
			var want []string
			for i := len(m.lines) - 1; i >= 0 && len(want) < a.n; i-- {
				if a.stream == 255 || m.lines[i].stream == a.stream {
					want = append(want, m.lines[i].text)
				}
			}
			slices.Reverse(want)
			if !slices.Equal(got, want) {
				return fmt.Errorf("Tail(%d,%d)=%v, want %v", a.n, a.stream, got, want)
			}
			return nil
		},
	)

	stateful.RunParallel(t, stateful.ParallelConfig[*LogBuffer, logBufModel]{
		Config: stateful.Config[*LogBuffer, logBufModel]{
			Init: func(t *homun.T) (*LogBuffer, logBufModel) {
				// Use small cap (3..12) to frequently trigger the 10% chunk-drop overflow path.
				capVal := t.Draw("cap", gen.IntRange(3, 12))
				return NewLogBuffer(capVal), logBufModel{max: capVal}
			},
			Actions: []stateful.ActionSpec[*LogBuffer, logBufModel]{
				addRule, seqRule, snapshotRule, sinceRule, clearRule, tailRule,
			},
			CheckInvariant: func(b *LogBuffer, m logBufModel) error {
				snap := b.Snapshot()
				if len(snap) > m.max {
					return fmt.Errorf("buffer len %d exceeded max %d", len(snap), m.max)
				}
				for i := 1; i < len(snap); i++ {
					if snap[i].Seq <= snap[i-1].Seq {
						return fmt.Errorf("non-monotonic seq at %d: %d <= %d", i, snap[i].Seq, snap[i-1].Seq)
					}
				}
				return nil
			},
		},
		Workers:          3,
		MaxPrefixSteps:   6,
		MaxParallelSteps: 4,
		ParallelRetries:  4,
		CloneModel:       cloneLogBufModel,
		EqualModel:       equalLogBufModel,
		HashModel:        hashLogBufModel,
		FinalSnapshot: func(b *LogBuffer) func(logBufModel) error {
			snap := b.Snapshot()
			seq := b.Seq()
			return func(finalM logBufModel) error {
				if seq != finalM.seq {
					return fmt.Errorf("final seq=%d, want %d", seq, finalM.seq)
				}
				if len(snap) != len(finalM.lines) {
					return fmt.Errorf("final len=%d, want %d", len(snap), len(finalM.lines))
				}
				for i, l := range snap {
					w := finalM.lines[i]
					if l.Seq != w.seq || l.Stream != w.stream || l.Text != w.text {
						return fmt.Errorf("final[%d]=%+v, want %+v", i, l, w)
					}
				}
				return nil
			}
		},
	}, homun.WithChecks(120))
}

func TestHomunCompareSnapshotsTotalOrder(t *testing.T) {
	baseTime := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	snapGen := homun.Custom(func(s *homun.Source) Snapshot {
		sec := s.Draw(gen.IntRange(0, 3))
		tm := baseTime.Add(time.Duration(sec) * time.Second)
		stamp := tm.Format("20060102-150405")
		name := stamp
		switch s.Draw(gen.IntRange(0, 2)) {
		case 1:
			name = fmt.Sprintf("%s-%d", stamp, s.Draw(gen.IntRange(1, 20)))
		case 2:
			name = s.Draw(gen.StringAlphaNum(1, 12))
		}
		return Snapshot{
			Name: name,
			Dir:  "/snaps/" + s.Draw(gen.ElementOf([]string{"a", "b", "c"})),
			Time: tm,
		}
	})

	homun.Check(t, func(t *homun.T) {
		a := t.Draw("a", snapGen)
		b := t.Draw("b", snapGen)
		c := t.Draw("c", snapGen)

		t.Always("reflexive", CompareSnapshots(a, a) == 0)
		ab := CompareSnapshots(a, b)
		ba := CompareSnapshots(b, a)
		t.Always("antisymmetric", ab == -ba, "cmp(a,b)=%d, cmp(b,a)=%d", ab, ba)
		bc := CompareSnapshots(b, c)
		ac := CompareSnapshots(a, c)
		if ab <= 0 && bc <= 0 {
			t.Always("transitive", ac <= 0, "not transitive: ab=%d bc=%d ac=%d", ab, bc, ac)
		}
		if ab < 0 && bc <= 0 || ab <= 0 && bc < 0 {
			t.Always("strict_transitive", ac < 0, "not strict transitive: ab=%d bc=%d ac=%d", ab, bc, ac)
		}
	}, homun.WithChecks(300))
}

func TestHomunRedactArgs(t *testing.T) {
	secrets := []string{"GVX_NET", "K3S_TOKEN", "GVX_HOST_TOKEN", "GVX_EXT_TOKEN"}
	nonSecrets := []string{"PATH", "HOME", "FOO", "GVX_OTHER"}
	secretValGen := gen.StringAlphaNum(8, 20).Map(func(s string) string { return "SECRET_" + s })

	homun.Check(t, func(t *homun.T) {
		secretVal := t.Draw("secret", secretValGen)
		secretKey := t.Draw("key", gen.ElementOf(secrets))
		safeKey := t.Draw("safe_key", gen.ElementOf(nonSecrets))
		safeVal := t.Draw("safe_val", gen.StringAlphaNum(1, 10))
		style := t.Draw("style", gen.IntRange(0, 7))

		var args []string
		switch style {
		case 0:
			args = []string{"run", "--token", secretVal, "-e", safeKey + "=" + safeVal}
		case 1:
			args = []string{"run", "-token", secretVal}
		case 2:
			args = []string{"run", "--token=" + secretVal}
		case 3:
			args = []string{"run", "-token=" + secretVal}
		case 4:
			args = []string{"run", "-e", secretKey + "=" + secretVal, "-e", safeKey + "=" + safeVal}
		case 5:
			args = []string{"run", "--env=" + secretKey + "=" + secretVal}
		case 6:
			args = []string{"run", "-env", secretKey + "=" + secretVal}
		case 7:
			args = []string{"run", secretKey + "=" + secretVal}
		}
		orig := slices.Clone(args)

		got := redactArgs(args)
		t.Always("input_not_mutated", slices.Equal(args, orig))
		for _, a := range got {
			if strings.Contains(a, secretVal) {
				t.Fatalf("secret %q leaked in redacted args %v (style=%d)", secretVal, got, style)
			}
		}
		if style == 0 || style == 4 {
			t.Always("safe_env_preserved", slices.Contains(got, safeKey+"="+safeVal))
		}
		// Idempotence.
		got2 := redactArgs(got)
		t.Always("idempotent", slices.Equal(got, got2), "redactArgs not idempotent: %v vs %v", got, got2)
	}, homun.WithChecks(200))
}
