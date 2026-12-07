# Nexora Master 4-Phase Roadmap

## Phase 1 — Headless Go Multi-Interface Engine (CLI) — COMPLETE

### Milestone 1.1: Networking Primitives & Probe (Complete)
- Repo scaffold, locked stack docs (`AGENT_RULES.md`, `ARCHITECTURE.md`, `ROADMAP.md`).
- Windows adapter discovery via `GetAdaptersAddresses` (`AF_INET`, `GAA_FLAG_INCLUDE_GATEWAYS`).
- Virtual/VPN/TUN filter + iPhone/Android USB tether & cellular classification.
- `IP_UNICAST_IF` (network byte order `htonl`) + `LocalAddr` bound dialer.
- Per-interface pure-Go Geo-DNS (`PreferGo: true`) + automatic bound DoH fallback (`1.1.1.1/dns-query`, `8.8.8.8/resolve`) + forced HTTP/1.1 client.
- `GetIfEntry2Ex` 64-bit OS byte-counter verification.
- `nexora probe` CLI (`--json`, `--all`, `--timeout`), unit tests, and live verification.

### Milestone 1.2: Segmented Engine & Crash-Safe Storage (Complete)
- Download coordinator with dynamic time-sized leases and generation numbers.
- AIMD per-host concurrency control (`429` / `Retry-After` compliant).
- Upper-half tail stealing (never stealing onto metered/capped links).
- Reservation-based per-interface data caps + read-side token-bucket rate limiters.
- 256 MiB sliding-window coalescing `.part` disk writer (avoiding NTFS zero-fill stalls).
- `modernc.org/sqlite` (WAL) + CRC32C journal (`Write → Sync → CRC32C → Commit`).
- `NotifyIpInterfaceChange` / `NotifyUnicastIpAddressChange` dynamic failover & `nexora download` live CLI progress.

### Milestone 1.3: Chaos Testing & Benchmarks (Complete)
- Zero-disk synthetic Chaos HTTP Test Server (`internal/testserver` + `nexora testserver`) simulating ignored `Range`, ETag drift, `429` throttling, IP-bound signed redirects, and stalled/dropped connections.
- 25-cycle crash/torn-write recovery loop, tail-stealing verification, disk-full WAL safety, and 264 MiB sliding-window memory bound verification (< 100 MiB RAM).
- `nexora bench` multi-NIC & connection-scaling benchmark command with `GetIfEntry2Ex` scorecard.

## Phase 2 — Daily Driver Desktop MVP — COMPLETE
- **Milestone 2.1 (Complete):**
  - Background tray daemon (`nexora daemon`, pure-Go Windows `Shell_NotifyIconW`) + `nexora ui` (Edge WebView2 App Window).
  - `127.0.0.1` session-authenticated REST & WebSocket API (`daemon.json` owner-only Windows DACL, `Origin`/`Host` + Bearer validation).
  - Persistent SQLite WAL job queue, time-window scheduler, auto-categorization, post-queue power hook.
  - **Boost Budget**, **Polite Mode**, **Reliability Score & Recipes**, and embedded **React + TypeScript + Tailwind UI** with **Live Per-Interface X-Ray** block map & multi-line speed graph.
- **Milestone 2.2 (Complete):**
  - Chrome Web Store compliant Manifest V3 Browser Extension (`extensions/browser/` building `dist/chrome`, `dist/edge`, `dist/firefox`) with smart download interception, authenticated cookie/header transfer, and passive HTML5 media stream detector.
  - ACL-secured Windows Named Pipe IPC (`\\.\pipe\nexora-daemon-<sid>`), stdio Native Messaging Host (`nexora --native`), and admin-free `HKCU` registration (`nexora install-native-host` / `uninstall-native-host`).
  - Windows DPAPI credential encryption (`CryptProtectData` / `CryptUnprotectData`), strict secret redaction, and Expired Download Address Refresh with 64 KiB sample-block SHA-256 verification.

