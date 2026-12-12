//go:build windows

package main

import (
	"errors"

	"golang.org/x/sys/windows"
)

const daemonInstanceMutex = `Local\NexoraDaemonInstance_v1`

// acquireDaemonSingleInstance enforces a single background Nexora daemon per Windows user session.
func acquireDaemonSingleInstance() (release func(), alreadyRunning bool, err error) {
	ptr, err := windows.UTF16PtrFromString(daemonInstanceMutex)
	if err != nil {
		return nil, false, err
	}
	h, err := windows.CreateMutex(nil, false, ptr)
	if err != nil {
		if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
			if h != 0 {
				_ = windows.CloseHandle(h)
			}
			return nil, true, nil
		}
		if h != 0 {
			_ = windows.CloseHandle(h)
		}
		return nil, false, err
	}
	return func() {
		if h != 0 {
			_ = windows.CloseHandle(h)
		}
	}, false, nil
}
