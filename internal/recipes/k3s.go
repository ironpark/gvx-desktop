package recipes

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/ironpark/gvx-desktop/internal/rungv"
	"github.com/ironpark/gvx-desktop/internal/sandbox"
)

// k3sAPIPort is where the k3s API server listens, in the sandbox and on
// the host.
const k3sAPIPort = 6443

// k3s's packaged load balancer, ServiceLB, gives a LoadBalancer service an
// address by taking the service's ports on every node, and the recipe's
// node is the sandbox: a port it takes reaches this computer only when the
// sandbox publishes it. With ServiceLB on, the recipe publishes the node's
// ports 80 and 443 on these.
const (
	ServiceLBHTTPPort  = 8080 // the host port of the node's port 80
	ServiceLBHTTPSPort = 8443 // the host port of the node's port 443
)

// serviceLBPorts are what the sandbox publishes for ServiceLB.
func serviceLBPorts() []string { return webPorts(ServiceLBHTTPPort, ServiceLBHTTPSPort) }

// webPorts publish the node's ports 80 and 443 on this computer's http and
// https, on the loopback alone.
func webPorts(http, https int) []string {
	return []string{
		fmt.Sprintf("127.0.0.1:%d:80", http),
		fmt.Sprintf("127.0.0.1:%d:443", https),
	}
}

// recipeWebPort reports whether p is a port as webPorts writes one: the
// node's port 80 or 443 alone, on the loopback. What the user published of
// those any other way is theirs.
func recipeWebPort(p string) bool {
	rs := publishedTCP(sandbox.Spec{Ports: []string{p}})
	return len(rs) == 1 && rs[0].Len == 1 && rs[0].IP == "127.0.0.1" && (rs[0].Guest == 80 || rs[0].Guest == 443)
}

// WebPorts are the ports of this computer that lead to the node's ports 80
// and 443, where ServiceLB puts a LoadBalancer service's and Traefik
// listens: 0 for one the sandbox does not publish.
func WebPorts(spec sandbox.Spec) (http, https int) {
	for _, r := range publishedTCP(spec) {
		if http == 0 && r.Guest <= 80 && 80 < r.Guest+r.Len {
			http = r.Host + 80 - r.Guest
		}
		if https == 0 && r.Guest <= 443 && 443 < r.Guest+r.Len {
			https = r.Host + 443 - r.Guest
		}
	}
	return http, https
}

// WithWebPorts returns spec with the node's ports 80 and 443 on this
// computer's http and https, in place of where the recipe had them. A spec
// that publishes neither, or has them the user's own way, is returned as
// it is.
func WithWebPorts(spec sandbox.Spec, http, https int) sandbox.Spec {
	if !slices.ContainsFunc(spec.Ports, recipeWebPort) {
		return spec
	}
	out := spec.Clone()
	out.Ports = slices.DeleteFunc(out.Ports, recipeWebPort)
	for i, p := range webPorts(http, https) {
		if _, ok := HostAddress(out, []int{80, 443}[i]); !ok {
			out.Ports = append(out.Ports, p)
		}
	}
	return out
}

// FreeWebPorts picks the ports of this computer a new cluster's ports 80
// and 443 go on: ServiceLBHTTPPort and ServiceLBHTTPSPort, or the first
// pair after them that no sandbox of existing publishes and free, when
// given, says nothing listens on. Two clusters, or a cluster and a server
// of the user's own on 8080, then start side by side.
func FreeWebPorts(existing []sandbox.Spec, free func(port int) bool) (http, https int) {
	used := map[int]bool{}
	for _, s := range existing {
		for _, r := range publishedTCP(s) {
			for p := r.Host; p < r.Host+r.Len; p++ {
				used[p] = true
			}
		}
	}
	ok := func(p int) bool { return !used[p] && (free == nil || free(p)) }
	for i := range 100 {
		if h, s := ServiceLBHTTPPort+i, ServiceLBHTTPSPort+i; ok(h) && ok(s) {
			return h, s
		}
	}
	return ServiceLBHTTPPort, ServiceLBHTTPSPort
}

