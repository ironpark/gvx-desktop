package ui

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/ironpark/ggui"
	"github.com/ironpark/ggui/icons/lucide"
	"github.com/ironpark/ggui/ui"
	"github.com/ironpark/ggui/widget"

	"github.com/ironpark/gvx-desktop/internal/sandbox"
)

// NATRule is one rule of a sandbox's firewall: what it does with traffic
// to or from an address, on a protocol and ports.
type NATRule struct {
	Action   string `json:"action"`
	CIDR     string `json:"cidr"`
	Protocol string `json:"protocol"`
	Ports    string `json:"ports"`
}

// NATDirection is a firewall's side: what happens to what no rule names,
// and the rules.
type NATDirection struct {
	Default string    `json:"default"`
	Rules   []NATRule `json:"rules"`
}

// NATPolicyView is the firewall a running sandbox has, as it was last
// read. None says it has none: all goes in and out as its network lets it.
type NATPolicyView struct {
	Loaded  bool
	Err     string
	None    bool
	Egress  NATDirection `json:"egress"`
	Ingress NATDirection `json:"ingress"`
	// PID is the run it was read of: another run may have another.
	PID int
}

// parseNATPolicy reads the policy as the runtime writes it: "null" for a
// sandbox without one.
func parseNATPolicy(raw []byte) (NATPolicyView, error) {
	v := NATPolicyView{Loaded: true}
	text := strings.TrimSpace(string(raw))
	if text == "" || text == "null" {
		v.None = true
		return v, nil
	}
	if err := json.Unmarshal([]byte(text), &v); err != nil {
		return NATPolicyView{Loaded: true, Err: err.Error()}, err
	}
	v.Loaded = true
	if v.Egress.Default == "" && v.Ingress.Default == "" && len(v.Egress.Rules) == 0 && len(v.Ingress.Rules) == 0 {
		v.None = true
	}
	return v, nil
}

// natPolicyAge is how long a firewall that was read is shown before it is
// read again.
const natPolicyAge = 10 * time.Second

// LoadNATPolicy reads the firewall of a running sandbox, for its Network
// tab. One read a moment ago, of the same run, is not read again.
func (m *Model) LoadNATPolicy(id string, pid int) {
	if m.Offline || m.sup == nil || m.NATPolicies == nil || id == "" {
		return
	}
	if at, ok := m.natPolicyAt[id]; ok && time.Since(at) < natPolicyAge && snapshot(m.NATPolicies)[id].PID == pid {
		return
	}
	if m.natPolicyAt == nil {
		m.natPolicyAt = map[string]time.Time{}
	}
	m.natPolicyAt[id] = time.Now()
	var view NATPolicyView
	m.async(func(ctx context.Context) error {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		raw, err := m.sup.NATPolicy(ctx, id)
		if err != nil {
			view = NATPolicyView{Loaded: true, Err: err.Error()}
			return nil
		}
		view, _ = parseNATPolicy(raw)
		return nil
	}, func(u ggui.UI, _ error) {
		view.PID = pid
		all := map[string]NATPolicyView{}
		for k, v := range u.Peek(m.NATPolicies) {
			all[k] = v
		}
		all[id] = view
		u.Set(m.NATPolicies, all)
	})
}

// bitRateText is a bandwidth limit as it is written: 10 Mbit/s.
func bitRateText(bps uint64) string {
	switch {
	case bps >= 1_000_000_000:
		return fmt.Sprintf("%.3g Gbit/s", float64(bps)/1e9)
	case bps >= 1_000_000:
		return fmt.Sprintf("%.3g Mbit/s", float64(bps)/1e6)
	case bps >= 1_000:
		return fmt.Sprintf("%.3g kbit/s", float64(bps)/1e3)
	}
	return fmt.Sprintf("%d bit/s", bps)
}

