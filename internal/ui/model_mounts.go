package ui

import (
	"fmt"
	"strings"

	"github.com/ironpark/ggui"

	"github.com/ironpark/gvx-desktop/internal/sandbox"
)

// mountKinds are the kinds of mount the form keeps lines of, in the order
// a spec's mounts are written from them.
var mountKinds = []sandbox.MountType{sandbox.MountVolume, sandbox.MountBind, sandbox.MountOverlay, sandbox.MountTmpfs}

// mountText is the draft's lines of one kind of mount, nil of a kind the
// form has none of.
func (d *Draft) mountText(t sandbox.MountType) *string {
	switch t {
	case sandbox.MountVolume:
		return &d.Volumes
	case sandbox.MountBind:
		return &d.Binds
	case sandbox.MountOverlay:
		return &d.Overlays
	case sandbox.MountTmpfs:
		return &d.Tmpfs
	}
	return nil
}

// mountLine writes a mount as the line of the form it is read from.
func mountLine(mt sandbox.Mount) string {
	switch mt.Type {
	case sandbox.MountVolume:
		return volumeMountLine(mt.Source, mt.Target, mt.ReadOnly, mt.Size, mt.Ephemeral)
	case sandbox.MountBind:
		return bindMountLine(mt)
	case sandbox.MountOverlay:
		return overlayMountLine(mt)
	}
	line := mt.Target
	var opts []string
	if mt.Size != "" {
		opts = append(opts, "size="+mt.Size)
	}
	if mt.ReadOnly {
		opts = append(opts, "ro")
	}
	if len(opts) > 0 {
		line += ":" + strings.Join(opts, ",")
	}
	return line
}

// parseMountLine reads one line of the form's mounts of kind t.
func parseMountLine(t sandbox.MountType, line string) (sandbox.Mount, error) {
	switch t {
	case sandbox.MountVolume:
		src, dst, ro, size, eph, err := parseVolumeMount(line)
		if err != nil {
			return sandbox.Mount{}, err
		}
		return sandbox.Mount{Type: t, Source: src, Target: dst, ReadOnly: ro, Size: size, Ephemeral: eph}, nil
	case sandbox.MountBind:
		return parseBindMount(line)
	case sandbox.MountOverlay:
		return parseOverlayMount(line)
	}
	target, opts, _ := strings.Cut(line, ":")
	mt := sandbox.Mount{Type: sandbox.MountTmpfs, Target: strings.TrimSpace(target)}
	for o := range strings.SplitSeq(opts, ",") {
		o = strings.TrimSpace(o)
		switch {
		case o == "", o == "rw":
		case strings.HasPrefix(o, "size="):
			mt.Size = strings.TrimPrefix(o, "size=")
		case o == "ro":
			mt.ReadOnly = true
		default:
			return sandbox.Mount{}, fmt.Errorf("tmpfs %q: unknown option %q (use size=... or ro)", line, o)
		}
	}
	return mt, nil
}

// MountRow is one mount of the draft as the editor lists it: a line of
// one of the draft's mount fields, read.
type MountRow struct {
	Type  sandbox.MountType
	Index int    // the line's place in its field, blank lines and comments counted
	Line  string // as written
	Mount sandbox.Mount
	Err   string // why the line does not read, "" of one that does
}

// mountRows are the draft's mounts, in the order a spec has them.
func mountRows(d Draft) []MountRow {
	var out []MountRow
	for _, t := range mountKinds {
		for i, l := range strings.Split(*d.mountText(t), "\n") {
			if l = strings.TrimSpace(l); l == "" || strings.HasPrefix(l, "#") {
				continue
			}
			row := MountRow{Type: t, Index: i, Line: l}
			mt, err := parseMountLine(t, l)
			if err == nil {
				err = mt.Validate()
			}
			if err != nil {
				row.Err = err.Error()
			}
			row.Mount = mt
			out = append(out, row)
		}
	}
	return out
}

// MountForm is the editor's form of one mount: a new one, or the line of
// the draft that Edit says it changes.
type MountForm struct {
	Open  bool
	Edit  bool // changes the line at Index of From's field rather than adding one
	From  sandbox.MountType
	Index int

	Type                sandbox.MountType
	Source, Target      string
	Size, Upper         string
	ReadOnly, Ephemeral bool
	Symlinks, HostPerms bool
	Scratch             bool
}