// k3sCommand is the server's command line. traefik is always off, and
// ServiceLB is unless serviceLB says otherwise. Its nodes pull the images
// of the local image registry as registries.yaml says.
func k3sCommand(serviceLB bool) string {
	disable := "traefik,servicelb"
	if serviceLB {
		disable = "traefik"
	}
	return "server --disable=" + disable + " --write-kubeconfig=/output/kubeconfig.yaml --write-kubeconfig-mode=644 " + privateRegistry()
}

// disabled reads the components a k3s command line turns off with
// --disable, which it may give more than once, as --disable=a,b or
// --disable a,b.
func disabled(args []string) []string {
	var out []string
	for i := 0; i < len(args); i++ {
		v, ok := strings.CutPrefix(args[i], "--disable=")
		if !ok && args[i] == "--disable" && i+1 < len(args) {
			v, ok = args[i+1], true
			i++
		}
		if ok {
			for c := range strings.SplitSeq(v, ",") {
				if c = strings.TrimSpace(c); c != "" {
					out = append(out, c)
				}
			}
		}
	}
	return out
}

// ServiceLBOf reads from a cluster's sandbox whether ServiceLB runs in it:
// whether its command leaves it enabled.
func ServiceLBOf(spec sandbox.Spec) bool {
	args, err := rungv.SplitArgs(spec.Command)
	if err != nil {
		return false
	}
	return !slices.Contains(disabled(args), "servicelb")
}

// WithServiceLB returns the cluster's sandbox with ServiceLB on or off, its
// other flags and ports untouched: on, servicelb leaves --disable and the
// node's ports 80 and 443 are published, unless the sandbox publishes
// them already; off, the reverse. The change takes a restart.
func WithServiceLB(spec sandbox.Spec, on bool) sandbox.Spec {
	spec = spec.Clone()
	args, err := rungv.SplitArgs(spec.Command)
	if err != nil {
		return spec
	}
	var out []string
	added := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		v, isFlag := strings.CutPrefix(a, "--disable=")
		if !isFlag && a == "--disable" && i+1 < len(args) {
			v, isFlag = args[i+1], true
			i++
		}
		if !isFlag {
			out = append(out, a)
			continue
		}
		var keep []string
		for c := range strings.SplitSeq(v, ",") {
			if c = strings.TrimSpace(c); c != "" && c != "servicelb" {
				keep = append(keep, c)
			}
		}
		if !on && !added {
			keep = append(keep, "servicelb")
			added = true
		}
		if len(keep) > 0 {
			out = append(out, "--disable="+strings.Join(keep, ","))
		}
	}
	if !on && !added {
		// A command with no --disable: k3s runs its subcommand first.
		at := 0
		if len(out) > 0 && !strings.HasPrefix(out[0], "-") {
			at = 1
		}
		out = slices.Insert(out, at, "--disable=servicelb")
	}
	spec.Command = rungv.FormatArgs(out)

	defaults := serviceLBPorts()
	if on {
		for i, p := range defaults {
			guest := []int{80, 443}[i]
			if _, ok := HostAddress(spec, guest); !ok {
				spec.Ports = append(spec.Ports, p)
			}
		}
	} else if !TraefikOf(spec) {
		// Traefik listens on the same ports, and keeps them.
		spec.Ports = slices.DeleteFunc(spec.Ports, recipeWebPort)
	}
	return spec
}

// LoadBalancerPorts are the ports of the node a LoadBalancer service can
// take and reach this computer through: none while ServiceLB is off, and
// with it on, those the sandbox publishes besides the API server's and the
// NodePorts.
func LoadBalancerPorts(spec sandbox.Spec) []int {
	if !ServiceLBOf(spec) && !TraefikOf(spec) {
		return nil
	}
	var out []int
	for _, r := range publishedTCP(spec) {
		for g := r.Guest; g < r.Guest+r.Len; g++ {
			if g != k3sAPIPort && (g < NodePortMin || g > NodePortMax) && !slices.Contains(out, g) {
				out = append(out, g)
			}
		}
	}
	return out
}

// K3sImageRepo is the Docker Hub repository for official k3s images.
const K3sImageRepo = "rancher/k3s"

// K3sVersion describes one rancher/k3s release users can pick.
type K3sVersion struct {
	Label string
	Image string
}

