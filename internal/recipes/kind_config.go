package recipes

import (
	"cmp"
	"fmt"
	"strconv"
	"strings"

	"github.com/ironpark/gvx-desktop/internal/sandbox"
)

// KindImportResult holds the ClusterConfig converted from a Kind Cluster YAML
// plus any non-fatal compatibility notes for fields that do not map 1:1 to k3s.
type KindImportResult struct {
	Config   ClusterConfig
	Warnings []string
}

type kindNodeDraft struct {
	role        string
	image       string
	extraPorts  []string
	extraMounts []sandbox.Mount
}

// ParseKindConfig parses a Kind Cluster YAML document (kind.x-k8s.io/v1alpha4
// or v1alpha3) into a GVX Desktop ClusterConfig. It does not require the kind
// binary or external YAML libraries. defaultImage is the k3s image of a node
// image that names no release the app knows: what new clusters are made
// with on the rungvx in use, or K3sImage when it is "". On a rungvx that is
// old for k3s (OldRungvxForK3s) a node image maps to no release that one
// does not run, and to the default instead.
func ParseKindConfig(rawYAML, defaultImage string, oldRungvx bool) (KindImportResult, error) {
	var res KindImportResult
	var (
		kindVal       string
		apiVersion    string
		controlPlanes int
		workers       int
	)

	var nodes []kindNodeDraft
	curNode := -1

	// Nested sub-block tracking inside a node item.
	section := "" // "", "extraPortMappings", "extraMounts", "kubeadmConfigPatches"
	var curPort struct {
		containerPort int
		hostPort      int
		listenAddr    string
		protocol      string
		active        bool
	}
	var curMount struct {
		hostPath      string
		containerPath string
		readOnly      bool
		active        bool
	}

	flushPort := func() {
		if !curPort.active || curNode < 0 {
			return
		}
		if curPort.containerPort > 0 {
			hp := curPort.hostPort
			if hp <= 0 {
				hp = curPort.containerPort
			}
			addr := curPort.listenAddr
			if addr == "" {
				addr = "127.0.0.1"
			}
			proto := strings.ToLower(curPort.protocol)
			spec := fmt.Sprintf("%s:%d:%d", addr, hp, curPort.containerPort)
			if proto == "udp" {
				spec += "/udp"
			}
			nodes[curNode].extraPorts = append(nodes[curNode].extraPorts, spec)
		}
		curPort.active = false
		curPort.containerPort = 0
		curPort.hostPort = 0
		curPort.listenAddr = ""
		curPort.protocol = ""
	}

	flushMount := func() {
		if !curMount.active || curNode < 0 {
			return
		}
		if curMount.hostPath != "" && curMount.containerPath != "" {
			nodes[curNode].extraMounts = append(nodes[curNode].extraMounts, sandbox.Mount{
				Type:     sandbox.MountBind,
				Source:   curMount.hostPath,
				Target:   curMount.containerPath,
				ReadOnly: curMount.readOnly,
			})
		}
		curMount.active = false
		curMount.hostPath = ""
		curMount.containerPath = ""
		curMount.readOnly = false
	}

	warnOnce := map[string]bool{}
	addWarn := func(key, msg string) {
		if !warnOnce[key] {
			warnOnce[key] = true
			res.Warnings = append(res.Warnings, msg)
		}
	}

	inNodes := false
	nodeIndent := -1
	lines := strings.Split(strings.ReplaceAll(rawYAML, "\r\n", "\n"), "\n")
	for _, raw := range lines {
		body := strings.TrimLeft(raw, " ")
		if body == "" || strings.HasPrefix(body, "#") {
			continue
		}
		indent := len(raw) - len(body)
		clean := stripYAMLInlineComment(body)
		if clean == "" || clean == "---" || clean == "..." {
			continue
		}

		// Top-level keys (indent == 0, excluding 0-indented sequence items under nodes:)
		if indent == 0 && !strings.HasPrefix(clean, "- ") {
			flushPort()
			flushMount()
			inNodes = false
			nodeIndent = -1
			section = ""
			k, v, ok := splitKV(clean)
			if !ok {
				continue
			}
			switch k {
			case "kind":
				kindVal = unquoteYAML(v)
			case "apiVersion":
				apiVersion = unquoteYAML(v)
			case "name":
				res.Config.Name = SanitizeClusterName(unquoteYAML(v))
			case "nodes":
				inNodes = true
			case "featureGates":
				addWarn("featureGates", "featureGates in kind.yaml are not automatically translated to k3s flags.")
			case "networking":
				addWarn("networking", "Custom Kind networking fields are skipped; k3s uses Flannel VXLAN and iptables-legacy.")
			case "kubeadmConfigPatches", "kubeadmConfigPatchesJSON6902":
				addWarn("kubeadm", "kubeadmConfigPatches apply to kubeadm only and are skipped for k3s.")
			}
			continue
		}

		if !inNodes {
			continue
		}

		// Node sequence item starts with "- " at nodeIndent (discovered on first item).
		if strings.HasPrefix(clean, "- ") && (nodeIndent < 0 || indent == nodeIndent) {
			nodeIndent = indent
			flushPort()
			flushMount()
			section = ""
			nodes = append(nodes, kindNodeDraft{})
			curNode = len(nodes) - 1
			rest := strings.TrimSpace(strings.TrimPrefix(clean, "- "))
			if k, v, ok := splitKV(rest); ok {
				applyNodeField(&nodes[curNode], k, unquoteYAML(v), &section, addWarn)
			}
			continue
		}
		if curNode < 0 {
			continue
		}

		// Nested list item inside extraPortMappings or extraMounts.
		if strings.HasPrefix(clean, "- ") && indent > nodeIndent {
			rest := strings.TrimSpace(strings.TrimPrefix(clean, "- "))
			switch section {
			case "extraPortMappings":
				flushPort()
				curPort.active = true
				if k, v, ok := splitKV(rest); ok {
					applyPortField(k, unquoteYAML(v), &curPort.containerPort, &curPort.hostPort, &curPort.listenAddr, &curPort.protocol)
				}
			case "extraMounts":
				flushMount()
				curMount.active = true
				if k, v, ok := splitKV(rest); ok {
					applyMountField(k, unquoteYAML(v), &curMount.hostPath, &curMount.containerPath, &curMount.readOnly)
				}
			}
			continue
		}

		k, v, ok := splitKV(clean)
		if !ok {
			continue
		}
		uv := unquoteYAML(v)
		switch {
		case indent <= 4 && (k == "role" || k == "image" || k == "extraPortMappings" || k == "extraMounts" || k == "kubeadmConfigPatches" || k == "labels"):
			flushPort()
			flushMount()
			applyNodeField(&nodes[curNode], k, uv, &section, addWarn)
		case section == "extraPortMappings" && curPort.active:
			applyPortField(k, uv, &curPort.containerPort, &curPort.hostPort, &curPort.listenAddr, &curPort.protocol)
		case section == "extraMounts" && curMount.active:
			applyMountField(k, uv, &curMount.hostPath, &curMount.containerPath, &curMount.readOnly)
		}
	}
	flushPort()
	flushMount()

	if kindVal != "" && kindVal != "Cluster" {
		return res, fmt.Errorf("expected kind: Cluster, got %q", kindVal)
	}
	if apiVersion != "" && !strings.HasPrefix(apiVersion, "kind.x-k8s.io/") {
		return res, fmt.Errorf("expected kind.x-k8s.io/* apiVersion, got %q", apiVersion)
	}

	var detectedImage string
	for _, n := range nodes {
		if n.role == "worker" {
			workers++
		} else {
			controlPlanes++
		}
		if detectedImage == "" && n.image != "" {
			detectedImage = n.image
		}
		res.Config.ExtraPorts = append(res.Config.ExtraPorts, n.extraPorts...)
		res.Config.ExtraMounts = append(res.Config.ExtraMounts, n.extraMounts...)
	}
	res.Config.Workers = workers
	if controlPlanes > 1 {
		addWarn("ha", fmt.Sprintf("Kind config specifies %d control-plane nodes; k3s runs 1 server node plus worker agents.", controlPlanes))
	}
	if detectedImage != "" {
		mapped, note := mapKindImageToK3s(detectedImage, cmp.Or(NormalizeK3sImage(defaultImage), K3sImage), oldRungvx)
		res.Config.Image = mapped
		if note != "" {
			res.Warnings = append(res.Warnings, note)
		}
	}
	return res, nil
}

