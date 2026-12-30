package netif

import (
	"net"
	"strings"
)

// Standard MIB-II IANA interface types used across OS implementations.
const (
	IfTypeEthernetCSMACD   uint32 = 6
	IfTypeSoftwareLoopback uint32 = 24
	IfTypePropVirtual      uint32 = 53
	IfTypeIEEE80211        uint32 = 71
	IfTypeTunnel           uint32 = 131
	IfTypeWWANPP           uint32 = 243
	IfTypeWWANPP2          uint32 = 244
)

var virtualKeywords = []string{
	"virtual",
	"vmware",
	"virtualbox",
	"vbox",
	"hyper-v",
	"vethernet",
	"wsl",
	"docker",
	"wintun",
	"wireguard",
	"tap-windows",
	"openvpn",
	"tailscale",
	"zerotier",
	"sing-box",
	"sing-tun",
	"clash",
	"xray",
	"v2ray",
	"nordlynx",
	"loopback",
	"teredo",
	"isatap",
	"bluetooth",
	"npcap",
	"miniport",
	"tunnel",
}

// IsVirtualOrIgnored reports whether an adapter is a virtual, VPN, TUN,
// loopback, Bluetooth, or helper adapter that must never be used for
// multi-interface aggregation.
func IsVirtualOrIgnored(friendlyName, description string, ifType uint32) (bool, string) {
	switch ifType {
	case IfTypeSoftwareLoopback:
		return true, "software loopback interface"
	case IfTypeTunnel:
		return true, "tunnel interface type"
	case IfTypePropVirtual:
		return true, "proprietary virtual interface type"
	}

	nameLower := strings.ToLower(strings.TrimSpace(friendlyName))
	descLower := strings.ToLower(strings.TrimSpace(description))

	for _, kw := range virtualKeywords {
		if strings.Contains(nameLower, kw) || strings.Contains(descLower, kw) {
			return true, "matched virtual/VPN keyword: " + kw
		}
	}

	if isTunnelAlias(nameLower) {
		return true, "tunnel/wireguard interface alias"
	}

	return false, ""
}

// isTunnelAlias catches short VPN/TUN interface names such as "tun", "tun0",
// "utun3", or "wg0" without rejecting unrelated words containing "tun".
func isTunnelAlias(nameLower string) bool {
	if nameLower == "tun" || nameLower == "tap" {
		return true
	}
	for _, prefix := range []string{"tun", "utun", "wg"} {
		if strings.HasPrefix(nameLower, prefix) && len(nameLower) > len(prefix) {
			rest := nameLower[len(prefix):]
			allDigits := true
			for i := 0; i < len(rest); i++ {
				if rest[i] < '0' || rest[i] > '9' {
					allDigits = false
					break
				}
			}
			if allDigits {
				return true
			}
		}
	}
	return false
}

// ClassifyLink determines the physical link kind and whether the link is likely
// metered (e.g., iPhone/Android USB tethering or cellular WWAN).
func ClassifyLink(friendlyName, description string, ifType uint32) (LinkKind, bool) {
	combined := strings.ToLower(friendlyName + " " + description)

	// Check USB tether markers BEFORE generic Ethernet because Windows presents
	// iPhone/Android USB tethers with IfType == IF_TYPE_ETHERNET_CSMACD (6).
	for _, kw := range []string{
		"apple mobile device",
		"remote ndis",
		"rndis",
		"usb ncm",
		"android",
		"usb ethernet",
	} {
		if strings.Contains(combined, kw) {
			return KindUSBTether, true
		}
	}

	if ifType == IfTypeWWANPP || ifType == IfTypeWWANPP2 {
		return KindCellular, true
	}
	for _, kw := range []string{
		"wwan",
		"mobile broadband",
		"cellular",
		"5g modem",
	} {
		if strings.Contains(combined, kw) {
			return KindCellular, true
		}
	}
	for _, tok := range []string{"lte", "qmi", "mbim"} {
		if containsWord(combined, tok) {
			return KindCellular, true
		}
	}

	if ifType == IfTypeIEEE80211 ||
		strings.Contains(combined, "wi-fi") ||
		strings.Contains(combined, "wifi") ||
		strings.Contains(combined, "wireless") ||
		strings.Contains(combined, "802.11") {
		return KindWiFi, false
	}

	if ifType == IfTypeEthernetCSMACD || strings.Contains(combined, "ethernet") {
		return KindEthernet, false
	}

	return KindUnknown, false
}

