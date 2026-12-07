# Nexora Non-Negotiable Engineering Rules

Every subsystem and contributor (human or AI) MUST obey these invariants.

## 1. Locked Technology Stack
- **Core Engine & Daemon:** Go (latest stable). Pure-Go, zero CGO where possible.
- **Windows Low-Level Networking:** `golang.org/x/sys/windows` (`GetAdaptersAddresses`, `IP_UNICAST_IF`, `GetIfEntry2Ex`, `NotifyIpInterfaceChange`, `NotifyUnicastIpAddressChange`, `SetThreadExecutionState`, DPAPI).
- **HTTP Transport:** Forced HTTP/1.1 for ranged multi-interface transfers (`ForceAttemptHTTP2: false`, empty `TLSNextProto`), with `refraction-networking/utls` planned in Phase 2/3.
- **Persistence (Phase 1.2+):** Pure-Go SQLite (`modernc.org/sqlite`, zero CGO) in WAL mode + hardware-accelerated CRC32C per-block verification.
- **Desktop UI (Phase 2 → 3):** React + TypeScript (Edge WebView2 in Phase 2, Wails single `.exe` in Phase 3). No Rust, no Tauri, no Electron.
- **Browser Extension (Phase 2):** Manifest V3 (TypeScript) via HKCU Native Messaging + ACL-secured Windows Named Pipes.
- **Media & Torrents (Phase 3):** Sidecar `yt-dlp` (extractor-only) + `FFmpeg` + `anacrolix/torrent` (single-interface bound with kill-switch).
- **Distribution & Security:** Reproducible GitHub Actions builds, published SHA-256 checksums, SignPath Foundation OSS signing, NEVER use UPX packers, Windows DPAPI for persisted cookies/auth headers.

## 2. Windows Multi-Interface Routing (`IP_UNICAST_IF`)
- Binding `LocalAddr` alone is NOT sufficient on Windows due to route metrics and the strong-host model.
- Every bound socket MUST set `IP_UNICAST_IF` (Winsock option `31` on `IPPROTO_IP`) **BEFORE `connect()`**, passing the IPv4 interface index in **network byte order (`htonl`)** alongside binding `LocalAddr` to the adapter's IPv4 address.
- **IPv6 future note:** `IPV6_UNICAST_IF` (option `31` on `IPPROTO_IPV6`) requires **host byte order** (unlike IPv4). Phase 1 is strictly IPv4-first for determinism.
- Isolate OS-specific networking behind `internal/netif` and `internal/dialer` using build tags (`//go:build windows`), keeping the public surface ready for Linux (`SO_BINDTODEVICE`) and macOS (`IP_BOUND_IF`).

## 3. Adapter Discovery, Identity & Classification
- Enumerate via `GetAdaptersAddresses` (`AF_INET`, `GAA_FLAG_INCLUDE_GATEWAYS`).
- Identify adapters by stable **GUID / MAC address**, NEVER by friendly name or transient interface index.
- Require `OperStatus == IfOperStatusUp`, non-loopback, non-tunnel, valid non-link-local IPv4 address, and at least one valid IPv4 default gateway.
- **Strict Virtual/VPN Filter:** Reject virtual, VPN, TUN, loopback, and helper adapters (`virtual`, `vmware`, `virtualbox`, `vbox`, `hyper-v`, `vethernet`, `wsl`, `docker`, `wintun`, `wireguard`, `tap-windows`, `openvpn`, `tailscale`, `zerotier`, `sing-box`, `sing-tun`, `clash`, `xray`, `v2ray`, `nordlynx`, `loopback`, `teredo`, `isatap`, `bluetooth`, `npcap`, `miniport`, plus TUN/WG interface aliases like `tun0`).
- **Tether & Metered Detection:** Classify `apple mobile device`, `rndis`, `usb ncm`, `android`, `usb ethernet` as `usb_tether` with `LikelyMetered = true`. Mark cellular/WWAN adapters as `cellular` with `LikelyMetered = true`.
- **Same-Gateway / Same-ISP Detection:** Verify real egress via concurrent public-IP probes AND `GetIfEntry2Ex` OS byte counters. Warn clearly if two interfaces share the same public IP or if Windows Connection Manager dropped Wi-Fi when Ethernet/USB was connected.

## 4. Per-Interface Geo-DNS
- System DNS does not honor per-socket interface binding and may point to a VPN/TUN adapter.
- Every interface MUST use its own pure-Go `net.Resolver{PreferGo: true}` whose `Dial` function binds sockets (`LocalAddr` + `IP_UNICAST_IF`) to that interface and explicitly targets that adapter's configured DNS servers (falling back to `1.1.1.1:53` and `8.8.8.8:53` over the bound socket). Cache DNS results per interface.

## 5. HTTP Range, Redirects & File Integrity
- Force HTTP/1.1 (`ForceAttemptHTTP2: false`, empty `TLSNextProto`) so each worker owns an independent TCP stream.
- Always send `Accept-Encoding: identity` so byte ranges correspond directly to raw file bytes.
- Validate `206 Partial Content` AND `Content-Range` on every chunk response. If a server ignores `Range` and returns `200 OK`, NEVER write it to a chunk offset — fall back cleanly to single-stream mode.
- Resolve redirect chains independently per interface when URLs may be IP-bound/signed.
- Validate entity identity via Strong `ETag` (`If-Range`), `Last-Modified`, and `Content-Length` (tolerating edge-specific ETag differences across ISPs only when `Content-Length` + `Last-Modified` match and sample-block hash check passes).

## 6. Dynamic Lease Scheduler, Tail Stealing & NTFS Crash-Safety (Phase 1.2)
- Dynamic time-sized leases (3–5s of observed interface throughput, aligned to 4–16 MiB blocks), with monotonic lease generation numbers to reject stale writes.
- Upper-half tail stealing for idle fast workers; full duplication only for genuinely stalled leases and NEVER onto metered/capped interfaces.
- AIMD per-host concurrency control respecting `429` and `Retry-After`.
- Reservation-based data caps (`downloaded_bytes` + `reserved_bytes` tracked before issuing leases) and read-side token-bucket rate limiting.
- **NTFS Zero-Fill Trap Prevention:** NEVER `SetEndOfFile` to e.g. 100 GB and write at 90 GB without admin privileges. Keep leases strictly inside a **256 MiB moving sliding window** near the write frontier.
- Single coalescing disk writer per download with bounded backpressure channel and `sync.Pool` buffers (< 100 MB RAM even on 50–100 GB files).
- **Strict Crash-Safety Order:** `Write to .part` → `Flush/Sync` → `Compute CRC32C` → `Commit to SQLite WAL`. Atomic rename only after 100% completion and verification.
- Handle `\\?\` long paths, RFC 6266 Unicode filenames, upfront disk-space checks, FAT32 4 GB warnings, and `SetThreadExecutionState`.

## 7. Security & Privacy (Phase 2+)
- Bind local API strictly to `127.0.0.1` with random per-session token + `Origin`/`Host` validation. Never expose `0.0.0.0` unauthenticated.
- Never log cookies or auth headers; encrypt persisted credentials with Windows DPAPI.
- Keep Chrome Web Store extension generic ("Download Manager & Media Detector") without mentioning YouTube downloading.
