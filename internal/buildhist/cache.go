package buildhist

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// Cache keeps what was read of a daemon's history in a directory, so that
// it shows while the daemon does not run.
type Cache struct {
	Dir string
}

const indexName = "index.json"

// Records are the builds the cache holds, as they were last listed.
func (c Cache) Records() []Record {
	var out []Record
	data, err := os.ReadFile(filepath.Join(c.Dir, indexName))
	if err != nil || json.Unmarshal(data, &out) != nil {
		return nil
	}
	return out
}

// SaveRecords keeps the list of builds, and drops the details of those no
// longer in it.
func (c Cache) SaveRecords(recs []Record) error {
	if err := os.MkdirAll(c.Dir, 0o700); err != nil {
		return err
	}
	data, err := json.Marshal(recs)
	if err != nil {
		return err
	}
	if err := writeFile(filepath.Join(c.Dir, indexName), data); err != nil {
		return err
	}
	keep := map[string]bool{indexName: true}
	for _, r := range recs {
		keep[detailName(r.Ref)] = true
	}
	entries, _ := os.ReadDir(c.Dir)
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".json") && !keep[e.Name()] {
			_ = os.Remove(filepath.Join(c.Dir, e.Name()))
		}
	}
	return nil
}

// Detail is the detail kept of a build as rec has it, if any is.
func (c Cache) Detail(rec Record) (Detail, bool) {
	var d Detail
	data, err := os.ReadFile(filepath.Join(c.Dir, detailName(rec.Ref)))
	if err != nil || json.Unmarshal(data, &d) != nil || d.Ref != rec.Ref || d.Generation != rec.Generation {
		return Detail{}, false
	}
	return d, true
}

// SaveDetail keeps the detail of a build.
func (c Cache) SaveDetail(d Detail) error {
	if err := os.MkdirAll(c.Dir, 0o700); err != nil {
		return err
	}
	data, err := json.Marshal(d)
	if err != nil {
		return err
	}
	return writeFile(filepath.Join(c.Dir, detailName(d.Ref)), data)
}

// RemoveDetail drops the detail kept of a build.
func (c Cache) RemoveDetail(ref string) { _ = os.Remove(filepath.Join(c.Dir, detailName(ref))) }

// detailName is the name of the file a build's detail is kept in: its ref,
// with only what a ref is made of.
func detailName(ref string) string {
	clean := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' {
			return r
		}
		return -1
	}, ref)
	if clean == "" {
		clean = "_"
	}
	return "build-" + clean + ".json"
}

// writeFile writes a file whole or not at all. What a build was given and
// printed is in it: only its owner reads it.
func writeFile(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}
