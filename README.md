<p align="center">
  <img src="assets/gvx-desktop-icon.svg" width="128" height="128" alt="A Go gopher in a space helmet">
</p>

<h1 align="center">GVX Desktop</h1>

<p align="center">
  <a href="https://github.com/ironpark/gvx-desktop/releases/latest"><img src="https://img.shields.io/github/v/release/ironpark/gvx-desktop?label=release" alt="Latest release"></a>
  <a href="https://github.com/ironpark/gvx-desktop/actions/workflows/ci.yml"><img src="https://img.shields.io/github/actions/workflow/status/ironpark/gvx-desktop/ci.yml?branch=main&label=CI" alt="CI status"></a>
  <a href="#install"><img src="https://img.shields.io/badge/platform-macOS%20%7C%20Windows%20%7C%20Linux-555" alt="Platforms: macOS, Windows, Linux"></a>
  <a href="#verify-downloads"><img src="https://img.shields.io/badge/SLSA-v1.0-2da44e" alt="SLSA v1.0 build provenance"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-Apache%202.0-blue" alt="Apache 2.0 License"></a>
</p>

<p align="center"><b>English</b> · <a href="README.ko.md">한국어</a></p>

GVX Desktop runs Linux containers as unprivileged [gvx](https://github.com/gfire-sigs/gvx) (gVisor) sandboxes without a shared Linux VM, a background daemon, or root privileges. Manage sandboxes, Docker containers, Compose stacks, images, snapshots, and Kubernetes clusters from a lightweight native desktop app built with [ggui](https://github.com/ironpark/ggui).

<p align="center">
  <img src="assets/tour.webp" width="960" alt="Demo of the overview and its charts, a sandbox's logs and network traffic, the sandbox editor, a build's trace, the network map, Kubernetes pods and Helm releases, and the command palette">
</p>

## GVX Desktop

Docker Desktop and OrbStack boot a long-lived Linux VM and run every container on the same guest kernel through `dockerd`. GVX Desktop implements the Docker Engine API directly and runs each container as its own isolated user-space sandbox:

- **No always-on VM or privileged daemon** — Nothing stays running in the background when your containers stop, no idle VM reserves gigabytes of RAM, and installation requires no `root` or administrator rights.
- **Stronger boundary per container** — Each sandbox runs with its own user-space kernel (`Sentry`), NAT firewall rules, bandwidth limits, and millisecond checkpoint/restore snapshots—a safer fit for untrusted third-party images and AI agent sandboxes.
- **Real Linux kernel escape hatch when needed** — On Apple silicon macOS, workloads that hit [gVisor limits](#known-limitations) or need `linux/amd64` can opt into a per-container Linux micro-VM (`--runtime=microvm` or per-image rules) sharing the same zero-copy EROFS image cache and Compose network.
- **Apache 2.0 & native UI** — Open source for personal and commercial use with no account or seat license, rendered natively on the GPU with [ggui](https://github.com/ironpark/ggui) (no Electron) on macOS, Windows, and Linux.

## Highlights

- **Docker & Compose, without `dockerd`** — Drop-in Docker Engine API with bundled `docker`, `buildx`, and `compose` CLIs, BuildKit builds with waterfall traces, overlay networking, healthchecks, bind mounts, and SSH agent forwarding.
- **Sandboxes & millisecond snapshots** — Create standalone `rungvx` sandboxes with live CPU, memory, and network charts, firewall and QoS policies, live port/mount updates, and on-demand gVisor checkpoint/restore.
- **Kubernetes & Helm** — Launch single- or multi-node `k3s` clusters with ServiceLB and Traefik, load cached images directly into the cluster, forward ports without `kubectl`, and manage Artifact Hub Helm releases.
- **Shared zero-copy cache & local registry** — One EROFS layer cache shared across sandboxes, Docker, and micro-VMs, an image layer/file browser, and a built-in OCI registry on `127.0.0.1:5001`.
- **Local HTTPS & AI agent MCP (Labs)** — Automatic `*.localhost` TLS routing via a local dev CA (no `/etc/hosts` edits) and an authenticated MCP server exposing sandbox, snapshot, container, and Kubernetes tools to Claude Code and other agents.
- **Native desktop & extensions** — Arrangeable Overview tiles, network connection map, sandboxed UI extensions, Command Palette (`⌘K`), automatic updates, and 7 UI languages.

## Install

### macOS

On an Apple silicon Mac running macOS 13 or later, download `gvx-desktop-<version>-macos-arm64.dmg` from the [latest release](https://github.com/ironpark/gvx-desktop/releases/latest), open it, and drag **GVX Desktop** to **Applications**.

New versions are offered in the app, under **Settings → GVX Desktop updates**.

<details>
<summary>Install with Homebrew</summary>

Install the cask with [Homebrew](https://brew.sh):

```sh
brew install --cask ironpark/tap/gvx-desktop
```

To update, run `brew update` first. Homebrew refreshes its copy of a third-party tap only once every `HOMEBREW_AUTO_UPDATE_SECS` (24 hours by default), so `brew upgrade` alone may not see a new release yet. The cask quits the running app before it replaces it, and Homebrew opens the new version afterwards. An upgrade from 0.9.0 or earlier leaves the old version running, because Homebrew follows the cask that was installed: quit it from the tray menu and open the app again.

```sh
brew update
brew upgrade --cask ironpark/tap/gvx-desktop
```

</details>

<details>
<summary>Verify the checksum</summary>

Download the `.sha256` file published next to the DMG, and check it from the folder containing both files before you open the DMG:

```sh
shasum -a 256 -c gvx-desktop-*-macos-arm64.dmg.sha256
```

[Verify downloads](#verify-downloads) has the build provenance check.

</details>

<details>
<summary>Releases before 0.13.0</summary>

macOS blocks a release before 0.13.0 that was downloaded directly. Try opening the app, then look for **Open Anyway** under **System Settings → Privacy & Security**. On macOS 14 and earlier, you can also Control-click the app and choose **Open**. After verifying the download, you can remove the quarantine attribute from the copy in **Applications** if needed:

```sh
xattr -dr com.apple.quarantine "/Applications/GVX Desktop.app"
```

The Homebrew cask handles the quarantine attribute for those builds automatically.

</details>

The macOS app bundle includes the official Docker CLI (`docker`, `buildx`, and `compose`) inside `Contents/Helpers`. Expose the bundled Docker CLI and `rungvx` to your terminals via `~/.gvx/bin` under **Settings → Docker** and **Settings → rungvx**.

### Windows

Supports `amd64` (Intel/AMD) and `arm64` (Arm). **Windows Hypervisor Platform** must be enabled to run sandboxes.

Download `gvx-desktop-<version>-windows-amd64-setup.exe` (or `arm64`) from the [latest release](https://github.com/ironpark/gvx-desktop/releases/latest) and run the wizard. It installs per user without administrator privileges, creates Start Menu and Desktop shortcuts, optionally registers the bundled Docker CLI (`%USERPROFILE%\.gvx\bin`) on your user `PATH`, and supports clean in-place upgrades and uninstallation from Windows **Installed apps**.

<details>
<summary>Install with the PowerShell script</summary>

Install or update from PowerShell with the interactive [installer](install.ps1):

```powershell
irm https://raw.githubusercontent.com/ironpark/gvx-desktop/main/install.ps1 | iex
```

The script presents an interactive TUI in English, Korean, or Japanese (detected from your settings or Windows locale, or toggled with `L`), checks for running instances, verifies the SHA-256 checksum, and runs the Setup EXE when available (falling back to the portable ZIP for older releases).

- **Update** by running the same command again.
- **Install a specific version**: `$env:GVX_DESKTOP_VERSION = '0.13.1'`
- **Choose installer language**: `$env:GVX_DESKTOP_LANG = 'en'` (`en`, `ko`, or `ja`)
- **Non-interactive install**: `$env:GVX_DESKTOP_NONINTERACTIVE = '1'`
- **Control Desktop shortcut**: `$env:GVX_DESKTOP_DESKTOP_SHORTCUT = '0'` (or `'1'`)
- **Auto-launch or skip launch prompt**: `$env:GVX_DESKTOP_LAUNCH = '1'` (or `'0'`)

</details>

<details>
<summary>Portable ZIP</summary>

Download `gvx-desktop-<version>-windows-amd64.zip` (or `arm64`) from the [release page](https://github.com/ironpark/gvx-desktop/releases), extract it, and run `GVX Desktop.exe`. Each archive includes `GVX Desktop.exe`, `ggfx_driver.dll`, and the bundled Docker CLI (`bin/docker.exe`, `cli-plugins/docker-buildx.exe`, `cli-plugins/docker-compose.exe`).

</details>

### Linux

Download the package for your distribution and CPU (`amd64`/`x86_64` or `arm64`/`aarch64`) from the [latest release](https://github.com/ironpark/gvx-desktop/releases/latest) and install it:

```sh
sudo apt install ./gvx-desktop_*_amd64.deb      # Debian, Ubuntu
sudo dnf install ./gvx-desktop-*.x86_64.rpm     # Fedora, RHEL
```

On Arch Linux and distributions based on it, install [`gvx-desktop-bin`](https://aur.archlinux.org/packages/gvx-desktop-bin) from the AUR with an AUR helper, or with `makepkg`. It installs the release's tarball, checked against its SHA-256, and the AUR helper updates it with the rest of the system:

```sh
yay -S gvx-desktop-bin                          # with an AUR helper
git clone https://aur.archlinux.org/gvx-desktop-bin.git && cd gvx-desktop-bin && makepkg -si   # without one
```

The packages add **GVX Desktop** to the application menu, install the `gvx-desktop` command, and bundle the Docker CLI (`docker`, `buildx`, `compose`) under `/usr/lib/gvx-desktop/`. Linux has no tray icon, so closing the window quits the app, unless **Keep running when the window closes** is on in **Settings → General**: then the window hides while the app and its sandboxes keep running, opening the app again shows it, and `Ctrl+Q` quits.

<details>
<summary>Other Linux distributions</summary>

Extract `gvx-desktop-<version>-linux-<arch>.tar.gz` over `/` or into `~/.local`. It contains the same `usr/` tree as the packages.

</details>

<a id="verify-downloads"></a>
<details>
<summary>Verify downloads (SLSA build provenance)</summary>

Every release ships `SHA256SUMS`, per-file `.sha256` files, `BUILD_INFO.txt`, and a signed SLSA v1.0 build provenance bundle (`gvx-desktop-v<version>.sigstore.json`). Verify any downloaded artifact with the GitHub CLI:

```sh
V=0.13.1  # release version
gh attestation verify "gvx-desktop-$V-macos-arm64.dmg" \
  --repo ironpark/gvx-desktop \
  --signer-workflow ironpark/gvx-desktop/.github/workflows/release.yml \
  --source-ref "refs/tags/v$V" \
  --deny-self-hosted-runners
```

</details>

## Quickstart

1. Open GVX Desktop. If **Overview** prompts you to set up the engine, select **Install rungvx**.
2. Go to **Sandboxes → New sandbox**, set **Image** to `nginx:alpine` and **Name** to `web`, and add `127.0.0.1:8080:80` under **Published ports**.
3. Select **Save and start**, then open `http://127.0.0.1:8080` in your browser or inspect live **Logs** and **Network** traffic in the detail sheet.
4. Prefer the Docker CLI? Start the **Docker** engine from **Overview** or **Docker**, add `~/.gvx/bin` to your `PATH` in **Settings → Docker**, and run `docker run` or `docker compose up` as usual.

## Known limitations

Because the default engine runs containers inside gVisor's user-space kernel (`rungvx`) rather than a full Linux VM, not every Docker workload works out of the box:

- **Kernel-level features in `gvx`** — Workloads that require kernel modules, `eBPF`, `io_uring`, `FUSE`, `iptables`/`nftables`, nested mounts (`overlayfs`, Docker-in-Docker), `systemd`, or unimplemented Linux syscalls cannot run in the default `gvx` runtime (`--privileged` grants capabilities only inside the sandboxed user-space kernel, never on the host).
  - *Workaround (macOS)*: Enable **Labs → Cross-architecture & micro-VMs** and run affected containers with `--runtime=microvm` (`runtime: microvm` in Compose, or a per-image routing rule) to boot a dedicated Linux kernel micro-VM per container. Windows and Linux do not yet have a micro-VM fallback.
- **Bind-mount and syscall-heavy I/O** — User-space syscall interception and mediated host bind mounts carry higher overhead than native Linux or a shared-kernel VM. Keep databases, package caches, and write-heavy paths on named `ext4lite` volumes rather than host bind mounts.
- **Cross-architecture images** — `rungvx` executes native-architecture Linux binaries only. Building and running `linux/amd64` images on `arm64` is supported on **Apple silicon macOS** via Rosetta (**Labs**); Windows and Linux run native-architecture images only.
- **Docker Engine API differences** — Docker Swarm, engine plugins, WebSocket attach, and `--network=container:<id>` are not implemented. `--network=host` falls back to the default NAT network with a warning (publish ports explicitly instead). In the `microvm` runtime, only TCP ports are published (no UDP port forwarding or checkpoint snapshots yet).
- **Platform & GPU constraints** — macOS requires Apple silicon (`arm64`, macOS 13+; Intel Macs are unsupported). Windows requires **Windows Hypervisor Platform** and runs Linux containers only. Experimental VirtIO-GPU (`venus`/`virgl`) requires a GPU-enabled `rungvx` build, cannot be combined with checkpoint/restore, and does not support NVIDIA CUDA passthrough.

## Manage the rungvx engine

GVX Desktop installs, updates, and (on macOS) signs `rungvx` with `com.apple.security.hypervisor` automatically. To use `rungvx` directly from your terminal, select **Add to PATH** under **Settings → rungvx → Terminal PATH** to link `~/.gvx/bin` into your shell profile (or user `PATH` on Windows).

<details>
<summary>Binary lookup order & update channels</summary>

GVX Desktop uses the first `rungvx` (or legacy `rungv`) executable it finds in this order:

1. The path set under **Settings → rungvx → rungvx path**
2. The `GVX_RUNGVX` or `GVX_RUNGV` environment variable
3. `PATH`
4. `~/.gvx/bin`
5. Locations relative to the app (including bundle resources), then `./bin` in the working directory
6. `/opt/homebrew/bin` and `/usr/local/bin` on non-Windows systems

For compatibility with older setups, installs and updates place the binary at `~/.gvx/bin/rungv` and create a `rungvx` link beside it when installing gvx v0.23 or later.

Choose an update channel under **Settings → rungvx updates → Channel**:

| Channel | How it installs `rungvx` |
| --- | --- |
| **Releases** | Downloads the latest [gvx release](https://github.com/gfire-sigs/gvx/releases) for your platform and verifies it against `SHA256SUMS`. |
| **From source** | Clones and builds `rungvx` locally from a Git repository and branch (defaults to gvx `main`). Requires Git and Go; the first build takes several minutes to compile gVisor. |

Running sandboxes continue using the `rungvx` binary they started with.

</details>

## Development & Release

For building from source, running tests, preview screenshots, localization, package architecture, and reproducible releases, see **[DEVELOPMENT.md](DEVELOPMENT.md)**. Version history and release notes are in **[CHANGELOG.md](CHANGELOG.md)**.

## License

GVX Desktop is licensed under the [Apache License 2.0](LICENSE).
