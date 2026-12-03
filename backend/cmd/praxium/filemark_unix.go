//go:build unix

package main

import (
	"os"
	"strconv"
	"syscall"
)

// fileIdentity is ":" and the device and the number of a file on the system, which a file renamed into place has anew (ADR-0162), or ""
// when the system says none.
func fileIdentity(info os.FileInfo) string {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return ""
	}
	return ":" + strconv.FormatUint(uint64(st.Dev), 10) + "." + strconv.FormatUint(uint64(st.Ino), 10)
}
