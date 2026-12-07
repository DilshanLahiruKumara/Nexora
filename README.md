# Nexora

**Nexora** is an open-source, Windows 11-first All-in-One Download Manager combining IDM-class segmented downloads with **driverless multi-network bandwidth aggregation** (no VPN, no virtual TUN/Wintun driver, no Administrator privileges).

## Locked Technology Stack

- **Core Engine & Daemon:** Go (pure Go, `CGO_ENABLED=0` where possible)
- **Windows Networking:** `golang.org/x/sys/windows` (`GetAdaptersAddresses`, `IP_UNICAST_IF`, `GetIfEntry2Ex`, `NotifyIpInterfaceChange`, `SetThreadExecutionState`, DPAPI)
- **HTTP Transport:** Forced HTTP/1.1 (`ForceAttemptHTTP2: false`, empty `TLSNextProto`) for ranged multi-interface transfers
- **Persistence (Phase 1.2+):** `modernc.org/sqlite` (zero CGO) in WAL mode + CRC32C per-block verification
- **Desktop UI (Phase 2 → 3):** React + TypeScript, packaged via Wails in Phase 3
- **Browser Extension (Phase 2):** Manifest V3 (TypeScript) via Native Messaging + Named Pipes

## Current Status: Milestone 1.1 (Multi-Interface Discovery, Socket Binding & Egress Probe)

Milestone 1.1 proves the foundational networking primitives on Windows 11:
- Physical adapter discovery via `GetAdaptersAddresses` (`AF_INET`, `GAA_FLAG_INCLUDE_GATEWAYS`)
- Strict filtering of virtual, VPN, TUN, loopback, and Bluetooth adapters
- Accurate USB tether (`KindUSBTether`) and cellular (`KindCellular`) classification with metered flags
- Per-socket OS binding using `LocalAddr` + `IP_UNICAST_IF` (network byte order `htonl`)
- Per-interface pure-Go Geo-DNS (`net.Resolver{PreferGo: true}`) bound to the target adapter
- Egress verification (`https://1.1.1.1/cdn-cgi/trace`, fallback `https://api.ipify.org`) paired with OS-level `GetIfEntry2Ex` byte-counter deltas

## Quick Start (Milestone 1.1)

```powershell
# Run static checks and unit tests
go vet ./...
go test -v ./...

# Build the CLI binary
go build -o bin/nexora.exe ./cmd/nexora

# Probe all active physical IPv4 interfaces concurrently
.\bin\nexora.exe probe

# Include filtered/ignored adapters for diagnostics
.\bin\nexora.exe probe --all

# Output machine-readable JSON
.\bin\nexora.exe probe --json
```

## Documentation

- [Engineering Rules & Pitfall Defenses](AGENT_RULES.md)
- [System Architecture](docs/ARCHITECTURE.md)
- [Master 4-Phase Roadmap](docs/ROADMAP.md)
