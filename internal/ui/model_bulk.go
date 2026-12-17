package ui

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ironpark/ggui"
	"github.com/ironpark/ggui/ui"

	"github.com/ironpark/gvx-desktop/internal/dockerapi"
	"github.com/ironpark/gvx-desktop/internal/localreg"
	"github.com/ironpark/gvx-desktop/internal/recipes"
	"github.com/ironpark/gvx-desktop/internal/rungv"
	"github.com/ironpark/gvx-desktop/internal/sandbox"
)

// ---- Bulk Image Removal -------------------------------------------------

// AskRemoveCachedImages confirms and removes multiple selected cached images
// in the unified list.
func (m *Model) AskRemoveCachedImages(u ggui.UI, rows []cachedImageRow, onDone func(ggui.UI)) {
	const busyKey = "dimg:bulk"
	if len(rows) == 0 || m.isBusy(busyKey) {
		return
	}

	ctrs := u.Peek(m.DockerContainers).Items
	sbRows := u.Peek(m.Rows)
	var removable []cachedImageRow
	skippedRunning := 0
	anySandboxUser := false
	anyCtrUser := false
	for _, row := range rows {
		if !row.fromGVX {
			sbs := sandboxImageUsers(sbRows, row.docker)
			if len(sbs) > 0 {
				if running := dockerImageRunningUsers(ctrs, row.docker); len(running) > 0 {
					skippedRunning++
					continue
				}
				anySandboxUser = true
			}
			if len(dockerImageUsers(ctrs, row.docker)) > 0 {
				anyCtrUser = true
			}
		} else {
			if len(sandboxImageUsers(sbRows, row.docker)) > 0 {
				anySandboxUser = true
			}
		}
		removable = append(removable, row)
	}
	if len(removable) == 0 {
		m.Toasts.Push(u, ui.Toast(
			tr("Could not remove some images"),
			tr("All selected images are currently used by running containers. Stop those containers first."),
		).Warning().Duration(8*time.Second))
		return
	}

	var notes []string
	notes = append(notes, trn(len(removable),
		"%d selected image is removed from the cache.",
		"%d selected images are removed from the cache.",
	))
	if skippedRunning > 0 {
		notes = append(notes, tr("Some selected images are in use by running containers and will be skipped."))
	}
	if anySandboxUser {
		notes = append(notes, tr("Some selected images are referenced by sandboxes and will be pulled again on their next start."))
	}
	if anyCtrUser {
		notes = append(notes, tr("Some selected images are used by containers. Force removing untags or deletes them."))
	}

	m.Confirm(u,
		trn(len(removable), "Remove %d image?", "Remove %d images?"),
		strings.Join(notes, " "),
		tr("Remove images"),
		func(u ggui.UI) {
			if m.isBusy(busyKey) {
				return
			}
			m.setBusy(u, busyKey, true)
			host := compute(func(r ggui.Read) string { return m.dockerBackendHost(r) })
			rungvClient := m.Client()
			sbSnap := slices.Clone(u.Peek(m.Rows))
			removed := 0
			m.async(func(ctx context.Context) error {
				var dc *dockerapi.Client
				defer func() {
					if dc != nil {
						dc.Close()
					}
				}()
				var errs []error
				for _, row := range removable {
					useRungv := row.fromGVX || len(sandboxImageUsers(sbSnap, row.docker)) > 0
					var err error
					if useRungv {
						target := row.docker.Target()
						if row.fromGVX {
							target = row.gvx.Ref()
						}
						err = rungvClient.RemoveImage(ctx, target, true)
					} else {
						if dc == nil {
							dc, err = dockerapi.New(host)
						}
						if err == nil {
							rctx, cancel := context.WithTimeout(ctx, 30*time.Second)
							err = dc.RemoveImagePlatform(rctx, row.docker.Target(), true, row.docker.Platform())
							cancel()
						}
					}
					if err != nil {
						errs = append(errs, fmt.Errorf("%s: %w", row.Ref(), err))
						continue
					}
					removed++
				}
				return errors.Join(errs...)
			}, func(u ggui.UI, err error) {
				m.setBusy(u, busyKey, false)
				if onDone != nil {
					onDone(u)
				}
				if err != nil {
					m.toastError(u, tr("Could not remove some images"), err)
				} else if removed > 0 {
					m.toastOK(u, trn(removed, "Removed %d image", "Removed %d images"), "")
				}
				m.LoadImages(u)
				m.LoadDockerImages(u)
				m.LoadDocker(u)
				m.LoadDisk()
			})
		},
	)
}

