package ext4lite

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/ironpark/homun"
	"github.com/ironpark/homun/gen"
)

func TestHomunScanLogOracle(t *testing.T) {
	type synthTag struct {
		blk      uint64
		escape   bool
		sameUUID bool
		payload  []byte
	}
	type synthTxn struct {
		tags    []synthTag
		revokes []uint64
	}

	tagGen := homun.Custom(func(s *homun.Source) synthTag {
		blk := s.Draw(gen.UintRange[uint64](0, 5000))
		if s.Draw(gen.BoolP(0.25)) {
			// Exercise high 32-bit block numbers in 64-bit mode.
			blk |= uint64(s.Draw(gen.UintRange[uint32](1, 16))) << 32
		}
		escape := s.Draw(gen.BoolP(0.3))
		sameUUID := s.Draw(gen.Bool())
		payload := make([]byte, blockSize)
		fill := s.Draw(gen.Byte())
		payload[0] = fill
		payload[blockSize-1] = fill ^ 0x5A
		if escape {
			// Original block started with jbd2Magic; on disk the first 4 bytes are zeroed.
			be.PutUint32(payload[0:4], 0)
		}
		return synthTag{blk: blk, escape: escape, sameUUID: sameUUID, payload: payload}
	})

	txnGen := homun.Custom(func(s *homun.Source) synthTxn {
		return synthTxn{
			tags:    s.Draw(gen.SliceOf(tagGen, 1, 4)),
			revokes: s.Draw(gen.SliceOf(gen.UintRange[uint64](0, 5000), 0, 4)),
		}
	})

	homun.Check(t, func(t *homun.T) {
		use64 := t.Draw("use64", gen.Bool())
		useChecksum := t.Draw("use_checksum", gen.Bool())
		startTid := t.Draw("start_tid", gen.UintRange[uint32](1, 100))
		txns := t.Draw("txns", gen.SliceOf(txnGen, 1, 4))
		trailingKind := t.Draw("trailing", gen.IntRange(0, 2)) // 0=none, 1=uncommitted desc, 2=bad checksum commit

		var compat, incompat uint32
		tagSize, recSize := 8, 4
		if use64 {
			incompat |= jbd2Incompat64bit
			tagSize, recSize = 12, 8
		}
		if useChecksum {
			compat |= jbd2CompatChecksum
		}

		// Block 0 is superblock; journal ring starts at first=1.
		blocks := make([][]byte, 1) // index 0 unused
		blocks[0] = make([]byte, blockSize)
		want := make([]logTxn, 0, len(txns))

		tid := startTid
		for _, tx := range txns {
			crc := ^uint32(0)
			var wantTxn logTxn
			wantTxn.tid = tid

			// Build descriptor block.
			desc := make([]byte, blockSize)
			be.PutUint32(desc[0:], jbd2Magic)
			be.PutUint32(desc[4:], jbd2BlockDescriptor)
			be.PutUint32(desc[8:], tid)

			off := 12
			descPos := uint32(len(blocks))
			for idx, tg := range tx.tags {
				blk := tg.blk
				if !use64 {
					blk &= 0xFFFFFFFF
				}
				var flags uint16
				if tg.escape {
					flags |= jbd2FlagEscape
				}
				if tg.sameUUID {
					flags |= jbd2FlagSameUUID
				}
				if idx == len(tx.tags)-1 {
					flags |= jbd2FlagLastTag
				}
				be.PutUint32(desc[off:], uint32(blk))
				be.PutUint16(desc[off+6:], flags)
				if tagSize == 12 {
					be.PutUint32(desc[off+8:], uint32(blk>>32))
				}
				wantTxn.tags = append(wantTxn.tags, logTag{
					blk:    blk,
					pos:    descPos + 1 + uint32(idx),
					escape: tg.escape,
				})
				off += tagSize
				if !tg.sameUUID {
					off += 16
				}
			}
			crc = crc32be(crc, desc)
			blocks = append(blocks, desc)
			for _, tg := range tx.tags {
				crc = crc32be(crc, tg.payload)
				blocks = append(blocks, slices.Clone(tg.payload))
			}

			// Optional revoke block.
			if len(tx.revokes) > 0 {
				rev := make([]byte, blockSize)
				be.PutUint32(rev[0:], jbd2Magic)
				be.PutUint32(rev[4:], jbd2BlockRevoke)
				be.PutUint32(rev[8:], tid)
				roff := 16
				for _, rblk := range tx.revokes {
					if !use64 {
						rblk &= 0xFFFFFFFF
					}
					if recSize == 8 {
						be.PutUint64(rev[roff:], rblk)
					} else {
						be.PutUint32(rev[roff:], uint32(rblk))
					}
					wantTxn.revokes = append(wantTxn.revokes, rblk)
					roff += recSize
				}
				be.PutUint32(rev[12:], uint32(roff))
				blocks = append(blocks, rev)
			}

			// Commit block.
			commit := make([]byte, blockSize)
			be.PutUint32(commit[0:], jbd2Magic)
			be.PutUint32(commit[4:], jbd2BlockCommit)
			be.PutUint32(commit[8:], tid)
			if useChecksum {
				commit[12] = jbd2CRC32Checksum
				commit[13] = jbd2CRC32Len
				be.PutUint32(commit[16:], crc)
			}
			blocks = append(blocks, commit)
			want = append(want, wantTxn)
			tid++
		}

		// Optionally append a partial or corrupt-checksum trailing transaction.
		switch trailingKind {
		case 1:
			desc := make([]byte, blockSize)
			be.PutUint32(desc[0:], jbd2Magic)
			be.PutUint32(desc[4:], jbd2BlockDescriptor)
			be.PutUint32(desc[8:], tid)
			be.PutUint16(desc[12+6:], jbd2FlagLastTag)
			blocks = append(blocks, desc, make([]byte, blockSize))
		case 2:
			if useChecksum {
				desc := make([]byte, blockSize)
				be.PutUint32(desc[0:], jbd2Magic)
				be.PutUint32(desc[4:], jbd2BlockDescriptor)
				be.PutUint32(desc[8:], tid)
				be.PutUint16(desc[12+6:], jbd2FlagLastTag)
				data := make([]byte, blockSize)
				commit := make([]byte, blockSize)
				be.PutUint32(commit[0:], jbd2Magic)
				be.PutUint32(commit[4:], jbd2BlockCommit)
				be.PutUint32(commit[8:], tid)
				commit[12] = jbd2CRC32Checksum
				commit[13] = jbd2CRC32Len
				crc := crc32be(crc32be(^uint32(0), desc), data)
				be.PutUint32(commit[16:], crc^0x1) // intentionally corrupted CRC
				blocks = append(blocks, desc, data, commit)
			}
		}

		// Add one zero sentinel block so scanLog stops cleanly at maxlen.
		blocks = append(blocks, make([]byte, blockSize))
		maxlen := uint32(len(blocks))

		read := func(pos uint32) ([]byte, error) {
			return slices.Clone(blocks[pos]), nil
		}

		got, err := scanLog(read, 1, startTid, 1, maxlen, compat, incompat)
		if err != nil {
			t.Fatalf("scanLog returned unexpected error: %v", err)
		}
		if len(got) != len(want) {
			t.Fatalf("scanLog txns len=%d, want %d (trailing=%d, checksum=%v)", len(got), len(want), trailingKind, useChecksum)
		}
		for i := range want {
			if got[i].tid != want[i].tid {
				t.Fatalf("txn[%d].tid=%d, want %d", i, got[i].tid, want[i].tid)
			}
			if !slices.Equal(got[i].tags, want[i].tags) {
				t.Fatalf("txn[%d].tags=%+v, want %+v", i, got[i].tags, want[i].tags)
			}
			if !slices.Equal(got[i].revokes, want[i].revokes) {
				t.Fatalf("txn[%d].revokes=%v, want %v", i, got[i].revokes, want[i].revokes)
			}
		}

		t.CoverBool("64bit", 25, 25, use64)
		t.CoverBool("checksum", 25, 25, useChecksum)
		t.Sometimes("bad_checksum_stopped", trailingKind == 2 && useChecksum)
		t.Sometimes("uncommitted_stopped", trailingKind == 1)
	}, homun.WithChecks(250))
}

