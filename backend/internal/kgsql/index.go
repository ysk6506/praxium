package kgsql

import (
	"sort"

	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// typeInfo is what the reads need about one object type, worked out once for a model.
type typeInfo struct {
	typ       model.ObjectType
	view      string
	byName    map[string]model.Property
	byNo      map[int]model.Property
	ancestors map[model.ObjectTypeID]bool
	traits    map[model.TraitID]bool
}

// index is the model by the names the queries and the views use.
type index struct {
	reg    *model.Registry
	byName map[string]*typeInfo
	byView map[string]*typeInfo
	all    []*typeInfo
	// links are the link types by the name of their view, which is what the link views say in their column type.
	links    map[string]model.LinkType
	linkView map[string]string
	kinds    map[model.ValueTypeID]model.BaseKind
}

func newIndex(reg *model.Registry) *index {
	ix := &index{reg: reg, byName: map[string]*typeInfo{}, byView: map[string]*typeInfo{}, links: map[string]model.LinkType{}, linkView: map[string]string{},
		kinds: map[model.ValueTypeID]model.BaseKind{}}
	for _, vt := range reg.ValueTypes() {
		ix.kinds[vt.ID] = vt.Base
	}
	traits := reg.Traits()
	for _, t := range reg.ObjectTypes() {
		info := &typeInfo{typ: t, view: pgschema.TypeViewName(t.Name), byName: map[string]model.Property{}, byNo: map[int]model.Property{},
			ancestors: map[model.ObjectTypeID]bool{t.ID: true}, traits: map[model.TraitID]bool{}}
		for _, p := range reg.EffectiveProperties(t.ID) {
			info.byName[p.Name] = p
			info.byNo[p.AttrNo] = p
			for _, a := range p.Aliases {
				if _, taken := info.byName[a]; !taken {
					info.byName[a] = p
				}
			}
		}
		for _, a := range reg.Ancestors(t.ID) {
			info.ancestors[a] = true
		}
		for _, tr := range traits {
			if reg.HasTrait(t.ID, tr.ID) {
				info.traits[tr.ID] = true
			}
		}
		ix.byName[t.Name] = info
		for _, a := range t.Aliases {
			if _, taken := ix.byName[a]; !taken {
				ix.byName[a] = info
			}
		}
		ix.byView[info.view] = info
		ix.all = append(ix.all, info)
	}
	sort.Slice(ix.all, func(i, j int) bool { return ix.all[i].typ.TypeNo < ix.all[j].typ.TypeNo })
	for _, l := range reg.LinkTypes() {
		view := pgschema.LinkViewName(l.Name)
		ix.links[view] = l
		ix.linkView[l.Name] = view
	}
	return ix
}

// kind is the kind of the value of a property.
func (ix *index) kind(p model.Property) model.BaseKind { return ix.kinds[p.ValueType] }

// typeOfView is the model name of the type a column type of the views says, or the text as it is.
func (ix *index) typeOfView(view string) string {
	if t, ok := ix.byView[view]; ok {
		return t.typ.Name
	}
	return view
}

// linkName is the model name of the link type whose view is named, or the text as it is.
func (ix *index) linkName(view string) string {
	if l, ok := ix.links[view]; ok {
		return l.Name
	}
	return view
}
