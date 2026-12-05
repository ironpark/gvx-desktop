<p align="center">
  <img src="assets/gvx-desktop-icon.svg" width="128" height="128" alt="우주 헬멧을 쓴 Go 고퍼">
</p>

<h1 align="center">GVX Desktop</h1>

<p align="center">
  <a href="https://github.com/ironpark/gvx-desktop/releases/latest"><img src="https://img.shields.io/github/v/release/ironpark/gvx-desktop?label=release" alt="최신 릴리스"></a>
  <a href="https://github.com/ironpark/gvx-desktop/actions/workflows/ci.yml"><img src="https://img.shields.io/github/actions/workflow/status/ironpark/gvx-desktop/ci.yml?branch=main&label=CI" alt="CI 상태"></a>
  <a href="#설치"><img src="https://img.shields.io/badge/platform-macOS%20%7C%20Windows%20%7C%20Linux-555" alt="지원 플랫폼: macOS, Windows, Linux"></a>
  <a href="#다운로드-검증"><img src="https://img.shields.io/badge/SLSA-v1.0-2da44e" alt="SLSA v1.0 빌드 프로비넌스"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-Apache%202.0-blue" alt="Apache 2.0 라이선스"></a>
</p>

<p align="center"><a href="README.md">English</a> · <b>한국어</b></p>