func TestHomunDamageVolumeNoPanicAndReadOnly(t *testing.T) {
	layerSrc, err := os.ReadFile(fixture(t, "layer.ext4"))
	if err != nil {
		t.Fatal(err)
	}
	crashSrc, err := os.ReadFile(fixture(t, "crash.ext4"))
	if err != nil {
		t.Fatal(err)
	}

	type flip struct {
		offset int
		mask   byte
	}
	flipGen := homun.Custom(func(s *homun.Source) flip {
		var off int
		if s.Draw(gen.BoolP(0.3)) {
			// Target the superblock header fields checked by checkSuper to exercise Open rejection paths too.
			off = s.Draw(gen.IntRange(superOffset, superOffset+0x110))
		} else {
			off = s.Draw(gen.IntRange(0, (1<<20)-1))
		}
		return flip{
			offset: off,
			mask:   s.Draw(gen.NonZeroByte()),
		}
	})

	homun.Check(t, func(t *homun.T) {
		useCrash := t.Draw("use_crash", gen.Bool())
		flips := t.Draw("flips", gen.SliceOf(flipGen, 1, 16))

		src := layerSrc
		if useCrash {
			src = crashSrc
		}
		b := bytes.Clone(src)
		for _, fl := range flips {
			if fl.offset < len(b) {
				b[fl.offset] ^= fl.mask
			}
		}
		before := bytes.Clone(b)

		p := filepath.Join(t.TempDir(), "damaged.ext4")
		if err := os.WriteFile(p, b, 0o600); err != nil {
			t.Fatalf("write damaged fixture: %v", err)
		}

		v, openErr := Open(p)
		if openErr == nil {
			walk(v, rootIno, 0)
			_ = v.Close()
		}

		after, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("reread fixture: %v", err)
		}
		t.Always("volume_readonly", bytes.Equal(before, after), "ext4lite modified volume file on disk")
		t.CoverBool("fixture_crash", 25, 25, useCrash)
		t.CoverBool("open_succeeded", 25, 3, openErr == nil)
	}, homun.WithChecks(80))
}

func FuzzHomunScanLog(f *testing.F) {
	homun.Fuzz(f, func(t *homun.T) {
		nBlocks := t.Draw("nblocks", gen.IntRange(2, 8))
		incompat := uint32(0)
		if t.Draw("is64", gen.Bool()) {
			incompat = jbd2Incompat64bit
		}
		compat := uint32(0)
		if t.Draw("csum", gen.Bool()) {
			compat = jbd2CompatChecksum
		}
		blocks := make([][]byte, nBlocks)
		for i := range nBlocks {
			blk := make([]byte, blockSize)
			raw := t.Draw("hdr", gen.Bytes(0, 64))
			copy(blk, raw)
			blocks[i] = blk
		}
		_, _ = scanLog(func(pos uint32) ([]byte, error) {
			return slices.Clone(blocks[pos]), nil
		}, 1, 1, 1, uint32(nBlocks), compat, incompat)
	}, homun.WithPropID("ext4lite_scanlog_fuzz"))
}
