//go:build !windows

package main

import (
	"os"
	"path/filepath"
	"syscall"
)

func diskFree(path string) (uint64, error) {
	for p := path; ; p = filepath.Dir(p) {
		if _, err := os.Stat(p); err == nil {
			var st syscall.Statfs_t
			if err := syscall.Statfs(p, &st); err != nil {
				return 0, err
			}
			return st.Bavail * uint64(st.Bsize), nil
		}
		if p == filepath.Dir(p) {
			return 0, os.ErrNotExist
		}
	}
}

// destinations lists places an incident folder can be copied to (thumb drives, other disks).
func destinations() []Destination {
	var out []Destination
	entries, _ := os.ReadDir("/Volumes")
	for _, e := range entries {
		p := filepath.Join("/Volumes", e.Name())
		if fi, err := os.Lstat(p); err != nil || fi.Mode()&os.ModeSymlink != 0 {
			continue // skip the boot volume link
		}
		free, _ := diskFree(p)
		out = append(out, Destination{Path: p, Label: e.Name(), Free: free})
	}
	return out
}