// mountFormOf is the form of a mount that is there.
func mountFormOf(mt sandbox.Mount) MountForm {
	return MountForm{
		Type: mt.Type, Source: mt.Source, Target: mt.Target, Size: mt.Size, Upper: mt.Upper,
		ReadOnly: mt.ReadOnly, Ephemeral: mt.Ephemeral,
		Symlinks: mt.Symlinks == sandbox.SymlinksContained, HostPerms: mt.Perms == sandbox.PermsHost,
		Scratch: mt.Scratch,
	}
}

// Mount is the mount the form describes, with only what its kind takes.
func (f MountForm) Mount() sandbox.Mount {
	mt := sandbox.Mount{Type: f.Type, Target: strings.TrimSpace(f.Target)}
	src, size := strings.TrimSpace(f.Source), strings.TrimSpace(f.Size)
	switch f.Type {
	case sandbox.MountVolume:
		mt.Source, mt.Size, mt.Ephemeral = src, size, f.Ephemeral
		mt.ReadOnly = f.ReadOnly && !f.Ephemeral
	case sandbox.MountBind:
		mt.Source, mt.ReadOnly = src, f.ReadOnly
		// A switch that is off is rungvx's own "virtual", which needs no
		// writing. With the host's permissions rungvx keeps the links in
		// the host folder too, whatever the switch says: it is written
		// out, for the mount to say what it does.
		if f.Symlinks || f.HostPerms {
			mt.Symlinks = sandbox.SymlinksContained
		}
		if f.HostPerms {
			mt.Perms = sandbox.PermsHost
		}
	case sandbox.MountOverlay:
		mt.Source, mt.Upper, mt.Scratch = src, strings.TrimSpace(f.Upper), f.Scratch
		if mt.Upper == "" {
			mt.Size = size
		}
		// Only a folder has modes and owners of its own to show.
		if f.HostPerms && mt.HostBase() {
			mt.Perms = sandbox.PermsHost
		}
	case sandbox.MountTmpfs:
		mt.Size, mt.ReadOnly = size, f.ReadOnly
	}
	return mt
}

// Problem says why the form's mount cannot be kept, "" of one that can:
// its line has to read back as the mount it was written from.
func (f MountForm) Problem() string {
	mt := f.Mount()
	if mt.Target == "" {
		return tr("Give the path in the sandbox.")
	}
	if err := mt.Validate(); err != nil {
		return err.Error()
	}
	back, err := parseMountLine(mt.Type, mountLine(mt))
	if err != nil {
		return err.Error()
	}
	if back != mt {
		return tr("A path here cannot hold \":/\".")
	}
	return ""
}

// AddMount opens the form on a new mount of kind t.
func (m *Model) AddMount(t sandbox.MountType) {
	m.MountForm.Set(MountForm{Open: true, Type: t})
}

// EditMount opens the form on a mount the draft has.
func (m *Model) EditMount(row MountRow) {
	f := mountFormOf(row.Mount)
	f.Open, f.Edit, f.From, f.Index = true, true, row.Type, row.Index
	m.MountForm.Set(f)
}

// CloseMountForm closes the form, keeping nothing of it.
func (m *Model) CloseMountForm() { m.MountForm.Set(MountForm{}) }

// SaveMount writes the form's mount to the draft: over the line it
// changes, or as a new last line of its kind.
func (m *Model) SaveMount() {
	f := ggui.Peek(m.MountForm)
	if !f.Open || f.Problem() != "" {
		return
	}
	mt := f.Mount()
	m.EditorTouched.Set(true)
	m.Draft.Update(func(d Draft) Draft {
		if f.Edit {
			if f.From == mt.Type {
				setMountLine(d.mountText(f.From), f.Index, mountLine(mt))
				return d
			}
			setMountLine(d.mountText(f.From), f.Index, "")
		}
		text := d.mountText(mt.Type)
		*text = strings.TrimPrefix(strings.TrimRight(*text, "\n")+"\n"+mountLine(mt), "\n")
		return d
	})
	m.CloseMountForm()
}

// RemoveMount takes a mount's line out of the draft.
func (m *Model) RemoveMount(row MountRow) {
	m.EditorTouched.Set(true)
	m.Draft.Update(func(d Draft) Draft {
		setMountLine(d.mountText(row.Type), row.Index, "")
		return d
	})
	if f := ggui.Peek(m.MountForm); f.Edit {
		m.CloseMountForm() // the line it changes may be another now
	}
}

// setMountLine writes line over line index of text, or takes that line
// out when line is "". The lines around it stay as written.
func setMountLine(text *string, index int, line string) {
	ls := strings.Split(*text, "\n")
	if index < 0 || index >= len(ls) {
		return
	}
	if line == "" {
		ls = append(ls[:index], ls[index+1:]...)
	} else {
		ls[index] = line
	}
	*text = strings.Join(ls, "\n")
}