// AskDeleteLocalRegistryImages confirms and deletes multiple tagged images from
// the built-in local registry.
func (m *Model) AskDeleteLocalRegistryImages(u ggui.UI, imgs []localreg.ImageEntry, onDone func(ggui.UI)) {
	const busyKey = "lreg:bulk"
	if len(imgs) == 0 || m.isBusy(busyKey) {
		return
	}

	var totalBytes int64
	for _, img := range imgs {
		totalBytes += img.Size
	}
	m.Confirm(u,
		trn(len(imgs), "Delete %d image?", "Delete %d images?"),
		trn(len(imgs),
			"%d selected tag is removed from the local registry (%s) and unused layers are reclaimed.",
			"%d selected tags are removed from the local registry (%s) and unused layers are reclaimed.",
			formatBytes(totalBytes),
		),
		tr("Delete images"),
		func(u ggui.UI) {
			if m.isBusy(busyKey) {
				return
			}
			srv := m.ensureLocalRegServer()
			if srv == nil {
				return
			}
			m.setBusy(u, busyKey, true)
			deleted := 0
			var reclaimed int64
			m.async(func(context.Context) error {
				var errs []error
				for _, img := range imgs {
					res, err := srv.DeleteTag(img.Repository, img.Tag)
					if err != nil {
						errs = append(errs, fmt.Errorf("%s: %w", img.Key(), err))
						continue
					}
					deleted++
					reclaimed += res.ReclaimedBytes
				}
				return errors.Join(errs...)
			}, func(u ggui.UI, err error) {
				m.setBusy(u, busyKey, false)
				if onDone != nil {
					onDone(u)
				}
				if err != nil {
					m.toastError(u, tr("Could not delete some images"), err)
				} else if deleted > 0 {
					detail := ""
					if reclaimed > 0 {
						detail = tr("Reclaimed %s.", formatBytes(reclaimed))
					}
					m.toastOK(u, trn(deleted, "Deleted %d image", "Deleted %d images"), detail)
				}
				m.LoadLocalRegistry(u)
			})
		},
	)
}

// ---- Bulk Container Actions ---------------------------------------------

// BulkContainerAction runs start or stop across all eligible selected containers.
func (m *Model) BulkContainerAction(u ggui.UI, action string, items []dockerapi.Container, onDone func(ggui.UI)) {
	targets := projectTargets(action, items)
	const busyKey = "ctr:bulk"
	if len(targets) == 0 || m.Offline || m.isBusy(busyKey) {
		return
	}
	m.setBusy(u, busyKey, true)
	host := compute(func(r ggui.Read) string { return m.dockerBackendHost(r) })
	doneCount := 0
	m.async(func(ctx context.Context) error {
		c, err := dockerapi.New(host)
		if err != nil {
			return err
		}
		defer c.Close()
		ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
		defer cancel()
		var mu sync.Mutex
		var wg sync.WaitGroup
		var errs []error
		for _, t := range targets {
			wg.Go(func() {
				act := action
				if act == "start" && t.State == "paused" {
					act = "unpause"
				}
				if err := dockerDo(ctx, c, act, t.ID); err != nil {
					mu.Lock()
					errs = append(errs, fmt.Errorf("%s: %w", t.Name(), err))
					mu.Unlock()
					return
				}
				if act == "unpause" {
					m.drainContainerSweeps(ctx, c, t.ID)
				}
				mu.Lock()
				doneCount++
				mu.Unlock()
			})
		}
		wg.Wait()
		return errors.Join(errs...)
	}, func(u ggui.UI, err error) {
		m.setBusy(u, busyKey, false)
		if onDone != nil {
			onDone(u)
		}
		if err != nil {
			title := tr("Could not stop some containers")
			if action == "start" {
				title = tr("Could not start some containers")
			}
			m.toastError(u, title, err)
		} else if doneCount > 0 {
			if action == "start" {
				m.toastOK(u, trn(doneCount, "Started %d container", "Started %d containers"), "")
			} else {
				m.toastOK(u, trn(doneCount, "Stopped %d container", "Stopped %d containers"), "")
			}
		}
		m.LoadDocker(u)
		if u.Peek(m.Page) == PageContainers {
			m.LoadContainerLogs(u)
		}
	})
}