// limitShare says how much of a bandwidth limit a rate takes: "34% of 10
// Mbit/s".
func limitShare(bytesPerSecond float64, limitBPS uint64) string {
	if limitBPS == 0 {
		return tr("no limit")
	}
	share := bytesPerSecond * 8 / float64(limitBPS) * 100
	return tr("%s of %s", fmt.Sprintf("%.0f%%", min(share, 999)), bitRateText(limitBPS))
}

// networkModeText says how a sandbox reaches the network.
func networkModeText(s sandbox.Spec) string {
	switch s.Network {
	case "none":
		return tr("No network")
	case "wg":
		return "WireGuard"
	}
	if s.IsolateLAN {
		return tr("NAT, without the local network")
	}
	return "NAT"
}

// networkView is a sandbox's Network tab: what it sends and receives, over
// the last minutes and against its limits, how it reaches the network, the
// firewall it has, and the ports it could not have.
func networkView(m *Model, r Row) ggui.Widget {
	id, spec, active := r.Spec.ID, r.Spec, r.State.Status.Active()
	key := historySandbox + id
	fact := func(label string, value ggui.Widget) ggui.Widget {
		return widget.Row(widget.Box(dimText(label)).Width(150), widget.Expanded(value)).Gap(8).Align(widget.AlignCenter)
	}
	text := func(s string) ggui.Widget { return widget.Text(s).Size(13) }

	var parts []ggui.Widget
	parts = append(parts, sectionTitle(tr("Traffic"), tr("What the sandbox receives and sends on its network, sampled while this page shows.")))
	if !active {
		parts = append(parts, ui.Caption(tr("Start the sandbox to see its traffic.")))
	} else {
		usage := ggui.Map(m.SandboxUsage, func(all map[string]Usage) Usage { return all[id] })
		now := ggui.View(usage, func(u Usage) ggui.Widget {
			if !u.Counted {
				return ui.Caption(tr("This sandbox reports no network counters."))
			}
			rate := "—"
			if u.HasNet {
				rate = netText(u.Rx, u.Tx)
			}
			rows := []ggui.Widget{
				fact(tr("Now"), ui.Mono(rate).Size(12)),
				fact(tr("Since it started"), ui.Mono("↓ "+humanBytes(int64(u.RxTotal))+"  ↑ "+humanBytes(int64(u.TxTotal))).Size(12)),
			}
			if spec.NetRXBPS > 0 || spec.NetTXBPS > 0 {
				rows = append(rows, fact(tr("Limit"), ui.Mono("↓ "+limitShare(u.Rx, spec.NetRXBPS)+"  ↑ "+limitShare(u.Tx, spec.NetTXBPS)).Size(12)))
			}
			return widget.Column(rows...).Gap(6).Stretch()
		})
		parts = append(parts, now, usageChart(m, key, MetricNetwork, ChartArea, 0, 150))
	}

	parts = append(parts, sectionTitle(tr("Reach"), ""),
		fact(tr("Network"), text(networkModeText(spec))))
	if spec.NetRXBPS > 0 || spec.NetTXBPS > 0 {
		limit := func(bps uint64) string {
			if bps == 0 {
				return tr("no limit")
			}
			return bitRateText(bps)
		}
		parts = append(parts, fact(tr("Bandwidth"), text("↓ "+limit(spec.NetRXBPS)+"  ↑ "+limit(spec.NetTXBPS))))
	}

	// The firewall a running sandbox on the NAT network has now.
	nat := spec.Network == "" || spec.Network == "nat"
	parts = append(parts, sectionTitle(tr("Firewall"), tr("What the sandbox may reach, and what may reach it, as the runtime holds it now.")))
	switch {
	case !nat:
		parts = append(parts, ui.Caption(tr("Only a sandbox on the NAT network has a firewall.")))
	case !active || !r.State.Control:
		if strings.TrimSpace(spec.NATPolicyFile) != "" {
			parts = append(parts, fact(tr("Policy file"), ui.Mono(tailPath(spec.NATPolicyFile, 60)).Size(12)))
		}
		parts = append(parts, ui.Caption(tr("Its rules show while the sandbox runs.")))
	default:
		m.LoadNATPolicy(id, r.State.PID)
		policy := ggui.Map(m.NATPolicies, func(all map[string]NATPolicyView) NATPolicyView { return all[id] }).WithEqual(nil)
		parts = append(parts, ggui.View(policy, func(p NATPolicyView) ggui.Widget {
			switch {
			case !p.Loaded:
				return ui.Caption(tr("Reading…"))
			case p.Err != "":
				return ui.Caption(tr("The firewall could not be read: %s", p.Err))
			case p.None:
				return ui.Caption(tr("No firewall: everything its network reaches is allowed."))
			}
			return widget.Column(
				natDirectionView(tr("Outbound"), p.Egress),
				natDirectionView(tr("Inbound"), p.Ingress),
			).Gap(12).Stretch()
		}))
	}

	// The ports it could not have: those it waits for now, and the last
	// times it was refused one.
	conflicts := ggui.Map(m.PortConflicts, func(all []PortConflict) []PortConflict {
		var out []PortConflict
		for _, c := range all {
			if c.Sandbox == id {
				out = append(out, c)
			}
		}
		return out
	}).WithEqual(nil)
	busy := r.State.Busy
	parts = append(parts, ggui.View(conflicts, func(list []PortConflict) ggui.Widget {
		if len(list) == 0 && len(busy) == 0 {
			return ggui.Empty()
		}
		rows := []ggui.Widget{sectionTitle(tr("Port conflicts"), tr("Ports something else on this computer had when the sandbox asked for them."))}
		for _, b := range busy {
			rows = append(rows, widget.Row(glyph(lucide.TriangleExclamationPoint, 14).Color(colorAmber),
				widget.Expanded(ui.Mono(fmt.Sprintf("%s/%s", b.Host, b.Proto)).Size(12)), dimText(tr("waiting"))).Gap(10).Align(widget.AlignCenter))
		}
		for _, c := range list {
			rows = append(rows, widget.Row(glyph(lucide.Clock, 14).Color(colorGray),
				widget.Expanded(ui.Mono(c.Port).Size(12)), dimText(c.At.Format("15:04:05"))).Gap(10).Align(widget.AlignCenter))
		}
		return widget.Column(rows...).Gap(8).Stretch()
	}))
	return widget.Padding(widget.Column(parts...).Gap(10).Stretch(), 8, 0)
}

