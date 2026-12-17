package ui

import (
	"context"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/ironpark/ggui"

	"github.com/ironpark/gvx-desktop/internal/dockerapi"
)

// What the Networks page lists: every network, those with containers on
// them, or those that were made and have none, which are the ones a prune
// removes.
const (
	NetworkScopeAll    = "all"
	NetworkScopeInUse  = "in-use"
	NetworkScopeUnused = "unused"
)

// sortNetworks puts the networks that were made first, by name, and the
// built-in ones after them: what is one's own is what is looked for.
func sortNetworks(list []dockerapi.Network) []dockerapi.Network {
	out := slices.Clone(list)
	slices.SortFunc(out, func(a, b dockerapi.Network) int {
		if a.Builtin() != b.Builtin() {
			if a.Builtin() {
				return 1
			}
			return -1
		}
		return strings.Compare(a.Name, b.Name)
	})
	return out
}

// scopeNetworks keeps the networks of a scope.
func scopeNetworks(list []dockerapi.Network, scope string) []dockerapi.Network {
	if scope != NetworkScopeInUse && scope != NetworkScopeUnused {
		return list
	}
	var out []dockerapi.Network
	for _, n := range list {
		used := len(n.Containers) > 0
		if scope == NetworkScopeInUse && used || scope == NetworkScopeUnused && !used && !n.Builtin() {
			out = append(out, n)
		}
	}
	return out
}

// filterNetworks keeps the networks whose name, driver, subnet, Compose
// project or ID has q in it.
func filterNetworks(list []dockerapi.Network, q string) []dockerapi.Network {
	q = strings.ToLower(strings.TrimSpace(q))
	if q == "" {
		return list
	}
	var out []dockerapi.Network
	for _, n := range list {
		sub, _ := n.Subnet()
		if strings.Contains(strings.ToLower(n.Name+" "+n.Driver+" "+sub+" "+n.Project()+" "+n.ID), q) {
			out = append(out, n)
		}
	}
	return out
}

// chosenNetwork is the network of id (its ID or name), or none: one that
// is gone takes its details with it.
func chosenNetwork(list []dockerapi.Network, id string) dockerapi.Network {
	if id == "" {
		return dockerapi.Network{}
	}
	for _, n := range list {
		if n.ID == id || n.Name == id {
			return n
		}
	}
	return dockerapi.Network{}
}

// NetworkMember is a container on a network, with what the containers'
// list knows of it: it is there while the network lists one the list does
// not have yet.
type NetworkMember struct {
	ID      string
	Name    string
	Address string // without its prefix length
	State   string // running, exited, …; "" when the list has no such container
	Names   []string
}