// AskRemoveContainers confirms and stops/removes multiple selected containers.
func (m *Model) AskRemoveContainers(u ggui.UI, items []dockerapi.Container, onDone func(ggui.UI)) {
	const busyKey = "ctr:bulk"
	if len(items) == 0 || m.isBusy(busyKey) {
		return
	}

	m.Confirm(u,
		trn(len(items), "Remove %d container?", "Remove %d containers?"),
		trn(len(items),
			"%d selected container is stopped and removed from the engine. Its volumes, networks and images stay.",
			"%d selected containers are stopped and removed from the engine. Their volumes, networks and images stay.",
		),
		tr("Remove containers"),
		func(u ggui.UI) {
			if m.Offline || m.isBusy(busyKey) {
				return
			}
			m.setBusy(u, busyKey, true)
			host := compute(func(r ggui.Read) string { return m.dockerBackendHost(r) })
			removed := 0
			m.async(func(ctx context.Context) error {
				c, err := dockerapi.New(host)
				if err != nil {
					return err
				}
				defer c.Close()
				ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
				defer cancel()
				var mu sync.Mutex
				var wg sync.WaitGroup
				var errs []error
				for _, t := range items {
					wg.Go(func() {
						if err := dockerDo(ctx, c, "remove", t.ID); err != nil {
							mu.Lock()
							errs = append(errs, fmt.Errorf("%s: %w", t.Name(), err))
							mu.Unlock()
							return
						}
						mu.Lock()
						removed++
						mu.Unlock()
					})
				}
				wg.Wait()
				return errors.Join(errs...)
			}, func(u ggui.UI, err error) {
				m.setBusy(u, busyKey, false)
				if onDone != nil {
					onDone(u)
				}
				if err != nil {
					m.toastError(u, tr("Could not remove some containers"), err)
				} else if removed > 0 {
					m.toastOK(u, trn(removed, "Removed %d container", "Removed %d containers"), "")
				}
				m.LoadDocker(u)
				if u.Peek(m.Page) == PageContainers {
					m.LoadContainerLogs(u)
				}
			})
		},
	)
}

// ---- Bulk Sandbox Actions -----------------------------------------------

// BulkStartSandboxes starts every stopped sandbox in ids.
func (m *Model) BulkStartSandboxes(u ggui.UI, ids []string, onDone func(ggui.UI)) {
	for _, id := range ids {
		if !m.sup.State(id).Status.Active() {
			m.StartSandbox(u, id)
		}
	}
	if onDone != nil {
		onDone(u)
	}
}

// BulkStopSandboxes stops every active sandbox in ids.
func (m *Model) BulkStopSandboxes(u ggui.UI, ids []string, onDone func(ggui.UI)) {
	for _, id := range ids {
		if m.sup.State(id).Status.Active() {
			m.StopSandbox(u, id)
		}
	}
	if onDone != nil {
		onDone(u)
	}
}