// natDirectionView is a side of a firewall: what it does by default, and
// its rules in their order.
func natDirectionView(title string, d NATDirection) ggui.Widget {
	def := strings.ToLower(strings.TrimSpace(d.Default))
	if def == "" {
		def = "allow"
	}
	rows := []ggui.Widget{
		widget.Row(
			widget.Text(title).Size(13).Weight(ggui.WeightSemibold),
			natActionBadge(def),
			dimText(tr("for what no rule names")),
		).Gap(8).Align(widget.AlignCenter),
	}
	for _, r := range d.Rules {
		what := r.CIDR
		if what == "" {
			what = tr("anywhere")
		}
		proto := strings.ToUpper(r.Protocol)
		if proto == "" {
			proto = tr("any protocol")
		}
		ports := r.Ports
		if ports == "" {
			ports = tr("all ports")
		}
		rows = append(rows, widget.Row(
			widget.Box(natActionBadge(strings.ToLower(r.Action))).Width(64),
			widget.Expanded(ui.Mono(what).Size(12)),
			dimText(proto+" · "+ports),
		).Gap(10).Align(widget.AlignCenter))
	}
	if len(d.Rules) == 0 {
		rows = append(rows, ui.Caption(tr("No rules.")))
	}
	return widget.Column(rows...).Gap(6).Stretch()
}

// natActionBadge marks what a rule does: lets through, or not.
func natActionBadge(action string) ggui.Widget {
	if action == "allow" || action == "accept" {
		return ui.Badge(tr("Allow")).Outline()
	}
	return ui.Badge(tr("Deny")).Secondary()
}
