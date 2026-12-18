package ingest

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/model"
)

type kauBuild struct {
	reg  *model.Registry
	cols map[string]bool
}

func (b *kauBuild) col(n string) string { b.cols[n] = true; return n }

func (b *kauBuild) key(typ model.ObjectType, k model.IdentityKey, depth int) (IdentityMap, bool) {
	im := IdentityMap{}
	if !k.Scheme.IsZero() {
		s, _ := b.reg.IdentifierScheme(k.Scheme)
		im.Scheme = s.Name
		if len(k.Components) == 0 {
			im.Column = b.col("c_scheme_" + s.Name)
			return im, true
		}
	}
	for _, c := range k.Components {
		switch {
		case c.Set:
			return im, false
		case !c.Context.IsZero():
			lt, _ := b.reg.LinkType(c.Context)
			if depth >= 4 {
				return im, false
			}
			ok := false
			for _, p := range b.reg.ObjectTypes() {
				if _, allowed := b.reg.BindingFor(typ.ID, p.ID, lt.ID); !allowed {
					continue
				}
				for _, pk := range b.reg.IdentityKeys(p.ID) {
					pim, pok := b.key(p, pk, depth+1)
					if pok {
						im.Components = append(im.Components, KeyComponent{Context: lt.Name, Parent: &ContextParent{ObjectType: p.Name, Identity: pim}})
						ok = true
						break
					}
				}
				if ok {
					break
				}
			}
			if !ok {
				return im, false
			}
		default:
			ref, _ := b.reg.Property(c.Property)
			im.Components = append(im.Components, KeyComponent{Property: ref.Property.Name, Column: b.col(fmt.Sprintf("c_%d_%s", depth, ref.Property.Name))})
		}
	}
	return im, true
}

// Every key of every type of the standard model is written in a mapping that the new flow compiles (ADR-0262): its scheme, its properties
// and, for a key that has contexts, a parent of a type that the link allows, found by that type's first key. The only keys that are not
// are the ones of a set of parents, which ADR-0086 left out and ADR-0262 lists.
//
// [REQ-1983]
func TestKauEveryKeyOfEveryTypeOfTheStandardModelCanBeWrittenInAMapping(t *testing.T) {
	reg := sxRegistry(t)
	out := map[string][]string{}
	for _, typ := range reg.ObjectTypes() {
		keys := reg.IdentityKeys(typ.ID)
		if len(keys) == 0 {
			out["nokey"] = append(out["nokey"], typ.Name)
			continue
		}
		for ki, k := range keys {
			b := &kauBuild{reg: reg, cols: map[string]bool{"name": true}}
			im, ok := b.key(typ, k, 0)
			shape := ""
			nctx, nprop := 0, 0
			for _, c := range k.Components {
				if !c.Context.IsZero() {
					nctx++
				} else {
					nprop++
				}
			}
			shape = fmt.Sprintf("ctx%d/prop%d/scheme%v", nctx, nprop, !k.Scheme.IsZero())
			if !ok {
				out["unbuildable "+shape] = append(out["unbuildable "+shape], fmt.Sprintf("%s#%d", typ.Name, ki))
				continue
			}
			var cols []map[string]string
			var names []string
			for c := range b.cols {
				names = append(names, c)
			}
			sort.Strings(names)
			for _, n := range names {
				cols = append(cols, map[string]string{"name": n})
			}
			colJSON, _ := json.Marshal(cols)
			src := `{"id":"src_a","adapter":"file","datasets":[{"id":"ds_a","parser":"csv","natural_key":["name"],"columns":` + string(colJSON) + `}]}`
			feed := Feed{ID: "f_a", Dataset: "ds_a", ObjectType: typ.Name, CreatesObjects: true, Basis: "declared",
				Attributes: []AttrMap{{Attribute: "name", Column: "name"}}, Identity: []IdentityMap{im}}
			mj, _ := json.Marshal(Mapping{Feeds: []Feed{feed}})
			_, err := sxCompile(t, src, string(mj), true)
			if err != nil {
				codes := sxErrors(err)
				msg := strings.Join(codes, ";")
				if len(msg) > 200 {
					msg = msg[:200]
				}
				if msg == "" {
					msg = err.Error()
					if len(msg) > 200 {
						msg = msg[:200]
					}
				}
				out["compile-fail "+shape+" "+msg] = append(out["compile-fail "+shape+" "+msg], fmt.Sprintf("%s#%d", typ.Name, ki))
				continue
			}
			out["ok "+shape] = append(out["ok "+shape], fmt.Sprintf("%s#%d", typ.Name, ki))
		}
	}
	// a key that cannot be written is a defect; the only ones left are the keys of a set of parents (ADR-0086), listed in ADR-0262
	var bad []string
	for k, v := range out {
		if !strings.HasPrefix(k, "ok ") {
			for _, n := range v {
				bad = append(bad, n)
			}
		}
	}
	sort.Strings(bad)
	if got, want := strings.Join(bad, " "), "Contract#0 MlagDomain#0 OnCallSchedule#0 OverlaySegment#0 Tunnel#0"; got != want {
		t.Errorf("the keys that cannot be written in a mapping are %s, want %s", got, want)
	}
}
