# Nexora

[![License: MIT](https://img.shields.io/badge/License-MIT-06B6D4.svg)](LICENSE)
[![Go: Zero-CGO](https://img.shields.io/badge/Go-CGO__ENABLED%3D0-00ADD8.svg)](go.mod)
[![Platform: Windows 11](https://img.shields.io/badge/Platform-Windows%2010%2F11%20x64-10B981.svg)](docs/ARCHITECTURE.md)
[![Release: v1.0.0](https://img.shields.io/badge/Release-v1.0.0-38BDF8.svg)](docs/ROADMAP.md)

**Nexora** is a pure-Go, zero-CGO, **Windows 11-first All-in-One Download Manager** uniting full IDM-class productivity with **driverless multi-network bandwidth aggregation**.

Plug in Wi-Fi + Ethernet + USB phone tethering side by side and combine their bandwidth on supported HTTP/HTTPS/HLS/DASH downloads — **no VPN subscription, no virtual TUN/Wintun driver, and zero Administrator privileges required.**

---

## Why Nexora?

| Capability | Nexora v1.0 | IDM | Speedify | Free Download Manager |
| :--- | :---: | :---: | :---: | :---: |
| **Driverless Multi-NIC Aggregation** (`IP_UNICAST_IF`) | Yes | No | Requires VPN + Driver | No |
| **Zero Admin Install & Runtime (`HKCU` Only)** | Yes | Partial | No (Driver) | Optional |
| **Live Per-Interface X-Ray Block Map & Speed Graph** | Yes | No | Limited | No |
| **BitTorrent + Strict Single-Interface Kill-Switch** | Yes (Zero-CGO) | No | VPN Kill-Switch | Yes (No NIC Pinning) |
| **Multi-NIC HLS/DASH + AES-128 & FFmpeg Muxing** | Yes | Single NIC | Tunnel Overhead | Limited |
| **Chrome uTLS Fingerprinting over Bound NICs** | Yes | Native WinINet | N/A | No |
| **Open Source & Reproducible (`CGO_ENABLED=0`)** | **MIT** | Proprietary | Proprietary | Closed Source |

---

## Verified Real-World & Chaos Benchmarks

Every number below comes directly from verified test runs in this repository:

- **Real Dual-ISP Live Aggregation (`nexora bench`, Wi-Fi + Ethernet 2):**
  - **99.6% aggregation efficiency** (`4.62 MiB/s` combined throughput)
  - **12.62 MiB peak heap RAM**, SHA-256 integrity verified end-to-end
- **Live Desktop UI Dual-ISP Run (Wi-Fi + Ethernet 2):**
  - **7.93 MiB/s** sustained aggregate throughput with **7 automatic tail-steals** (`Test` verified SHA-256)
- **Sliding-Window Disk & Memory Bounds (`TestChaosMemoryBound256MiBSlidingWindow`):**
  - Sustained **357–522 MiB/s** synthetic transfer on a 264 MiB payload with **~77–81 MiB peak Go heap RAM** (256 MiB coalescing window avoids NTFS zero-fill stalls)
- **Crash & Torn-Write Resilience (`TestChaosCrashRecovery25Cycles`):**
  - **25 / 25** randomized mid-flight kill + partial/corrupt `.part` recovery cycles completed with **0 bytes lost** (`modernc.org/sqlite` WAL + CRC32C block journal)

---

## Architecture Overview

```text
+-------------------------------------------------------------------------+
|                    Native Desktop Window (nexora-gui.exe)               |
|    Win32 + WebView2 (go-webview2, Zero-CGO) • Embedded React/Tailwind   |
+------------------------------------+------------------------------------+
                                     | 127.0.0.1 REST + WebSocket
                                     | (Bearer Token + Host/Origin ACL)
+------------------------------------v------------------------------------+
|                      Background Daemon (nexora.exe)                     |
|  Windows Tray (Shell_NotifyIconW) • ACL Named Pipe IPC (Browser MV3)    |
+-----------+---------------------------+-------------------------+-------+
            |                           |                         |
+-----------v-----------+   +-----------v-----------+   +---------v-------+
| Multi-NIC HTTP/Media  |   | BitTorrent Engine     |   | SQLite WAL +    |
| • IP_UNICAST_IF bind  |   | • anacrolix/torrent   |   | DPAPI Storage   |
| • Bound DoH + uTLS    |   | • Single Unlimited NIC|   | • CRC32C Blocks |
| • HLS / DASH / FFmpeg |   | • OS Metered Kill-Sw. |   | • Safe Cookies  |
+-----------------------+   +-----------------------+   +-----------------+
```

### Signature Engineering Guarantees
1. **Strict Zero-CGO Core (`CGO_ENABLED=0`):** Pure-Go Win32 syscalls (`golang.org/x/sys/windows`), pure-Go SQLite (`modernc.org/sqlite`), pure-Go BitTorrent (`anacrolix/torrent`), and pure-Go WebView2 bindings (`go-webview2`).
2. **Boost Budget & Polite Mode:** Never blow through metered hotspot quotas (reservations + non-metered tail stealing) and automatically yield via zero-admin gateway RTT probes during gaming/calls.
3. **Single-Interface Torrent Kill-Switch:** BitTorrent/Magnet transfers bind strictly to a chosen unlimited adapter (`IP_UNICAST_IF` + `LocalAddr`) and freeze cleanly (`paused_killswitch`) if that interface drops.
4. **Hardened Security:** Loopback-only HTTP with random 256-bit Bearer token (`%LOCALAPPDATA%\Nexora\daemon.json` owner-only Windows DACL), owner-ACL Windows Named Pipes (`\\.\pipe\nexora-daemon-<sid>`), Windows DPAPI encrypted cookies/headers, and expired-link refresh verified by 64 KiB sample SHA-256 hashes.

---

## Quick Start (Windows 10 / 11 x64)

### Option 1: Per-User Installer (No Admin Required)
Run `Nexora-Setup-v1.0.0-windows-amd64.exe` from Releases — installs cleanly into `%LOCALAPPDATA%\Programs\Nexora`, optionally adds `nexora.exe` to your user `PATH`, and launches the native Desktop Window (`nexora-gui.exe`).

### Option 2: Portable ZIP or Native Window
Extract `nexora-v1.0.0-windows-amd64-portable.zip` anywhere and launch:

```powershell
.\nexora-gui.exe
```

`nexora-gui.exe` automatically starts `nexora.exe daemon` in the background (zero console window flash), hosts the React UI in a native WebView2 window with Nexora taskbar branding, and leaves the tray daemon running when closed.

### Option 3: CLI Power Commands

```powershell
# Inspect physical adapters, metered flags, and verified external egress IPs
.\bin\nexora.exe probe

# Multi-interface segmented HTTP/HTTPS download
.\bin\nexora.exe download --url https://example.com/archive.iso --out .\archive.iso

# Multi-NIC media extraction & HLS/DASH download (uses optional yt-dlp + ffmpeg sidecars)
.\bin\nexora.exe tools status
.\bin\nexora.exe media probe --url https://example.com/video-page
.\bin\nexora.exe media download --url https://example.com/video-page

# BitTorrent / Magnet download bound to a specific unlimited interface
.\bin\nexora.exe torrent add "magnet:?xt=urn:btih:..." --iface "<adapter-id>"

# Multi-NIC aggregation benchmark
.\bin\nexora.exe bench --url https://speed.hetzner.de/100MB.bin

# Register HKCU Native Messaging Host across all 7 browsers (zero admin required)
.\bin\nexora.exe install-native-host --auto
.\bin\nexora.exe ui
```

---

## Browser Extension (Chrome / Edge / Firefox & Chromium Forks)

Install directly from any official store — official Store IDs are permanently embedded in Nexora v1.2.2 and pre-configured automatically by `Nexora-Setup.exe` and `nexora install-native-host --auto` across Chrome, Edge, Brave, Vivaldi, Opera, Chromium, and Firefox:

- **Chrome Web Store** (Chrome, Brave, Opera, Vivaldi, Chromium): [Nexora — Download Manager & Media Detector](https://chromewebstore.google.com/detail/acndbinkfmakejpabikfkhhbmmbbicii) (`acndbinkfmakejpabikfkhhbmmbbicii`)
- **Microsoft Edge Add-ons**: [Nexora Download Manager](https://microsoftedge.microsoft.com/addons/detail/odpeamgoacnacdcoejdfdecohgjpmafm) (`odpeamgoacnacdcoejdfdecohgjpmafm`)
- **Mozilla Firefox Add-ons (AMO)**: [Nexora Download Manager](https://addons.mozilla.org/addon/nexora-download-manager/) (`nexora@dilshanlahiru.com`)

Prebuilt offline Manifest V3 archives (`nexora-extension-{chrome,edge,firefox}-v1.2.1.zip`) are also published on [GitHub Releases](https://github.com/DilshanLahiruKumara/Nexora/releases), featuring synced capture rules, Shadow DOM frosted-glass video/batch pills, authenticated cookie transfer over ACL-secured Named Pipe IPC, standalone Capture -> Live Transfer -> Download Complete mini-windows, and Expired Download Address Refresh.

---

## Building from Source

Requirements: **Go 1.26+**, **Node.js 20 LTS+**, and Windows 10/11 (Edge WebView2 Runtime is built into Windows 11). No C compiler / GCC is needed.

```powershell
git clone https://github.com/DilshanLahiruKumara/Nexora.git
cd Nexora

# Run full zero-CGO unit & chaos verification suite
$env:CGO_ENABLED = "0"
go vet ./...
go test -count=1 ./...

# Build stripped reproducible CLI, GUI, Desktop UI, Extension zips & SHA256SUMS.txt
.\scripts\build-release.ps1 -Version "1.2.2"
```

---

## Documentation

- [Engineering Rules & Pitfall Defenses](AGENT_RULES.md)
- [System Architecture](docs/ARCHITECTURE.md)
- [Master 4-Phase Roadmap](docs/ROADMAP.md)
- [Code Signing & Reproducible Builds](docs/SIGNING.md)
- [Browser Extension Privacy Policy](docs/PRIVACY_POLICY.md)
- [License (MIT)](LICENSE)