// K3sVersions are the offline fallback k3s releases used before the registry
// tag list is loaded (and for mapping kind.yaml node images).
var K3sVersions = []K3sVersion{
	{Label: "v1.37 (default)", Image: K3sImage},
	{Label: "v1.36", Image: "rancher/k3s:v1.36.7-k3s1"},
	{Label: "v1.35", Image: "rancher/k3s:v1.35.11-k3s1"},
	{Label: "v1.34", Image: "rancher/k3s:v1.34.13-k3s1"},
	{Label: "v1.33", Image: K3sLegacyImage},
	{Label: "v1.32", Image: "rancher/k3s:v1.32.3-k3s1"},
	{Label: "v1.31", Image: "rancher/k3s:v1.31.4-k3s1"},
}

type k3sSemver struct {
	major, minor, patch, rev int
}

// ParseK3sVersion parses a stable rancher/k3s image tag of the form
// v<major>.<minor>.<patch>-k3s<rev> (excluding pre-releases like -rc1 and
// arch-suffixed tags like -amd64).
func ParseK3sVersion(tag string) (major, minor, patch, rev int, ok bool) {
	tag = strings.TrimSpace(tag)
	rest, hasV := strings.CutPrefix(tag, "v")
	if !hasV {
		return 0, 0, 0, 0, false
	}
	verPart, revPart, hasK3s := strings.Cut(rest, "-k3s")
	if !hasK3s || verPart == "" || revPart == "" {
		return 0, 0, 0, 0, false
	}
	rev, err := strconv.Atoi(revPart)
	if err != nil || rev < 1 {
		return 0, 0, 0, 0, false
	}
	parts := strings.Split(verPart, ".")
	if len(parts) != 3 {
		return 0, 0, 0, 0, false
	}
	major, err = strconv.Atoi(parts[0])
	if err != nil || major < 1 {
		return 0, 0, 0, 0, false
	}
	minor, err = strconv.Atoi(parts[1])
	if err != nil || minor < 0 {
		return 0, 0, 0, 0, false
	}
	patch, err = strconv.Atoi(parts[2])
	if err != nil || patch < 0 {
		return 0, 0, 0, 0, false
	}
	return major, minor, patch, rev, true
}

func compareK3sTagDesc(aTag, bTag string) int {
	aMaj, aMin, aPat, aRev, aOK := ParseK3sVersion(aTag)
	bMaj, bMin, bPat, bRev, bOK := ParseK3sVersion(bTag)
	if aOK != bOK {
		if aOK {
			return -1
		}
		return 1
	}
	if aOK {
		if c := cmp.Compare(bMaj, aMaj); c != 0 {
			return c
		}
		if c := cmp.Compare(bMin, aMin); c != 0 {
			return c
		}
		if c := cmp.Compare(bPat, aPat); c != 0 {
			return c
		}
		return cmp.Compare(bRev, aRev)
	}
	return strings.Compare(aTag, bTag)
}

// K3sChange is how one k3s release stands to another, for a cluster that
// is to go from the one to the other.
type K3sChange int

const (
	K3sSame      K3sChange = iota // the same release
	K3sPatch                      // newer, in the same minor version
	K3sMinor                      // the next minor version
	K3sSkip                       // newer by more than one minor version
	K3sDowngrade                  // older
	K3sUnknown                    // one of them is no release tag
)

// K3sChangeOf says how the image to stands to the image from. Kubernetes
// keeps a cluster's data across an upgrade of one minor version at a time,
// and not across a downgrade.
func K3sChangeOf(from, to string) K3sChange {
	from, to = NormalizeK3sImage(from), NormalizeK3sImage(to)
	if from == to {
		return K3sSame
	}
	fMaj, fMin, fPat, fRev, fOK := ParseK3sVersion(K3sTagOf(from))
	tMaj, tMin, tPat, tRev, tOK := ParseK3sVersion(K3sTagOf(to))
	if !fOK || !tOK {
		return K3sUnknown
	}
	switch {
	case tMaj != fMaj:
		if tMaj > fMaj {
			return K3sSkip
		}
		return K3sDowngrade
	case tMin == fMin:
		if tPat > fPat || tPat == fPat && tRev > fRev {
			return K3sPatch
		}
		if tPat == fPat && tRev == fRev {
			return K3sSame
		}
		return K3sDowngrade
	case tMin == fMin+1:
		return K3sMinor
	case tMin > fMin:
		return K3sSkip
	}
	return K3sDowngrade
}

