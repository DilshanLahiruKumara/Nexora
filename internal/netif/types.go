// Package netif provides OS-abstracted network interface discovery, filtering,
// link classification, and OS-level byte counter inspection.
package netif

import (
	"fmt"
	"net"
)

// LinkKind classifies the physical transport medium of a network interface.
type LinkKind string

const (
	KindEthernet  LinkKind = "ethernet"
	KindWiFi      LinkKind = "wifi"
	KindUSBTether LinkKind = "usb_tether"
	KindCellular  LinkKind = "cellular"
	KindUnknown   LinkKind = "unknown"
)

// Interface describes a discovered network adapter and its IPv4 configuration.
type Interface struct {
	GUID              string   `json:"guid"`
	MAC               string   `json:"mac,omitempty"`
	IfIndex           uint32   `json:"if_index"`
	LUID              uint64   `json:"luid"`
	FriendlyName      string   `json:"friendly_name"`
	Description       string   `json:"description"`
	IfType            uint32   `json:"if_type"`
	OperStatus        uint32   `json:"oper_status"`
	IsUp              bool     `json:"is_up"`
	Kind              LinkKind `json:"kind"`
	LikelyMetered     bool     `json:"likely_metered"`
	LocalIPv4         net.IP   `json:"local_ipv4,omitempty"`
	Gateways          []net.IP `json:"gateways,omitempty"`
	DNSServers        []net.IP `json:"dns_servers,omitempty"`
	ReceiveLinkSpeed  uint64   `json:"receive_link_speed_bps"`
	TransmitLinkSpeed uint64   `json:"transmit_link_speed_bps"`
	Filtered          bool     `json:"filtered"`
	FilterReason      string   `json:"filter_reason,omitempty"`
}

// StableID returns a durable identifier for the adapter across reboots and
// interface index changes, preferring GUID, then MAC, then interface index.
func (i Interface) StableID() string {
	if i.GUID != "" {
		return i.GUID
	}
	if i.MAC != "" {
		return i.MAC
	}
	return fmt.Sprintf("ifindex-%d", i.IfIndex)
}

// ByteCounters holds OS-level interface octet counters.
type ByteCounters struct {
	RxBytes uint64 `json:"rx_bytes"`
	TxBytes uint64 `json:"tx_bytes"`
}

// CounterDelta computes the non-negative byte delta between two counter
// snapshots, clamping to zero if the OS counter wrapped or reset.
func CounterDelta(before, after ByteCounters) ByteCounters {
	var delta ByteCounters
	if after.RxBytes >= before.RxBytes {
		delta.RxBytes = after.RxBytes - before.RxBytes
	}
	if after.TxBytes >= before.TxBytes {
		delta.TxBytes = after.TxBytes - before.TxBytes
	}
	return delta
}
