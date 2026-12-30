package netif

import (
	"net"
	"testing"
)

func TestIsVirtualOrIgnored(t *testing.T) {
	tests := []struct {
		name        string
		friendly    string
		description string
		ifType      uint32
		wantIgnored bool
	}{
		{
			name:        "physical wifi",
			friendly:    "Wi-Fi",
			description: "MediaTek Wi-Fi 6E MT7902 Wireless LAN Card",
			ifType:      IfTypeIEEE80211,
			wantIgnored: false,
		},
		{
			name:        "physical usb ethernet",
			friendly:    "Ethernet 2",
			description: "USB2.0 Ethernet Adapter",
			ifType:      IfTypeEthernetCSMACD,
			wantIgnored: false,
		},
		{
			name:        "iphone usb tether",
			friendly:    "Ethernet 3",
			description: "Apple Mobile Device Ethernet",
			ifType:      IfTypeEthernetCSMACD,
			wantIgnored: false,
		},
		{
			name:        "android rndis",
			friendly:    "Ethernet 4",
			description: "Remote NDIS based Internet Sharing Device",
			ifType:      IfTypeEthernetCSMACD,
			wantIgnored: false,
		},
		{
			name:        "loopback type",
			friendly:    "Loopback Pseudo-Interface 1",
			description: "Software Loopback Interface 1",
			ifType:      IfTypeSoftwareLoopback,
			wantIgnored: true,
		},
		{
			name:        "tunnel type",
			friendly:    "Teredo Tunneling",
			description: "Microsoft Teredo Tunneling Adapter",
			ifType:      IfTypeTunnel,
			wantIgnored: true,
		},
		{
			name:        "sing-tun adapter",
			friendly:    "tun0",
			description: "sing-tun Tunnel",
			ifType:      IfTypePropVirtual,
			wantIgnored: true,
		},
		{
			name:        "sing-tun even with other type",
			friendly:    "tun0",
			description: "sing-tun Tunnel",
			ifType:      IfTypeEthernetCSMACD,
			wantIgnored: true,
		},
		{
			name:        "tap-windows openvpn",
			friendly:    "Local Area Connection",
			description: "TAP-Windows Adapter V9",
			ifType:      IfTypeEthernetCSMACD,
			wantIgnored: true,
		},
		{
			name:        "wintun wireguard",
			friendly:    "wg0",
			description: "WireGuard Tunnel",
			ifType:      IfTypeEthernetCSMACD,
			wantIgnored: true,
		},
		{
			name:        "hyper-v vethernet",
			friendly:    "vEthernet (WSL)",
			description: "Hyper-V Virtual Ethernet Adapter",
			ifType:      IfTypeEthernetCSMACD,
			wantIgnored: true,
		},
		{
			name:        "vmware",
			friendly:    "VMware Network Adapter VMnet8",
			description: "VMware Virtual Ethernet Adapter",
			ifType:      IfTypeEthernetCSMACD,
			wantIgnored: true,
		},
		{
			name:        "virtualbox",
			friendly:    "Ethernet 5",
			description: "VirtualBox Host-Only Ethernet Adapter",
			ifType:      IfTypeEthernetCSMACD,
			wantIgnored: true,
		},
		{
			name:        "bluetooth pan",
			friendly:    "Bluetooth Network Connection",
			description: "Bluetooth Device (Personal Area Network)",
			ifType:      IfTypeEthernetCSMACD,
			wantIgnored: true,
		},
		{
			name:        "tailscale",
			friendly:    "Tailscale",
			description: "Tailscale Tunnel",
			ifType:      IfTypeEthernetCSMACD,
			wantIgnored: true,
		},
		{
			name:        "clash / xray / v2ray / nordlynx / zerotier / npcap",
			friendly:    "Clash",
			description: "Clash Meta Wintun",
			ifType:      IfTypeEthernetCSMACD,
			wantIgnored: true,
		},
		{
			name:        "non-tunnel word containing tun",
			friendly:    "Fortune LAN",
			description: "Realtek Gaming GbE Family Controller",
			ifType:      IfTypeEthernetCSMACD,
			wantIgnored: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, reason := IsVirtualOrIgnored(tc.friendly, tc.description, tc.ifType)
			if got != tc.wantIgnored {
				t.Fatalf("IsVirtualOrIgnored(%q, %q, %d) = (%v, %q), want %v",
					tc.friendly, tc.description, tc.ifType, got, reason, tc.wantIgnored)
			}
			if got && reason == "" {
				t.Fatalf("expected non-empty filter reason when ignored=true")
			}
		})
	}
}

