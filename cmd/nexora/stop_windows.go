package main

import (
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"github.com/nexora-dl/nexora/internal/daemon"
	"golang.org/x/sys/windows"
)

func stopDaemon(args []string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	fs := flag.NewFlagSet("stop-daemon", flag.ContinueOnError)
	dir := fs.String("install-dir", filepath.Dir(exe), "installed Nexora directory")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if !filepath.IsAbs(*dir) {
		return errors.New("expected absolute install directory")
	}
	info, _ := daemon.ReadDaemonInfo(daemon.DefaultDataDir())
	deadline := time.Now().Add(8 * time.Second)
	for {
		force := time.Now().After(deadline)
		count, err := visitInstalled(*dir, force, info)
		if err != nil || count == 0 {
			return err
		}
		info = nil
		if force {
			if time.Now().After(deadline.Add(2 * time.Second)) {
				return errors.New("installed Nexora is still running")
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// Compare the executable on the same process handle used for the fallback.
// Never terminate by image name or by a previously observed PID.
func visitInstalled(dir string, force bool, info *daemon.DaemonInfo) (int, error) {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return 0, err
	}
	defer windows.CloseHandle(snapshot)
	var p windows.ProcessEntry32
	p.Size = uint32(unsafe.Sizeof(p))
	n := 0
	for err = windows.Process32First(snapshot, &p); err == nil; err = windows.Process32Next(snapshot, &p) {
		name := windows.UTF16ToString(p.ExeFile[:])
		if int(p.ProcessID) == os.Getpid() || !(strings.EqualFold(name, "nexora.exe") || strings.EqualFold(name, "nexora-gui.exe")) {
			continue
		}
		access := uint32(windows.PROCESS_QUERY_LIMITED_INFORMATION)
		h, e := windows.OpenProcess(access, false, p.ProcessID)
		if e != nil {
			if errors.Is(e, windows.ERROR_INVALID_PARAMETER) {
				continue
			}
			return n, e
		}
		defer windows.CloseHandle(h)
		buf := make([]uint16, 32768)
		size := uint32(len(buf))
		if e = windows.QueryFullProcessImageName(h, 0, &buf[0], &size); e != nil {
			return n, e
		}
		if !strings.EqualFold(windows.UTF16ToString(buf[:size]), filepath.Join(dir, name)) {
			continue
		}
		n++
		if force {
			// Keeping h open pins the process object while requesting termination rights.
			kill, e := windows.OpenProcess(access|windows.PROCESS_TERMINATE, false, p.ProcessID)
			if e != nil {
				return n, e
			}
			defer windows.CloseHandle(kill)
			size = uint32(len(buf))
			if e = windows.QueryFullProcessImageName(kill, 0, &buf[0], &size); e != nil {
				return n, e
			}
			if !strings.EqualFold(windows.UTF16ToString(buf[:size]), filepath.Join(dir, name)) {
				continue
			}
			if e = windows.TerminateProcess(kill, 1); e != nil {
				return n, e
			}
		} else if info != nil && info.PID == int(p.ProcessID) && strings.EqualFold(name, "nexora.exe") {
			req, e := http.NewRequest(http.MethodPost, fmt.Sprintf("http://127.0.0.1:%d/api/v1/shutdown", info.Port), nil)
			if e != nil {
				return n, e
			}
			req.Header.Set("Authorization", "Bearer "+info.Token)
			client := http.Client{Timeout: 3 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
			if resp, e := client.Do(req); e == nil {
				resp.Body.Close()
			}
		}
	}
	if errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		err = nil
	}
	return n, err
}
