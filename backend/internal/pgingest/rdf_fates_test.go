package pgingest

import (
	"time"
)

// rdfNow is the time of the run of the fates test: the first waits below are counted at it.
var rdfNow = rdfT0.Add(48*time.Hour + 30*time.Minute + 500*time.Millisecond)
