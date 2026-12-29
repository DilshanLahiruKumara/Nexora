package winshell

import (
	"fmt"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// COM vtable slots from IFileDialog, IUnknown and IShellItem.
type dialog struct{ v *[21]uintptr }
type item struct{ v *[6]uintptr }

func PickFolder(owner uintptr, initial string) (string, error) {
	var result string
	err := sta(func() error {
		cls, _ := windows.GUIDFromString("{DC1C5A9C-E88A-4DDE-A5A1-60F82A20AEF7}")
		iid, _ := windows.GUIDFromString("{D57C7288-D4AD-4768-BE02-9D969532D960}")
		var d *dialog
		hr, _, _ := ole.NewProc("CoCreateInstance").Call(uintptr(unsafe.Pointer(&cls)), 0, 1, uintptr(unsafe.Pointer(&iid)), uintptr(unsafe.Pointer(&d)))
		if int32(hr) < 0 {
			return fmt.Errorf("IFileOpenDialog: %#x", hr)
		}
		self := uintptr(unsafe.Pointer(d))
		defer syscall.SyscallN(d.v[2], self)
		var opts uint32
		hr, _, _ = syscall.SyscallN(d.v[10], self, uintptr(unsafe.Pointer(&opts)))
		if int32(hr) < 0 {
			return fmt.Errorf("GetOptions: %#x", hr)
		}
		const fosPickFolders = 0x20
		const fosForceFilesystem = 0x40
		hr, _, _ = syscall.SyscallN(d.v[9], self, uintptr(opts|fosPickFolders|fosForceFilesystem))
		if int32(hr) < 0 {
			return fmt.Errorf("SetOptions: %#x", hr)
		}
		if initial != "" {
			if p, e := windows.UTF16PtrFromString(initial); e == nil {
				sid, _ := windows.GUIDFromString("{43826D1E-E718-42EE-BC55-A1E261C37BFE}")
				var folder *item
				hr, _, _ = shell.NewProc("SHCreateItemFromParsingName").Call(uintptr(unsafe.Pointer(p)), 0, uintptr(unsafe.Pointer(&sid)), uintptr(unsafe.Pointer(&folder)))
				if int32(hr) >= 0 {
					syscall.SyscallN(d.v[12], self, uintptr(unsafe.Pointer(folder)))
					syscall.SyscallN(folder.v[2], uintptr(unsafe.Pointer(folder)))
				}
			}
		}
		hr, _, _ = syscall.SyscallN(d.v[3], self, owner)
		if uint32(hr) == 0x800704c7 {
			return nil
		} // user cancelled
		if int32(hr) < 0 {
			return fmt.Errorf("Show: %#x", hr)
		}
		var selected *item
		hr, _, _ = syscall.SyscallN(d.v[20], self, uintptr(unsafe.Pointer(&selected)))
		if int32(hr) < 0 {
			return fmt.Errorf("GetResult: %#x", hr)
		}
		defer syscall.SyscallN(selected.v[2], uintptr(unsafe.Pointer(selected)))
		var name *uint16
		const sigdnFileSysPath = 0x80058000
		hr, _, _ = syscall.SyscallN(selected.v[5], uintptr(unsafe.Pointer(selected)), sigdnFileSysPath, uintptr(unsafe.Pointer(&name)))
		if int32(hr) < 0 {
			return fmt.Errorf("GetDisplayName: %#x", hr)
		}
		defer windows.CoTaskMemFree(unsafe.Pointer(name))
		result = windows.UTF16PtrToString(name)
		return nil
	})
	return result, err
}
