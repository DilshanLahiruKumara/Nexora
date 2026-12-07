# Nexora System Architecture

## 1. Overview

Nexora is a single-binary (Go) multi-network download engine and desktop manager engineered for **driverless multi-interface bandwidth aggregation** on Windows 11 (with clean OS abstraction for future Linux and macOS support).

Unlike VPN/bonding solutions that tunnel traffic through a remote relay or require Wintun/TAP drivers and Administrator privileges, Nexora performs **socket-level interface binding directly inside user-space TCP workers** using Windows `IP_UNICAST_IF` + `LocalAddr`, paired with per-interface Geo-DNS and dynamic HTTP range scheduling.

## 2. Package Architecture

### Phase 1.1 (Implemented)
- `cmd/nexora`: CLI entrypoint (`nexora probe`, `nexora version`) with human-readable and `--json` diagnostics.
- `internal/netif`:
  - `types.go`: OS-independent interface descriptors (`Interface`, `LinkKind`, `ByteCounters`, `CounterDelta`, `StableID`).
  - `filter.go`: Virtual/VPN/TUN rejection rules, physical link classification (`ethernet`, `wifi`, `usb_tether`, `cellular`), IPv4 usability checks, and Windows Connection Manager Wi-Fi drop detection.
  - `discover_windows.go`: `GetAdaptersAddresses` (`AF_INET`, `GAA_FLAG_INCLUDE_GATEWAYS`) enumeration, deep-copied IPv4 addresses, stable GUID/MAC identity.
  - `counters_windows.go`: `GetIfEntry2Ex` (`MibIfRow2`) 64-bit `InOctets`/`OutOctets` reader for OS-level packet verification.
- `internal/dialer`:
  - `sockopt_windows.go`: `IP_UNICAST_IF` (Winsock option `31`, network byte order `htonl`) socket control hook.
  - `dialer.go`: `BoundDialer` with per-interface pure-Go Geo-DNS (`net.Resolver{PreferGo: true}`) bound to the adapter, per-interface DNS cache, and forced HTTP/1.1 `http.Client`.
  - `probe.go`: Concurrent egress probe (`https://1.1.1.1/cdn-cgi/trace` + `https://api.ipify.org` fallback) measuring RTT, public IP, and `GetIfEntry2Ex` OS byte deltas, plus shared-public-IP detection.

### Phase 1.2 (Planned)
- `internal/scheduler`: Dynamic time-sized lease coordinator, generation numbers, upper-half tail stealing, AIMD host concurrency, reservation-based per-interface data caps, token-bucket rate limiters.
- `internal/storage`: 256 MiB sliding-window coalescing `.part` disk writer, `sync.Pool` aligned buffers, `SetThreadExecutionState`, long-path (`\\?\`) support.
- `internal/journal`: `modernc.org/sqlite` (WAL mode) + hardware-accelerated CRC32C block verification (`Write → Sync → CRC32C → Commit`).
- `internal/netwatch`: `NotifyIpInterfaceChange` / `NotifyUnicastIpAddressChange` hot-plug & failover watcher.

### Phase 1.3 (Planned)
- `testserver/`: Chaos HTTP server simulating ignored `Range`, ETag drift, `429` throttling, IP-bound redirects, and random socket resets.

### Phase 2–4 (Planned)
- Daemon & Queue Engine (`127.0.0.1` authenticated REST/WS API), Boost Budget, Polite Mode (gateway RTT AIMD), Reliability Score & Recipes, React + TypeScript UI (Live Per-Interface X-Ray), Manifest V3 Browser Extension (Native Messaging + Named Pipes), `yt-dlp` / `FFmpeg` / `anacrolix/torrent`, Wails packaging.

## 3. Windows Low-Level Packet Path

```text
BoundHTTPClient(iface)
  ├─ Proxy: nil (bypass system proxy)
  ├─ HTTP/1.1 forced (ForceAttemptHTTP2: false, empty TLSNextProto)
  ├─ BoundDialer.ResolveIPv4(host)
  │    └─ net.Resolver{PreferGo: true}
  │         └─ udp4/tcp4 socket bound via LocalAddr(iface.LocalIPv4) + IP_UNICAST_IF(htonl(iface.IfIndex))
  │         └─ queries iface.DNSServers -> fallback 1.1.1.1:53 / 8.8.8.8:53
  └─ tcp4 net.Dialer
       ├─ LocalAddr: iface.LocalIPv4
       └─ Control: setsockopt(IPPROTO_IP, IP_UNICAST_IF, htonl(iface.IfIndex)) before connect()
```

## 4. The 4 Killer Differentiators
1. **Boost Budget:** Rule-driven data cap policies (e.g., Ethernet-only until final 5% tail, metered tether capped at 200 MB).
2. **Polite Mode:** Application-layer gateway RTT probing with AIMD backoff so downloads never lag calls or games.
3. **Download Reliability Score & Recipes:** Pre-download 0–100 health scoring + 1-click profiles (Gaming, Mobile Data Saver, Night Unlimited).
4. **Live Per-Interface X-Ray View:** Real-time color-coded block map visualizing which physical interface downloaded each byte range.