// K3sMinorOf is the minor version of a k3s image, as "1.32", or "" for
// one that is no release tag.
func K3sMinorOf(image string) string {
	maj, min, _, _, ok := ParseK3sVersion(K3sTagOf(NormalizeK3sImage(image)))
	if !ok {
		return ""
	}
	return strconv.Itoa(maj) + "." + strconv.Itoa(min)
}

// K3sTagOf returns the tag portion of a rancher/k3s image reference, or the
// full image string for non-rancher/k3s images.
func K3sTagOf(image string) string {
	img := strings.TrimSpace(image)
	img = strings.TrimPrefix(img, "docker.io/")
	if tag, ok := strings.CutPrefix(img, K3sImageRepo+":"); ok && tag != "" {
		return tag
	}
	return image
}

// NormalizeK3sImage canonicalizes docker.io/rancher/k3s:<tag> to rancher/k3s:<tag>.
func NormalizeK3sImage(image string) string {
	img := strings.TrimSpace(image)
	if rest, ok := strings.CutPrefix(img, "docker.io/"+K3sImageRepo+":"); ok && rest != "" {
		return K3sImageRepo + ":" + rest
	}
	return img
}

// K3sVersionsFromTags filters registry tags from rancher/k3s down to stable
// multi-arch release tags, sorted newest first.
func K3sVersionsFromTags(tags []string, limit int) []K3sVersion {
	seen := map[string]bool{}
	var valid []string
	for _, t := range tags {
		t = strings.TrimSpace(t)
		if t == "" || seen[t] {
			continue
		}
		if _, _, _, _, ok := ParseK3sVersion(t); !ok {
			continue
		}
		seen[t] = true
		valid = append(valid, t)
	}
	slices.SortFunc(valid, compareK3sTagDesc)
	if limit > 0 && len(valid) > limit {
		valid = valid[:limit]
	}
	out := make([]K3sVersion, 0, len(valid))
	for _, t := range valid {
		out = append(out, K3sVersion{
			Label: t,
			Image: K3sImageRepo + ":" + t,
		})
	}
	return out
}

// MergeK3sVersions combines fetched remote k3s releases with locally cached
// rancher/k3s images, the active image, and the default K3sImage, deduplicated
// and sorted newest first.
func MergeK3sVersions(remote []K3sVersion, localImages []string, currentImage string) []K3sVersion {
	seen := map[string]bool{}
	var out []K3sVersion
	add := func(img string) {
		img = NormalizeK3sImage(img)
		if img == "" || seen[img] {
			return
		}
		seen[img] = true
		out = append(out, K3sVersion{
			Label: K3sTagOf(img),
			Image: img,
		})
	}
	if len(remote) > 0 {
		for _, v := range remote {
			add(v.Image)
		}
	} else {
		for _, v := range K3sVersions {
			add(v.Image)
		}
	}
	for _, img := range localImages {
		norm := NormalizeK3sImage(img)
		if strings.HasPrefix(norm, K3sImageRepo+":") {
			add(norm)
		}
	}
	add(currentImage)
	add(K3sImage)
	slices.SortFunc(out, func(a, b K3sVersion) int {
		return compareK3sTagDesc(a.Label, b.Label)
	})
	return out
}

// TraefikOf reports whether k3s's bundled Traefik ingress controller is enabled.
func TraefikOf(spec sandbox.Spec) bool {
	args, err := rungv.SplitArgs(spec.Command)
	if err != nil {
		return false
	}
	return !slices.Contains(disabled(args), "traefik")
}

// WithTraefik returns spec with k3s's Traefik ingress controller enabled or disabled.
// Enabling Traefik ensures node ports 80 and 443 are published (8080/8443) so
// Ingress routes can reach the host; disabling removes them unless ServiceLB is on.
func WithTraefik(spec sandbox.Spec, on bool) sandbox.Spec {
	spec = setDisabledComponent(spec, "traefik", !on)
	defaults := serviceLBPorts()
	if on {
		for i, p := range defaults {
			guest := []int{80, 443}[i]
			if _, ok := HostAddress(spec, guest); !ok {
				spec.Ports = append(spec.Ports, p)
			}
		}
	} else if !ServiceLBOf(spec) {
		spec.Ports = slices.DeleteFunc(spec.Ports, recipeWebPort)
	}
	return spec
}

