//go:build windows

// Package dialer provides OS-bound sockets, per-interface pure-Go DNS
// resolution, forced HTTP/1.1 clients, and concurrent egress probing.
package dialer

import (
	"encoding/binary"
	"fmt"
	"math/bits"
	"syscall"

	"golang.org/x/sys/windows"
)

const (
	// IPUnicastIF is Winsock socket option IP_UNICAST_IF (level IPPROTO_IP).
	// On Windows, IPv4 IP_UNICAST_IF expects the interface index in network byte order (htonl).
	IPUnicastIF = 31

	// IPv6UnicastIF is Winsock socket option IPV6_UNICAST_IF (level IPPROTO_IPV6).
	// Unlike IPv4, Windows expects the IPv6 interface index in host byte order.
	// Reserved for future IPv6 support; Phase 1 is strictly IPv4-first.
	IPv6UnicastIF = 31
)

// htonl converts a 32-bit unsigned integer from host byte order (little-endian
// on Windows x86/amd64/arm64) to network byte order (big-endian).
func htonl(v uint32) uint32 {
	return bits.ReverseBytes32(v)
}

// encodeIPv4UnicastIF encodes an IPv4 interface index into the exact 4-byte
// big-endian (network byte order) representation expected by IP_UNICAST_IF.
func encodeIPv4UnicastIF(ifIndex uint32) [4]byte {
	var b [4]byte
	binary.BigEndian.PutUint32(b[:], ifIndex)
	return b
}

// NewBoundControl returns a net.Dialer / net.ListenConfig Control callback
// that binds every newly created IPv4 socket to ifIndex using IP_UNICAST_IF
// before connect() is invoked.
func NewBoundControl(ifIndex uint32) func(network, address string, c syscall.RawConn) error {
	return func(network, address string, c syscall.RawConn) error {
		return bindSocketToInterface(network, address, c, ifIndex)
	}
}

func bindSocketToInterface(_, _ string, c syscall.RawConn, ifIndex uint32) error {
	if ifIndex == 0 {
		return fmt.Errorf("IP_UNICAST_IF: interface index must be non-zero")
	}
	if c == nil {
		return fmt.Errorf("IP_UNICAST_IF: raw connection is nil")
	}

	optBytes := encodeIPv4UnicastIF(ifIndex)
	var sockErr error
	if err := c.Control(func(fd uintptr) {
		sockErr = windows.Setsockopt(
			windows.Handle(fd),
			windows.IPPROTO_IP,
			IPUnicastIF,
			&optBytes[0],
			int32(len(optBytes)),
		)
	}); err != nil {
		return fmt.Errorf("raw socket control: %w", err)
	}
	if sockErr != nil {
		return fmt.Errorf("setsockopt(IP_UNICAST_IF=%d): %w", ifIndex, sockErr)
	}
	return nil
}
