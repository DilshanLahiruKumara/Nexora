//go:build windows

package dialer

import (
	"encoding/binary"
	"net"
	"testing"

	"golang.org/x/sys/windows"
)

func TestHtonlAndEncodeIPv4UnicastIF(t *testing.T) {
	tests := []struct {
		ifIndex   uint32
		wantBytes [4]byte
		wantHtonl uint32
	}{
		{
			ifIndex:   1,
			wantBytes: [4]byte{0x00, 0x00, 0x00, 0x01},
			wantHtonl: 0x01000000,
		},
		{
			ifIndex:   12,
			wantBytes: [4]byte{0x00, 0x00, 0x00, 0x0c},
			wantHtonl: 0x0c000000,
		},
		{
			ifIndex:   258, // 0x00000102
			wantBytes: [4]byte{0x00, 0x00, 0x01, 0x02},
			wantHtonl: 0x02010000,
		},
		{
			ifIndex:   0x12345678,
			wantBytes: [4]byte{0x12, 0x34, 0x56, 0x78},
			wantHtonl: 0x78563412,
		},
	}

	for _, tc := range tests {
		gotBytes := encodeIPv4UnicastIF(tc.ifIndex)
		if gotBytes != tc.wantBytes {
			t.Fatalf("encodeIPv4UnicastIF(%#x) = %x, want %x", tc.ifIndex, gotBytes, tc.wantBytes)
		}
		if gotHtonl := htonl(tc.ifIndex); gotHtonl != tc.wantHtonl {
			t.Fatalf("htonl(%#x) = %#x, want %#x", tc.ifIndex, gotHtonl, tc.wantHtonl)
		}
		if binary.LittleEndian.Uint32(gotBytes[:]) != tc.wantHtonl {
			t.Fatalf("little-endian memory view of network bytes %x != htonl %#x", gotBytes, tc.wantHtonl)
		}
	}
}

func TestSetsockoptIPUnicastIFOnWinsockSocket(t *testing.T) {
	s, err := windows.Socket(windows.AF_INET, windows.SOCK_STREAM, windows.IPPROTO_TCP)
	if err != nil {
		t.Fatalf("windows.Socket failed: %v", err)
	}
	defer func() {
		if cerr := windows.Closesocket(s); cerr != nil {
			t.Errorf("Closesocket failed: %v", cerr)
		}
	}()

	var testIndex uint32 = 1
	if ifaces, err := net.Interfaces(); err == nil {
		for _, ifc := range ifaces {
			if ifc.Index > 1 {
				testIndex = uint32(ifc.Index)
				break
			}
		}
	}

	// Winsock IP_UNICAST_IF is asymmetric: setsockopt requires network byte
	// order (big-endian / htonl), while getsockopt returns host byte order.
	optBytes := encodeIPv4UnicastIF(testIndex)
	if err := windows.Setsockopt(s, windows.IPPROTO_IP, IPUnicastIF, &optBytes[0], int32(len(optBytes))); err != nil {
		t.Fatalf("Setsockopt(IP_UNICAST_IF=%d) failed: %v", testIndex, err)
	}

	var got [4]byte
	gotLen := int32(len(got))
	if err := windows.Getsockopt(s, windows.IPPROTO_IP, IPUnicastIF, &got[0], &gotLen); err != nil {
		t.Fatalf("Getsockopt(IP_UNICAST_IF) failed: %v", err)
	}
	gotIndex := binary.LittleEndian.Uint32(got[:])
	if gotLen != 4 || gotIndex != testIndex {
		t.Fatalf("Getsockopt(IP_UNICAST_IF) returned %d (raw %x, len=%d), want %d", gotIndex, got, gotLen, testIndex)
	}
}

func TestBindSocketToInterfaceRejectsZeroIndex(t *testing.T) {
	err := bindSocketToInterface("tcp4", "1.1.1.1:443", nil, 0)
	if err == nil {
		t.Fatalf("expected error for ifIndex == 0")
	}
}
