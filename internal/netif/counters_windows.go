//go:build windows

package netif

import (
	"fmt"

	"golang.org/x/sys/windows"
)

// ReadInterfaceBytes queries Windows MIB_IF_ROW2 via GetIfEntry2Ex to return
// the OS-level 64-bit received and transmitted byte counters for ifIndex.
func ReadInterfaceBytes(ifIndex uint32) (ByteCounters, error) {
	if ifIndex == 0 {
		return ByteCounters{}, fmt.Errorf("ReadInterfaceBytes: interface index must be non-zero")
	}

	var row windows.MibIfRow2
	row.InterfaceIndex = ifIndex

	if err := windows.GetIfEntry2Ex(windows.MibIfEntryNormal, &row); err != nil {
		return ByteCounters{}, fmt.Errorf("GetIfEntry2Ex(ifIndex=%d): %w", ifIndex, err)
	}

	return ByteCounters{
		RxBytes: row.InOctets,
		TxBytes: row.OutOctets,
	}, nil
}