## Phase 3 — Media, Torrents & Native Packaging (V1) — COMPLETE
- **Milestone 3.1 (Complete):**
  - Optional Chrome TLS fingerprinting (`github.com/refraction-networking/utls`, ALPN forced `http/1.1`) routed strictly over bound `IP_UNICAST_IF` + `LocalAddr` dialers with automatic 403 retry fallback.
  - Extractor-only `yt-dlp` metadata engine (`--dump-single-json`), temporary owner-ACL cookie files, and strict DRM / live-stream rejection (`ErrDRMProtected`, `ErrLiveStreamUnsupported`).
  - Native Go HLS (`.m3u8` master/variant/fMP4/byterange + pure-Go AES-128-CBC decryption) and DASH (`.mpd` `SegmentTemplate`/`SegmentTimeline`/`SegmentList`) multi-interface segment scheduler with SQLite WAL segment resume, Boost Budget, and Polite Mode.
  - `FFmpeg` lossless remuxer, audio extractor (`MP3 320k`, `M4A`), subtitle embedder, and real-time `-progress pipe:1` muxing telemetry (`StatusMuxing`).
  - Sidecar manager (`nexora tools status|install`), `nexora media probe|download`, Daemon REST endpoints (`/api/v1/media/probe`, `/api/v1/media/download`, `/api/v1/tools/status`), and Desktop UI **Media & Video** tab + rolling EWMA Speed Graph scale + custom Nexora SVG favicon.
- **Milestone 3.2 (Complete):**
  - Pure-Go `anacrolix/torrent` BitTorrent & Magnet engine (`internal/torrent/`) pinned strictly to a single unlimited interface (`IP_UNICAST_IF` + `LocalAddr`) with a hard OS-monitored **Kill-Switch** (`paused_killswitch`, zero metered data leak), selective file downloading, seed ratio caps, and `nexora torrent` CLI.
  - Full IDM backend parity: live per-connection worker telemetry (`WorkerProgress`), live per-job speed cap & completion actions (`Open File`, `Open Folder`, `Shutdown`), multi-queue Sun–Sat day-of-week scheduler with retries & post-queue actions, custom editable category rules, batch IPC (`add_batch_downloads`), and optional `confirm_browser_downloads` confirmation flow.
  - Chrome Web Store compliant MV3 Extension v0.6.0 (`chrome`/`edge`/`firefox`) with Shadow DOM in-page overlays (Floating Video Pill, Batch Link Selection Pill, Top-Right Mini Progress Card) & 3 context menus.
  - Redesigned Desktop UI: expandable IDM-style Categories Tree, 3-tab `JobInspector` (Live Per-Connection Breakdown Table + pulsing X-Ray + live Speed Limiter + On Completion), `DownloadInfoModal`, `TorrentsView` (with Kill-Switch shield), `SchedulerView` (with Sun–Sat day pills), and compact/detailed multi-select bulk actions.
- **Milestone 3.3 (Complete):**
  - Native Windows GUI window executable (`cmd/nexora-gui`, pure-Go `go-webview2`, `-H=windowsgui`, zero console flash, single-instance foreground activation, automatic daemon lifecycle, Edge `--app=` fallback).
  - Multi-resolution brand icon generator (`scripts/gen_icon.go` -> `assets/nexora.ico` 16/32/48/64/128/256 + extension PNGs), embedded Windows `.syso` Version/Icon/Manifest resources (`PerMonitorV2` DPI awareness, `longPathAware`), and custom tray/taskbar icon loading.
  - Zero-admin Windows startup toggle (`HKCU\Software\Microsoft\Windows\CurrentVersion\Run`), per-user Inno Setup 6 installer (`installer/nexora.iss`, `PrivilegesRequired=lowest`), reproducible release pipeline (`scripts/build-release.ps1` + `SHA256SUMS.txt`), GitHub Actions CI/CD (`.github/workflows/ci.yml`, `release.yml`), and SignPath Foundation signing guide (`docs/SIGNING.md`).

## Phase 4 — Pro Ecosystem (V2)
- Per-download HTTP/SOCKS5 proxy routing.
- Authenticated Remote Web Dashboard & Telegram Bot control.
- Linux (`SO_BINDTODEVICE`) and macOS (`IP_BOUND_IF`) `netif`/`dialer` implementations.
