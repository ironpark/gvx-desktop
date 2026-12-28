# Changelog

All notable changes to GVX Desktop are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [0.20.0] - 2026-12-28

### Changed

- **Images live outside the cache folder on macOS**: the app keeps images in `~/Library/Application Support/gvx/layers`, beside the volumes, where rungvx has them in `~/Library/Caches`. Cleaning tools empty that folder, and macOS may when the disk runs low, which took the images of running containers: they ran on until the next restart and then failed with `image is not in the layer cache`, and an image that was built on the computer was lost. The first start moves the images and leaves a link at the old place, so a `rungvx` in a terminal and an older GVX Desktop use the same ones. When a cleaner removes the link, only the link is gone, and the next start makes it again. Time Machine leaves the folder out, as it does the cache. A **Layer cache directory** in Settings is used as before, and so is the default of a rungvx before v0.24, and on Linux and Windows nothing moves.

### Added

- **Lost images come back by themselves**: a container whose image is gone from the layer cache, or misses one of its layers, downloads it again as it starts, by the digest it was made with. A record of an earlier version has no digest, so the tag is downloaded, and used only when it still names the same image; a tag that moved on is never put in its place unasked. The other containers do not wait for the download, and one that fails is tried again as the restart policy says.
- **Containers say that their image is missing**: the list shows **Downloading image** or **Image missing**, and the details say what to do, such as building the image again. Such a container restarted for ever with the reason only in its log; now it stops, with the reason in `docker inspect` too.

## [0.19.0] - 2026-12-28

### Changed

- **UI framework**: upgraded `ggui` to `v0.38.1`, with `ggfx` `v0.18.0`, `ggwd` `v0.11.1` and `svgx` `v0.5.2`. A change repaints and lays out only what it reaches, and Korean text is laid out about seven times faster. The text of an input field sits in the middle of its height, and the two-line fields of the sandbox editor are two lines tall. The window is told at once when the screens change on macOS. The command palette draws only the rows in sight.
- **Build tool**: release builds use the `ggui` command `v0.26.1`.
- **Update checks while the app runs**: the app looks for a newer rungvx and a newer GVX Desktop again when you come back to its window, or are in it, and 8 hours have passed since it last looked. It looked for rungvx only as it started. A check that failed, as one right after the computer wakes, is made again when you come back 10 minutes later or more, and an update can be started while one is on its way.
- **Terminal**: upgraded `gostty` to `v0.2.0`, which brings the terminal emulator to ghostty `vt-1.1.0`. Resizing or scrolling a screen with many hyperlinks or combined characters no longer crashes or hangs, and on Linux arm64 the terminal library loads with glibc 2.17 or later instead of 2.29.
- **gvx SDK**: upgraded `z.gfire.dev/gvx` to `v0.44`.
- **MCP server**: upgraded the MCP Go SDK to `v1.9.1`.

### Fixed

- **Snapshots of another rungvx**: a snapshot now keeps the version of rungvx that took it, in its exported file too, and shows it in the list. Restoring one that another version took asks first, and importing one says so, as rungvx restores it only when its saved state did not change in between: the snapshots of v0.42 do not restore with v0.43, nor those of v0.43 with v0.44. A restore that fails for that now says so, with the version to use where it is known, instead of showing a line of a Go stack dump.
- **The New sandbox button in translations**: the Overview of an app without sandboxes names the button as the language does, where it had its English name.

## [0.18.0] - 2026-12-21

### Changed

- **Networks between containers without WireGuard**: with rungvx v0.42 or later, a container on a user or Compose network gets a packet-link NIC (`-link-nic`), whose packets come to the app over a Unix socket as they are, with no WireGuard encryption or NAT on the way: 500 MB went from one container to another in about 4.9 s on macOS, against about 5.4 s before. On Windows, where WireGuard took no packet over about 2 KB and the links had a 1420-byte MTU, they now have 60000 bytes as on macOS and Linux. With an older rungvx, containers still link with WireGuard.
- **Docker's embedded DNS address from rungvx**: with rungvx v0.42 or later, rungvx itself answers `127.0.0.11:53` (`-dns-stub`), so a container on a user network no longer runs a DNS relay of netinit's, which took about 15 MB of memory and showed in `docker top`.
- **UI framework**: upgraded `ggui` to `v0.33.2`, with `ggfx` `v0.15.1` and `svgx` `v0.4.0`, for their fixes to scrolling, menus, selects, comboboxes, tables and partial repaints.
- **Build tool**: release builds use the `ggui` command `v0.26.0`.
- **gvx SDK**: upgraded `z.gfire.dev/gvx` to `v0.42`.

### Fixed

- **Build history cache concurrent writes**: `buildhist.Cache` now writes via unique temporary files (`os.CreateTemp`) instead of a shared `.tmp` path, avoiding rename races when background prefetching and detail views save the same build concurrently.
- **Custom network gateway validation**: creating a user network with an explicit IPv4 gateway now rejects the subnet's network and broadcast addresses in addition to out-of-subnet addresses.
- **Helm values YAML path insertion idempotence**: inserting a dotted path under an existing scalar key no longer appends duplicate fallback comment lines when applied more than once.

## [0.17.0] - 2026-12-18

### Changed

- **UI framework**: upgraded `ggui` to `v0.32.0`, with `ggfx` `v0.14.0` and `ggwd` `v0.10.0`, and moved the app to its new API. The page behind a dialog, a sheet or the command palette is dimmed and no longer blurred, and a dialog's buttons sit on the dialog's own surface in place of a band.
- **Build tool**: release builds use the `ggui` command `v0.25.0`.
- **Terminal**: upgraded `gostty` to `v0.1.0`, which brings the terminal emulator to ghostty `vt-1.0.2`.

### Fixed