// setDisabledComponent adds or removes comp from k3s's --disable flag list.
func setDisabledComponent(spec sandbox.Spec, comp string, disable bool) sandbox.Spec {
	spec = spec.Clone()
	args, err := rungv.SplitArgs(spec.Command)
	if err != nil {
		return spec
	}
	var out []string
	added := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		v, isFlag := strings.CutPrefix(a, "--disable=")
		if !isFlag && a == "--disable" && i+1 < len(args) {
			v, isFlag = args[i+1], true
			i++
		}
		if !isFlag {
			out = append(out, a)
			continue
		}
		var keep []string
		for c := range strings.SplitSeq(v, ",") {
			if c = strings.TrimSpace(c); c != "" && c != comp {
				keep = append(keep, c)
			}
		}
		if disable && !added {
			keep = append(keep, comp)
			added = true
		}
		if len(keep) > 0 {
			out = append(out, "--disable="+strings.Join(keep, ","))
		}
	}
	if disable && !added {
		at := 0
		if len(out) > 0 && !strings.HasPrefix(out[0], "-") {
			at = 1
		}
		out = slices.Insert(out, at, "--disable="+comp)
	}
	spec.Command = rungv.FormatArgs(out)
	return spec
}

// WithK3sImage returns spec updated to run the specified rancher/k3s image.
func WithK3sImage(spec sandbox.Spec, image string) sandbox.Spec {
	image = strings.TrimSpace(image)
	if image == "" {
		return spec
	}
	out := spec.Clone()
	out.Image = image
	return out
}

// coreMount reports whether target is a mount the recipe gives a node: its
// data, the folder of its kubeconfig and registries file, and an agent's
// identity.
func coreMount(target string) bool {
	return target == "/var/lib/rancher" || target == "/output" || target == NodeIdentityDir
}

// ExtraMountsOf returns user-configured bind mounts on a k3s node (excluding
// the recipe's own: see coreMount).
func ExtraMountsOf(spec sandbox.Spec) []sandbox.Mount {
	var out []sandbox.Mount
	for _, m := range spec.Mounts {
		if coreMount(m.Target) {
			continue
		}
		out = append(out, m)
	}
	return out
}

// WithExtraMounts replaces user-configured extra mounts on spec while keeping
// the recipe's own mounts intact.
func WithExtraMounts(spec sandbox.Spec, extra []sandbox.Mount) sandbox.Spec {
	out := spec.Clone()
	var kept []sandbox.Mount
	for _, m := range out.Mounts {
		if coreMount(m.Target) {
			kept = append(kept, m)
		}
	}
	for _, m := range extra {
		if strings.TrimSpace(m.Source) == "" || strings.TrimSpace(m.Target) == "" {
			continue
		}
		if coreMount(m.Target) {
			continue
		}
		if m.Type == "" {
			m.Type = sandbox.MountBind
		}
		kept = append(kept, m)
	}
	out.Mounts = kept
	return out
}

// WithNodePortRange replaces any NodePort range publication on spec with
// 127.0.0.1:minPort-maxPort:minPort-maxPort (or removes it when maxPort < minPort).
func WithNodePortRange(spec sandbox.Spec, minPort, maxPort int) sandbox.Spec {
	out := spec.Clone()
	out.Ports = slices.DeleteFunc(out.Ports, func(raw string) bool {
		rs := publishedTCP(sandbox.Spec{Ports: []string{raw}})
		return len(rs) == 1 && rs[0].Guest >= NodePortMin && rs[0].Guest <= NodePortMax
	})
	if minPort >= NodePortMin && maxPort <= NodePortMax && maxPort >= minPort {
		out.Ports = append(out.Ports, fmt.Sprintf("127.0.0.1:%d-%d:%d-%d", minPort, maxPort, minPort, maxPort))
	}
	return out
}
