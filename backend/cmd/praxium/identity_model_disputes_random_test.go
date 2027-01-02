package main

import (
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// The properties of the values that are nobody's (ADR-0266 decision 2.4) over the random orders of the reference model.

// [REQ-2057]
func TestIdentityModelNoBundleHoldsADisputedKeyAndRecordsAloneNeverPutTwoSerialNumbersTogether(t *testing.T) {
	idmEvery(t, func(_, after *idmModel, _ *idmDecision) string {
		gone := after.disputed()
		for _, b := range after.out {
			for _, k := range b.keys {
				if gone[k.String()] {
					return "a bundle holds the disputed key " + k.String()
				}
			}
		}
		alone := after.clone()
		alone.dec = nil
		w := alone.work()
		w.joinRecords()
		for _, b := range w.bundles() {
			serials := slices.DeleteFunc(slices.Clone(b.keys), func(k idmKey) bool { return k.scheme != "S" })
			if len(serials) > 1 {
				return "records alone put two serial numbers in one bundle: " + strings.Join(b.recs, " ")
			}
		}
		return ""
	})
}

// The records of each group, and the records that are told, do not depend on the order the signatures put the keys of one priority in.
//
// [REQ-2054] [REQ-2057]
func TestIdentityGroupsDoNotDependOnTheOrderOfTheSignatures(t *testing.T) {
	read := func(res ingest.GroupResult) string {
		var out []string
		for _, g := range res.Groups {
			names := slices.Clone(g.Records)
			sort.Strings(names)
			out = append(out, strings.Join(names, ","))
		}
		sort.Strings(out)
		return strings.Join(out, " ") + " told " + strings.Join(res.Told, ",")
	}
	idmEvery(t, func(_, after *idmModel, _ *idmDecision) string {
		var records, turned []ingest.GroupRecord
		for name, r := range after.recs {
			x, y := ingest.GroupRecord{ID: name}, ingest.GroupRecord{ID: name}
			for _, k := range r.keys {
				g := ingest.GroupKey{Sig: idmKeyHash(k), Stage: idmPriority[k.scheme], Ord: idmPriority[k.scheme], Method: k.scheme, Strong: k.scheme != "M", Natural: k.String()}
				x.Keys = append(x.Keys, g)
				// the other signatures put the keys of one priority in another order
				g.Sig[0] ^= 0xff
				y.Keys = append(y.Keys, g)
			}
			records, turned = append(records, x), append(turned, y)
		}
		slices.Reverse(turned)
		if a, b := read(ingest.ComputeGroups(records, nil, nil)), read(ingest.ComputeGroups(turned, nil, nil)); a != b {
			return "one order gives " + a + " and another " + b
		}
		return ""
	})
}
