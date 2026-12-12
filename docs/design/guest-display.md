# 게스트 화면 출력 설계와 gvx 요청사항

Status: Draft — 검토 단계. 구현 전이며, 아래 수치는 모두 일회성 실험 결과입니다.

대상 독자: gvx 메인테이너. 1~4장은 GVX Desktop이 무엇을 어떻게 만들려는지, 5장은 그 과정에서 gvx에 필요한 것입니다. 5장만 읽어도 요청 내용은 이해되도록 썼습니다.

---

## 1. 요약

GVX Desktop에 "샌드박스 안의 리눅스 GUI를 앱 창에서 보고 조작하는" 기능을 넣으려 합니다. 게스트 안에서 Wayland 컴포지터를 화면 없는 모드로 돌리고, 그 출력을 호스트 창에 그립니다.

현재 gvx만으로도 CPU 렌더링과 프레임 복사로는 동작합니다(실험으로 확인). gvx에 요청하는 것은 그 위의 두 한계를 없애는 세 가지입니다.

| 번호 | 요청 | 없으면 | 있으면 |
| :--- | :--- | :--- | :--- |
| R1 | 렌더 노드의 PRIME(dma-buf) 지원 | GUI 앱이 GPU로 그리지 못함 | 앱과 컴포지터가 모두 GPU 사용 |
| R2 | 게스트와 호스트가 함께 매핑하는 공유 메모리 영역 | 프레임마다 바이트 스트림 복사 | 스트림 복사 없음, 모든 호스트 OS에 적용 가능 |
| R3 | GPU 버퍼를 호스트 표면으로 내보내기 (로드맵 Phase 3) | 화면을 한 번 읽어 와야 함 | 복사 없음 |

우선순위는 R1, R2, R3 순입니다. R1과 R2가 있으면 R3 없이도 실용적인 수준이 될 것으로 봅니다(5.4절).

---

## 2. 목표와 비목표

### 목표

- 샌드박스 하나의 리눅스 데스크톱 화면을 GVX Desktop 창 하나에 표시하고, 마우스·키보드 입력을 전달합니다.
- 게스트 이미지는 배포판 패키지만으로 구성합니다(커널 모듈, systemd, 특수 드라이버 없음).
- 포트를 열지 않고 `rungvx exec` 입출력만으로 연결합니다.
- macOS, Linux, Windows 호스트에서 같은 구조를 씁니다.

### 비목표

- gvx가 호스트 창을 직접 만들거나 창 관리를 하는 것. 창은 GVX Desktop이 소유합니다.
- gvx가 데스크톱 세션을 관리하는 것. 세션은 전부 게스트 사용자 공간에서 돕니다. 로드맵이 범위 밖으로 둔 "full Linux desktop session managers"를 요청하지 않습니다.
- 소리, 하드웨어 비디오 코덱, GPU 연산.

---

## 3. 현재 gvx에서 확인한 사실

환경: macOS arm64(`hvf`), 게스트 Debian 13(Mesa 25.0.7, labwc 0.8.3, wayvnc 0.9.1). GPU·공유 메모리·화면 방식 실험은 `rungvx` v0.39.10012026120704, 나머지(Xvnc, Wayland 스파이크, 전송 속도)는 v0.36.10002026113000입니다.

### 3.1 되는 것

| 항목 | 결과 |
| :--- | :--- |
| 화면 없는 컴포지터 | labwc(headless, pixman)에서 `foot`, GTK 4 `zenity`가 정상 표시 |
| 화면 읽기 | `rungvx exec … grim -t ppm -`로 1920×1200(6.9 MB)을 약 30 ms에 수신(프로세스 시작 포함) |
| 입력 | 게스트 가상 키보드(`wtype`)와 VNC 포인터·키 입력이 앱에 전달됨 |
| 실행 중 화면 크기 변경 | `wlr-randr --custom-mode`로 1280×720에서 1920×1200으로 변경 |
| VNC 경유 | 1280×720 전체 프레임(3.7 MB) 12~18 ms, 타이핑 후 바뀐 영역만 전송(614 KB, 16 KB) |
| 전체 데스크톱 | Xvnc + Xfce(`dbus-launch startxfce4`, systemd 없음) 동작, 프로세스 21개 |
| GPU 렌더링 | `-gpu=virgl`에서 게스트 렌더러 `virgl (Apple M5 Ultra)`, OpenGL 4.1 / ES 3.0 |
| GPU 합성 | `weston --backend=headless --renderer=gl`이 virgl로 합성, 캡처 가능 |
| 게스트 내부 fd 전달 | 게스트 프로세스 사이의 `SCM_RIGHTS`(공유 메모리 fd) 동작 |