// containsWord reports whether token appears in s bounded by non-alphanumeric
// characters (preventing e.g. "lte" from matching "Realtek").
func containsWord(s, token string) bool {
	if token == "" {
		return false
	}
	offset := 0
	for {
		idx := strings.Index(s[offset:], token)
		if idx < 0 {
			return false
		}
		start := offset + idx
		end := start + len(token)
		leftOK := start == 0 || !isAlphaNum(s[start-1])
		rightOK := end == len(s) || !isAlphaNum(s[end])
		if leftOK && rightOK {
			return true
		}
		offset = start + 1
	}
}

func isAlphaNum(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

// IsValidUsableIPv4 reports whether ip is a routable unicast IPv4 address
// suitable for outbound socket binding (rejecting nil, 0.0.0.0, 127.0.0.0/8,
// 169.254.0.0/16 APIPA link-local, and multicast).
func IsValidUsableIPv4(ip net.IP) bool {
	ip4 := ip.To4()
	if ip4 == nil {
		return false
	}
	if ip4.IsUnspecified() || ip4.IsLoopback() || ip4.IsLinkLocalUnicast() || ip4.IsLinkLocalMulticast() || ip4.IsMulticast() {
		return false
	}
	return true
}

// HasDisconnectedWiFi reports whether any non-virtual Wi-Fi interface is
// currently down, which commonly happens when Windows Connection Manager drops
// Wi-Fi upon connecting Ethernet or USB tethering.
func HasDisconnectedWiFi(all []Interface) bool {
	for _, iface := range all {
		if virt, _ := IsVirtualOrIgnored(iface.FriendlyName, iface.Description, iface.IfType); virt {
			continue
		}
		if iface.Kind == KindWiFi && !iface.IsUp {
			return true
		}
	}
	return false
}

var nonVPNVirtualKeywords = []string{
	"vmware",
	"virtualbox",
	"vbox",
	"hyper-v",
	"vethernet",
	"wsl",
	"docker",
	"loopback",
	"teredo",
	"isatap",
	"bluetooth",
	"npcap",
	"miniport",
}

var vpnKeywords = []string{
	"wintun",
	"wireguard",
	"tap-windows",
	"openvpn",
	"tailscale",
	"zerotier",
	"sing-box",
	"sing-tun",
	"clash",
	"xray",
	"v2ray",
	"nordlynx",
	"mullvad",
	"protonvpn",
	"warp",
	"cloudflare",
	"expressvpn",
	"surfshark",
	"cyberghost",
	"cisco anyconnect",
	"globalprotect",
	"fortinet",
	"fortissl",
	"mihomo",
	"nekoray",
	"v2rayn",
	"hiddify",
	"outline",
	"amnezia",
}

// IsActiveVPNAdapter reports whether ifc is an operationally UP virtual VPN or
// TUN adapter with an assigned IPv4 address or default gateway, explicitly
// excluding hypervisor/local virtual switches such as Docker, WSL, or Hyper-V.
func IsActiveVPNAdapter(ifc Interface) bool {
	if !ifc.IsUp || (ifc.LocalIPv4 == nil && len(ifc.Gateways) == 0) {
		return false
	}
	if ifc.IfType == IfTypeSoftwareLoopback {
		return false
	}

	nameLower := strings.ToLower(strings.TrimSpace(ifc.FriendlyName))
	descLower := strings.ToLower(strings.TrimSpace(ifc.Description))
	combined := nameLower + " " + descLower

	for _, kw := range nonVPNVirtualKeywords {
		if strings.Contains(combined, kw) {
			// Some VPN clients (Cisco AnyConnect) ship as "Miniport" adapters.
			if kw == "miniport" && matchesVPNKeyword(combined) {
				continue
			}
			return false
		}
	}

	if ifc.IfType == IfTypeTunnel || isTunnelAlias(nameLower) {
		return true
	}
	if matchesVPNKeyword(combined) {
		return true
	}
	return containsWord(combined, "vpn")
}

func matchesVPNKeyword(combined string) bool {
	for _, kw := range vpnKeywords {
		if strings.Contains(combined, kw) {
			return true
		}
	}
	return false
}

// DetectActiveVPNAdapter scans discovered adapters and returns the first active
// VPN/TUN adapter when present.
func DetectActiveVPNAdapter(all []Interface) (Interface, bool) {
	for _, ifc := range all {
		if IsActiveVPNAdapter(ifc) {
			return ifc, true
		}
	}
	return Interface{}, false
}
