package adapter

import (
	"golang.org/x/sys/windows"
	"net/netip"
	"path/filepath"
	"unsafe"
)

func (d *native) SyncNames(req map[string]netip.Addr) (map[string]bool, error) {
	dir, e := windows.GetSystemDirectory()
	if e != nil {
		return nil, e
	}
	return writeNames(filepath.Join(dir, "drivers", "etc", "hosts"), req)
}

// ReplaceFileW preserves the original file's access control list.
func replaceNames(path, tmp string) error {
	dst, e := windows.UTF16PtrFromString(path)
	if e != nil {
		return e
	}
	src, e := windows.UTF16PtrFromString(tmp)
	if e != nil {
		return e
	}
	proc := windows.NewLazySystemDLL("kernel32.dll").NewProc("ReplaceFileW")
	ret, _, err := proc.Call(uintptr(unsafe.Pointer(dst)), uintptr(unsafe.Pointer(src)), 0, 0, 0, 0)
	if ret == 0 {
		return err
	}
	return nil
}
