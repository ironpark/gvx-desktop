package ui

import (
	"runtime"
	"slices"
	"testing"

	"github.com/ironpark/ggui"

	"github.com/ironpark/gvx-desktop/internal/sandbox"
)

// The editor lists a draft's mounts from its lines, in the order a spec
// has them, and says of a line that does not read why.
func TestMountRowsReadTheDraftsLines(t *testing.T) {
	d := DraftFrom(sandbox.Spec{Name: "dev", Image: "alpine"})
	d.Volumes = "# data\npgdata:/var/lib/data:size=2g\n\n/scratch:ephemeral"
	d.Binds = "~/src:/src:ro,symlinks=contained,perms=host"
	d.Overlays = "~/project:/work:upper=branch\nbroken"
	d.Tmpfs = "/tmp:size=64m"
	rows := mountRows(d)
	var got []string
	for _, r := range rows {
		got = append(got, string(r.Type)+" "+r.Mount.Target)
	}
	want := []string{"volume /var/lib/data", "volume /scratch", "bind /src", "overlay /work", "overlay ", "tmpfs /tmp"}
	if !slices.Equal(got, want) {
		t.Fatalf("rows = %q, want %q", got, want)
	}
	if rows[0].Index != 1 || rows[1].Index != 3 {
		t.Errorf("places of the volume lines = %d and %d, want 1 and 3", rows[0].Index, rows[1].Index)
	}
	if rows[4].Err == "" || rows[4].Line != "broken" {
		t.Errorf("the line that does not read: %+v", rows[4])
	}
	if s := mountSummary(rows[2].Mount); s != "read-only · host symbolic links · host permissions" {
		t.Errorf("summary of the bind mount = %q", s)
	}
	// Each mount goes through its form and back unchanged.
	for _, r := range rows {
		if r.Err != "" {
			continue
		}
		f := mountFormOf(r.Mount)
		if f.Problem() != "" || f.Mount() != r.Mount || mountLine(f.Mount()) != r.Line {
			t.Errorf("%s through the form: %+v, line %q, problem %q", r.Line, f.Mount(), mountLine(f.Mount()), f.Problem())
		}
	}
}

// The form adds a mount as a line of its kind, changes the line it was
// opened on, moves a mount whose kind changed, and leaves the other lines,
// comments among them, as written.
func TestMountFormWritesTheDraft(t *testing.T) {
	m, p, _ := kubeModel(t, true)
	frames(p)
	ggui.RunAction(func(u ggui.UI) { m.OpenEditor(u, sandbox.Spec{Name: "dev", Image: "alpine"}) })
	ggui.RunAction(func(u ggui.UI) {
		u.Update(m.Draft, func(d Draft) Draft { d.Volumes = "# data\npgdata:/var/lib/data"; return d })
	})

	if runtime.GOOS == "windows" {
		t.Skip("the form of this test keeps permissions in the host's files, which Windows has no way to")
	}
	ggui.RunAction(func(u ggui.UI) { m.AddMount(u, sandbox.MountBind) })
	if f := snapshot(m.MountForm); f.Problem() == "" {
		t.Error("an empty form has no problem")
	}
	ggui.RunAction(func(u ggui.UI) { m.SaveMount(u) }) // refused: nothing to keep
	ggui.RunAction(func(u ggui.UI) {
		u.Update(m.MountForm, func(f MountForm) MountForm { f.Source, f.Target, f.HostPerms = "~/src", "/src", true; return f })
	})
	ggui.RunAction(func(u ggui.UI) { m.SaveMount(u) })
	d := snapshot(m.Draft)
	if d.Binds != "~/src:/src:symlinks=contained,perms=host" || snapshot(m.MountForm).Open || !snapshot(m.EditorTouched) {
		t.Fatalf("after adding: binds %q, form %+v", d.Binds, snapshot(m.MountForm))
	}

	ggui.RunAction(func(u ggui.UI) { m.AddMount(u, sandbox.MountVolume) })
	ggui.RunAction(func(u ggui.UI) {
		u.Update(m.MountForm, func(f MountForm) MountForm { f.Source, f.Target, f.Size = "cache", "/cache", "1g"; return f })
	})
	ggui.RunAction(func(u ggui.UI) { m.SaveMount(u) })
	if d = snapshot(m.Draft); d.Volumes != "# data\npgdata:/var/lib/data\ncache:/cache:size=1g" {
		t.Fatalf("after adding a volume: %q", d.Volumes)
	}

	// Changing the first volume keeps its place and the comment over it.
	rows := mountRows(d)
	ggui.RunAction(func(u ggui.UI) { m.EditMount(u, rows[0]) })
	ggui.RunAction(func(u ggui.UI) { u.Update(m.MountForm, func(f MountForm) MountForm { f.ReadOnly = true; return f }) })
	ggui.RunAction(func(u ggui.UI) { m.SaveMount(u) })
	if d = snapshot(m.Draft); d.Volumes != "# data\npgdata:/var/lib/data:ro\ncache:/cache:size=1g" {
		t.Fatalf("after changing a volume: %q", d.Volumes)
	}

	// A mount whose kind changes leaves its field for the other's. The
	// host's permissions stay with the folder: an overlay shows them too,
	// and its form has the switch.
	ggui.RunAction(func(u ggui.UI) { m.EditMount(u, mountRows(d)[2]) })
	ggui.RunAction(func(u ggui.UI) {
		u.Update(m.MountForm, func(f MountForm) MountForm { f.Type = sandbox.MountOverlay; return f })
	})
	ggui.RunAction(func(u ggui.UI) { m.SaveMount(u) })
	if d = snapshot(m.Draft); d.Binds != "" || d.Overlays != "~/src:/src:perms=host" {
		t.Fatalf("after changing a kind: binds %q, overlays %q", d.Binds, d.Overlays)
	}

	ggui.RunAction(func(u ggui.UI) { m.RemoveMount(u, mountRows(d)[1]) })
	if d = snapshot(m.Draft); d.Volumes != "# data\npgdata:/var/lib/data:ro" {
		t.Fatalf("after removing a volume: %q", d.Volumes)
	}
	spec, err := d.Spec()
	if err != nil || len(spec.Mounts) != 2 || spec.Mounts[1].Type != sandbox.MountOverlay {
		t.Errorf("the spec of the draft: %+v, %v", spec.Mounts, err)
	}
}

func TestMountFormSaysWhatIsWrong(t *testing.T) {
	for _, c := range []struct {
		f    MountForm
		good bool
	}{
		{MountForm{Type: sandbox.MountTmpfs, Target: "/tmp", Size: "64m"}, true},
		{MountForm{Type: sandbox.MountTmpfs, Target: "tmp"}, false},
		{MountForm{Type: sandbox.MountVolume, Target: "/data"}, false},
		{MountForm{Type: sandbox.MountVolume, Target: "/data", Ephemeral: true, ReadOnly: true}, true},
		{MountForm{Type: sandbox.MountBind, Source: "~/a", Target: "/a", Upper: "x", Size: "1g"}, true},
		{MountForm{Type: sandbox.MountBind, Source: "~/a:/b", Target: "/a"}, true},
		{MountForm{Type: sandbox.MountBind, Source: "~/a", Target: "/a:/b"}, false},
		{MountForm{Type: sandbox.MountOverlay, Source: "base", Target: "/a", Upper: "base"}, false},
		{MountForm{Type: sandbox.MountOverlay, Source: "base", Target: "/a", Upper: "up", Size: "1g"}, true},
	} {
		if got := c.f.Problem(); (got == "") != c.good {
			t.Errorf("%+v: problem %q, want good %v", c.f, got, c.good)
		}
	}
}
