//go:build !unix

package main

import "os"

// fileIdentity is "" on a system whose files say no identity: the size and the time of a file are its mark (ADR-0162).
func fileIdentity(os.FileInfo) string { return "" }