// networkMembers are the containers on n, by name.
func networkMembers(n dockerapi.Network, ctrs []dockerapi.Container) []NetworkMember {
	byID := map[string]dockerapi.Container{}
	for _, c := range ctrs {
		byID[c.ID] = c
	}
	var out []NetworkMember
	for id, nm := range n.Containers {
		addr, _, _ := strings.Cut(nm.IPv4Address, "/")
		mem := NetworkMember{ID: id, Name: nm.Name, Address: addr}
		if c, ok := byID[id]; ok {
			mem.State = c.State
			if mem.Name == "" {
				mem.Name = c.Name()
			}
			if ep, ok := c.NetworkSettings.Networks[n.Name]; ok {
				mem.Names = ep.DNSNames
				if len(mem.Names) == 0 {
					mem.Names = ep.Aliases
				}
			}
		}
		out = append(out, mem)
	}
	slices.SortFunc(out, func(a, b NetworkMember) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// networkCandidates are the containers that can be put on n: those not on
// it, by name. None can be put on host or none.
func networkCandidates(n dockerapi.Network, ctrs []dockerapi.Container) []dockerapi.Container {
	if n.ID == "" || n.Name == "host" || n.Name == "none" {
		return nil
	}
	var out []dockerapi.Container
	for _, c := range ctrs {
		if _, on := n.Containers[c.ID]; on {
			continue
		}
		if _, on := c.NetworkSettings.Networks[n.Name]; on {
			continue
		}
		out = append(out, c)
	}
	slices.SortFunc(out, func(a, b dockerapi.Container) int { return strings.Compare(a.Name(), b.Name()) })
	return out
}

// SelectNetwork opens a network's details on the Networks page, by ID or
// name.
func (m *Model) SelectNetwork(u ggui.UI, id string) {
	u.Set(m.SelectedNetwork, id)
	if id != "" {
		m.raiseSheet(u)
	}
}

// CloseNetwork puts the open network's details away.
func (m *Model) CloseNetwork(u ggui.UI) { u.Set(m.SelectedNetwork, "") }

// ShowNetwork opens the Networks page on a network, by name or ID.
func (m *Model) ShowNetwork(u ggui.UI, id string) {
	u.Set(m.NetworkQuery, "")
	u.Set(m.NetworkScope, NetworkScopeAll)
	u.Set(m.NetworkTab, 0)
	m.SelectNetwork(u, id)
	m.Go(u, PageNetworks)
}

// LoadDockerNetworks reads the engine's networks. Asked for while a
// listing runs, it lists them again after it.
func (m *Model) LoadDockerNetworks(u ggui.UI) {
	if m.Offline {
		return
	}
	if u.Peek(m.ContainersAccess) != ContainersOpen {
		u.Set(m.DockerNetworks, Listing[dockerapi.Network]{})
		return
	}
	if pe := u.Peek(m.DockerProxyErr); pe != "" {
		u.Set(m.DockerNetworks, Listing[dockerapi.Network]{Loaded: true, Err: pe})
		return
	}
	if seErr := u.Peek(m.SandboxEngineStatus).Err; seErr != "" {
		u.Set(m.DockerNetworks, Listing[dockerapi.Network]{Loaded: true, Err: seErr})
		return
	}
	if m.dockerNetworksLoading {
		m.dockerNetworksAgain = true
		return
	}
	m.dockerNetworksLoading = true
	host := compute(func(r ggui.Read) string { return m.dockerBackendHost(r) })
	var items []dockerapi.Network
	u.Update(m.DockerNetworks, func(l Listing[dockerapi.Network]) Listing[dockerapi.Network] { l.Loading = true; return l })
	m.async(func(ctx context.Context) error {
		c, err := dockerapi.New(host)
		if err != nil {
			return err
		}
		defer c.Close()
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		items, err = c.Networks(ctx)
		return err
	}, func(u ggui.UI, err error) {
		m.dockerNetworksLoading = false
		if m.dockerNetworksAgain {
			m.dockerNetworksAgain = false
			m.LoadDockerNetworks(u)
			return
		}
		if u.Peek(m.ContainersAccess) != ContainersOpen {
			return
		}
		l := Listing[dockerapi.Network]{Items: items, Loaded: true}
		if err != nil {
			l.Err = err.Error()
		}
		u.Set(m.DockerNetworks, l)
	})
}

// networkCall runs fn against the engine and lists the networks and
// containers again after it, saying how it went.
func (m *Model) networkCall(u ggui.UI, busyKey string, fn func(context.Context, *dockerapi.Client) error, failed string, done func(ggui.UI)) {
	if busyKey != "" {
		if m.isBusy(busyKey) {
			return
		}
		m.setBusy(u, busyKey, true)
	}
	host := compute(func(r ggui.Read) string { return m.dockerBackendHost(r) })
	m.async(func(ctx context.Context) error {
		c, err := dockerapi.New(host)
		if err != nil {
			return err
		}
		defer c.Close()
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		return fn(ctx, c)
	}, func(u ggui.UI, err error) {
		if busyKey != "" {
			m.setBusy(u, busyKey, false)
		}
		if err != nil {
			m.toastError(u, failed, err)
		} else if done != nil {
			done(u)
		}
		m.LoadDockerNetworks(u)
		m.LoadDocker(u)
	})
}

// AskRemoveNetwork confirms and removes a network no container is on.
func (m *Model) AskRemoveNetwork(u ggui.UI, n dockerapi.Network) {
	busyKey := "net:" + n.ID
	if m.isBusy(busyKey) {
		return
	}
	m.Confirm(u, tr("Remove %s?", n.Name), tr("The network is removed from the engine. Compose makes its project's network again at the next up."), tr("Remove network"), func(u ggui.UI) {
		m.networkCall(u, busyKey, func(ctx context.Context, c *dockerapi.Client) error {
			return c.RemoveNetwork(ctx, n.ID)
		}, tr("Could not remove %s", n.Name), func(u ggui.UI) { m.toastOK(u, tr("Removed %s", n.Name), "") })
	})
}

// AskPruneNetworks removes the networks no container is on.
func (m *Model) AskPruneNetworks(u ggui.UI) {
	const busyKey = "net:prune"
	if m.isBusy(busyKey) {
		return
	}
	m.Confirm(u, tr("Remove unused networks?"), tr("Every network that no container is on is removed. The built-in ones stay."), tr("Remove unused"), func(u ggui.UI) {
		var deleted []string
		m.networkCall(u, busyKey, func(ctx context.Context, c *dockerapi.Client) error {
			var err error
			deleted, err = c.PruneNetworks(ctx)
			return err
		}, tr("Could not remove unused networks"), func(u ggui.UI) {
			if len(deleted) == 0 {
				m.toastOK(u, tr("No unused networks"), "")
				return
			}
			m.toastOK(u, trn(len(deleted), "Removed %d network", "Removed %d networks"), strings.Join(deleted, ", "))
		})
	})
}

// networkForm reads the form a network is made from: whether it can be
// made as it stands, and what is wrong with it once something is. A name
// is what docker takes for one; the subnet is an IPv4 one, optional, and a
// gateway an address in it.
func networkForm(name, subnet, gateway string, existing []dockerapi.Network) (ok bool, problem string) {
	name, subnet, gateway = strings.TrimSpace(name), strings.TrimSpace(subnet), strings.TrimSpace(gateway)
	switch {
	case name == "":
		// Nothing wrong yet, and nothing to make.
	case !isValidVolumeName(name):
		return false, tr("A name is letters, digits, '-', '_' and '.', and starts with a letter or digit.")
	case slices.ContainsFunc(existing, func(n dockerapi.Network) bool { return n.Name == name }):
		return false, tr("A network named %s exists already.", name)
	}
	var prefix netip.Prefix
	if subnet != "" {
		p, err := netip.ParsePrefix(subnet)
		if err != nil || !p.Addr().Is4() || p.Bits() > 30 {
			return false, tr("A subnet is an IPv4 range with its prefix length, as 10.89.5.0/24.")
		}
		prefix = p.Masked()
		for _, n := range existing {
			sub, _ := n.Subnet()
			if o, err := netip.ParsePrefix(sub); err == nil && o.Overlaps(prefix) {
				return false, tr("The subnet overlaps the one of %s (%s).", n.Name, sub)
			}
		}
	}
	if gateway != "" {
		a, err := netip.ParseAddr(gateway)
		switch {
		case subnet == "":
			return false, tr("A gateway needs a subnet to be in.")
		case err != nil || !prefix.Contains(a):
			return false, tr("The gateway is an address in the subnet, as its first one.")
		}
	}
	return name != "", ""
}

// OpenNetworkDialog clears the form and opens the dialog that makes a
// network.
func (m *Model) OpenNetworkDialog(u ggui.UI) {
	u.Set(m.NetworkName, "")
	u.Set(m.NetworkSubnet, "")
	u.Set(m.NetworkGateway, "")
	u.Set(m.NetworkInternal, false)
	u.Set(m.NetworkOpen, true)
}

// CreateNetwork makes the network of the form, and opens its details: it
// is there to put containers on.
func (m *Model) CreateNetwork(u ggui.UI) {
	const busyKey = "net:create"
	name := strings.TrimSpace(u.Peek(m.NetworkName))
	subnet, gateway := strings.TrimSpace(u.Peek(m.NetworkSubnet)), strings.TrimSpace(u.Peek(m.NetworkGateway))
	if ok, _ := networkForm(name, subnet, gateway, u.Peek(m.DockerNetworks).Items); !ok || m.isBusy(busyKey) {
		return
	}
	req := dockerapi.NetworkCreate{Name: name, Internal: u.Peek(m.NetworkInternal), Subnet: subnet, Gateway: gateway}
	m.networkCall(u, busyKey, func(ctx context.Context, c *dockerapi.Client) error {
		_, err := c.CreateNetwork(ctx, req)
		return err
	}, tr("Could not create the network"), func(u ggui.UI) {
		u.Set(m.NetworkOpen, false)
		u.Set(m.NetworkQuery, "")
		u.Set(m.NetworkScope, NetworkScopeAll)
		u.Set(m.NetworkTab, 0)
		m.SelectNetwork(u, name)
		m.toastOK(u, tr("Network created"), tr("Containers on %s reach each other by name.", name))
	})
}

// ConnectNetwork puts a container on a network: it keeps the ones it is
// on, and the containers of this one reach it by its name.
func (m *Model) ConnectNetwork(u ggui.UI, n dockerapi.Network, c dockerapi.Container) {
	name := c.Name()
	m.networkCall(u, "net:"+n.ID, func(ctx context.Context, cl *dockerapi.Client) error {
		return cl.ConnectNetwork(ctx, n.ID, c.ID, nil)
	}, tr("Could not connect %s to %s", name, n.Name), func(u ggui.UI) {
		m.toastOK(u, tr("Connected %s to %s", name, n.Name), "")
	})
}

// AskDisconnectNetwork takes a container off a network once the user says
// so: what reached it there by name no longer does.
func (m *Model) AskDisconnectNetwork(u ggui.UI, n dockerapi.Network, mem NetworkMember) {
	name := mem.Name
	if name == "" {
		name = mem.ID[:min(12, len(mem.ID))]
	}
	m.Confirm(u, tr("Disconnect %s from %s?", name, n.Name),
		tr("The containers on %s no longer reach it, nor it them. It stays on its other networks, and can be connected again.", n.Name),
		tr("Disconnect"), func(u ggui.UI) {
			m.networkCall(u, "net:"+n.ID, func(ctx context.Context, cl *dockerapi.Client) error {
				return cl.DisconnectNetwork(ctx, n.ID, mem.ID)
			}, tr("Could not disconnect %s from %s", name, n.Name), func(u ggui.UI) {
				m.toastOK(u, tr("Disconnected %s from %s", name, n.Name), "")
			})
		})
}