- **⌘W closes the window on macOS** (#26): the File menu has a Close Window item on ⌘W, which does what the window's close button does: it hides the app to the menu bar, or, with that setting off, asks to quit.
- **Docker's embedded DNS address on user networks** (#27): a container on a user or Compose network now has a DNS server at `127.0.0.11:53` (UDP and TCP), as under Docker, so configs that name it, such as nginx's `resolver 127.0.0.11`, resolve the other containers' names instead of failing with `Connection refused`. It relays to the same DNS server `/etc/resolv.conf` names.
- **Container hostnames in lower case** (#27): a container's `hostname` is now one of its names on its networks, as Docker's resolver has it, found in any case, and a hostname with capitals is also in its own `/etc/hosts` in lower case. A Node `fetch("http://platypus:3000")` from a container whose hostname is `Platypus`, which lowers the host as URLs do, no longer fails with `ENOTFOUND` on Alpine images.
- **Large transfers between containers on Windows** (#27): a container on a user or Compose network sent nothing larger than about 2 KB to another one on Windows, where WireGuard takes no larger messages, so a bulk transfer stalled with nothing received and interactive database transactions hung (`idle in transaction`, Prisma `P2028`). The links between containers use a 1420-byte MTU on Windows.

## [0.16.0] - 2026-12-14

### Added

- **WebSocket container attach (`GET /containers/{id}/attach/ws`)**: Docker clients, SDKs, and web terminals can attach to containers over WebSocket with raw binary output frames, stdin forwarding, log replay, and TTY `detachKeys` support.
- **Automatic TCP port publishing for `--network=host`**: containers created with `--network=host` on the `gvx` runtime now enable `rungvx --auto-publish` (honoring **Settings → Docker → Publish ports on LAN** via `--auto-publish-addr=0.0.0.0`) so guest TCP listeners become reachable on the host without explicit `-p` flags.
- **Volumes without access times**: a volume mount can be set not to record access times (`noatime`, rungvx v0.38), so reads write nothing to the volume: a switch in the form of a volume mount, or `:noatime` in its line.

### Changed

- **Structured network options**: with rungvx v0.39 or later, a sandbox's network goes to rungvx as one `-net` (`nat,isolate-lan,policy=…,tx-bps=…,rx-bps=…` or `wg,conf=…`) in place of `-isolate-lan`, `--nat-policy-file`, `--net-tx-bps`, `--net-rx-bps` and `-wg-conf`, which rungvx v0.39 deprecates and warns of on every start and restore. An older rungvx is given the flags it knows. The command line the app shows and copies follows the installed rungvx.
- **Mount paths with commas**: with rungvx v0.39 or later, a path in a `--mount` that holds a comma or an equals sign, or starts with a quote, goes in quotes, so rungvx's stricter spec parser reads it whole.
- **gvx SDK**: upgraded `z.gfire.dev/gvx` to `v0.39`, with its `ext4lite` fix that keeps a file's data flag when a flush misses a write.
- **Go toolchain**: release builds use Go `1.27.5`, with its six standard-library security fixes.
- **Build tool**: release builds use the `ggui` command `v0.22.0`, which compiles with Go's `simd` experiment.
- **UI framework**: upgraded `ggui` to `v0.27.4`, with `ggfx` `v0.13.0` and `ggwd` `v0.8.1`. Looping motion, such as spinners, the text caret and animated icons, is handed to the OS compositor; spare heap memory goes back to the system once the windows stop drawing; and the system's fallback fonts no longer decide how tall a line of text is, which moves some text by a pixel. The preview renderer (`-render-dir`) draws through `wdfx`, as ggwd now needs a renderer it is given.

### Fixed

- **Chart axes with long decimals**: a chart over small values, such as a CPU history under 1%, labelled its axis `0.30000000000000004` and `0.07500000000000001`. Its figures are now rounded (`0.3`, `0.075`).
- **Published ports past the tile's edge**: on Overview, a long list of ports, such as k3s's, cut the source beside it down to "…" and ran past the tile. The source and the ports now share the line, each cut short with an ellipsis where there is not room for both.

## [0.15.0] - 2026-12-08

### Added

- **Run as this computer's user**: a sandbox can run its guest as the user and groups that run it here (`--user=host`, rungvx v0.35, macOS and Linux), with a switch under Advanced. It writes to the folders that keep the host's permissions as that user does on the computer; in the others the files are root's, as the editor says.
- **Host permissions for the workspace**: the workspace has the switch a shared folder has for keeping modes and groups in the host's own files (rungvx v0.32, macOS and Linux).
- **Copy-on-write mounts every user can write to**: an overlay can let every user of the guest write over its base, whatever the base's modes say, since what is written stays in the layer above (`scratch`), and one over a host folder can show the folder's own modes and owners (`perms=host`). The form of a mount has a switch for each, the workspace kept in memory has the first, and both need rungvx v0.35.
- **KVM**: the execution backends a sandbox can be set to are the ones rungvx says the computer has, which on Linux with `/dev/kvm` now includes `kvm` (rungvx v0.35).

### Changed

- **gvx SDK**: upgraded `z.gfire.dev/gvx` to `v0.36`.
- **UI framework**: upgraded `ggui` to `v0.20.0`, with `ggfx` `v0.7.0` and `ggwd` `v0.3.0` (coalesced frame pacing, idle motion policy, idle-gap stats, native Core Animation loops on macOS, Wayland session preference, and hidden-first-frame stability).

### Fixed

- **Keep `gvx` Docker context selected across restarts** (#25): selecting `gvx` in GVX Desktop now persists until you explicitly switch back (e.g. to `desktop-linux`), restores `gvx` on launch if another tool changed `currentContext` while the app was closed, serializes `~/.docker/config.json` writes across bundled CLI plugin setup, `buildx install`, and context changes while preserving symlinks, keeps `buildx` configuration probe-safe when re-opening after `rungvx` updates, and compares Windows `unix://` endpoints case-insensitively.
- **A terminal as root after a restore**: a sandbox set to run as a user had its terminals, and whatever else was started in it, run as root once it was restored from a snapshot. A restore is now told the user.
- **A memory limit rungvx refuses**: the editor refuses a memory limit under `6m`, which rungvx does at the start, and a fraction of a byte such as `0.5b`, which rungvx before v0.36 took for no limit at all.

## [0.14.1] - 2026-12-07

### Fixed

- **Names cut short in the Sandboxes list**: the name and the image had what the other columns left: little at the window's first size, and a few letters in a somewhat wider window, where the network column took its room too. The other columns are now as wide as what they hold, and as the window narrows they leave one at a time (the network, the uptime, the ports, the image, the source) while the name stays.
- **The micro-VM badge over the source**: the badge of a container that runs in a micro-VM was drawn over the next column when the name had no room. In the list it is now "VM", with the rest in its tip, and nothing of a name's cell is drawn past its edge.

## [0.14.0] - 2026-12-07

### Added

- **Copy-on-write mounts**: a sandbox can mount a host folder or a volume as a read-only base and keep what the guest writes in memory, or in a volume of its own (`BASE:/guest/path[:upper=NAME][,size=1g]`), and the workspace has a switch for the same. A host folder as the base needs rungvx v0.32.
- **Host permissions on bind mounts**: `perms=host` on a bind mount keeps modes and groups in the host's own files in place of `.gvx_meta` (rungvx v0.32, macOS and Linux).
- **Umask**: a sandbox can set the guest's umask, in octal or `host` for this computer's (rungvx v0.32).
- **CPU features for snapshots**: a sandbox that allows snapshots can limit the guest to a CPU profile, such as `portable`, so that a snapshot restores on another computer of the same architecture (rungvx v0.34).
- **Ports to a guest Unix socket**: a published port can lead to a Unix socket of the guest's, from a host port or a host socket (`8080:unix:/run/app.sock`, `unix:~/app.sock:unix:/run/app.sock`), and the sandbox's ports show where each leads (rungvx v0.30).
- **Why to update rungvx**: the notice of a newer rungvx says what this app does only on the releases past the one in use.
- **Snapshots to and from a file**: a snapshot can be exported as one `.gvxsnap` file and imported on another computer, from the Snapshots page. The file holds the checkpoint, the sandbox's settings and the volumes it mounts, since rungvx restores a snapshot only beside volumes that are as they were when it was taken; an import makes the sandbox, puts its volumes in place and pulls its image by digest. A snapshot restores on the same operating system and architecture, and the list shows the CPU profile a snapshot was taken with. A file may be someone else's: before it is imported the app says all its sandbox reaches of the computer (folders, files, variables, sockets, ports and rungvx flags), takes no more from it than it says it holds, and leaves out what would start the sandbox unasked. An export is refused of a volume that is in use or was written after the snapshot was taken, and keeps the volumes from every sandbox while it copies them.
- **Start again**: a sandbox can be set to start again when its guest ends with an error, or however it ends. The wait doubles from a second with each run that ends within ten seconds, the app gives up at the fifth such run in a row, and a sandbox the user stops stays stopped.
- **Mounts as a list**: the editor lists a sandbox's mounts one row each, with a form that offers what each kind of mount takes: a folder picker, read-only, host symbolic links, host permissions, a size, the volume that keeps an overlay's changes. The lines are still there to write, behind "Edit as text".
- **Upgrade a cluster**: a cluster on an older Kubernetes than new ones are made with shows the newer release beside its version, with the next step to take, one minor version at a time.
- **What rungvx lacks, before a start**: the editor says when a sandbox asks for something the rungvx in use does not have, and which release has it, in place of a failed start saying so.
- **Host permissions for Docker binds**: a setting, off by default, mounts the folders that new containers bind with `perms=host`, so that a `chmod` in a container reaches the file on the computer, no `.gvx_meta` is written into the folder, and a symbolic link made there is a link on the computer too. A container can then not `chown` what it binds, and an image that does at its start, as `postgres` does with its data folder, fails there (rungvx v0.32, macOS and Linux).
- **`DOCKER_HOST` of a Docker engine in a sandbox**: a published port that leads to a `docker.sock` of the guest's has a button that copies the line that sets `DOCKER_HOST` to it, as the computer's shell takes it.
- **Advice for an image volume too large to copy**: when a start fails because an image keeps more at a path it declares a volume than rungvx copies into memory, the failure says so, names the path and gives the `--tune` flag that raises the limit, or says to raise the memory limit when that is what kept the copy small, in place of "no space left on device" alone.

### Changed

- **Kubernetes**: a new cluster runs k3s `v1.37.3` in place of `v1.33.1`, on rungvx v0.31 and later, which fixed what kept the newer releases from running; on an older rungvx the default stays `v1.33.1`, and the version picker says so of a release that needs the newer one. Clusters that are made keep their version.
- **gvx SDK**: upgraded `z.gfire.dev/gvx` to `v0.34`.

### Fixed

- **Adding the first node to a cluster on Kubernetes v1.34 or later**: the server no longer stays ended after it moves onto the nodes' network. kube-proxy of those releases ends k3s once over the node's changed address; the app starts the server again, and the node joins.
- **Importing a kind configuration on rungvx before v0.31**: a node image becomes a k3s release that rungvx runs: the one new clusters are made with there, in place of `v1.37.3` or of a release the image names that needs a newer rungvx.
- **Restoring a snapshot of a renamed sandbox**: a snapshot restores under the name its sandbox had when it was taken, which rungvx keeps the bundle's host folders by; under another name the restore failed with "missing restore workspace".
- **Sandboxes that read the same volume**: two sandboxes can run over the same volume when neither writes it, as two copy-on-write mounts of one base do, or two read-only mounts. The app refused the second one.
- **Ports to a guest Unix socket without a network**: a port that leads to a socket of the guest's is accepted with the network set to none or WireGuard, where rungvx takes it.
- **Options rungvx refuses**: a umask past `0777`, `perms=host` with `symlinks=virtual` or on a single file, and a volume that keeps an overlay's writes while it is mounted elsewhere are refused in the editor or at the start, in the app's words.
- **README**: Docker-in-Docker, nested `overlayfs` mounts and legacy `iptables` are no longer listed as what the `gvx` runtime cannot run.

## [0.13.2] - 2026-12-07

### Added

- **Keep running when the window closes, on Linux** (#21): Linux has no tray, so closing the window quit the app, and with it every sandbox and the Docker socket. A switch in **Settings → General**, off by default, hides the window in place of quitting; opening GVX Desktop again shows it, and a start at login then opens no window.
- **`Ctrl+Q` quits on Linux** (#21): through the same path as the tray's **Quit** elsewhere, so **Stop running sandboxes on quit without asking** applies.

### Changed

- **UI framework**: upgraded `ggui` to `v0.19.2`, with `ggfx` `v0.4.1`, `ggwd` `v0.2.2` and the Lucide icons that go with them.

### Fixed

- **Text with NVIDIA's OpenGL driver on Linux**: text is no longer drawn corrupted or over other text.
- **Input methods on X11**: a key no longer arrives ahead of the syllable an XIM input method such as `kime` is committing, as a space did before the last Korean syllable.
- **Logs that follow their end**: scrolling up with the wheel no longer snaps back to the last line while the scroll is still moving.
- **Line breaks**: text, text fields and code break lines at every Unicode line break (`\r`, `\v`, `\f`, `U+0085`, `U+2028`, `U+2029`) as at `\n`, and code numbers its lines the same way.

## [0.13.1] - 2026-12-06

### Added

- **Arch Linux package on the AUR** (#20): `gvx-desktop-bin` installs a release's Linux tarball, checked against its SHA-256, with the files as they were built. The release workflow writes the `PKGBUILD` and `.SRCINFO` with `release/aur.sh`, builds, checks with `namcap`, installs and removes the package on Arch Linux on every run, and pushes it to the AUR on a release when `AUR_SSH_PRIVATE_KEY` is set.
- **XDG Desktop Portal on Linux**: choosing a folder, opening a link, showing a file in the file manager and open at login go through the desktop's portal, with `zenity`, `kdialog` and `xdg-open` as fallbacks where there is no portal.
- **Wayland**: the folder dialog is attached to the window that opened it, and a second launch of the app raises the open window.

### Changed

- **UI framework**: upgraded `ggui` to `v0.19.0` (with `ggwd` `v0.2.0` and the Lucide icons of the same commit) and the pinned `ggui` CLI to `v0.18.0`.

### Fixed

- **Updates on Arch Linux** (#20): a copy that pacman installed is no longer taken for an RPM install where `rpm-tools` is present, so the update dialog does not offer `sudo rpm -U`, which would write over pacman's files.
- **Healthcheck `start_period`**: the start period is measured on the monotonic clock, so a change of the wall clock does not skew it, and a probe of a container that has been paused is skipped in place of counting as a failure.

## [0.13.0] - 2026-12-05

### Added

- **Developer ID signing & notarization on macOS**: the macOS app and its DMG are signed with a Developer ID under the hardened runtime and notarized by Apple, so a downloaded build opens without **Open Anyway** or removing the quarantine attribute; the terminal's library ships in the bundle's `Contents/Frameworks`, where it is signed with the app.
- **One Sandboxes page, a rebuilt shell, and an arrangeable Overview**: sandboxes, Docker containers, Compose projects and cluster nodes are listed together, with details in a sheet that rises over the list; the shell has a header joined to a collapsible sidebar and a framed content area, and the Overview is a dashboard of tiles that can be added, removed, resized and moved.
- **Builds page**: reads the BuildKit builder's history without an external trace viewer: build info and timing, step logs, the trace as a waterfall, the Dockerfile with per-line cost, and earlier builds of the same target, with the builds of one Compose run grouped and history kept past the builder's idle stop.
- **Network traffic, connection map, and tile options**: usage samples carry what a sandbox or container receives and sends, with a sortable Network column and ten minutes of history; a sandbox's sheet has a Network tab (traffic now and since start against its bandwidth limit, how it reaches the network, its firewall rule by rule, and the ports it could not have); Networks can draw a map from this computer's ports and local HTTPS names to what runs and the networks containers are on; the Overview gains Chart, Network and Connections tiles, and a tile has a menu for what it shows, so one page can hold several charts set differently.
- **Helm releases**: a Helm tab on the Kubernetes page lists releases and installs, upgrades and uninstalls charts found on Artifact Hub; a chart is rendered with Helm's own engine and the chosen values before anything is installed, so a missing required value, a schema violation or an unsupported Kubernetes version shows in the dialog; a release opens a sheet with its overview, install progress and log, resources, values and notes; values are written in a YAML editor with completions under the caret.
- **Kubernetes page**: pods are a tab of the Kubernetes page with a detail sheet, with observability views, several clusters, and `*.k8s.localhost` routing; new clusters start with ServiceLB and Traefik on the first free pair of host ports from `8080`/`8443`; the Cluster tab says what needs attention (nodes without CPU, DNS not running, pods that are unschedulable, cannot pull, or keep failing); a dialog changes a cluster's Kubernetes version, and a cluster is deleted with its nodes and volumes.
- **Networks**: a network is made with a name and optional subnet and opens a sheet with its containers, where containers are connected to it and taken off it.
- **MCP tools**: Kubernetes tools, including `k8s_search_charts`, `k8s_list_helm_releases`, `k8s_install_chart` and `k8s_uninstall_chart`.
- **Extensions**: an empty-state block and chosen list rows in the UI vocabulary, a `ui_revision` in the host info so a newer kind is sent only to a host that reads it, a wider large dialog, and an extension's own sandbox listed on the Sandboxes page under System.

### Changed

- **UI framework**: upgraded `ggui` to `v0.17.1` and the pinned `ggui` CLI to `v0.17.0`; logs and build output build only the lines in view and select across lines, text cut to an ellipsis shows its tooltip only while cut, and Settings are in tabs under a fixed head.
- **New clusters run `rancher/k3s:v1.33.1-k3s1`**; existing clusters keep their version and flags.

### Removed

- **`docker:dind` compatibility mode**: the app's own sandbox engine is the only Docker engine, with each container its own sandbox and no `dockerd` anywhere. The engine mode switch, shared folders list and `daemon.json` editor are gone, and the old keys in `settings.json` are ignored. A Docker Engine sandbox saved by an earlier version is kept as an ordinary sandbox with its volume, to run or delete; it no longer starts with the app.

### Fixed

- **k3s agents stay joined**: an agent keeps its node password in a volume of its own, so it joins again after a restart, a cluster reset, or the removal of a node of its name.
- **Extensions**: an extension that was allowed but never built has its image built or pulled before it starts, extensions start once the engine is found (in place of failing with "rungvx binary not found"), and an extension that exits before it is healthy says the last line it wrote.
- **Nodes report their CPUs**: kubelet no longer reports zero CPU, so `coredns` is scheduled.
- **Pod terminal**: the pod's Terminal tab opens the terminal.

## [0.12.3] - 2026-12-03

### Fixed

- **Keychain & `ggui` patch update**: upgraded `github.com/ironpark/keychain` to `v0.1.1` and `github.com/ironpark/ggui` to `v0.13.1`, fixing Linux Secret Service compatibility when `ReadAlias("default")` differs from `/org/freedesktop/secrets/collection/login` (reading legacy `go-keyring` secrets, migrating on `Set`, and purging both collections on `Delete`), restoring the `/run/user/<uid>/bus` D-Bus socket fallback when `DBUS_SESSION_BUS_ADDRESS` and `XDG_RUNTIME_DIR` are unset, and updating existing macOS Keychain items to `""` in place via `SecKeychainItemModifyAttributesAndData` without `Delete`+`Add`.

## [0.12.2] - 2026-12-03

### Added

- **Direct `ext4lite` RW upper writes for stopped `PUT /archive`**: integrated `z.gfire.dev/gvx` VFS + `ext4lite` to extract tar archives directly into stopped containers' upper layer (replacing the deferred archive staging queue) so `HEAD`/`GET`/`changes`/`export`/`commit` immediately observe uploaded files, with `SyncAllFilesystems`, lower-layer copy-up (preserving permissions including `0000`, UID/GID, and mtimes), whiteout/opaque handling, parent-symlink rejection, mount-destination `409 Conflict` checks, and per-container rootfs lock serialization.

### Changed

- **UI framework & pure-Go keychain migration**: upgraded `ggui` to `v0.13.0` (with updated Lucide and Tabler icon submodules) and migrated extension secret storage directly to `github.com/ironpark/keychain v0.1.0` (`keychain.Store`, `keychain.Scope`, and `ggui.CurrentKeychain()` in tests/Probes), removing `internal/keychain` and dropping `zalando/go-keyring`, `godbus/dbus/v5`, and `danieljoos/wincred`.
- **Unified socket, peer-close, half-close & hijack tracking (`internal/netx`)**: consolidated macOS (`ForkLock` + `F_DUPFD_CLOEXEC` + `EVFILT_USER`) and Linux (`EPOLL_CLOEXEC` + `eventfd`) peer-close detection, graceful half-close piping, `HijackTracker` (with `http.Flusher` preservation and `SHUT_RDWR` wakeup on `CloseAll`), and POSIX atomic `os.Link` Unix socket binding into a single `internal/netx` package.

### Fixed

- **Docker Engine API, streaming & mount protocol defects**: unified inactive container stream teardown (`endContainerStreams`) with `runGen` generation fencing and continuous restart log cursors (`streamResubscribe`), consolidated hijacked stdin into a two-phase state machine preserving TTY `detachKeys` after broken-pipe and context-aware sync `execStart`, purified `planMountsWithOptions` (deferring `CreateMountpoint` directory creation to `materializeMounts` while preserving `SymlinksContained` and host-absolute checks), and hardened `--unix-forward` delimiter validation.
- **Extension Docker scope & Windows NAT policy**: unified Windows scoped Docker endpoints on `tcp://`, added host-gateway-only NAT firewall policies (`10.0.2.2/32` + `127.0.0.1/32` allowlist with default-deny egress and child deny-all ingress / published port rejection without `network` permission), dynamically re-injected scoped Docker ports/sockets across sandbox `create`/`start`/`restore` with `PermDocker` revocation checks, supported slashed network names (`/networks/{id...}`) with `POST`-only `/connect`/`/disconnect` routing, and re-verified container network ownership (including custom `"nat"`/`"default"` names) on `start`/`restart`/`unpause`.
- **`dockerapi.Client` structural timeouts**: enforced default request timeouts centrally in `sendWithHeader` via `cancelOnCloseReadCloser` and shared a single handshake timeout budget across `Exec` creation and upgrade before clearing the deadline on live streams.

## [0.12.1] - 2026-12-03

### Changed

- **UI framework & toolchain upgrade**: migrated to `ggui v0.12.0` (`platform`, `ship/installer`, `ship/updater`, `dev/record`, updated icon submodules, and pinned `ggui` CLI `v0.12.0`), replaced empty placeholder `widget.Box()` returns with `ggui.Empty()` to eliminate ghost layout gaps, unified `main.go` menu rebuilding under a single `ggui.Effect`, removed 18 obsolete i18n keys across the 6 non-English catalogs, and modernized Go idioms with `go fix`.

### Fixed

- **macOS background reliability (App Nap & LaunchAgent)** (#19): acquired an `NSProcessInfo` background activity assertion (`NSActivityUserInitiatedAllowingIdleSystemSleep`) with OS-thread-locked autorelease pools and disabled automatic/sudden termination in `Info.plist`; atomically wrote `.app` bundle LaunchAgents using `ggui.AppID()`, `AssociatedBundleIdentifiers`, case-insensitive `.app` matching, and `/usr/bin/open -g -a <bundle> --args -hidden` to avoid AMFI Launch Constraint violations while ignoring ephemeral `/AppTranslocation/` and `/Volumes/` bundle paths.
- **Overlay DNS discovery, split-DNS & failover** (#19): discovered reachable global and domain-scoped resolvers (including custom ports) from `scutil --dns` on macOS, isolated split-DNS domain failures so private names never leak to global resolvers or pick up false `NXDOMAIN`, preserved healthy split-DNS caches across transient `scutil` timeouts, added stale-while-revalidate refresh with cancelable shutdown, sliced per-query timeout budgets with reserved host fallback time, validated response IDs and `A`/`AAAA` RDATA lengths, enforced UDP concurrency limits, and fixed `AAAA` `NODATA` / absolute QNAME / `ClassINET` handling in `systemAnswer`.
- **Security hardening across MCP, sandboxes, builds & extensions**: added persistent `0600` Bearer token authentication to the built-in MCP server (blocking unauthenticated guest `10.0.2.2` access) with auto-populated client config snippets; blocked leading `-` CLI/Git flag injection in `sandbox.Spec.Image`, `rungv` source/export commands, and `askShell`; closed chained-symlink and hardlink escapes in Docker build context tar extraction; removed `gvx-` directory-prefix auto-trust for extensions; capped SSE event accumulation (4 MiB) and `/v1/events` subscriber counts; replaced recursive `.dockerignore` `**` matching with DP + 1 MiB read limit; hardened extension Git clones and Markdown link `ui:open-url` enforcement; disabled `HTTP_PROXY` on `extsdk` local Host API clients; and added `CrossOriginProtection` on Windows scoped Docker TCP proxies.
- **Concurrency, lifecycle, storage & installer reliability**: closed `MCPServer`, `LocalProxy`, and `LocalRegistry` before `StopAll` and `FinishUpdate` on exit; added cleanup cancellation to `startAppUpdates()`; fixed `keychain.timed.Get` data race and untimed `probe()`; mutex-protected Windows ConPTY/process handles; serialized `Engine.SetAmd64`; aborted corrupted `localreg` chunked uploads and expired idle sessions; validated `imagefs` layer digests/formats, `OpenDocker` path normalization, and EROFS short-read/overflow edge cases; fixed `kubeapi.PortConn` error retention and `nil` report guard; tracked active `tcpUnixBridge` connections on close; re-applied latest local proxy routes after async start; deleted anonymous volumes before marking containers removed; moved macOS bundle updater logs into the private stage directory; added `/T` and `StartupApproved\Run` cleanup to the Windows installer; and added failure-path rollbacks/temp-file cleanup across `rungv`, `store`, `sandbox`, and `engine`.

## [0.12.0] - 2026-11-29

### Added

- **`gvx-ctrl/2` runtime capabilities**:
  - **On-demand streamed checkpoints**: sandboxes running on `rungvx` builds with `checkpoint -o` support can be snapshotted at any time via compressed streamed checkpoints (`-o <dir> -z`) without pre-opening a checkpoint bundle directory at launch, and repeated snapshots during a single run write to distinct timestamped directories.
  - **Live in-place remount & volume hotplug**: toggle existing bind, named volume, and tmpfs mounts between read-write and read-only in place (`mount remount`), hot-attach/detach named `ext4lite` volumes live when `--allow-volume-attach` is supported, and update `--pids-limit` without restarting.
  - **Guest kernel logs (`dmesg`) & Sentry log level**: switch between **Output** and **Kernel (dmesg)** in the sandbox **Logs** tab, and adjust a running sandbox's Sentry log verbosity (`warning` / `info` / `debug`) from its action menu.
- **New `rungvx` v0.24–v0.28 CLI options in Sandbox Editor**:
  - Added **PIDs limit** (`--pids-limit`), **Read-only root file system** (`--read-only`), **Environment files** (`--env-file`), volume size limits and anonymous ephemeral scratch volumes (`size=...`, `ephemeral`), **Volume directory** via `-volume-dir` alongside `-cache-dir` (`rungvx` v0.24+), and host symbolic links in bind mounts via `symlinks=contained` (`rungvx` v0.26+, including a Sandbox Engine toggle in Settings).
  - Added **GPU acceleration** (`-gpu=venus|virgl`) and **GPU memory limit** (`-gpu-memory-limit`) controls when using a GPU-enabled `rungvx` build, enforcing mutual exclusion with checkpoint/restore.
- **macOS Apple silicon GPU extension (`-ext`) & `gvx-gpu-renderer` updater**:
  - Added an opt-in **Include GPU extension** switch under **Settings → rungvx updates** (`darwin/arm64` Releases channel) that installs `rungvx-*-darwin-arm64-ext.tar.gz` and verifies/extracts `gvx-gpu-renderer` into `~/.gvx/libexec/gvx-gpu-renderer/`.
  - Handles releases that omit `gvx-gpu-renderer` or `-ext` gracefully by preserving an installed renderer, falling back to the newest release carrying one, or installing standard `rungvx` when `-ext` is absent. Fully localized across all 7 UI languages.

### Changed

- **Toolchain & dependency updates**: updated `ggui` to `v0.9.3` (with `ggfx v0.3.2` and `svgx v0.1.1`), pinned `ggui` CLI `v0.9.2`, updated bundled Docker CLI to `29.10.1` and Docker Compose to `v5.8.1`, and refreshed Go module dependencies.
- **Event-driven extension watching**: replaced the continuous 20 Hz (`50ms`) extension status poller with `ext.Manager.Changes()` signal notifications and a 1 Hz idle fallback.
- **Codebase & localization hygiene**: migrated `httputil.ReverseProxy.Director` to `Rewrite`, resolved all 28 `staticcheck` findings, and removed 35 obsolete unused keys across the 6 non-English i18n catalogs.

### Fixed

- **Hardened archive extraction & Docker proxy validation**: extracted `gvx-gpu-renderer` tarballs through Go 1.27 `os.Root` with symlink-parent rejection and `os.Lstat` checks, enforced size limits and gzip trailer close in `rungvx`/app extractors, and rejected oversized (`>4 MiB`) `POST /containers/create` payloads in `dockerproxy` with HTTP 413 instead of bypassing bind-mount checks.
- **Service shutdown & sandbox supervisor concurrency**: fixed shutdown races in `CloseLocalProxy`, `CloseMCPServer`, and `CloseLocalRegistry`; fixed `Supervisor.launch` overwriting `GVX_VOLUME_DIR`, concurrent start/volume TOCTOU, error-path FD/checkpoint directory leaks, and lock-order hazards in `exited`/`Stop`; and rolled back orphaned network endpoints on concurrent container removal.
- **Feature probing & UI reliability**: avoided permanently caching launch/signal failures in `rungvx` feature probing, invalidated the feature cache after **Sign rungvx**, added generation counters and ticker cleanup to `Model`, normalized `Mount.validate` guest paths with `path.Clean`, sorted releases by semver rather than API order, and fixed the test data race in `TestSelectAndInstallSpecificRungvRelease` (32/32 packages passing `-race`).

## [0.11.4] - 2026-11-26

### Added

- **Multi-select checkboxes & bulk actions**: added leading checkboxes with a tri-state **Select all** header checkbox and an inline bulk action bar across **Images** (Cached, GVX, Docker, Local Registry), **Containers** (including tri-state Compose project group checkboxes), **Sandboxes**, **Volumes**, **Networks**, and **Snapshots** for bulk remove/delete and bulk start/stop. Non-removable items (in-use volumes, built-in or active-container networks) remain disabled with explanatory tooltips and are excluded from **Select all**. Fully localized across all 7 UI languages.

### Changed

- **Extension `uiblock` layout polish**: vertical form `KindSelect` controls now stretch cleanly to full width instead of capping at `260px`, and clickable `KindCard` widgets wrap their styled card directly without double outer padding or center-squished inner text.

### Fixed

- **Extension folder picker cancellation**: canceling the OS folder picker from an extension UI now returns a normal canceled result instead of an HTTP 500 host error.

## [0.11.3] - 2026-11-26

### Added

- **Per-image micro-VM routing rules**: register specific Docker images or wildcard patterns (such as `postgres:16` or `ghcr.io/org/*`) to automatically run in the per-container Linux micro-VM runtime without needing `--runtime=microvm` (explicit `--runtime=gvx` still overrides). Manage rules live in **Labs → Cross-architecture & micro-VMs** or toggle them directly from an image's menu (**Always run in micro-VM** / **Stop running in micro-VM**) on the **Images** page, where matching images display a `micro-VM` badge across all 7 UI languages.
- **Git extension updates & manifest `[i18n]`**: added one-click **Update** for Git-installed extensions (`git pull --ff-only` and automatic rebuild, pausing for permission approval if new permissions are requested), and added `[i18n.<locale>]` localization support in `extension.toml` for extension names, descriptions, views, commands, and settings labels across the sidebar, extension headers, command palette, and settings.

### Changed

- **Stable left-aligned extension toolbar**: left-aligned lifted extension toolbars (`chrome = "toolbar"`) with compact toolbar button sizing so tabs stay anchored across view switches.
- The update notice for a Homebrew install gives `brew update` and `brew upgrade --cask ironpark/tap/gvx-desktop` as two commands, with the cask's full tap name, as the README does. The banner no longer puts the command in its sentence: **Copy command** copies both lines, and **Settings** shows them in a code block, as it does for the other package managers ([#18](https://github.com/ironpark/gvx-desktop/pull/18)).

## [0.11.2] - 2026-11-26

### Changed

- **Extension page header & layout polish**: replaced wide text host buttons (`Reload`, `Logs`, `Settings`) with compact tooltipped icon buttons separated by a vertical divider, and placed lifted extension toolbars (`chrome = "toolbar"`) inside a horizontally scrollable flex slot so host controls never squash or overlap at any window width.
- **Extension view spacing**: restored consistent outer padding (`12px / 16px`) on full-bleed `Fill` extension views, added `6px` pane gutters on both sides of `KindSplit` dividers, increased `KindCard` padding and `KindSelect` max width, and added `size = "small"` support for `KindTabs`.
- **Localized extension permissions**: translated all extension permission descriptions and risk badges (`High`, `Medium`, `Low`) across all 7 UI languages (`en`, `ko`, `ja`, `zh-Hans`, `zh-Hant`, `de`, `hi`).

## [0.11.1] - 2026-11-26

### Fixed

- Fixed installing Git extensions failing immediately with `git clone: context canceled` because `Model.initExtensions` passed the ephemeral `m.async` callback context to `ext.Manager.Start`, canceling the manager's lifetime context as soon as startup returned.
- Fixed uninstalling an extension while viewing its page to return to the dedicated **Extensions** page instead of **Settings**.

## [0.11.0] - 2026-11-26

### Added

- **Labs: Extensions system & Go SDK** (`internal/ext`, `internal/uiblock`, `internal/keychain`, `pkg/extsdk`):
  - Opt-in **Extensions** toggle in **Labs** that unlocks a dedicated **Extensions** sidebar page (between **Labs** and **Settings**) to install extensions from Git repositories or local directories, review and approve permissions, manage allowed host folders, inspect logs, and configure extension settings.
  - Sandboxed extension runtime inside isolated `rungvx` containers with scoped Docker API proxying, Host API (`/v1/sandboxes`, `/v1/snapshots`, `/v1/secrets`, `/v1/storage`, gesture-gated UI intents), OS keychain vault (`internal/keychain`), declarative native UI blocks (`internal/uiblock`), MCP tool bridging, and developer binary mode.
  - Public Go SDK (`github.com/ironpark/gvx-desktop/pkg/extsdk`) with the reference GitHub Actions extension ([`gvx-ext-github-actions`](https://github.com/ironpark/gvx-ext-github-actions)).
- **Volume directory** in the `rungvx` section of Settings places named volumes in a folder of your choice. The app passes it to `rungvx` as `GVX_VOLUME_DIR`, which gvx reads once [gfire-sigs/gvx#259](https://github.com/gfire-sigs/gvx/issues/259) is fixed. An empty setting keeps `rungvx`'s default. The setting applies only while **Layer cache directory** is empty, because `rungvx` keeps volumes in `<cacheDir>/volumes` when it gets `-cache-dir` ([#15](https://github.com/ironpark/gvx-desktop/issues/15), [#16](https://github.com/ironpark/gvx-desktop/pull/16), [#17](https://github.com/ironpark/gvx-desktop/pull/17)).
- The `rungvx` section of Settings warns when named volumes lie in `~/Library/Caches`, which macOS empties when the disk runs low, and when the volume directory does not apply because the `rungvx` in use ignores it or a layer cache directory is set. Each warning names the setting to change ([#16](https://github.com/ironpark/gvx-desktop/pull/16), [#17](https://github.com/ironpark/gvx-desktop/pull/17)).

### Changed

- **Switched user-facing `rungv` references to `rungvx`**: updated UI copy, menus, CLI previews, error messages, all 7 translation catalogs, and documentation to `rungvx` while keeping backwards compatibility with legacy `rungv` binaries, existing `settings.json` keys, and `$GVX_RUNGV` (with `$GVX_RUNGVX` checked first).
- **Windows color tray icon**: displays the full-color GVX mark in the Windows taskbar notification area (`Template: false`), while keeping the monochrome template silhouette in the macOS menu bar.

### Fixed

- Normalized trailing slashes in Sandbox Engine archive/stat path resolution (`internal/engine/archive.go`).
- The help text of **Layer cache directory** said that named volumes live in a `volumes` folder beside it. `rungvx` keeps them inside it, in `<cacheDir>/volumes`, and the text now also says that the volume directory then does not apply ([#16](https://github.com/ironpark/gvx-desktop/pull/16), [#17](https://github.com/ironpark/gvx-desktop/pull/17)).

## [0.10.2] - 2026-11-25

### Added

- **Settings → rungv updates** now lets you choose a specific published `rungv`/`rungvx` release from a **Release version** dropdown (or follow **Latest**), supporting downgrades, reinstalls, and download cancellation.

### Fixed

- **Install rungv** and **Update rungv** work again with gvx v0.23 and later, which renamed the program to `rungvx` and its release archives to `rungvx-<tag>-<os>-<arch>`. The app looked only for `rungv-*` archives and failed with "the release has no rungv for this system". It now takes either archive and installs the binary where it installed rungv before, so the path in Settings, the `~/.gvx/bin` link and the terminal's `PATH` keep working. It also finds a `rungvx` next to where it looks for `rungv`, reads `rungvx version`, recognizes `rungvx`'s own stderr lines (control error codes, published ports, the platform, and the lines kept out of container logs), and builds `./cmd/rungvx` when building from source. When the `rungv` in `~/.gvx/bin` is a `rungvx`, an install, an update or **Add to PATH** also puts a `rungvx` link beside it (a tracked copy on Windows), so terminals have the name gvx's own docs use ([#12](https://github.com/ironpark/gvx-desktop/issues/12)).
- Sandbox stderr logs now style `rungvx:` prefix lines in muted gray alongside `rungv:` lines.

## [0.10.1] - 2026-11-24

### Fixed

- In the Sandbox Engine, containers with a read-only root filesystem (`docker run --read-only`, Compose `read_only: true`) on a user network now resolve the other containers' names too. `netinit` could not replace their `/etc/resolv.conf` and only printed a warning, so an image's own file (Debian's names `1.1.1.1`) stayed and name lookups skipped the engine's DNS. It now binds a copy naming the relay over the file, as Docker binds its own `resolv.conf` ([#11](https://github.com/ironpark/gvx-desktop/pull/11)).

## [0.10.0] - 2026-11-24

### Added

- **Labs: Per-container Linux micro-VM runtime** (Apple silicon macOS, `--runtime=microvm` / Compose `runtime: microvm`):
  - Automatically runs `linux/amd64` containers inside a lightweight per-container Apple Virtualization.framework Linux micro-VM with Rosetta for Linux (`x86_64`), and optionally runs `linux/arm64` containers on a real Linux 6.18.64 kernel (no Rosetta required) for workloads that hit gVisor compatibility limits (`io_uring`, `iptables`/`nftables`, `FUSE`, `--privileged` VPNs, etc.).
  - Shares `rungv`'s EROFS image cache directly via zero-copy `virtio-blk` / `erofs` layer mounts, with persistent per-container `ext4` writable layers, `ext4lite` named volume sharing with host `flock` locking, directory and single-file bind mounts, `tmpfs`, cgroup v2 CPU/memory/PID limits, TCP port forwarding (`-p`/`-P`, Labs `*.localhost`, MCP), and full container controls (`exec`, TTY/Terminal, `top`, `stats`, `pause`/`unpause`, `cp`, `diff`, `export`, `commit`).
  - Adds per-VM resource controls in **Labs → Cross-architecture & micro-VMs** (`apple/container`-aligned defaults: 4 vCPUs clamped to host CPUs, 1024 MiB RAM), plus `micro-VM` and `amd64` badges in **Containers** and **Images** across all 7 languages.
- **Mixed Compose overlay networking (`gvx ↔ microvm`)**: micro-VM containers join user-defined Docker and Compose networks via vsock `gvx0` TUN and an in-guest `127.0.0.11:53` DNS relay bridged directly into `overlay.Fabric`, enabling bidirectional `gvx ↔ microvm` and `microvm ↔ microvm` service-name communication, live `docker network connect`/`disconnect`, and `--internal` network isolation without extra host listeners.

### Changed

- Upgraded `github.com/ironpark/gvx-desktop-vm` to `v0.2.0` (`vm-assets-v2` kernel & initramfs with `erofs`, `loop`, `tun`, and `wireguard` modules, container runtime RPCs, and vsock overlay transport).

### Fixed

- On macOS, quitting with ⌘Q, the Dock's **Quit**, or a quit Apple event now quits the app as the tray's **Quit** does, instead of only hiding it to the tray while **Keep running when the window closes** is on. A quit asked again while the sandboxes stop adds no second stop ([#7](https://github.com/ironpark/gvx-desktop/issues/7)).
- The Homebrew cask quits the running app before an upgrade or uninstall replaces it, so the old version no longer keeps running after `brew upgrade`. The app's update notice for a Homebrew install and the README now say `brew update && brew upgrade --cask gvx-desktop`, since `brew upgrade` alone may not see a release for up to a day ([#7](https://github.com/ironpark/gvx-desktop/issues/7)).
- Fixed Sandbox Engine containers whose image sets a non-root `USER` failing on user-defined and Compose networks with `netinit: setgroups: operation not permitted` (exit 126) by running the `netinit` wrapper as `0:0` before dropping to the container's configured user ([#9](https://github.com/ironpark/gvx-desktop/pull/9)).
- Fixed Sandbox Engine containers on a user-defined or Compose network failing to resolve other containers' names when their image ships its own `/etc/resolv.conf` (such as Debian-based `python:*-slim`, `redis`, and `postgres` images naming `1.1.1.1`) by having `netinit` point `/etc/resolv.conf` at `rungv`'s DNS relay (`10.0.2.3`), while leaving user-mounted `/etc/resolv.conf` or `/etc` untouched ([#10](https://github.com/ironpark/gvx-desktop/pull/10)).
- Fixed the Windows PowerShell installer (`install.ps1`) passing an unquoted `--dir` path containing spaces (`...\Programs\GVX Desktop`) to `gvx-desktop-*-setup.exe`, causing silent setup installs to exit with code 1.

## [0.9.0] - 2026-11-24

### Added

- **Built-in local OCI registry** (`internal/localreg` on `127.0.0.1:5001`): embedded OCI Distribution v1.1 / Registry V2 server with disk persistence, garbage collection, automatic start/stop alongside Docker and Kubernetes, Settings controls, and an **Images → Local Registry** tab — no `registry:2` container needed.
- **Labs: Local HTTPS routing (`*.localhost`)** (`internal/localproxy` on `:18080` / `:18443`): built-in loopback HTTP/HTTPS reverse proxy with a persistent local development CA, dynamic TLS leaf certificates, and automatic live routing for running containers, Compose services, sandboxes, and Kubernetes port forwards without editing `/etc/hosts`.
- **Labs: AI Agent MCP Server** (`internal/mcpserver` on `http://127.0.0.1:18787/mcp`, powered by `modelcontextprotocol/go-sdk`): embedded Streamable HTTP Model Context Protocol server exposing 14 tools (sandboxes, exec, logs, millisecond checkpoint snapshots & restore, containers, images, and local routes) with one-click endpoint, Claude Code CLI, and JSON config copy.
- **Bundled Docker CLI, Windows GUI Setup Installer, and Sparkle 2 updates**:
  - Ship pinned official `docker`, `docker-buildx`, and `docker-compose` binaries inside macOS, Windows, and Linux release packages (`release/docker-cli.env`).
  - Added self-contained Windows GUI setup and uninstaller wizard (`cmd/installer`, `gvx-desktop-<version>-windows-<arch>-setup.exe`) with optional bundled Docker CLI user `PATH` registration and clean upgrades.
  - Integrated Sparkle 2 `appcast.xml` app updates (Ed25519 signed) with GitHub Releases fallback.
- **One-click `rungv` terminal PATH management**: register or unregister `~/.gvx/bin` on your terminal `PATH` directly from **Settings → rungv**.
- **Expanded Docker Sandbox Engine capabilities**: container `Healthcheck` and Compose `service_healthy`, image history/import/search, `docker cp` on stopped containers, `--volumes-from`, container/image disk sizes, opt-in LAN port publishing (`0.0.0.0`), and host SSH agent forwarding (`--unix-forward`).
- **Multi-node Kubernetes & direct image loading**: add k3s agent sandboxes to clusters and import images directly via **Load into cluster** (`ctr -n k8s.io images import`).
- **`rungv` v0.21 feature adoption**: live port, mount, QoS, and NAT policy updates on running sandboxes, `rungv push`, `blkio` statistics, `bind_failed` event handling, and live mounts on snapshot restore.

### Changed

- **Native Sandbox Engine is now the default Docker mode**: each container runs directly as an unprivileged gvx sandbox; unmodified `docker:dind` remains available as **Compatibility** mode under **Settings → Docker**.
- **Unified Images view**: merged **GVX Sandboxes** and **Docker** image tabs into a single **Cached Images** tab in default Sandbox Engine mode (kept split in Compatibility mode).
- **Native Zig GPU renderer & UI refresh**: upgraded `ggui` to `v0.8.2` with the Zig-backed native GPU renderer (`ggfx`), added compact collapsible Docker and Kubernetes sidebar groups, and polished dialogs, terminal, and i18n across all 7 languages.
- **Cross-platform Labs**: enabled the **Labs** page on macOS, Windows, and Linux (Apple silicon Rosetta `amd64` cross-architecture builds remains macOS `arm64`-only inside Labs).
- **Documentation split**: moved contributor, architecture, and reproducible release documentation out of `README.md` into [DEVELOPMENT.md](DEVELOPMENT.md).

### Fixed

- Fixed Windows `/.gvx-netinit: permission denied` (#6) by mounting `netinit` through a read-only directory carrying hostfs `.gvx_meta` mode `0755`.
- Hardened Windows overlay UDP/DNS (`SIO_UDP_CONNRESET` handling and transient Winsock error recovery), BuildKit loopback TCP listener, legacy `POST /build` hostfs metadata/symlinks, and `GetAdaptersAddresses` guards.
- Fixed Sandbox Engine container rename `DNSNames`, restart bridge restoration, CPU quota enforcement, image list filters, quiet builds, running image removal (`rmi`), and line-streaming / `syncPortsDelay` data races.

## [0.8.0] - 2026-11-23

### Added

- Added the **Labs** page above Settings and hid engine menus when their engine is stopped.
- Added Sandbox Engine `diff`, `export`, and `commit` support, including for stopped containers.
- Added SLSA v1.0 build provenance attestations (`actions/attest`) and the reproducible release pipeline (`release/repro-build.sh`, `release/repro-pack.go`, `release/toolchain.env`).
- Added interactive TTY support for `docker run -t` and `docker exec -t` on Windows.

### Changed

- Upgraded `ggui` to `v0.7.1`, updated `gvx-desktop-vm` to `v0.1.1` with published `amd64` builder VM assets, and aligned per-OS `GOAMD64`/`GOARM64` levels with `gvx`.

### Fixed

- Fixed `rungv port ls` argument ordering relative to socket flags (#3).

## [0.7.0] - 2026-11-23

### Added

- Introduced the experimental native **Sandbox Engine** running Docker containers directly as gvx sandboxes without `dockerd`, including user-defined container overlay networking and a **Networks** page.
- Added Rosetta VM-based `linux/amd64` image builds on Apple silicon macOS.
- Adopted `rungv` v0.20 control-socket commands (`exec`, `cp`, `pause`/`unpause`, live updates).

### Changed

- Improved Docker Engine graceful shutdown, `daemon.json` reload, and published port tracking.
- Upgraded `ggui` to `v0.6.3`.

## [0.6.0] - 2026-11-21

### Added

- Added in-app self-updater checking GitHub Releases with SHA-256 verification.
- Added host-facing Docker API proxy (`internal/dockerproxy`), host folder sharing for Docker bind mounts (including Windows path conversion), cluster image registry (`127.0.0.1:5001`), and Kubernetes ServiceLB support.
- Surfaced port-publishing errors reported by `rungv`.

## [0.5.1] - 2026-11-20

### Added

- Added interactive multilingual PowerShell installer TUI (`install.ps1`) for Windows supporting English, Korean, and Japanese.

### Fixed

- Fixed intermittent terminal test flakiness.

## [0.5.0] - 2026-11-20

### Added

- Added image file/layer explorer for inspecting container images.
- Added customizable Git repository and branch selection for building `rungv` from source.

### Changed

- Polished update banner, size formatting, GVX naming, and translations; upgraded `ggui` to `v0.5.8`.

## [0.4.0] - 2026-11-19

### Added

- Added **Containers** page with Compose project grouping, resource stats, logs, and in-app container shell terminal.
- Added **Pods**, **Workloads**, and **Services** pages for k3s clusters with `kubectl`-free port forwarding and in-app pod terminal.

### Changed

- Unified CI release builds (including macOS `.app` and `.dmg`) on Linux runners and refreshed the recorded `assets/tour.gif` walkthrough.

## [0.3.0] - 2026-11-19

### Added

- Added automatic `docker` (`gvx` context) and `kubectl` (`gvx-k3s` context) setup and engine auto-resume on app startup.
- Added 5 additional UI languages: Japanese, Simplified Chinese, Traditional Chinese, German, and Hindi.

## [0.2.0] - 2026-11-19

### Added

- Added Windows (`amd64`, `arm64`) releases, one-line PowerShell installer (`install.ps1`), and Linux (`.deb`, `.rpm`, `.tar.gz`) releases.
- Added start-at-login and tray mode hiding from the macOS Dock.
- Added Apache License 2.0 and CI translation checks.

## [0.1.0] - 2026-11-18

### Added

- Initial release of GVX Desktop for Apple silicon macOS with Homebrew cask distribution.
- Sandbox management, image registry search (Docker Hub & Quay), `ext4lite`/`hostfs` volumes, checkpoint snapshots, `rungv` installer/updater, and English & Korean UI.

[Unreleased]: https://github.com/ironpark/gvx-desktop/compare/v0.20.0...HEAD
[0.20.0]: https://github.com/ironpark/gvx-desktop/compare/v0.19.0...v0.20.0
[0.19.0]: https://github.com/ironpark/gvx-desktop/compare/v0.18.0...v0.19.0
[0.18.0]: https://github.com/ironpark/gvx-desktop/compare/v0.17.0...v0.18.0
[0.17.0]: https://github.com/ironpark/gvx-desktop/compare/v0.16.0...v0.17.0
[0.16.0]: https://github.com/ironpark/gvx-desktop/compare/v0.15.0...v0.16.0
[0.15.0]: https://github.com/ironpark/gvx-desktop/compare/v0.14.1...v0.15.0
[0.14.1]: https://github.com/ironpark/gvx-desktop/compare/v0.14.0...v0.14.1
[0.14.0]: https://github.com/ironpark/gvx-desktop/compare/v0.13.2...v0.14.0
[0.13.2]: https://github.com/ironpark/gvx-desktop/compare/v0.13.1...v0.13.2
[0.13.1]: https://github.com/ironpark/gvx-desktop/compare/v0.13.0...v0.13.1
[0.13.0]: https://github.com/ironpark/gvx-desktop/compare/v0.12.3...v0.13.0
[0.12.3]: https://github.com/ironpark/gvx-desktop/compare/v0.12.2...v0.12.3
[0.12.2]: https://github.com/ironpark/gvx-desktop/compare/v0.12.1...v0.12.2
[0.12.1]: https://github.com/ironpark/gvx-desktop/compare/v0.12.0...v0.12.1
[0.12.0]: https://github.com/ironpark/gvx-desktop/compare/v0.11.4...v0.12.0
[0.11.4]: https://github.com/ironpark/gvx-desktop/compare/v0.11.3...v0.11.4
[0.11.3]: https://github.com/ironpark/gvx-desktop/compare/v0.11.2...v0.11.3
[0.11.2]: https://github.com/ironpark/gvx-desktop/compare/v0.11.1...v0.11.2
[0.11.1]: https://github.com/ironpark/gvx-desktop/compare/v0.11.0...v0.11.1
[0.11.0]: https://github.com/ironpark/gvx-desktop/compare/v0.10.2...v0.11.0
[0.10.2]: https://github.com/ironpark/gvx-desktop/compare/v0.10.1...v0.10.2
[0.10.1]: https://github.com/ironpark/gvx-desktop/compare/v0.10.0...v0.10.1
[0.10.0]: https://github.com/ironpark/gvx-desktop/compare/v0.9.0...v0.10.0
[0.9.0]: https://github.com/ironpark/gvx-desktop/compare/v0.8.0...v0.9.0
[0.8.0]: https://github.com/ironpark/gvx-desktop/compare/v0.7.0...v0.8.0
[0.7.0]: https://github.com/ironpark/gvx-desktop/compare/v0.6.0...v0.7.0
[0.6.0]: https://github.com/ironpark/gvx-desktop/compare/v0.5.1...v0.6.0
[0.5.1]: https://github.com/ironpark/gvx-desktop/compare/v0.5.0...v0.5.1
[0.5.0]: https://github.com/ironpark/gvx-desktop/compare/v0.4.0...v0.5.0
[0.4.0]: https://github.com/ironpark/gvx-desktop/compare/v0.3.0...v0.4.0
[0.3.0]: https://github.com/ironpark/gvx-desktop/compare/v0.2.0...v0.3.0
[0.2.0]: https://github.com/ironpark/gvx-desktop/compare/v0.1.0...v0.2.0
[0.1.0]: https://github.com/ironpark/gvx-desktop/releases/tag/v0.1.0