func TestClassifyLink(t *testing.T) {
	tests := []struct {
		name        string
		friendly    string
		description string
		ifType      uint32
		wantKind    LinkKind
		wantMetered bool
	}{
		{
			name:        "iphone usb tether",
			friendly:    "Ethernet 3",
			description: "Apple Mobile Device Ethernet",
			ifType:      IfTypeEthernetCSMACD,
			wantKind:    KindUSBTether,
			wantMetered: true,
		},
		{
			name:        "android rndis",
			friendly:    "Ethernet 4",
			description: "Remote NDIS based Internet Sharing Device",
			ifType:      IfTypeEthernetCSMACD,
			wantKind:    KindUSBTether,
			wantMetered: true,
		},
		{
			name:        "usb ncm",
			friendly:    "Ethernet 6",
			description: "USB NCM Host Device",
			ifType:      IfTypeEthernetCSMACD,
			wantKind:    KindUSBTether,
			wantMetered: true,
		},
		{
			name:        "cellular wwan",
			friendly:    "Cellular",
			description: "Qualcomm Snapdragon X55 5G",
			ifType:      IfTypeWWANPP,
			wantKind:    KindCellular,
			wantMetered: true,
		},
		{
			name:        "cellular lte keyword",
			friendly:    "Cellular 2",
			description: "Sierra Wireless EM7455 LTE Modem",
			ifType:      IfTypeEthernetCSMACD,
			wantKind:    KindCellular,
			wantMetered: true,
		},
		{
			name:        "wifi",
			friendly:    "Wi-Fi",
			description: "MediaTek Wi-Fi 6E MT7902 Wireless LAN Card",
			ifType:      IfTypeIEEE80211,
			wantKind:    KindWiFi,
			wantMetered: false,
		},
		{
			name:        "ethernet",
			friendly:    "Ethernet",
			description: "Realtek PCIe GbE Family Controller",
			ifType:      IfTypeEthernetCSMACD,
			wantKind:    KindEthernet,
			wantMetered: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			kind, metered := ClassifyLink(tc.friendly, tc.description, tc.ifType)
			if kind != tc.wantKind || metered != tc.wantMetered {
				t.Fatalf("ClassifyLink(%q, %q, %d) = (%v, %v), want (%v, %v)",
					tc.friendly, tc.description, tc.ifType, kind, metered, tc.wantKind, tc.wantMetered)
			}
		})
	}
}

func TestIsValidUsableIPv4(t *testing.T) {
	tests := []struct {
		ip   net.IP
		want bool
	}{
		{nil, false},
		{net.IPv4(0, 0, 0, 0), false},
		{net.IPv4(127, 0, 0, 1), false},
		{net.IPv4(169, 254, 10, 20), false},
		{net.IPv4(224, 0, 0, 1), false},
		{net.ParseIP("fe80::1"), false},
		{net.IPv4(192, 168, 1, 50), true},
		{net.IPv4(172, 20, 10, 2), true},
		{net.IPv4(10, 0, 0, 15), true},
	}

	for _, tc := range tests {
		if got := IsValidUsableIPv4(tc.ip); got != tc.want {
			t.Fatalf("IsValidUsableIPv4(%v) = %v, want %v", tc.ip, got, tc.want)
		}
	}
}

func TestCounterDelta(t *testing.T) {
	before := ByteCounters{RxBytes: 1000, TxBytes: 500}
	after := ByteCounters{RxBytes: 2500, TxBytes: 700}
	d := CounterDelta(before, after)
	if d.RxBytes != 1500 || d.TxBytes != 200 {
		t.Fatalf("unexpected delta: %+v", d)
	}

	// Counter reset / underflow guard.
	resetAfter := ByteCounters{RxBytes: 100, TxBytes: 50}
	d2 := CounterDelta(before, resetAfter)
	if d2.RxBytes != 0 || d2.TxBytes != 0 {
		t.Fatalf("expected clamped zero delta on counter reset, got %+v", d2)
	}
}

func TestHasDisconnectedWiFi(t *testing.T) {
	all := []Interface{
		{FriendlyName: "Wi-Fi", Kind: KindWiFi, IfType: IfTypeIEEE80211, IsUp: false},
		{FriendlyName: "Ethernet 2", Kind: KindUSBTether, IfType: IfTypeEthernetCSMACD, IsUp: true},
	}
	if !HasDisconnectedWiFi(all) {
		t.Fatalf("expected HasDisconnectedWiFi to detect down Wi-Fi adapter")
	}

	all[0].IsUp = true
	if HasDisconnectedWiFi(all) {
		t.Fatalf("expected HasDisconnectedWiFi to be false when Wi-Fi is up")
	}
}

func TestVPNMiniportAdapterDetected(t *testing.T) {
	up := func(desc string) Interface {
		return Interface{FriendlyName: "Ethernet 3", Description: desc, IfType: IfTypeEthernetCSMACD, IsUp: true, LocalIPv4: net.IPv4(10, 8, 0, 2)}
	}
	if !IsActiveVPNAdapter(up("Cisco AnyConnect Virtual Miniport Adapter for Windows x64")) {
		t.Fatal("Cisco AnyConnect not detected")
	}
	for _, desc := range []string{"WAN Miniport (IP)", "Hyper-V Virtual Ethernet Adapter", "VirtualBox Host-Only Ethernet Adapter"} {
		if IsActiveVPNAdapter(up(desc)) {
			t.Fatalf("%q treated as a VPN", desc)
		}
	}
}

func TestVPNMiniportRequiresActiveUsableAdapter(t *testing.T) {
	nic := Interface{Description: "Cisco AnyConnect Virtual Miniport Adapter", IfType: IfTypeEthernetCSMACD, IsUp: true, LocalIPv4: net.IPv4(10, 1, 1, 1)}
	down, empty, loop := nic, nic, nic
	down.IsUp = false
	empty.LocalIPv4 = nil
	loop.IfType = IfTypeSoftwareLoopback
	if _, ok := DetectActiveVPNAdapter([]Interface{down, empty, loop}); ok {
		t.Fatal("inactive, empty or loopback VPN reported")
	}
	if _, ok := DetectActiveVPNAdapter([]Interface{down, nic}); !ok {
		t.Fatal("missed active VPN miniport")
	}
}
