package ingest

import (
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"net/netip"
	"slices"
	"strconv"
	"strings"
)

// The pairs: the rows a link condition's derived dataset is made of (derivedrun.go calls makePairs).

func (d *deriver) makePairs(ctx context.Context, spec *derivedSpec, emit func(derivedRow) error) error {
	switch spec.pair.kind {
	case ConditionInRange:
		return d.pairRange(ctx, spec, emit)
	case ConditionSameParent:
		return d.pairParent(spec, emit)
	}
	return d.pairFollow(spec, emit)
}

// pairParent pairs every row of the From view with every other row that has the same parent.
func (d *deriver) pairParent(spec *derivedSpec, emit func(derivedRow) error) error {
	ps := spec.pair
	fAt, tAt := placesOf(colIndex(spec.inputs[0].cols), ps.parentFrom), placesOf(colIndex(spec.inputs[1].cols), ps.parentTo)
	ls, err := d.resorted(spec, 0, keyedBy(fAt))
	if err != nil {
		return err
	}
	defer ls.remove()
	rs, err := d.resorted(spec, 1, keyedBy(tAt))
	if err != nil {
		return err
	}
	defer rs.remove()
	return d.joinRows(spec, ls, rs, func(l spoolRec, group []*joinRight) (bool, string, error) {
		made := false
		for _, g := range group {
			if ps.self && g.rec.key == l.key {
				continue
			}
			g.used, made = true, true
			if err := emit(derivedRow{key: l.key + keySep + g.rec.key, cells: append(slices.Clone(l.cells), g.rec.key)}); err != nil {
				return false, "", err
			}
		}
		return made, "", nil
	})
}

// pairFollow pairs every row of the From view with the one row of the view the followed link arrives at that has its key, and reads the columns it needs of that row.
func (d *deriver) pairFollow(spec *derivedSpec, emit func(derivedRow) error) error {
	ps := spec.pair
	via := &linkPlan{keyType: ps.viaType}
	keyed := func(at []int) func(c []string) string {
		return func(c []string) string {
			parts := make([]string, len(at))
			for i, a := range at {
				t, ok := via.tidyKey(c[a])
				if !ok {
					return ""
				}
				parts[i] = t
			}
			return "1" + strings.Join(parts, keySep)
		}
	}
	fAt, tAt := placesOf(colIndex(spec.inputs[0].cols), ps.viaFrom), placesOf(colIndex(spec.inputs[1].cols), ps.viaTo)
	takeAt := placesOf(colIndex(spec.inputs[1].cols), ps.take)
	ls, err := d.resorted(spec, 0, keyed(fAt))
	if err != nil {
		return err
	}
	defer ls.remove()
	rs, err := d.resorted(spec, 1, keyed(tAt))
	if err != nil {
		return err
	}
	defer rs.remove()
	return d.joinRows(spec, ls, rs, func(l spoolRec, group []*joinRight) (bool, string, error) {
		switch {
		case len(group) == 0:
			return false, "", nil
		case len(group) > 1:
			return false, DropAmbiguousVia, nil
		}
		g := group[0]
		cells := slices.Clone(l.cells)
		for _, a := range takeAt {
			v := strings.TrimSpace(g.rec.cells[a])
			if v == "" {
				return false, DropNoValue, nil
			}
			cells = append(cells, g.rec.cells[a])
		}
		g.used = true
		return true, "", emit(derivedRow{key: l.key + keySep + g.rec.key, cells: cells})
	})
}

// DropAmbiguousVia and DropInvalidRange are the reasons a row of a pair of a link condition did not make a row.
const (
	DropAmbiguousVia = "ambiguous_via"
	DropInvalidRange = "invalid_range"
)

// rangeKey is the text that orders the values of a type by their value, of fixed width, and false for a text that is no value of the type.
func rangeKey(kind, text string) (string, bool) {
	text = strings.TrimSpace(text)
	switch kind {
	case "ipv4_address":
		a, err := netip.ParseAddr(text)
		if err != nil || !a.Is4() {
			return "", false
		}
		b := a.As4()
		return fmt.Sprintf("%08x", binary.BigEndian.Uint32(b[:])), true
	case "integer":
		n, err := strconv.ParseInt(text, 10, 64)
		if err != nil {
			return "", false
		}
		return fmt.Sprintf("%016x", uint64(n)^(1<<63)), true
	}
	f, err := strconv.ParseFloat(text, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return "", false
	}
	bits := math.Float64bits(f)
	if bits>>63 == 1 {
		bits = ^bits
	} else {
		bits |= 1 << 63
	}
	return fmt.Sprintf("%016x", bits), true
}

// rangeOf is the first and the last value of the range a row of the To view gives, as rangeKey texts, and false for a range that is none.
func (ps *pairSpec) rangeOf(cells []string, at []int) (lo, hi string, ok bool) {
	if ps.rangeKind == RangeCIDR {
		pfx, err := netip.ParsePrefix(strings.TrimSpace(cells[at[0]]))
		if err != nil || !pfx.Addr().Is4() {
			return "", "", false
		}
		b := pfx.Masked().Addr().As4()
		first := binary.BigEndian.Uint32(b[:])
		last := uint32(uint64(first) | (uint64(1)<<(32-pfx.Bits()) - 1))
		return fmt.Sprintf("%08x", first), fmt.Sprintf("%08x", last), true
	}
	lo, ok1 := rangeKey(ps.valueType, cells[at[0]])
	hi, ok2 := rangeKey(ps.valueType, cells[at[1]])
	return lo, hi, ok1 && ok2 && lo <= hi
}

// rangeActive is a range of the To view that holds the values being looked at.
type rangeActive struct {
	rec  spoolRec
	hi   string
	used bool
}

