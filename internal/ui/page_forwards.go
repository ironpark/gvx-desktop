package ui

import (
	"strings"

	"github.com/ironpark/ggui"
	"github.com/ironpark/ggui/icons/lucide"
	"github.com/ironpark/ggui/ui"
	"github.com/ironpark/ggui/ui/icons"
	"github.com/ironpark/ggui/widget"
)

// forwardsCard lists the port forwards that run, over each view of the
// cluster, with what can be done to each; nothing while none runs.
func forwardsCard(m *Model) ggui.Widget {
	return ggui.View(m.Forwards, func(list []PortForward) ggui.Widget {
		if len(list) == 0 {
			return ggui.Empty()
		}
		rows := []ggui.Widget{sectionHead(tr("Port forwards"),
			tip(dimText(trn(len(list), "%d port forward", "%d port forwards")),
				tr("Ports of this computer the app carries into the cluster. They stop when you stop them, when their pod or service goes, when the cluster stops, and when the app quits.")))}
		for _, f := range list {
			rows = append(rows, forwardRow(m, f))
		}
		return widget.Padding(widget.Column(append(rows, hairline())...).Stretch(), 0, 0, 20, 0)
	})
}

// forwardRow is a port forward: where it listens and what it reaches, how
// its connections went, and its actions.
func forwardRow(m *Model, f PortForward) ggui.Widget {
	col, state := colorGreen, trn(f.Served, "%d connection carried", "%d connections carried")
	if f.Err != "" {
		col, state = colorAmber, tr("The last connection failed")
	}
	var note ggui.Widget = widget.Text(f.Target.Namespace + " · " + state).Size(13).Color(colorGray).NoWrap().Ellipsis()
	if f.Err != "" {
		note = tip(note, f.Err)
	}
	return lineRow(
		stateDot(col),
		ui.Mono(f.Address()).Size(12).NoWrap(),
		dimText(tr("to")).Size(13),
		widget.Text(f.TargetText()).Size(13).Weight(ggui.WeightMedium).NoWrap().Ellipsis(),
		widget.Expanded(note),
		tip(iconButton(lucide.ExternalLink, tr("Open %s", f.URL()), func(u ggui.UI) { m.Open(u, f.URL()) }), tr("Open in browser")),
		tip(iconButton(lucide.Copy, tr("Copy address %s", f.Address()), func(u ggui.UI) { m.Copy(u, f.Address(), f.Address()) }), tr("Copy address")),
		smallButton(tr("Stop"), func(u ggui.UI) { m.StopForward(u, f.ID, "") }),
	)
}

// digits keeps the digits of what is typed in a port's field.
func digits(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, s)
}

// forwardDialog starts a port forward to a pod or a service: the port of
// it, offered from those it declares, and the port of this computer.
func forwardDialog(m *Model) ggui.Widget {
	title := ui.HeadingOf(ggui.Map(m.ForwardDraft, func(d ForwardDraft) string { return tr("Forward a port to %s", d.What()) })).Size(17)
	text := ui.CaptionOf(ggui.Map(m.ForwardDraft, func(d ForwardDraft) string {
		if d.Target.Service != "" {
			return tr("Connections to a port of this computer are carried to a ready pod of the service in %s, through the cluster's API server, as kubectl port-forward does.", d.Target.Namespace)
		}
		return tr("Connections to a port of this computer are carried to the pod in %s, through the cluster's API server, as kubectl port-forward does.", d.Target.Namespace)
	}))
	clearErr := func(u ggui.UI, _ string) { u.Set(m.ForwardErr, "") }
	portHint := func(val ggui.Readable[string]) ggui.Widget {
		return ggui.View(ggui.Map(val, func(s string) bool {
			if strings.TrimSpace(s) == "" {
				return false
			}
			_, ok := parsePort(s)
			return !ok
		}), func(bad bool) ggui.Widget {
			if !bad {
				return ggui.Empty()
			}
			return ui.Caption(tr("Port must be between 1 and 65535.")).Color(colorRed).Size(11)
		})
	}
	remote := ggui.View(m.ForwardDraft, func(d ForwardDraft) ggui.Widget {
		label, help := tr("Port of the pod"), tr("The pod declares no ports; type the one it listens on.")
		if d.Target.Service != "" {
			label, help = tr("Port of the service"), tr("The service has no TCP ports; type one.")
		}
		field := ui.TextField(m.ForwardRemote).Filter(digits).Placeholder("80").Name(label).
			OnChange(act1(clearErr)).OnSubmit(func(string) { ggui.RunAction(func(u ggui.UI) { m.SubmitForward(u) }) })
		f := ui.Field(label, field)
		switch len(d.Ports) {
		case 0:
			return widget.Column(f.Help(help), portHint(m.ForwardRemote)).Gap(4).Stretch()
		case 1:
			return widget.Column(f, portHint(m.ForwardRemote)).Gap(4).Stretch() // the one it has is in the field
		}
		chips := ggui.View(m.ForwardRemote, func(cur string) ggui.Widget {
			var list []ggui.Widget
			for _, p := range d.Ports {
				num := itoa(p.Port)
				text := num
				if p.Name != "" {
					text += " · " + p.Name
				}
				b := ui.Badge(text).OnTap(func() { ggui.RunAction(func(u ggui.UI) { m.PickForwardPort(u, p.Port) }) })
				if strings.TrimSpace(cur) != num {
					b = b.Outline()
				}
				list = append(list, b)
			}
			return widget.Wrap(list...).Gap(6)
		})
		return widget.Column(f, portHint(m.ForwardRemote), chips).Gap(8).Stretch()
	})
	local := widget.Column(
		ui.Field(tr("Port of this computer"),
			ui.TextField(m.ForwardLocal).Filter(digits).Placeholder("8080").Name(tr("Port of this computer")).
				OnChange(act1(clearErr)).OnSubmit(func(string) { ggui.RunAction(func(u ggui.UI) { m.SubmitForward(u) }) })).
			Help(tr("On 127.0.0.1, so only this computer reaches it. The same number is offered when it is free, and past 8000 for one below 1024.")),
		portHint(m.ForwardLocal),
	).Gap(4).Stretch()
	failed := ggui.View(m.ForwardErr, func(err string) ggui.Widget {
		if err == "" {
			return ggui.Empty()
		}
		return ui.Alert(tr("Could not forward the port"), err).Destructive().Icon(icons.Alert)
	})
	invalid := ggui.Combine(m.ForwardRemote, m.ForwardLocal, func(r, l string) bool {
		_, okR := parsePort(r)
		_, okL := parsePort(l)
		return !okR || !okL
	})
	return presented(m.ForwardOpen, ui.Dialog("", widget.Column(
		widget.Padding(widget.Column(title, text).Gap(4).Stretch(), 0, 28, 0, 0),
		remote,
		local,
		failed,
	).Gap(14).Stretch()).Name(tr("Forward a port")).Width(480).Footer(
		ui.Button(tr("Cancel"), func(u ggui.UI) { u.Set(m.ForwardOpen, false) }).Outline(),
		ui.Button(tr("Forward"), m.SubmitForward).Leading(glyph(lucide.ArrowLeftRight, 14)).BindDisabled(invalid),
	))
}