### 3.2 안 되는 것

| 항목 | 관찰 | 원인 |
| :--- | :--- | :--- |
| GPU로 그린 창을 컴포지터에 넘기기 | `weston-simple-egl`이 `wayland-egl: display does not support prime` 뒤 SIGSEGV. Weston 로그 `dmabuf support: no`. `eglinfo -p gbm`은 `eglInitialize failed` | `DRM_IOCTL_PRIME_HANDLE_TO_FD` / `PRIME_FD_TO_HANDLE`이 `EOPNOTSUPP` (`ext/extensions/gpu/virtgpu/ioctl.go`의 `refusedIoctls`) |
| 공유 폴더 파일을 공유 메모리로 쓰기 | 게스트가 bind mount의 파일을 `MAP_SHARED`로 쓰면 호스트 매핑에는 `msync(MS_SYNC)`나 종료 때만 반영됨. `MS_ASYNC`는 반영 안 됨 | 페이지가 Sentry 메모리에 있고 호스트 파일로는 쓰기 반영(복사)으로만 나감 |
| 위 경로의 비용 | 1080p 한 프레임(8.3 MB)에 `MS_SYNC` 평균 6.9 ms, 최대 17 ms. 호스트가 본 150프레임 중 37번은 반영 도중 상태 | 프레임 단위 원자성이 없음 |
| 전달 소켓으로 fd 넘기기 | `--unix-forward` 소켓에서 게스트 `sendmsg`는 성공하나 호스트는 보조 데이터 0개 수신 | 게스트 fd는 호스트에서 의미가 없음(예상된 동작) |
| GPU 결과를 호스트 화면에 | 경로 없음 | `gvx-gpu-renderer`가 창 없는 CGL 컨텍스트만 만들고 `scanout_idx`를 쓰지 않음(`gl_cgl_darwin.c`) |

### 3.3 전송 속도 참고값

게스트→호스트, 각 한 번 측정: `--unix-forward` 소켓 약 642 MiB/s, `rungvx exec` 표준 출력 약 520 MiB/s. 1080p 전체 프레임 60 Hz는 약 500 MB/s라서 스트림 복사 방식의 한계 근처입니다.

---

## 4. 아키텍처

### 4.1 구성

```
호스트 (GVX Desktop)                         게스트 (샌드박스)
┌───────────────────────────┐               ┌─────────────────────────────────────┐
│ 화면 창 (ggui)             │               │ 앱들 (터미널, GTK, Qt, 브라우저 …)    │
│  · 프레임을 텍스처로 올림   │               │      │ Wayland (wl_shm / dma-buf)    │
│  · 입력 이벤트 수집        │               │      ▼                               │
│        ▲        │         │               │ 컴포지터 (headless 출력)              │
│        │        ▼         │   rungvx exec │      │ 화면 캡처 · 가상 입력           │
│ 화면 세션 (프로토콜 처리)   │◄─────────────►│ 화면 에이전트 (정적 바이너리 하나)     │
└───────────────────────────┘    stdio      └─────────────────────────────────────┘
```

- **컴포지터**: 창 배치, 포커스, 팝업, 클립보드 같은 Wayland 서버 역할을 맡습니다. 물리 출력 없이 메모리 안의 화면 하나에 합성합니다.
- **화면 에이전트**: GVX Desktop이 게스트에 넣는 정적 Go 바이너리입니다. 컴포지터의 클라이언트로 붙어 화면을 읽고 입력을 넣습니다.
- **화면 세션**: 호스트에서 `rungvx exec`로 에이전트를 실행하고 그 입출력으로 프레임과 입력을 주고받습니다.

### 4.2 컴포지터: 두 가지 방식

**방식 A — 화면 방식 (먼저 만들 것).** 배포판의 wlroots 계열 컴포지터(labwc 등)를 그대로 씁니다. 앱 창 하나에 리눅스 데스크톱 화면이 통째로 보입니다.

- 컴포지터를 우리가 구현하지 않으므로 앱 호환성이 배포판 수준입니다. 3.1의 `foot`, GTK 4가 그 예입니다.
- 실행: `WLR_BACKENDS=headless WLR_LIBINPUT_NO_DEVICES=1 LIBSEAT_BACKEND=noop labwc`. 렌더러는 지금은 `WLR_RENDERER=pixman`(CPU)입니다.
- 게스트 이미지에 컴포지터 패키지가 있어야 합니다. 이미지에 넣을지 실행 때 설치할지는 미정입니다.