// AskDeleteSandboxes confirms and deletes multiple selected sandboxes.
func (m *Model) AskDeleteSandboxes(u ggui.UI, ids []string, onDone func(ggui.UI)) {
	if len(ids) == 0 {
		return
	}

	specsAll := u.Peek(m.Specs)
	var gone []string
	seen := map[string]bool{}
	anyRunning := false
	extraAgents := 0
	for _, id := range ids {
		spec, ok := m.spec(id)
		if !ok || seen[id] {
			continue
		}
		seen[id] = true
		gone = append(gone, id)
		if m.sup.State(id).Status.Active() {
			anyRunning = true
		}
		if spec.Recipe == recipes.Kubernetes {
			for _, ag := range agentsOfServer(specsAll, spec) {
				if !seen[ag] {
					seen[ag] = true
					gone = append(gone, ag)
					extraAgents++
					if m.sup.State(ag).Status.Active() {
						anyRunning = true
					}
				}
			}
		}
	}
	if len(gone) == 0 {
		return
	}

	text := trn(len(ids),
		"%d selected sandbox and its logs are removed. Volumes and images stay.",
		"%d selected sandboxes and their logs are removed. Volumes and images stay.",
	)
	if anyRunning {
		text = tr("Running sandboxes will be stopped first.") + " " + text
	}
	if extraAgents > 0 {
		text = trn(extraAgents, "Its %d other node is deleted with it. ", "Its %d other nodes are deleted with it. ") + text
	}

	m.Confirm(u,
		trn(len(gone), "Delete %d sandbox?", "Delete %d sandboxes?"),
		text,
		tr("Delete sandboxes"),
		func(u ggui.UI) {
			timeout := time.Duration(u.Peek(m.Settings).StopTimeout) * time.Second
			for _, g := range gone {
				m.forgetRestart(g)
			}
			m.async(func(context.Context) error {
				var errs []error
				for _, g := range gone {
					errs = append(errs, m.sup.Stop(g, timeout))
				}
				return errors.Join(errs...)
			}, func(u ggui.UI, _ error) {
				for _, g := range gone {
					m.sup.Forget(g)
					m.setResume(u, g, false)
				}
				specs := slices.DeleteFunc(slices.Clone(u.Peek(m.Specs)), func(s sandbox.Spec) bool {
					return slices.Contains(gone, s.ID)
				})
				if slices.Contains(gone, u.Peek(m.Selected)) {
					next := ""
					if len(specs) > 0 {
						next = specs[0].ID
					}
					m.Select(u, next)
				}
				m.saveSpecs(u, specs)
				if onDone != nil {
					onDone(u)
				}
				m.Toasts.Push(u, ui.Toast(
					trn(len(gone), "Deleted %d sandbox", "Deleted %d sandboxes"),
					tr("Its volumes are still listed under Volumes."),
				).Info())
			})
		},
	)
}

// ---- Bulk Volume Removal ------------------------------------------------

// AskRemoveVolumes confirms and deletes multiple selected unused volumes.
func (m *Model) AskRemoveVolumes(u ggui.UI, vols []rungv.Volume, onDone func(ggui.UI)) {
	const busyKey = "vol:bulk"
	if len(vols) == 0 || m.isBusy(busyKey) {
		return
	}
	var targets []rungv.Volume
	for _, v := range vols {
		if !v.InUse {
			targets = append(targets, v)
		}
	}
	if len(targets) == 0 {
		return
	}

	m.Confirm(u,
		trn(len(targets), "Delete %d volume?", "Delete %d volumes?"),
		trn(len(targets),
			"All data in %d selected volume is deleted. This cannot be undone.",
			"All data in %d selected volumes is deleted. This cannot be undone.",
		),
		tr("Delete volumes"),
		func(u ggui.UI) {
			if m.isBusy(busyKey) {
				return
			}
			m.setBusy(u, busyKey, true)
			c := m.Client()
			deleted := 0
			m.async(func(ctx context.Context) error {
				var errs []error
				for _, v := range targets {
					if err := c.RemoveVolume(ctx, v.Name); err != nil {
						errs = append(errs, fmt.Errorf("%s: %w", v.Name, err))
						continue
					}
					deleted++
				}
				return errors.Join(errs...)
			}, func(u ggui.UI, err error) {
				m.setBusy(u, busyKey, false)
				if onDone != nil {
					onDone(u)
				}
				if err != nil {
					m.toastError(u, tr("Could not delete some volumes"), err)
				} else if deleted > 0 {
					m.toastOK(u, trn(deleted, "Deleted %d volume", "Deleted %d volumes"), "")
				}
				m.LoadVolumes(u)
				m.LoadDisk()
			})
		},
	)
}

