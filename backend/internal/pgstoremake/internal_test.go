package pgstoremake

import (
	"fmt"
)

type failRecorder struct {
	failed  bool
	message string
}

func (f *failRecorder) Helper() {}

func (f *failRecorder) Fatalf(format string, args ...any) {
	f.failed, f.message = true, fmt.Sprintf(format, args...)
}

func (f *failRecorder) Logf(string, ...any) {}

func (f *failRecorder) Cleanup(func()) {}
