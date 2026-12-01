//go:build windows

package main

import (
	"os"
	"path/filepath"
	"syscall"
	"unsafe"
)

var (
	kernel32         = syscall.NewLazyDLL("kernel32.dll")
	getDiskFreeSpace = kernel32.NewProc("GetDiskFreeSpaceExW")
	getDriveType     = kernel32.NewProc("GetDriveTypeW")
	getVolumeInfo    = kernel32.NewProc("GetVolumeInformationW")
)

func diskFree(path string) (uint64, error) {
	p := path
	for {
		if _, err := os.Stat(p); err == nil {
			break
		}
		if p == filepath.Dir(p) {
			return 0, os.ErrNotExist
		}
		p = filepath.Dir(p)
	}
	ptr, err := syscall.UTF16PtrFromString(p)
	if err != nil {
		return 0, err
	}
	var free uint64
	r, _, e := getDiskFreeSpace.Call(uintptr(unsafe.Pointer(ptr)), uintptr(unsafe.Pointer(&free)), 0, 0)
	if r == 0 {
		return 0, e
	}
	return free, nil
}

const (
	driveRemovable = 2
	driveFixed     = 3
)

// destinations lists other drives (thumb drives, other disks) an incident folder can be copied to.
func destinations() []Destination {
	var out []Destination
	for c := 'D'; c <= 'Z'; c++ {
		root := string(c) + `:\`
		ptr, _ := syscall.UTF16PtrFromString(root)
		t, _, _ := getDriveType.Call(uintptr(unsafe.Pointer(ptr)))
		if t != driveRemovable && t != driveFixed {
			continue
		}
		if _, err := os.Stat(root); err != nil {
			continue
		}
		name := make([]uint16, 261)
		getVolumeInfo.Call(uintptr(unsafe.Pointer(ptr)), uintptr(unsafe.Pointer(&name[0])), 261, 0, 0, 0, 0, 0)
		label := syscall.UTF16ToString(name)
		kind := "Disk"
		if t == driveRemovable {
			kind = "Thumb drive"
		}
		if label == "" {
			label = kind
		}
		free, _ := diskFree(root)
		out = append(out, Destination{Path: root, Label: string(c) + ": " + label + " (" + kind + ")", Free: free})
	}
	return out
}
