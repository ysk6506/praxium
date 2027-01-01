package pgingest

import (
	"context"
	"database/sql"
	"encoding/json"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// The identity keys a merge keeps of the object it takes in (ADR-0266 decision 10): the history says which keys the object had, and a revert of the merge writes them
// into the row of the pair when the object has none to read any more. They are read before the apply, while the object is still there with its values and identifiers,
// and from what its records give of a key that is no attribute of the object (the claims of no scheme, ingest/keyvalueclaims.go).
// An object that never was (calc_born) has none.

// eventKeysPage is how many absorbed objects one statement reads.
const eventKeysPage = 1000

const eventKeyTypesSQL = "SELECT DISTINCT o.type_no FROM {cevent} c JOIN {obj} o ON o.obj_no = c.retired_obj_no WHERE c.event_kind = 'merge' ORDER BY 1"

const eventKeyObjectsSQL = "SELECT t.obj_no, t.doc FROM {cevent} c JOIN {T} t ON t.obj_no = c.retired_obj_no WHERE c.event_kind = 'merge' AND c.retired_obj_no > $1 " +
	"ORDER BY c.retired_obj_no LIMIT $2"

const eventKeyIdentsSQL = "SELECT obj_no, scheme, value FROM {oident} WHERE obj_no = ANY($1::text::bigint[]) AND seq_to IS NULL"

// eventKeyValuesSQL are the values of the keys the records of the objects $1 give that their feeds make no attributes of.
const eventKeyValuesSQL = "SELECT t.no, k.value FROM unnest($1::text::bigint[]) AS t(no) CROSS JOIN LATERAL (SELECT y.src_no, y.dataset_no, y.key, y.def_no FROM {rref} y " +
	"WHERE y.target_no = t.no AND y.role = {IDENT} OFFSET 0) y CROSS JOIN LATERAL (SELECT c.rid FROM {rec} c WHERE c.src_no = y.src_no AND c.dataset_no = y.dataset_no " +
	"AND c.key = y.key LIMIT 1) c CROSS JOIN LATERAL (SELECT x.value FROM {claim} x WHERE x.rid = c.rid AND x.feed_no = y.def_no AND x.scheme_no = 0 AND NOT x.held OFFSET 0) k"

const eventKeyWriteSQL = "UPDATE {cevent} c SET absorbed_keys = u.value FROM jsonb_each($1::jsonb) u WHERE c.retired_obj_no = u.key::bigint"

// eventKeys writes the keys of the absorbed objects of the merges of the run into calc_event.
func (r *diffRun) eventKeys(ctx context.Context, tx *sql.Tx) error {
	var types []int
	err := r.query(ctx, tx, "read the types of the absorbed objects", eventKeyTypesSQL, func(rows *sql.Rows) error {
		var t int
		err := rows.Scan(&t)
		types = append(types, t)
		return err
	})
	if err != nil {
		return err
	}
	for _, t := range types {
		keys := r.st.Keys[t]
		for after := int64(0); len(keys) > 0; {
			n, last, err := r.eventKeysOfPage(ctx, tx, t, keys, after)
			if err != nil {
				return err
			}
			if after = last; n < eventKeysPage {
				break
			}
		}
	}
	return nil
}

// eventKeysOfPage writes the keys of a page of the absorbed objects of a type, and gives how many the page had and the last of them.
func (r *diffRun) eventKeysOfPage(ctx context.Context, tx *sql.Tx, typeNo int, keys []ingest.KeptKey, after int64) (int, int64, error) {
	attrs := map[int64]map[int]graph.Attr{}
	var objects []string
	err := r.query(ctx, tx, "read the absorbed objects", r.ofType(eventKeyObjectsSQL, typeNo), func(rows *sql.Rows) error {
		var no int64
		var doc []byte
		if err := rows.Scan(&no, &doc); err != nil {
			return err
		}
		a, err := graph.DecodeAttrs(doc)
		attrs[no], after = a, no
		objects = append(objects, strconv.FormatInt(no, 10))
		return err
	}, after, eventKeysPage)
	if err != nil || len(objects) == 0 {
		return 0, after, err
	}
	idents := map[int64]map[string][]string{}
	err = r.query(ctx, tx, "read the identifiers of the absorbed objects", eventKeyIdentsSQL, func(rows *sql.Rows) error {
		var no int64
		var scheme, value string
		if err := rows.Scan(&no, &scheme, &value); err != nil {
			return err
		}
		if idents[no] == nil {
			idents[no] = map[string][]string{}
		}
		idents[no][scheme] = append(idents[no][scheme], value)
		return nil
	}, "{"+strings.Join(objects, ",")+"}")
	if err != nil {
		return 0, after, err
	}
	given, err := r.eventKeyValues(ctx, tx, objects)
	if err != nil {
		return 0, after, err
	}
	out := map[string][]graph.IdentityKeyValue{}
	for no, a := range attrs {
		if held := keyValues(keys, a, idents[no], given[no], r.st.Placeholders); len(held) > 0 {
			out[strconv.FormatInt(no, 10)] = held
		}
	}
	if len(out) > 0 {
		raw, _ := json.Marshal(out) // maps of texts cannot fail to be written
		_, err = r.exec(ctx, tx, "keep the keys of the absorbed objects", eventKeyWriteSQL, string(raw))
	}
	return len(objects), after, err
}

// eventKeyValues are the values of keys the records of each object give beside its attributes: one map of properties and values for a key of a record.
func (r *diffRun) eventKeyValues(ctx context.Context, tx *sql.Tx, objects []string) (map[int64][]map[string]string, error) {
	out := map[int64][]map[string]string{}
	err := r.query(ctx, tx, "read the keys the records of the absorbed objects give", eventKeyValuesSQL, func(rows *sql.Rows) error {
		var no int64
		var text []byte
		if err := rows.Scan(&no, &text); err != nil {
			return err
		}
		values := map[string]string{}
		err := json.Unmarshal(text, &values)
		out[no] = append(out[no], values)
		return err
	}, "{"+strings.Join(objects, ",")+"}")
	return out, err
}

// keyValues are the values the keys have on an object, in the order of the keys' names and the values, without the placeholders. A key of several properties has a
// value only when the object has every one.
func keyValues(keys []ingest.KeptKey, attrs map[int]graph.Attr, idents map[string][]string, given []map[string]string, placeholders []string) []graph.IdentityKeyValue {
	keep := func(values []string) []string {
		return slices.DeleteFunc(slices.Clone(values), func(v string) bool { return slices.Contains(placeholders, strings.ToLower(strings.TrimSpace(v))) })
	}
	held := map[graph.IdentityKeyValue]bool{}
	for _, k := range keys {
		values := keep(idents[k.Name])
		if len(k.Parts) > 0 {
			cols := make([][]string, len(k.Parts))
			for i, p := range k.Parts {
				cols[i] = keep(model.PropertyKeyValues(attrs[p.AttrNo].Value, p.ValueType))
			}
			values = append(model.JoinKeyColumns(cols), givenValues(k.Name, given, keep)...)
		}
		for _, v := range values {
			held[graph.IdentityKeyValue{Scheme: k.Name, Value: v}] = true
		}
	}
	return slices.SortedFunc(maps.Keys(held), func(a, b graph.IdentityKeyValue) int {
		if c := strings.Compare(a.Scheme, b.Scheme); c != 0 {
			return c
		}
		return strings.Compare(a.Value, b.Value)
	})
}

// givenValues are the values of the key of properties named name among what records give: a record that gives every property of the key gives a value of it.
func givenValues(name string, given []map[string]string, keep func([]string) []string) []string {
	var out []string
	for _, values := range given {
		refs := strings.Split(name, "+")
		parts := make([]string, 0, len(refs))
		for _, ref := range refs {
			if v, ok := values[ref]; ok {
				parts = append(parts, v)
			}
		}
		if len(parts) == len(refs) && len(keep(parts)) == len(refs) {
			out = append(out, model.JoinKeyValue(parts...))
		}
	}
	return out
}