**방식 B — 창 단위 방식 (이후 검토).** 에이전트가 직접 Wayland 컴포지터가 되어, 게스트의 최상위 창 하나를 호스트 창 하나로 띄웁니다(crosvm의 sommelier와 같은 형태).

- 스파이크: 약 200줄의 순수 Go 서버(`wl_compositor`, `wl_shm`, `xdg_wm_base`)로 `weston-simple-shm`의 프레임을 받아 호스트로 보냈습니다.
- 실제 앱은 더 많은 인터페이스를 요구합니다. `foot`은 `wl_subcompositor`가 없어 멈췄고 GTK 4는 필수 인터페이스 부족으로 거부했습니다. `wl_seat`, `wl_data_device`, 팝업, 텍스트 입력까지 구현해야 하므로 방식 A 뒤로 미룹니다.

두 방식 모두 5장의 요청은 같습니다. 방식 B에서는 에이전트가 직접 dma-buf를 받는 쪽이 됩니다.

### 4.3 에이전트가 쓰는 Wayland 프로토콜 (방식 A)

| 용도 | 프로토콜 |
| :--- | :--- |
| 화면 읽기(바뀐 영역 포함) | `wlr-screencopy-unstable-v1` 또는 `ext-image-copy-capture-v1` |
| 포인터 | `wlr-virtual-pointer-unstable-v1` |
| 키보드 | `virtual-keyboard-unstable-v1` |
| 화면 크기 변경 | `wlr-output-management-unstable-v1` |
| 클립보드 | `ext-data-control-v1` |

wayvnc가 하는 일과 같습니다. VNC를 쓰지 않는 이유는 포트 공개와 인증이 필요하고, 실험에서 wayvnc가 화면 크기 변경을 새 접속에도 반영하지 않았기 때문입니다.

### 4.4 에이전트와 호스트 사이의 프로토콜

`rungvx exec`의 표준 입출력 위에 길이가 붙은 메시지를 주고받습니다.

- 게스트→호스트: 화면 정보(크기, 형식), 프레임(순번, 바뀐 사각형 목록, 픽셀), 커서 모양, 클립보드.
- 호스트→게스트: 화면 크기 변경, 포인터 이동·버튼·스크롤, 키, 클립보드, 프레임 수신 확인(흐름 제어).

R2가 들어오면 "픽셀" 부분만 공유 메모리로 옮기고 메시지에는 순번과 사각형만 남깁니다(5.2절).

### 4.5 단계

| 단계 | gvx 조건 | 앱 그리기 | 합성 | 호스트 전달 |
| :--- | :--- | :--- | :--- | :--- |
| 0 | 현재 | CPU | CPU | 스트림 복사 |
| 1 | R1 | GPU | GPU | 읽어 오기 + 스트림 복사 |
| 2 | R1 + R2 | GPU | GPU | 읽어 오기 1회, 스트림 복사 없음 |
| 3 | R3 | GPU | GPU | 복사 없음 |

단계 0은 gvx 변경 없이 GVX Desktop에서 진행합니다. 아래 요청은 단계 0을 막지 않습니다.

---

## 5. gvx 요청사항

### 5.1 R1 — 렌더 노드의 PRIME(dma-buf) 지원

**현재.** `/dev/dri/renderD128`에서 `DRM_IOCTL_PRIME_HANDLE_TO_FD`와 `DRM_IOCTL_PRIME_FD_TO_HANDLE`이 `EOPNOTSUPP`입니다. Mesa의 Wayland EGL은 GPU 버퍼를 dma-buf fd로 컴포지터에 넘기므로, GPU로 그리는 Wayland 클라이언트가 시작하지 못합니다(3.2절). 화면 없이 그려서 읽어 오는 용도(헤드리스 Chromium)는 영향이 없어서 지금까지 드러나지 않은 것으로 보입니다.

**요청.**

1. 가상 GPU 리소스를 가리키는 fd를 만드는 `PRIME_HANDLE_TO_FD`.
2. 그 fd를 같은 프로세스나 다른 게스트 프로세스의 DRM fd에서 손잡이로 되돌리는 `PRIME_FD_TO_HANDLE`. 호스트 렌더러에서는 한 리소스를 두 컨텍스트가 함께 쓰게 됩니다.
3. 그 fd가 게스트 안의 유닉스 소켓 `SCM_RIGHTS`로 전달되는 것.

