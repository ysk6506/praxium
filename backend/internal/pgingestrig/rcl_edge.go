package pgingestrig

import (
	"time"
)

func RclAt(n int) time.Time { return RdfT0.Add(time.Duration(n) * 13 * time.Hour) }
