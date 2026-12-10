package pgingestmake

import (
	"github.com/ysk6506/praxium/backend/internal/pgingestrig"
	"time"
)

func rdfWaitsByKey(ws []pgingestrig.RdfWaitOut, dataset string) map[string][]pgingestrig.RdfWaitOut {
	out := map[string][]pgingestrig.RdfWaitOut{}
	for _, w := range ws {
		if w.Dataset == dataset {
			out[w.Key] = append(out[w.Key], w)
		}
	}
	return out
}

func rdfTimes(h int) time.Time { return pgingestrig.RdfT0.Add(time.Duration(h) * time.Hour) }
