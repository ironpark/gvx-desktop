package buildhist

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/ironpark/homun"
	"github.com/ironpark/homun/gen"
	"github.com/ironpark/homun/stateful"
	"google.golang.org/protobuf/encoding/protowire"
)

func genWireBytes() homun.Gen[[]byte] {
	structured := homun.Custom(func(s *homun.Source) []byte {
		var b []byte
		nFields := s.Draw(gen.IntRange(0, 12))
		for range nFields {
			num := protowire.Number(s.Draw(gen.IntRange(1, 25)))
			wt := s.Draw(gen.IntRange(0, 3))
			switch wt {
			case 0:
				b = protowire.AppendTag(b, num, protowire.VarintType)
				b = protowire.AppendVarint(b, s.Draw(gen.UintRange[uint64](0, 1<<32)))
			case 1:
				b = protowire.AppendTag(b, num, protowire.BytesType)
				b = protowire.AppendBytes(b, s.Draw(gen.Bytes(0, 32)))
			case 2:
				b = protowire.AppendTag(b, num, protowire.Fixed32Type)
				b = protowire.AppendFixed32(b, s.Draw(gen.UintRange[uint32](0, 1<<16)))
			default:
				b = protowire.AppendTag(b, num, protowire.Fixed64Type)
				b = protowire.AppendFixed64(b, s.Draw(gen.UintRange[uint64](0, 1<<32)))
			}
		}
		return b
	})
	return gen.Weighted(
		gen.Weight(3, structured),
		gen.Weight(1, gen.Bytes(0, 128)),
	)
}

func TestHomunProtoDecodersNoPanic(t *testing.T) {
	wireGen := genWireBytes()
	homun.Check(t, func(t *homun.T) {
		raw := t.Draw("raw", wireGen)
		_, _ = decodeTime(raw)
		_, _, _, _ = decodeEntry(raw)
		_, _ = decodeDescriptor(raw)
		_, _ = decodeResultInfo(raw)
		_, errRec := decodeRecord(raw)
		_, _ = decodeEvent(raw)
		_, _ = decodeStatus(raw)
		t.CoverBool("record_decoded", 20, 5, errRec == nil)
	}, homun.WithChecks(300))
}

func FuzzHomunProtoDecoders(f *testing.F) {
	homun.Fuzz(f, func(t *homun.T) {
		raw := t.Draw("raw", genWireBytes())
		_, _ = decodeTime(raw)
		_, _ = decodeDescriptor(raw)
		_, _ = decodeResultInfo(raw)
		_, _ = decodeRecord(raw)
		_, _ = decodeEvent(raw)
		_, _ = decodeStatus(raw)
	}, homun.WithPropID("buildhist_proto_decoders_fuzz"))
}