호스트로 fd를 내보내는 것은 요청하지 않습니다. 전부 게스트 안, Sentry 안의 일입니다.

**수용 기준.** `-gpu=virgl`, Debian 13 게스트에서:

- `eglinfo -p surfaceless`에 `EGL_EXT_image_dma_buf_import`와 `EGL_MESA_image_dma_buf_export`가 보입니다.
- `eglinfo -p gbm`이 초기화됩니다.
- `weston --backend=headless --renderer=gl` 로그가 `dmabuf support: yes`이고, 그 위에서 `weston-simple-egl`과 `weston-simple-dmabuf-egl`이 동작합니다.
- `WLR_BACKENDS=headless WLR_RENDERER=gles2 labwc`가 시작되고 `zwp_linux_dmabuf_v1`을 광고합니다(현재 동작 여부는 시험하지 않았습니다).

**질문.**

- 거부 목록의 다른 ioctl 58개는 `EACCES`인데 PRIME 2개와 syncobj 12개만 `EOPNOTSUPP`입니다. 보안 경계로 막은 것인지, 아직 구현하지 않은 것인지 알고 싶습니다.
- `DRM_IOCTL_SYNCOBJ_*`도 전부 거부됩니다. venus(Vulkan) 클라이언트나 명시적 동기화에 필요할 수 있는데, R1과 함께 봐야 하는지 판단을 부탁드립니다. 저희는 venus 경로를 시험하지 않았습니다.

### 5.2 R2 — 게스트와 호스트가 함께 매핑하는 공유 메모리 영역

**현재.** 게스트의 메모리를 호스트 프로세스가 직접 볼 방법이 없습니다. bind mount의 파일은 `MAP_SHARED`여도 쓰기 반영으로만 호스트에 나갑니다(3.2절). 그래서 프레임을 스트림으로 복사합니다.

`pkg/gvx/shm`의 `Importer`가 호스트 공유 메모리를 게스트에 매핑하는 기능을 이미 갖고 있고 GPU 확장이 이를 씁니다. 다만 CLI 사용자가 쓸 수 있는 입구가 없습니다.

**요청.** `rungvx run`에서 이름 붙은 공유 메모리 영역을 만들고 게스트에 매핑 가능한 파일로 노출하는 옵션입니다. 형태는 예시입니다.

```
rungvx run --shm name=display,size=64m,dst=/run/gvx/display …
```

- 게스트: `dst`를 열어 `MAP_SHARED`로 매핑합니다. 쓰기가 호스트의 같은 페이지에 바로 보입니다.
- 호스트: `rungvx`를 실행한 프로세스가 같은 영역을 매핑할 수단이 필요합니다. 호스트 쪽 경로나 이름을 지정하는 방식, 또는 제어 소켓(`-S`)으로 fd를 받는 방식 어느 쪽이든 좋습니다.
- 필요한 권한은 읽기·쓰기뿐이고 `PROT_EXEC`는 필요 없습니다. 크기는 고정이면 됩니다.

**우리가 쓰는 방식.** 영역에 화면 버퍼 2~3개를 두고, 에이전트가 바뀐 부분을 써 넣은 뒤 `exec` 입출력으로 "버퍼 k, 순번 n, 바뀐 사각형"만 알립니다. 호스트는 그 영역에서 바로 텍스처로 올립니다. 호스트는 영역의 내용을 신뢰하지 않는 픽셀로만 다룹니다.

**수용 기준.**

- 게스트가 영역에 쓴 값이 `msync` 없이 호스트 매핑에서 보입니다.
- 3장의 시험(1080p 프레임을 60 Hz로 쓰기)에서 게스트 쪽 프레임당 비용이 메모리 쓰기 수준입니다.
- 샌드박스 종료 때 영역이 정리되고, 크기가 샌드박스별 한도에 포함됩니다.

**질문.**

- `Importer`의 신뢰 규칙은 "신뢰할 수 없는 호스트 워커가 소유한 메모리"를 전제로 합니다. 여기서는 소유자가 `rungvx` 자신이거나 실행한 프로세스입니다. 잠금(lockdown) 모델에서 허용 가능한 형태가 무엇인지 알고 싶습니다.
- `Importer`의 실제 백엔드는 지금 `hvf`뿐이고 나머지는 "첫 생산자와 함께" 추가한다고 되어 있습니다. 이 요청이 Linux `systrap`·`kvm`, Windows `whpx`·`winsystrap`의 첫 생산자가 될 수 있는지요.
- checkpoint·restore와 함께 쓸 수 있으면 좋습니다(내용은 버려져도 됩니다). GPU 확장처럼 checkpoint를 막아야 한다면 그 제약을 알려 주세요.

