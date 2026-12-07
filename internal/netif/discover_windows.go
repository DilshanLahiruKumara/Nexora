//go:build windows

package netif

import (
	"fmt"
	"net"
	"sort"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	initialAdapterBufSize = 15 * 1024
	maxAdapterBufRetries  = 5
	unknownLinkSpeed      = ^uint64(0)
)

// DiscoverActiveIPv4 returns all active, non-virtual physical IPv4 interfaces
// that have an operational Up status, usable IPv4 address, and default gateway.
func DiscoverActiveIPv4() ([]Interface, error) {
	all, err := DiscoverAllIPv4()
	if err != nil {
		return nil, err
	}
	active := make([]Interface, 0, len(all))
	for _, iface := range all {
		if !iface.Filtered {
			active = append(active, iface)
		}
	}
	return active, nil
}

// DiscoverAllIPv4 enumerates all Windows IPv4 adapters via GetAdaptersAddresses,
// classifying each adapter and marking Filtered + FilterReason for any adapter
// excluded from active aggregation.
func DiscoverAllIPv4() ([]Interface, error) {
	const flags = windows.GAA_FLAG_INCLUDE_GATEWAYS

	bufLen := uint32(initialAdapterBufSize)
	var buf []byte

	for attempt := 0; attempt < maxAdapterBufRetries; attempt++ {
		buf = make([]byte, bufLen)
		aa := (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0]))
		err := windows.GetAdaptersAddresses(windows.AF_INET, flags, 0, aa, &bufLen)
		if err == nil {
			return parseAdapters((*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0]))), nil
		}
		if err != windows.ERROR_BUFFER_OVERFLOW {
			return nil, fmt.Errorf("GetAdaptersAddresses: %w", err)
		}
	}

	return nil, fmt.Errorf("GetAdaptersAddresses: buffer overflow after %d attempts", maxAdapterBufRetries)
}

func parseAdapters(head *windows.IpAdapterAddresses) []Interface {
	var out []Interface
	for aa := head; aa != nil; aa = aa.Next {
		friendly := windows.UTF16PtrToString(aa.FriendlyName)
		desc := windows.UTF16PtrToString(aa.Description)
		guid := cstrToString(aa.AdapterName, 256)
		mac := formatMAC(aa.PhysicalAddress[:], aa.PhysicalAddressLength)
		kind, metered := ClassifyLink(friendly, desc, aa.IfType)

		localIP := extractFirstUsableIPv4(aa.FirstUnicastAddress)
		gateways := extractGateways(aa.FirstGatewayAddress)
		dnsServers := extractDNSServers(aa.FirstDnsServerAddress)

		rxSpeed := aa.ReceiveLinkSpeed
		if rxSpeed == unknownLinkSpeed {
			rxSpeed = 0
		}
		txSpeed := aa.TransmitLinkSpeed
		if txSpeed == unknownLinkSpeed {
			txSpeed = 0
		}

		isUp := aa.OperStatus == windows.IfOperStatusUp
		filtered, reason := evaluateFilter(friendly, desc, aa.IfType, aa.IfIndex, isUp, localIP, gateways)

		out = append(out, Interface{
			GUID:              guid,
			MAC:               mac,
			IfIndex:           aa.IfIndex,
			LUID:              aa.Luid,
			FriendlyName:      friendly,
			Description:       desc,
			IfType:            aa.IfType,
			OperStatus:        aa.OperStatus,
			IsUp:              isUp,
			Kind:              kind,
			LikelyMetered:     metered,
			LocalIPv4:         localIP,
			Gateways:          gateways,
			DNSServers:        dnsServers,
			ReceiveLinkSpeed:  rxSpeed,
			TransmitLinkSpeed: txSpeed,
			Filtered:          filtered,
			FilterReason:      reason,
		})
	}

	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Filtered != out[j].Filtered {
			return !out[i].Filtered
		}
		if out[i].LikelyMetered != out[j].LikelyMetered {
			return !out[i].LikelyMetered
		}
		return out[i].IfIndex < out[j].IfIndex
	})

	return out
}

func evaluateFilter(friendly, desc string, ifType, ifIndex uint32, isUp bool, localIP net.IP, gateways []net.IP) (bool, string) {
	if virt, reason := IsVirtualOrIgnored(friendly, desc, ifType); virt {
		return true, reason
	}
	if !isUp {
		return true, "adapter is not operational (down)"
	}
	if ifIndex == 0 {
		return true, "missing IPv4 interface index"
	}
	if localIP == nil {
		return true, "no usable unicast IPv4 address"
	}
	if len(gateways) == 0 {
		return true, "no IPv4 default gateway"
	}
	return false, ""
}

func extractFirstUsableIPv4(head *windows.IpAdapterUnicastAddress) net.IP {
	for u := head; u != nil; u = u.Next {
		if ip := copyUsableIPv4(u.Address); ip != nil {
			return ip
		}
	}
	return nil
}

func extractGateways(head *windows.IpAdapterGatewayAddress) []net.IP {
	var gateways []net.IP
	seen := make(map[string]struct{})
	for g := head; g != nil; g = g.Next {
		ip := copyUsableIPv4(g.Address)
		if ip == nil {
			continue
		}
		key := ip.String()
		if _, ok := seen[key]; !ok {
			seen[key] = struct{}{}
			gateways = append(gateways, ip)
		}
	}
	return gateways
}

func extractDNSServers(head *windows.IpAdapterDnsServerAdapter) []net.IP {
	var servers []net.IP
	seen := make(map[string]struct{})
	for d := head; d != nil; d = d.Next {
		ip := copyUsableIPv4(d.Address)
		if ip == nil {
			continue
		}
		key := ip.String()
		if _, ok := seen[key]; !ok {
			seen[key] = struct{}{}
			servers = append(servers, ip)
		}
	}
	return servers
}

// copyUsableIPv4 safely extracts an IPv4 address from a Windows SocketAddress
// and copies it into an independent 4-byte slice so the underlying buffer from
// GetAdaptersAddresses is never retained.
func copyUsableIPv4(sa windows.SocketAddress) net.IP {
	if sa.Sockaddr == nil {
		return nil
	}
	raw := sa.IP()
	if !IsValidUsableIPv4(raw) {
		return nil
	}
	ip4 := raw.To4()
	copied := make(net.IP, net.IPv4len)
	copy(copied, ip4)
	return copied
}

func formatMAC(raw []byte, length uint32) string {
	if length == 0 || int(length) > len(raw) {
		return ""
	}
	parts := make([]string, length)
	for i := uint32(0); i < length; i++ {
		parts[i] = fmt.Sprintf("%02X", raw[i])
	}
	return strings.Join(parts, ":")
}

func cstrToString(p *byte, maxLen int) string {
	if p == nil || maxLen <= 0 {
		return ""
	}
	buf := make([]byte, 0, 64)
	for i := 0; i < maxLen; i++ {
		b := *(*byte)(unsafe.Add(unsafe.Pointer(p), i))
		if b == 0 {
			break
		}
		buf = append(buf, b)
	}
	return string(buf)
}