func TestHomunCacheStateful(t *testing.T) {
	refs := []string{"ref-alpha", "ref-beta", "ref-gamma"}
	baseTime := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	type cacheModel struct {
		records []Record
		details map[string]Detail // ref -> detail
	}

	saveRecsGen := homun.Custom(func(s *homun.Source) []Record {
		picked := s.Draw(gen.Subset(refs))
		out := make([]Record, len(picked))
		for i, ref := range picked {
			out[i] = Record{
				Ref:        ref,
				Frontend:   "dockerfile.v0",
				Generation: s.Draw(gen.IntRange(1, 3)),
				CreatedAt:  baseTime.Add(time.Duration(i) * time.Minute),
			}
		}
		return out
	})

	saveRecsRule := stateful.StaticRuleErr("SaveRecords", 4, saveRecsGen,
		func(c Cache, recs []Record) (struct{}, error) { return struct{}{}, c.SaveRecords(recs) },
		func(m *cacheModel, recs []Record, _ struct{}, err error) error {
			if err != nil {
				return fmt.Errorf("SaveRecords: %v", err)
			}
			m.records = slices.Clone(recs)
			keep := map[string]bool{}
			for _, r := range recs {
				keep[r.Ref] = true
			}
			for ref := range m.details {
				if !keep[ref] {
					delete(m.details, ref)
				}
			}
			return nil
		},
	)

	detailGen := homun.Custom(func(s *homun.Source) Detail {
		return Detail{
			Ref:        s.Draw(gen.ElementOf(refs)),
			Generation: s.Draw(gen.IntRange(1, 3)),
		}
	})

	saveDetailRule := stateful.StaticRuleErr("SaveDetail", 4, detailGen,
		func(c Cache, d Detail) (struct{}, error) { return struct{}{}, c.SaveDetail(d) },
		func(m *cacheModel, d Detail, _ struct{}, err error) error {
			if err != nil {
				return fmt.Errorf("SaveDetail(%q): %v", d.Ref, err)
			}
			m.details[d.Ref] = d
			return nil
		},
	)

	removeDetailRule := stateful.StaticRule("RemoveDetail", 3, gen.ElementOf(refs),
		func(c Cache, ref string) struct{} { c.RemoveDetail(ref); return struct{}{} },
		func(m *cacheModel, ref string, _ struct{}) error {
			delete(m.details, ref)
			return nil
		},
	)

	getDetailRule := stateful.StaticRule("GetDetail", 4,
		gen.Pair(gen.ElementOf(refs), gen.IntRange(1, 3)),
		func(c Cache, p gen.Tuple2[string, int]) struct {
			d  Detail
			ok bool
		} {
			d, ok := c.Detail(Record{Ref: p.First, Generation: p.Second})
			return struct {
				d  Detail
				ok bool
			}{d, ok}
		},
		func(m *cacheModel, p gen.Tuple2[string, int], got struct {
			d  Detail
			ok bool
		}) error {
			want, exists := m.details[p.First]
			wantOK := exists && want.Generation == p.Second
			if got.ok != wantOK {
				return fmt.Errorf("Detail(%s, gen=%d) ok=%v, want %v", p.First, p.Second, got.ok, wantOK)
			}
			if wantOK && (got.d.Ref != want.Ref || got.d.Generation != want.Generation) {
				return fmt.Errorf("Detail(%s) = %+v, want %+v", p.First, got.d, want)
			}
			return nil
		},
	)

	stateful.Run(t, stateful.Config[Cache, cacheModel]{
		Init: func(t *homun.T) (Cache, cacheModel) {
			return Cache{Dir: t.TempDir()}, cacheModel{details: map[string]Detail{}}
		},
		Actions: []stateful.ActionSpec[Cache, cacheModel]{
			saveRecsRule, saveDetailRule, removeDetailRule, getDetailRule,
		},
		CheckInvariant: func(c Cache, m cacheModel) error {
			got := c.Records()
			if len(got) != len(m.records) {
				return fmt.Errorf("Records() len=%d, want %d", len(got), len(m.records))
			}
			for i := range m.records {
				if got[i].Ref != m.records[i].Ref || got[i].Generation != m.records[i].Generation {
					return fmt.Errorf("Records()[%d]=%+v, want %+v", i, got[i], m.records[i])
				}
			}
			return nil
		},
	}, homun.WithChecks(80))
}

func TestHomunCacheParallelSaveDetail(t *testing.T) {
	// Reproduces concurrent SaveDetail calls on the same ref (as ui/model_builds.go
	// does from its background prefetcher and user detail-open goroutines).
	type parModel struct {
		lastGen int
		saved   bool
	}
	clonePar := func(m parModel) parModel { return m }
	eqPar := func(a, b parModel) bool { return a == b }
	hashPar := func(m parModel) uint64 {
		h := stateful.NewModelHasher()
		h.WriteBool(m.saved)
		h.WriteInt(m.lastGen)
		return h.Sum64()
	}

	const sharedRef = "shared-build-ref"

	saveRule := stateful.StaticRuleErr("SaveDetail", 5, gen.IntRange(1, 5),
		func(c Cache, g int) (struct{}, error) {
			return struct{}{}, c.SaveDetail(Detail{Ref: sharedRef, Generation: g})
		},
		func(m *parModel, g int, _ struct{}, err error) error {
			if err != nil {
				return fmt.Errorf("concurrent SaveDetail(gen=%d) failed: %v", g, err)
			}
			m.saved = true
			m.lastGen = g
			return nil
		},
	)

	readRule := stateful.StaticRule("ReadDetail", 3, gen.IntRange(1, 5),
		func(c Cache, g int) bool {
			_, ok := c.Detail(Record{Ref: sharedRef, Generation: g})
			return ok
		},
		func(m *parModel, g int, ok bool) error {
			want := m.saved && m.lastGen == g
			if ok != want {
				return fmt.Errorf("Detail(gen=%d)=%v, want %v (lastGen=%d)", g, ok, want, m.lastGen)
			}
			return nil
		},
	)

	stateful.RunParallel(t, stateful.ParallelConfig[Cache, parModel]{
		Config: stateful.Config[Cache, parModel]{
			Init: func(t *homun.T) (Cache, parModel) {
				return Cache{Dir: t.TempDir()}, parModel{}
			},
			Actions: []stateful.ActionSpec[Cache, parModel]{saveRule, readRule},
		},
		Workers:          4,
		MaxPrefixSteps:   2,
		MaxParallelSteps: 4,
		ParallelRetries:  5,
		CloneModel:       clonePar,
		EqualModel:       eqPar,
		HashModel:        hashPar,
	}, homun.WithChecks(60))
}