### 5.3 R3 — GPU 버퍼를 호스트 표면으로 내보내기 (로드맵 Phase 3)

**현재.** `docs/moonshots.md`의 Phase 3 "Display presentation to the host desktop"은 시작 전이고, 방식 비교부터 하도록 되어 있습니다. 후보 중 Wayland cross-domain 브리지에는 "OS별 호스트 컴포지터" 비용이 적혀 있습니다.

**제안.** Phase 3을 둘로 나누면 gvx 쪽 범위가 줄어듭니다.

- gvx가 맡는 것: 게스트가 지정한 GPU 버퍼를 호스트 OS의 공유 표면으로 내보내고, 프레임 갱신을 알리는 것.
- 임베더(GVX Desktop)가 맡는 것: 그 표면을 자기 창에 그리는 것, 입력, 창 관리.

이렇게 하면 gvx는 호스트 컴포지터나 창 코드를 갖지 않아도 됩니다.

**필요한 것.**

1. 게스트가 "이 리소스가 지금 화면 내용"이라고 알리는 수단. cross-domain 컨텍스트든, 가상 카드 노드의 scanout이든, 전용 ioctl이든 형태는 가리지 않습니다. 호출하는 쪽은 게스트 컴포지터나 우리 에이전트입니다.
2. 렌더러가 그 버퍼를 내보내는 것. macOS는 IOSurface, Windows는 DXGI 공유 핸들, Linux는 dma-buf fd.
3. 그 핸들과 프레임 알림(순번, 바뀐 영역, 동기화)을 `rungvx`를 실행한 프로세스에 전달하는 인터페이스.

**수용 기준.** GPU로 합성한 게스트 화면이 픽셀 읽기 없이 임베더 창에 표시됩니다. 로드맵의 "Electron 창 확인"은 방식 A에서는 게스트 화면 안의 Electron 창으로 충족됩니다.

**질문.** 이 분리가 Phase 3의 방향과 맞는지, 그리고 지금 0으로 보고하는 `VIRTGPU_PARAM_CROSS_DEVICE`와 cross-domain capset에 대한 계획이 있는지 알고 싶습니다.

### 5.4 우선순위와 근거

1. **R1.** 우회할 방법이 없습니다. 브라우저와 GL 앱이 GPU를 쓰려면 반드시 필요하고, 변경 범위가 Sentry의 렌더 노드와 렌더러의 리소스 공유로 한정됩니다.
2. **R2.** GPU와 무관하게 모든 화면 전달에서 스트림 복사를 없앱니다. GPU 확장이 없는 Linux·Windows 호스트에도 효과가 있습니다. R1과 합치면 GPU로 합성한 화면을 공유 영역으로 한 번 읽어 오는 구조가 되어 R3의 대부분을 대신합니다.
3. **R3.** 가장 큰 작업입니다. 4K나 전체 화면이 계속 바뀌는 경우에만 R1 + R2와 차이가 날 것으로 예상합니다.

---

## 6. 확인하지 못한 것

- 에이전트의 연속 스트림(바뀐 영역만 계속 전송)은 구현하지 않았습니다. 화면 읽기와 입력을 각각 한 번씩 확인했습니다.
- 5장의 "필요한 것"은 소스 구조와 crosvm 선례를 근거로 한 추정입니다. gvx 내부 설계와 맞지 않는 부분이 있을 수 있습니다.
- venus(Vulkan) 경로, Qt, Xwayland는 확인하지 않았습니다. Xwayland는 `xeyes` 프로세스가 떴지만 화면에서 창을 보지 못했습니다.
- 한글 입력(IME), 클립보드, HiDPI 배율은 시험하지 않았습니다.
- Linux·Windows 호스트에서는 아무것도 실행하지 않았습니다. 모든 실험은 macOS arm64입니다.
- GPU 확장을 켠 상태에서 GL 앱이 CPU 렌더링으로 내려가 정상 동작하는지는 확인하지 않았습니다. 확인한 것은 `weston-simple-egl`이 죽는다는 것뿐입니다.