// ---- Bulk Network Removal -----------------------------------------------

// AskRemoveNetworks confirms and removes multiple selected removable networks.
func (m *Model) AskRemoveNetworks(u ggui.UI, nets []dockerapi.Network, onDone func(ggui.UI)) {
	const busyKey = "net:bulk"
	if len(nets) == 0 || m.isBusy(busyKey) {
		return
	}
	var targets []dockerapi.Network
	for _, n := range nets {
		if networkRemovable(n) == "" {
			targets = append(targets, n)
		}
	}
	if len(targets) == 0 {
		return
	}

	m.Confirm(u,
		trn(len(targets), "Remove %d network?", "Remove %d networks?"),
		trn(len(targets),
			"%d selected network is removed from the engine.",
			"%d selected networks are removed from the engine.",
		),
		tr("Remove networks"),
		func(u ggui.UI) {
			removed := 0
			m.networkCall(u, busyKey, func(ctx context.Context, c *dockerapi.Client) error {
				var errs []error
				for _, n := range targets {
					if err := c.RemoveNetwork(ctx, n.ID); err != nil {
						errs = append(errs, fmt.Errorf("%s: %w", n.Name, err))
						continue
					}
					removed++
				}
				return errors.Join(errs...)
			}, tr("Could not remove some networks"), func(u ggui.UI) {
				if onDone != nil {
					onDone(u)
				}
				if removed > 0 {
					m.toastOK(u, trn(removed, "Removed %d network", "Removed %d networks"), "")
				}
			})
		},
	)
}

// ---- Bulk Snapshot Deletion ---------------------------------------------

// AskDeleteSnapshots confirms and removes multiple selected snapshot bundles.
func (m *Model) AskDeleteSnapshots(u ggui.UI, snaps []sandbox.Snapshot, onDone func(ggui.UI)) {
	if len(snaps) == 0 {
		return
	}
	var totalBytes int64
	for _, s := range snaps {
		totalBytes += s.Size
	}
	m.Confirm(u,
		trn(len(snaps), "Delete %d snapshot?", "Delete %d snapshots?"),
		trn(len(snaps),
			"%d selected snapshot bundle (%s) is removed from disk.",
			"%d selected snapshot bundles (%s) are removed from disk.",
			formatBytes(totalBytes),
		),
		tr("Delete snapshots"),
		func(ggui.UI) {
			deleted := 0
			m.async(func(context.Context) error {
				var errs []error
				for _, s := range snaps {
					if err := removeAll(s.Dir); err != nil {
						errs = append(errs, fmt.Errorf("%s: %w", s.Name, err))
						continue
					}
					deleted++
				}
				return errors.Join(errs...)
			}, func(u ggui.UI, err error) {
				if onDone != nil {
					onDone(u)
				}
				if err != nil {
					m.toastError(u, tr("Could not delete some snapshots"), err)
				} else if deleted > 0 {
					m.toastOK(u, trn(deleted, "Deleted %d snapshot", "Deleted %d snapshots"), "")
				}
				m.LoadSnapshots(u)
			})
		},
	)
}
