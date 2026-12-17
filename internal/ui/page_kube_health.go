package ui

import (
	"github.com/ironpark/ggui"
	"github.com/ironpark/ggui/ui"
	"github.com/ironpark/ggui/widget"
)

// clusterProblemsCard says, at the head of the Cluster view, what is wrong
// in the cluster while anything is: what a pod that does not start would
// otherwise be the first sign of. Nothing shows of a cluster that is well.
func clusterProblemsCard(m *Model) ggui.Widget {
	problems := ggui.Derived(func(r ggui.Read) []ClusterProblem {
		l := r.Get(m.Pods)
		if !r.Get(m.PodsOpen) || !l.Loaded || l.Err != "" {
			return nil
		}
		return clusterProblems(r.Get(m.KubeNodes), l.Items, r.Get(m.Now))
	}).WithEqual(problemsEqual)
	return ggui.View(problems, func(list []ClusterProblem) ggui.Widget {
		if len(list) == 0 {
			return ggui.Empty()
		}
		rows := []ggui.Widget{sectionHead(tr("Needs attention"), nil)}
		for _, p := range list {
			rows = append(rows, problemRow(m, p))
		}
		return widget.Padding(widget.Column(append(rows, hairline())...).Stretch(), 0, 0, 20, 0)
	})
}

// problemRow is one thing wrong: what, what follows from it, what the
// cluster itself says of it, and the way to it.
func problemRow(m *Model, p ClusterProblem) ggui.Widget {
	title, text := problemText(p)
	col := colorAmber
	if p.Kind == problemNoCPU || p.Kind == problemDNS {
		col = colorRed
	}
	lines := []ggui.Widget{
		widget.Text(title).Size(13).Weight(ggui.WeightMedium),
		widget.Text(text).Size(12.5).Color(colorDim),
	}
	if p.Why != "" {
		lines = append(lines, ui.OverflowTooltip(ui.Mono(p.Why).Size(11.5).Color(colorGray).NoWrap().Ellipsis()))
	}
	var action ggui.Widget
	switch {
	case p.Kind == problemNoCPU:
		action = smallButton(tr("Restart cluster"), m.AskRestartCluster)
	case len(p.Pods) == 1:
		action = smallButton(tr("Open pod"), func(u ggui.UI) { m.ShowProblemPods(u, p) })
	default:
		action = smallButton(tr("Show pods"), func(u ggui.UI) { m.ShowProblemPods(u, p) })
	}
	return widget.Column(
		hairline(),
		widget.Box(widget.Row(
			widget.Box(stateDot(col)).Pad(4, 0, 0, 0),
			widget.Expanded(widget.Column(lines...).Gap(2).Stretch()),
			action,
		).Gap(12).Align(widget.AlignStart)).Pad(9, 0),
	).Stretch()
}