func applyNodeField(n *kindNodeDraft, k, v string, section *string, addWarn func(string, string)) {
	switch k {
	case "role":
		n.role = v
		*section = ""
	case "image":
		n.image = v
		*section = ""
	case "extraPortMappings":
		*section = "extraPortMappings"
	case "extraMounts":
		*section = "extraMounts"
	case "kubeadmConfigPatches":
		*section = "kubeadmConfigPatches"
		addWarn("kubeadm", "kubeadmConfigPatches apply to kubeadm only and are skipped for k3s.")
	case "labels":
		*section = ""
	}
}

func applyPortField(k, v string, containerPort, hostPort *int, listenAddr, protocol *string) {
	switch k {
	case "containerPort":
		if n, err := strconv.Atoi(v); err == nil {
			*containerPort = n
		}
	case "hostPort":
		if n, err := strconv.Atoi(v); err == nil {
			*hostPort = n
		}
	case "listenAddress":
		*listenAddr = v
	case "protocol":
		*protocol = v
	}
}

func applyMountField(k, v string, hostPath, containerPath *string, readOnly *bool) {
	switch k {
	case "hostPath":
		*hostPath = v
	case "containerPath":
		*containerPath = v
	case "readOnly":
		*readOnly = strings.EqualFold(v, "true")
	}
}

func mapKindImageToK3s(img, def string, old bool) (string, string) {
	if strings.Contains(img, "rancher/k3s") {
		return img, ""
	}
	_, tag, ok := strings.Cut(img, ":")
	if ok {
		tag, _, _ = strings.Cut(tag, "@")
		for _, v := range K3sVersions {
			prefix := strings.SplitN(v.Label, " ", 2)[0] // e.g. "v1.32"
			if strings.HasPrefix(tag, prefix) && !(old && K3sNeedsRungvx(v.Image)) {
				return v.Image, fmt.Sprintf("Mapped Kind node image %s to %s.", img, v.Image)
			}
		}
	}
	return def, fmt.Sprintf("Mapped Kind node image %s to default %s.", img, def)
}

func splitKV(line string) (k, v string, ok bool) {
	idx := strings.IndexByte(line, ':')
	if idx <= 0 {
		return "", "", false
	}
	k = strings.TrimSpace(line[:idx])
	v = strings.TrimSpace(line[idx+1:])
	return k, v, true
}

func unquoteYAML(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && ((s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'')) {
		return s[1 : len(s)-1]
	}
	return s
}

func stripYAMLInlineComment(s string) string {
	var q byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		if q != 0 {
			if c == q {
				q = 0
			}
			continue
		}
		if c == '"' || c == '\'' {
			q = c
			continue
		}
		if c == '#' && (i == 0 || s[i-1] == ' ') {
			return strings.TrimRight(s[:i], " \t")
		}
	}
	return strings.TrimRight(s, " \t")
}