GVX Desktop은 공유 Linux VM, 백그라운드 데몬, root 권한 없이 Linux 컨테이너를 비특권 [gvx](https://github.com/gfire-sigs/gvx)(gVisor) 샌드박스로 실행합니다. [ggui](https://github.com/ironpark/ggui)로 만든 가벼운 네이티브 데스크톱 앱에서 샌드박스, Docker 컨테이너, Compose 스택, 이미지, 스냅샷, Kubernetes 클러스터를 관리할 수 있습니다.

<p align="center">
  <img src="assets/tour.webp" width="960" alt="개요와 차트, 샌드박스 로그와 네트워크 트래픽, 샌드박스 편집기, 빌드 트레이스, 네트워크 지도, Kubernetes 파드와 Helm 릴리스, 명령 팔레트 시연">
</p>

## GVX Desktop

Docker Desktop과 OrbStack은 상주형 Linux VM 하나를 띄우고 모든 컨테이너를 같은 게스트 커널과 `dockerd` 위에서 실행합니다. GVX Desktop은 앱 자체에서 Docker Engine API를 직접 처리하며, 각 컨테이너를 독립된 사용자 공간 샌드박스로 실행합니다.

- **상주 VM·특권 데몬 없음** — 컨테이너가 멈추면 백그라운드에 남는 프로세스나 수 기가바이트의 유휴 VM 메모리가 없으며, `root`나 관리자 권한 없이 사용자 영역에 설치됩니다.
- **컨테이너마다 분리된 격리 경계** — 각 샌드박스가 독립된 사용자 공간 커널(`Sentry`), NAT 방화벽 규칙, 대역폭 제한, 밀리초 단위의 체크포인트 스냅샷/복원을 갖추고 있어 외부 이미지나 AI 에이전트 샌드박스를 실행하기에 안전합니다.
- **필요할 때 선택하는 실제 Linux 커널** — Apple Silicon macOS에서는 [gVisor 제약](#known-limitations)에 걸리는 워크로드나 `linux/amd64` 이미지를 컨테이너별 Linux 마이크로 VM(`--runtime=microvm` 또는 이미지별 규칙)으로 실행할 수 있으며, 동일한 제로카피 EROFS 이미지 캐시와 Compose 네트워크를 그대로 공유합니다.
- **Apache 2.0 오픈소스 & 네이티브 UI** — 계정이나 유료 시트 라이선스 없이 개인·상업 환경 모두에서 자유롭게 쓸 수 있으며, Electron 대신 [ggui](https://github.com/ironpark/ggui) GPU 네이티브 렌더러로 macOS, Windows, Linux에서 가볍게 동작합니다.

## 주요 기능

- **`dockerd` 없는 Docker 및 Compose** — 내장 Docker Engine API와 번들 `docker`·`buildx`·`compose` CLI, 워터폴 트레이스를 볼 수 있는 BuildKit 빌드, 오버레이 네트워크, 헬스체크, 바인드 마운트, SSH 에이전트 포워딩을 지원합니다.
- **샌드박스 및 밀리초 스냅샷** — 독립 `rungvx` 샌드박스의 실시간 CPU·메모리·네트워크 차트, 방화벽 및 QoS 정책, 실행 중 포트·마운트 변경, 온디맨드 gVisor 체크포인트 스냅샷과 복원을 제공합니다.
- **Kubernetes 및 Helm** — ServiceLB와 Traefik이 포함된 단일·멀티 노드 `k3s` 클러스터 구동, 캐시 이미지 즉시 로드, `kubectl` 없는 포트 포워딩, Artifact Hub Helm 차트 설치·관리를 지원합니다.
- **제로카피 공유 캐시 및 내장 레지스트리** — 샌드박스·Docker·마이크로 VM이 함께 쓰는 EROFS 레이어 캐시, 이미지 파일·레이어 탐색기, 별도 컨테이너 없이 동작하는 내장 로컬 OCI 레지스트리(`127.0.0.1:5001`)를 제공합니다.
- **로컬 HTTPS 및 AI 에이전트 MCP (실험실)** — `/etc/hosts` 수정 없이 로컬 개발 CA로 동작하는 `*.localhost` TLS 라우팅과, Claude Code 등 에이전트에서 샌드박스·스냅샷·컨테이너·Kubernetes를 다루는 인증 기반 MCP 서버를 내장합니다.
- **네이티브 데스크톱 및 확장** — 타일 배치를 바꿀 수 있는 개요 화면, 네트워크 연결 지도, 샌드박스 격리형 확장 플러그인, 명령 팔레트(`⌘K`), 자동 업데이트, 7개 언어를 지원합니다.

## 설치

### macOS

macOS 13 이상이 설치된 Apple Silicon Mac에서 [최신 릴리스](https://github.com/ironpark/gvx-desktop/releases/latest)의 `gvx-desktop-<version>-macos-arm64.dmg`를 내려받아 연 다음 **GVX Desktop**을 **응용 프로그램** 폴더로 옮깁니다.

새 버전은 앱의 **설정 → GVX Desktop 업데이트**에서 안내합니다.

<details>
<summary>Homebrew로 설치</summary>

[Homebrew](https://brew.sh)로 cask를 설치합니다.

```sh
brew install --cask ironpark/tap/gvx-desktop
```

업데이트할 때는 먼저 `brew update`를 실행합니다. Homebrew는 서드파티 tap을 `HOMEBREW_AUTO_UPDATE_SECS`(기본 24시간)마다 한 번만 새로 받으므로, `brew upgrade`만으로는 새 릴리스가 아직 보이지 않을 수 있습니다. cask는 실행 중인 앱을 종료한 뒤 교체하고, Homebrew가 새 버전을 다시 엽니다. 0.9.0 이하에서 업그레이드하면 Homebrew가 이미 설치된 cask를 따르므로 예전 버전이 계속 실행됩니다. 이때는 트레이 메뉴에서 종료한 뒤 앱을 다시 엽니다.

```sh
brew update
brew upgrade --cask ironpark/tap/gvx-desktop
```

</details>

<details>
<summary>체크섬 확인</summary>

DMG와 함께 게시된 `.sha256` 파일을 내려받고, DMG를 열기 전에 두 파일이 있는 폴더에서 확인합니다.

```sh
shasum -a 256 -c gvx-desktop-*-macos-arm64.dmg.sha256
```

빌드 출처 검증은 [다운로드 검증](#다운로드-검증)에 있습니다.

</details>

<details>
<summary>0.13.0 이전 릴리스</summary>

0.13.0 이전 릴리스를 직접 내려받으면 macOS가 차단합니다. 앱을 한 번 열어 본 뒤 **시스템 설정 → 개인정보 보호 및 보안 → 그래도 열기**를 확인합니다. macOS 14 이하에서는 앱을 Control 키를 누른 채 클릭하고 **열기**를 선택할 수도 있습니다. 다운로드를 검증한 뒤 필요한 경우 **응용 프로그램** 폴더에 있는 앱의 격리 속성을 제거합니다.

```sh
xattr -dr com.apple.quarantine "/Applications/GVX Desktop.app"
```

Homebrew cask는 이 빌드들의 격리 속성을 자동으로 처리합니다.

</details>

macOS 앱 번들에는 공식 Docker CLI(`docker`, `buildx`, `compose`)가 `Contents/Helpers` 안에 포함되어 있습니다. **설정 → Docker** 및 **설정 → rungvx**에서 `~/.gvx/bin`을 통해 번들 Docker CLI와 `rungvx`를 터미널 `PATH`에 등록할 수 있습니다.

### Windows

`amd64`(Intel/AMD)와 `arm64`(Arm)를 지원합니다. 샌드박스를 실행하려면 **Windows 하이퍼바이저 플랫폼** 기능을 켜야 합니다.

[최신 릴리스](https://github.com/ironpark/gvx-desktop/releases/latest)에서 `gvx-desktop-<version>-windows-amd64-setup.exe`(또는 `arm64`)를 다운로드해 실행합니다. 관리자 권한 없이 현재 사용자 영역에 설치되며, 시작 메뉴와 바탕 화면 바로가기 생성, 번들 Docker CLI(`%USERPROFILE%\.gvx\bin`)의 사용자 `PATH` 등록 옵션, 깔끔한 업그레이드와 Windows **설치된 앱**에서의 제거를 지원합니다.

<details>
<summary>PowerShell 스크립트로 설치</summary>

인터랙티브 [설치 스크립트](install.ps1)로 PowerShell에서 바로 설치하거나 업데이트할 수 있습니다.

```powershell
irm https://raw.githubusercontent.com/ironpark/gvx-desktop/main/install.ps1 | iex
```

스크립트는 영어·한국어·일본어 TUI(설정 또는 Windows 로캘에서 자동 감지, 실행 중 `L` 키로 전환)를 제공하며, 실행 중인 앱 확인, SHA-256 체크섬 검증 후 릴리스에 설치 프로그램(`.exe`)이 있으면 이를 실행하고 이전 릴리스에서는 포터블 ZIP으로 자동 폴백합니다.

- **업데이트**: 같은 명령을 다시 실행합니다.
- **특정 버전 설치**: `$env:GVX_DESKTOP_VERSION = '0.13.1'`
- **설치 언어 지정**: `$env:GVX_DESKTOP_LANG = 'ko'` (`en`, `ko`, `ja`)
- **비대화형 설치**: `$env:GVX_DESKTOP_NONINTERACTIVE = '1'`
- **바탕 화면 바로가기 제어**: `$env:GVX_DESKTOP_DESKTOP_SHORTCUT = '0'` (또는 `'1'`)
- **설치 후 자동 실행/건너뛰기**: `$env:GVX_DESKTOP_LAUNCH = '1'` (또는 `'0'`)

</details>

<details>
<summary>포터블 ZIP</summary>

[릴리스 페이지](https://github.com/ironpark/gvx-desktop/releases)에서 `gvx-desktop-<version>-windows-amd64.zip`(또는 `arm64`)을 내려받아 압축을 푼 뒤 `GVX Desktop.exe`를 실행합니다. 아카이브에는 `GVX Desktop.exe`, `ggfx_driver.dll`, 그리고 번들 Docker CLI(`bin/docker.exe`, `cli-plugins/docker-buildx.exe`, `cli-plugins/docker-compose.exe`)가 들어 있습니다.

</details>

### Linux

[최신 릴리스](https://github.com/ironpark/gvx-desktop/releases/latest)에서 배포판과 CPU(`amd64`/`x86_64` 또는 `arm64`/`aarch64`)에 맞는 패키지를 내려받아 설치합니다.

```sh
sudo apt install ./gvx-desktop_*_amd64.deb      # Debian, Ubuntu
sudo dnf install ./gvx-desktop-*.x86_64.rpm     # Fedora, RHEL
```

Arch Linux와 그 기반 배포판에서는 AUR의 [`gvx-desktop-bin`](https://aur.archlinux.org/packages/gvx-desktop-bin) 패키지를 AUR 헬퍼나 `makepkg`로 설치합니다. 릴리스의 tarball을 SHA-256으로 확인해 설치하며, 업데이트는 AUR 헬퍼가 시스템의 다른 패키지와 함께 처리합니다.

```sh
yay -S gvx-desktop-bin                          # AUR 헬퍼 사용
git clone https://aur.archlinux.org/gvx-desktop-bin.git && cd gvx-desktop-bin && makepkg -si   # 헬퍼 없이
```

패키지는 응용 프로그램 메뉴에 **GVX Desktop**을 추가하고 `gvx-desktop` 명령과 번들 Docker CLI(`docker`, `buildx`, `compose`)를 `/usr/lib/gvx-desktop/` 아래에 설치합니다. Linux에는 트레이 아이콘이 없어 창을 닫으면 앱이 종료됩니다. **설정 → 일반**에서 **창을 닫아도 계속 실행**을 켜면 창을 닫아도 앱과 샌드박스가 계속 실행되고, 앱을 다시 열면 창이 나타나며, `Ctrl+Q`로 종료합니다.

<details>
<summary>다른 Linux 배포판</summary>

`gvx-desktop-<version>-linux-<arch>.tar.gz`를 `/` 또는 `~/.local`에 풉니다. 패키지와 같은 `usr/` 구조가 들어 있습니다.

</details>

<a id="다운로드-검증"></a>
<details>
<summary>다운로드 검증 (SLSA 빌드 프로비넌스)</summary>

모든 릴리스는 `SHA256SUMS`, 파일별 `.sha256`, `BUILD_INFO.txt`, 그리고 서명된 SLSA v1.0 빌드 프로비넌스 번들(`gvx-desktop-v<version>.sigstore.json`)을 함께 게시합니다. GitHub CLI로 다운로드한 파일을 검증할 수 있습니다.

```sh
V=0.13.1  # 릴리스 버전
gh attestation verify "gvx-desktop-$V-macos-arm64.dmg" \
  --repo ironpark/gvx-desktop \
  --signer-workflow ironpark/gvx-desktop/.github/workflows/release.yml \
  --source-ref "refs/tags/v$V" \
  --deny-self-hosted-runners
```

</details>

## 빠른 시작

1. GVX Desktop을 엽니다. **개요** 화면에 엔진 설치 안내가 표시되면 **rungvx 설치**를 선택합니다.
2. **샌드박스 → 새 샌드박스**에서 **이미지**에 `nginx:alpine`, **이름**에 `web`, **게시 포트**에 `127.0.0.1:8080:80`을 입력합니다.
3. **저장하고 시작**을 누른 뒤 브라우저에서 `http://127.0.0.1:8080`을 열거나 상세 시트에서 실시간 **로그**와 **네트워크** 트래픽을 확인합니다.
4. Docker CLI를 그대로 쓰고 싶다면 **개요** 또는 **Docker** 페이지에서 Docker 엔진을 켜고 **설정 → Docker**에서 `~/.gvx/bin`을 `PATH`에 추가한 뒤 평소처럼 `docker run`이나 `docker compose up`을 실행하면 됩니다.

<a id="known-limitations"></a>

## 알려진 제약 사항

기본 엔진이 전체 Linux VM 대신 gVisor 사용자 공간 커널(`rungvx`) 위에서 컨테이너를 실행하므로, 모든 Docker 워크로드가 그대로 동작하지는 않습니다.

- **`gvx` 런타임의 커널 기능 제약** — 커널 모듈, `eBPF`, `io_uring`, `FUSE`, `iptables`/`nftables`, 중첩 마운트(`overlayfs`, Docker-in-Docker), `systemd`, 또는 gVisor에 아직 구현되지 않은 Linux 시스콜에 의존하는 워크로드는 기본 `gvx` 런타임에서 동작하지 않습니다(`--privileged`를 지정해도 샌드박스 내부 사용자 공간 커널의 권한만 부여되며 호스트 커널 권한은 열리지 않습니다).
  - *우회 방법 (macOS)*: **실험실 → 크로스 아키텍처 및 마이크로 VM**을 켜고 해당 컨테이너를 `--runtime=microvm`(Compose의 `runtime: microvm` 또는 이미지별 자동 라우팅 규칙)으로 실행하면 컨테이너 전용 Linux 커널 마이크로 VM에서 구동됩니다. Windows와 Linux에서는 아직 마이크로 VM 폴백을 지원하지 않습니다.
- **바인드 마운트 및 시스콜 집약 I/O 성능** — 사용자 공간 시스콜 처리와 호스트 바인드 마운트 중개 특성상, 대량의 작은 파일을 다루는 빌드나 DB 워크로드는 네이티브 Linux나 공유 커널 VM보다 느릴 수 있습니다. 데이터베이스나 패키지 캐시는 호스트 바인드 마운트 대신 명명된 `ext4lite` 볼륨 사용을 권장합니다.
- **크로스 아키텍처 이미지** — `rungvx`는 호스트와 동일한 아키텍처의 Linux 바이너리만 직접 실행합니다. `arm64`에서 `linux/amd64` 이미지를 빌드·실행하는 기능은 현재 **Apple Silicon macOS**(실험실 Rosetta 연동)에서만 지원되며, Windows와 Linux에서는 네이티브 아키텍처 이미지만 실행할 수 있습니다.
- **Docker Engine API 차이점** — Docker Swarm, 엔진 플러그인, WebSocket attach, `--network=container:<id>`는 지원하지 않습니다. `--network=host`는 경고와 함께 기본 NAT 네트워크로 대체되므로 필요한 포트를 명시적으로 게시해야 합니다. 또한 `microvm` 런타임에서는 현재 TCP 포트 게시만 지원됩니다(UDP 포트 포워딩 및 체크포인트 스냅샷 미지원).
- **플랫폼 및 GPU 제약** — macOS는 Apple Silicon(`arm64`, macOS 13 이상) 전용이며 Intel Mac은 지원하지 않습니다. Windows는 **Windows 하이퍼바이저 플랫폼** 활성화가 필요하며 Linux 컨테이너만 실행합니다. 실험적 VirtIO-GPU(`venus`/`virgl`) 가속은 GPU 지원 `rungvx` 빌드가 필요하며, 체크포인트/복원과 동시에 쓸 수 없고 NVIDIA CUDA 패스스루는 지원하지 않습니다.

## rungvx 엔진 관리

GVX Desktop은 `rungvx` 설치, 업데이트, 그리고 macOS에서의 `com.apple.security.hypervisor` 권한 서명을 앱 안에서 자동으로 처리합니다. 터미널에서도 `rungvx`를 직접 실행하려면 **설정 → rungvx → 터미널 PATH**에서 **PATH에 추가**를 선택해 `~/.gvx/bin`을 셸 프로필(Windows는 사용자 `PATH`)에 등록하세요.

<details>
<summary>실행 파일 탐색 순서 및 업데이트 채널</summary>

GVX Desktop은 다음 순서로 검색해 처음 발견한 `rungvx`(또는 기존 `rungv`) 실행 파일을 사용합니다.

1. **설정 → rungvx → rungvx 경로**에 지정한 경로
2. `GVX_RUNGVX` 또는 `GVX_RUNGV` 환경 변수
3. `PATH`
4. `~/.gvx/bin`
5. 앱 실행 파일 기준 경로(번들 리소스 포함), 그다음 현재 작업 디렉터리의 `./bin`
6. Windows 이외 환경의 `/opt/homebrew/bin`과 `/usr/local/bin`

기존 환경과의 호환을 위해 설치와 업데이트는 `~/.gvx/bin/rungv`에 바이너리를 두고, gvx v0.23 이상에서는 옆에 `rungvx` 링크도 함께 만듭니다.

**설정 → rungvx 업데이트 → 채널**에서 설치 및 업데이트 채널을 선택할 수 있습니다.

| 채널 | `rungvx` 설치 방식 |
| --- | --- |
| **릴리스** | 플랫폼에 맞는 최신 [gvx 릴리스](https://github.com/gfire-sigs/gvx/releases)를 내려받고 `SHA256SUMS`로 검증합니다. |
| **소스에서 빌드** | Git 저장소와 브랜치(기본값은 gvx `main`)에서 `rungvx`를 로컬 빌드합니다. Git과 Go가 필요하며, 첫 빌드에서는 gVisor를 컴파일하므로 몇 분 걸릴 수 있습니다. |

실행 중인 샌드박스는 시작할 때 사용한 `rungvx` 바이너리로 계속 실행됩니다.

</details>

## 개발 및 릴리스

소스 빌드, 테스트, 화면 미리 보기, 번역, 패키지 아키텍처, 재현 가능한 릴리스 절차는 **[DEVELOPMENT.md](DEVELOPMENT.md)**를, 버전별 변경 이력은 **[CHANGELOG.md](CHANGELOG.md)**를 참고하세요.

## 라이선스

GVX Desktop은 [Apache License 2.0](LICENSE)으로 배포됩니다.