// rangeSweep is the state of the sweep that pairs the values of the From view with the ranges of the To view, both read in order of their first value: the ranges that
// hold the value being looked at are the only ones held in memory (active).
type rangeSweep struct {
	d       *deriver
	spec    *derivedSpec
	ps      *pairSpec
	emit    func(derivedRow) error
	L, R    *peeked
	ln, rn  *DeriveInput
	valueAt int
	// width is the length of the text of a first value in the sort key of a range.
	width  int
	active []*rangeActive
}

// pairRange pairs every row of the From view with the row of the To view whose range holds its value: the values and the ranges are read in order of their first
// value, and the ranges that hold the value being looked at are the only ones held in memory. A value that no range holds, and one that more than one holds, make a
// pair with the text that says it, so that the link says why it has no end.
func (d *deriver) pairRange(ctx context.Context, spec *derivedSpec, emit func(derivedRow) error) error {
	ps := spec.pair
	sw := &rangeSweep{d: d, spec: spec, ps: ps, emit: emit, valueAt: colIndex(spec.inputs[0].cols)[ps.valueCol]}
	rangeAt := placesOf(colIndex(spec.inputs[1].cols), ps.rangeCols)
	if sw.width = map[string]int{"ipv4_address": 8}[ps.valueType]; sw.width == 0 {
		sw.width = 16
	}
	ls, err := d.resorted(spec, 0, func(c []string) string {
		switch k, ok := rangeKey(ps.valueType, c[sw.valueAt]); {
		case strings.TrimSpace(c[sw.valueAt]) == "":
			return ""
		case !ok:
			return "0"
		default:
			return "1" + k
		}
	})
	if err != nil {
		return err
	}
	defer ls.remove()
	rs, err := d.resorted(spec, 1, func(c []string) string {
		lo, hi, ok := ps.rangeOf(c, rangeAt)
		if !ok {
			return "0"
		}
		return "1" + lo + hi
	})
	if err != nil {
		return err
	}
	defer rs.remove()
	sw.ln, sw.rn = &d.counts[spec.id].Inputs[0], &d.counts[spec.id].Inputs[1]
	lsrc, err := ls.open()
	if err != nil {
		return err
	}
	defer lsrc.close()
	rsrc, err := rs.open()
	if err != nil {
		return err
	}
	defer rsrc.close()
	sw.L, sw.R = newPeeked(lsrc), newPeeked(rsrc)
	return sw.run(ctx)
}

// run goes through the values in order, then counts the ranges that were left.
func (sw *rangeSweep) run(ctx context.Context) error {
	for {
		l, ok := sw.L.head()
		if !ok {
			break
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		sw.L.take()
		if err := sw.value(l); err != nil {
			return err
		}
	}
	for _, a := range sw.active {
		sw.retire(a)
	}
	sw.dropRest()
	if sw.L.err != nil {
		return sw.L.err
	}
	return sw.R.err
}

// retire counts a range that no value can reach any more as used or not.
func (sw *rangeSweep) retire(a *rangeActive) {
	if a.used {
		sw.rn.Through++
	} else {
		sw.rn.drop(DropNoMatch, 1)
	}
}

// paired makes the pair of a row of the From view with what it found.
func (sw *rangeSweep) paired(l spoolRec, link string) error {
	sw.ln.Through++
	return sw.emit(derivedRow{key: l.key, cells: append(slices.Clone(l.cells), link)})
}

// value pairs one row of the From view: a row with no value is dropped, a text that is no value of the type has no range, and the others find the ranges that hold them.
func (sw *rangeSweep) value(l spoolRec) error {
	switch l.sort {
	case "":
		sw.ln.drop(DropNoValue, 1)
		return nil
	case "0":
		return sw.paired(l, PairNoMatch+strings.TrimSpace(l.cells[sw.valueAt]))
	}
	v := l.sort[1:]
	if err := sw.admit(v); err != nil {
		return err
	}
	kept := sw.active[:0]
	for _, a := range sw.active {
		if a.hi < v {
			sw.retire(a)
		} else {
			kept = append(kept, a)
		}
	}
	sw.active = kept
	for _, a := range sw.active {
		a.used = true
	}
	text := strings.TrimSpace(l.cells[sw.valueAt])
	switch len(sw.active) {
	case 0:
		return sw.paired(l, PairNoMatch+text)
	case 1:
		return sw.paired(l, sw.active[0].rec.key)
	}
	return sw.paired(l, PairAmbiguous+text)
}

// admit takes the ranges that begin at or before the value from the rows of the To view: those that end before it hold nothing, the others are active.
func (sw *rangeSweep) admit(v string) error {
	for {
		r, ok := sw.R.head()
		if !ok {
			return nil
		}
		if r.sort == "0" {
			sw.rn.drop(DropInvalidRange, 1)
			sw.R.take()
			continue
		}
		if r.sort[1:1+sw.width] > v {
			return nil
		}
		sw.R.take()
		hi := r.sort[1+sw.width:]
		if hi < v {
			sw.rn.drop(DropNoMatch, 1)
			continue
		}
		if len(sw.active) >= sw.d.group {
			return &incompleteMaking{reason: "more than " + strconv.Itoa(sw.d.group) + " ranges of " + sw.spec.inputs[1].id + " hold one value, more than a derived dataset holds at once"}
		}
		sw.active = append(sw.active, &rangeActive{rec: r, hi: hi})
	}
}

// dropRest counts the ranges that begin after the last value: none holds a value.
func (sw *rangeSweep) dropRest() {
	for {
		r, ok := sw.R.head()
		if !ok {
			return
		}
		sw.R.take()
		if r.sort == "0" {
			sw.rn.drop(DropInvalidRange, 1)
		} else {
			sw.rn.drop(DropNoMatch, 1)
		}
	}
}
