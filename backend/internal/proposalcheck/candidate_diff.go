package proposalcheck

import (
	"sort"

	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// diff makes the summary of the difference from the counts of the two sides.
func (c *candidateRun) diff(base, next *counts) {
	c.diffObjects(base, next)
	c.diffLinks(base, next)
	c.out.Changed = c.out.ObjectsAdded() != 0 || c.out.ObjectsRemoved() != 0 || c.out.LinksAdded() != 0 || c.out.LinksRemoved() != 0 || c.out.ObjectsModified() != 0
	sort.Slice(c.out.Datasets, func(i, j int) bool {
		a, b := c.out.Datasets[i], c.out.Datasets[j]
		return a.Source+"/"+a.Dataset < b.Source+"/"+b.Dataset
	})
}

// diffObjects counts, for each object type, what the candidate adds and takes away: an object is the same on both sides when its hash is.
func (c *candidateRun) diffObjects(base, next *counts) {
	types := map[string]bool{}
	for t := range base.objects {
		types[t] = true
	}
	for t := range next.objects {
		types[t] = true
	}
	for _, t := range sortedSet(types) {
		d := TypeDelta{Type: t}
		d.Base, d.Removed = weighed(base.objects[t], next.objects[t])
		d.Next, d.Added = weighed(next.objects[t], base.objects[t])
		d.Modified = modified(base.objects[t], next.objects[t], base.values[t], next.values[t])
		c.out.ObjectsBase += d.Base
		c.out.ObjectsNext += d.Next
		c.out.Objects = append(c.out.Objects, d)
	}
}

// weighed is the weight of a side, and the weight of what the other side lacks of it.
func weighed(side, other map[ingest.KeyHash]float64) (total, lacking int64) {
	for h, w := range side {
		total += round(w)
		if _, ok := other[h]; !ok {
			lacking += round(w)
		}
	}
	return total, lacking
}

// modified is the weight of the objects both sides make whose values are not the same on the two sides. An object that one side gives no value hash for (its source
// was not computed on that side) is not counted.
func modified(base, next map[ingest.KeyHash]float64, baseVals, nextVals map[ingest.KeyHash]uint64) int64 {
	var n int64
	for h, w := range next {
		if _, both := base[h]; !both {
			continue
		}
		vb, okb := baseVals[h]
		vn, okn := nextVals[h]
		if okb && okn && vb != vn {
			n += round(w)
		}
	}
	return n
}

// diffLinks does the same for the link types, which are counted and not hashed.
func (c *candidateRun) diffLinks(base, next *counts) {
	lt := map[string]bool{}
	for t := range base.links {
		lt[t] = true
	}
	for t := range next.links {
		lt[t] = true
	}
	for _, t := range sortedSet(lt) {
		d := TypeDelta{Type: t, Base: round(base.links[t]), Next: round(next.links[t])}
		if d.Next > d.Base {
			d.Added = d.Next - d.Base
		} else {
			d.Removed = d.Base - d.Next
		}
		c.out.LinksBase += d.Base
		c.out.LinksNext += d.Next
		c.out.Links = append(c.out.Links, d)
	}
}

func round(f float64) int64 { return int64(f + 0.5) }
