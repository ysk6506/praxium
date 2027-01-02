package pgduplicates

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/ysk6506/praxium/backend/internal/duplicates"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// Index is core.duplicates's Index over the tables of one KG (ADR-0242 decision 2): the objects that have a value are found by the indexes of the tables, with no
// table of its own. A name is found by the index of the names of the type, an identifier by the index of the identifiers (scheme and value), and a property by
// the index of the search set (pgschema.DefaultSearchSet puts the properties of the keys and of the signs the scan asks for in it), so a value is found in
// the time of an index whatever the number of the objects. The objects of the type and of its subtypes are found. It reads what is there now: the scan judges what it
// finds against its own read point, so an object that came after it is left to the pass that follows.
type Index struct {
	pool *pgconn.Pool
	kg   graph.KGID
	reg  func() *model.Registry

	mu     sync.Mutex
	schema string
}

var _ duplicates.Index = (*Index)(nil)

// NewIndex makes the index of a KG. reg gives the model the KG is read by.
func NewIndex(pool *pgconn.Pool, kg graph.KGID, reg func() *model.Registry) *Index {
	return &Index{pool: pool, kg: kg, reg: reg}
}

// schemaName is the storage schema of the KG.
func (ix *Index) schemaName(ctx context.Context) (string, error) {
	ix.mu.Lock()
	defer ix.mu.Unlock()
	if ix.schema != "" {
		return ix.schema, nil
	}
	var no int64
	err := ix.pool.Tx(ctx, pgconn.RoleAPIRead, true, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT kg_no FROM kg_catalog WHERE kg_id = $1`, ix.kg.String()).Scan(&no)
	})
	if err == sql.ErrNoRows {
		return "", kernel.Errorf(graph.CodeKGNotFound, "no KG %q", ix.kg)
	}
	if err != nil {
		return "", pgconn.DBErr(err, "find the storage schema of the KG")
	}
	ix.schema = pgschema.SchemaName(no)
	return ix.schema, nil
}

// Find implements duplicates.Index.
func (ix *Index) Find(ctx context.Context, typeID model.ObjectTypeID, fact, value string, limit int) ([]graph.ObjectID, error) {
	schema, err := ix.schemaName(ctx)
	if err != nil {
		return nil, err
	}
	q, args, err := findQuery(ix.reg(), schema, duplicates.Ask{Type: typeID, Fact: fact, Value: value}, limit)
	if err != nil || q == "" {
		return nil, err
	}
	var out []graph.ObjectID
	err = ix.pool.Tx(ctx, pgconn.RoleAPIRead, true, func(tx *sql.Tx) error {
		var err error
		out, err = refsOf(ctx, tx, q, args)
		return err
	})
	return out, pgconn.DBErr(err, "find the objects that have a value")
}

// findBatch is how many lookups FindEach makes in one transaction.
const findBatch = 500

var _ duplicates.BulkIndex = (*Index)(nil)

// FindEach implements duplicates.BulkIndex: the lookups of Find, many in one transaction, so that a lookup costs one round trip and not the four of its own.
func (ix *Index) FindEach(ctx context.Context, asks []duplicates.Ask, limit int) ([][]graph.ObjectID, error) {
	schema, err := ix.schemaName(ctx)
	if err != nil {
		return nil, err
	}
	out := make([][]graph.ObjectID, len(asks))
	reg := ix.reg()
	for from := 0; from < len(asks); from += findBatch {
		now := asks[from:min(len(asks), from+findBatch)]
		err = ix.pool.Tx(ctx, pgconn.RoleAPIRead, true, func(tx *sql.Tx) error {
			// lookups of one shape are one statement: the database makes its plan once for them, which costs more than a lookup by an index
			made := map[string]*sql.Stmt{}
			for i, a := range now {
				q, args, err := findQuery(reg, schema, a, limit)
				if err != nil {
					return err
				}
				if q == "" {
					continue
				}
				st := made[q]
				if st == nil {
					if st, err = tx.PrepareContext(ctx, q); err != nil {
						return err
					}
					made[q] = st
				}
				rows, err := st.QueryContext(ctx, args...)
				if err != nil {
					return err
				}
				if out[from+i], err = refsFrom(rows); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return nil, pgconn.DBErr(err, "find the objects that have a value")
		}
	}
	return out, nil
}

// refsOf are the objects a lookup finds.
func refsOf(ctx context.Context, tx *sql.Tx, q string, args []any) ([]graph.ObjectID, error) {
	rows, err := tx.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	return refsFrom(rows)
}

// refsFrom reads the objects of the rows of a lookup and closes them.
func refsFrom(rows *sql.Rows) ([]graph.ObjectID, error) {
	defer func() { _ = rows.Close() }()
	var out []graph.ObjectID
	for rows.Next() {
		var ref string
		if err := rows.Scan(&ref); err != nil {
			return nil, err
		}
		id, err := kernel.ParseID[graph.ObjectKind](ref)
		if err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// findQuery is the statement that finds the refs of up to limit objects of the type and its subtypes that have the value for the fact, in the order of the refs; it
// is empty when nothing can have the value (no key of the fact is held by a table).
func findQuery(reg *model.Registry, schema string, ask duplicates.Ask, limit int) (string, []any, error) {
	typeID, value := ask.Type, ask.Value
	keys, err := keysOfFact(reg, typeID, ask.Fact)
	if err != nil || len(keys) == 0 {
		return "", nil, err
	}
	self, ok := reg.ObjectType(typeID)
	if !ok {
		return "", nil, kernel.Errorf(kernel.CodeInvalidValue, "the model has no type %q", typeID)
	}
	types := append(append([]model.ObjectType{}, reg.Subtypes(typeID)...), self)
	if limit < 1 {
		limit = 1 << 30
	}
	var branches []string
	var args []any
	lk := &lookup{reg: reg, schema: schema, types: types}
	for _, key := range keys {
		b, a, err := lk.branchesOf(key, value, len(args), limit)
		if err != nil {
			return "", nil, err
		}
		branches, args = append(branches, b...), append(args, a...)
	}
	if len(branches) == 0 {
		return "", nil, nil
	}
	args = append(args, limit)
	return `SELECT o.ref FROM (` + strings.Join(branches, " UNION ") + `) u JOIN ` + pgschema.Qualified(schema, pgschema.TableObject) +
		` o ON o.obj_no = u.obj_no AND o.retired_seq IS NULL ORDER BY o.ref LIMIT $` + strconv.Itoa(len(args)), args, nil
}

// keysOfFact is the keys a fact of the scan asks: the key of a line, or the keys of a sign of the judge of the type.
func keysOfFact(reg *model.Registry, typeID model.ObjectTypeID, fact string) ([]string, error) {
	switch {
	case strings.HasPrefix(fact, "k:"):
		return []string{strings.TrimPrefix(fact, "k:")}, nil
	case strings.HasPrefix(fact, "e:"):
		j, ok := reg.IdentityJudgeOf(typeID)
		if !ok {
			return nil, nil
		}
		for _, ev := range j.Evidence {
			if ev.ID == strings.TrimPrefix(fact, "e:") {
				return ev.Keys, nil
			}
		}
		return nil, nil
	}
	return nil, kernel.Errorf(kernel.CodeInvalidValue, "the fact %q is neither a key nor a sign", fact)
}

// lookup is what the selects of one lookup by value are made from: the model, the schema of the KG, and the types that can hold the value.
type lookup struct {
	reg    *model.Registry
	schema string
	types  []model.ObjectType
}

// branchesOf are the selects of the objects that have the value for a key, one for each table that can hold it. n is how many arguments there are already.
func (l *lookup) branchesOf(key, value string, n, limit int) ([]string, []any, error) {
	schema, types := l.schema, l.types
	switch {
	case key == model.EvidenceName:
		var out []string
		args := []any{value}
		for _, t := range types {
			out = append(out, fmt.Sprintf(`(SELECT obj_no FROM %s WHERE name = $%d LIMIT %d)`, pgschema.Qualified(schema, pgschema.TypeTable(t.TypeNo)), n+1, limit))
		}
		return out, args, nil
	case strings.HasPrefix(key, "is."):
		nos := make([]string, 0, len(types))
		for _, t := range types {
			nos = append(nos, strconv.Itoa(t.TypeNo))
		}
		q := fmt.Sprintf(`(SELECT i.obj_no FROM %s i JOIN %s o ON o.obj_no = i.obj_no WHERE i.scheme = $%d AND i.value = $%d AND i.seq_to IS NULL AND o.type_no IN (%s) LIMIT %d)`,
			pgschema.Qualified(schema, pgschema.TableObjectIdentifier), pgschema.Qualified(schema, pgschema.TableObject), n+1, n+2, strings.Join(nos, ","), limit)
		return []string{q}, []any{key, value}, nil
	}
	return l.propertyBranches(key, value, n, limit)
}

// propertyBranches are the selects for a key that is a property or properties joined by "+", whose value is the values of the parts joined (model.JoinKeyValue).
func (l *lookup) propertyBranches(key, value string, n, limit int) ([]string, []any, error) {
	reg, schema, types := l.reg, l.schema, l.types
	parts := strings.Split(key, "+")
	values := []string{value}
	if len(parts) > 1 {
		values = strings.Split(value, model.JoinKeyValue("", ""))
	}
	if len(values) != len(parts) {
		return nil, nil, nil
	}
	args := make([]any, len(values))
	for i, v := range values {
		args[i] = v
	}
	var out []string
	for _, t := range types {
		conds := make([]string, 0, len(parts))
		for i, part := range parts {
			cond, ok, err := propertyCond(reg, t, part, n+i+1)
			if err != nil {
				return nil, nil, err
			}
			if !ok {
				conds = nil
				break
			}
			conds = append(conds, cond)
		}
		if len(conds) == len(parts) {
			out = append(out, fmt.Sprintf(`(SELECT obj_no FROM %s WHERE %s LIMIT %d)`, pgschema.Qualified(schema, pgschema.TypeTable(t.TypeNo)), strings.Join(conds, " AND "), limit))
		}
	}
	if len(out) == 0 {
		return nil, nil, nil
	}
	return out, args, nil
}

// propertyCond is the condition that the document of a type has the value $arg for the property, written as the index of the search set is, so that it is used.
// A property that the document of the type does not hold (the type lacks it, or its value is volatile) is no condition: ok is false.
func propertyCond(reg *model.Registry, t model.ObjectType, id string, arg int) (string, bool, error) {
	pid, err := kernel.ParseID[model.PropertyKind](id)
	if err != nil {
		return "", false, kernel.Errorf(kernel.CodeInvalidValue, "the key part %q is no property id", id)
	}
	ref, ok := reg.Property(pid)
	if !ok {
		return "", false, kernel.Errorf(kernel.CodeInvalidValue, "the model has no property %q", id)
	}
	held := false
	for _, p := range reg.EffectiveProperties(t.ID) {
		if p.AttrNo == ref.Property.AttrNo && p.EffectiveHistory() != model.HistoryVolatile {
			held = true
		}
	}
	if !held {
		return "", false, nil
	}
	vt, ok := reg.ValueType(ref.Property.ValueType)
	if !ok {
		return "", false, kernel.Errorf(kernel.CodeInvalidValue, "the property %q has no value type", id)
	}
	if vt.Base == model.BaseList {
		return fmt.Sprintf(`(doc->'%d'->'v') @> to_jsonb($%d::text)`, ref.Property.AttrNo, arg), true, nil
	}
	if vt.Base == model.BaseMap {
		return "", false, nil
	}
	expr, err := pgschema.Expr("doc", ref.Property.AttrNo, vt.Base)
	if err != nil {
		return "", false, err
	}
	typ, err := pgschema.ColumnType(vt.Base)
	if err != nil {
		return "", false, err
	}
	return fmt.Sprintf(`%s = $%d::%s`, expr, arg, typ), true, nil
}

// Rows reads the live rows of objects by their ids: the name, the attributes of the document (without the volatile ones), the references of the sources and
// the type. An object that is not there is left out. The attribute values are as the document keeps them.
func (ix *Index) Rows(ctx context.Context, ids []graph.ObjectID) (map[graph.ObjectID]graph.ObjectRow, error) {
	out := map[graph.ObjectID]graph.ObjectRow{}
	if len(ids) == 0 {
		return out, nil
	}
	schema, err := ix.schemaName(ctx)
	if err != nil {
		return nil, err
	}
	refs := make([]string, len(ids))
	for i, id := range ids {
		refs[i] = id.String()
	}
	list := jsonText(refs)
	err = ix.pool.Tx(ctx, pgconn.RoleAPIRead, true, func(tx *sql.Tx) error {
		types, e := typesOf(ctx, tx, schema, list)
		if e != nil {
			return e
		}
		nos := make([]int, 0, len(types))
		for no := range types {
			nos = append(nos, no)
		}
		sort.Ints(nos)
		for _, no := range nos {
			if e := readRows(ctx, tx, schema, no, list, out); e != nil {
				return e
			}
		}
		return nil
	})
	return out, pgconn.DBErr(err, "read the rows of the objects")
}

// typesOf says which type tables hold the live objects of the refs.
func typesOf(ctx context.Context, tx *sql.Tx, schema, list string) (map[int]bool, error) {
	rows, err := tx.QueryContext(ctx, `SELECT DISTINCT type_no FROM `+pgschema.Qualified(schema, pgschema.TableObject)+
		` WHERE retired_seq IS NULL AND ref IN (SELECT jsonb_array_elements_text($1::jsonb))`, list)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[int]bool{}
	for rows.Next() {
		var no int
		if err := rows.Scan(&no); err != nil {
			return nil, err
		}
		out[no] = true
	}
	return out, rows.Err()
}

func readRows(ctx context.Context, tx *sql.Tx, schema string, typeNo int, list string, out map[graph.ObjectID]graph.ObjectRow) error {
	rows, err := tx.QueryContext(ctx, `SELECT ref, name, doc, source_refs, seq_from FROM `+pgschema.Qualified(schema, pgschema.TypeTable(typeNo))+
		` WHERE ref IN (SELECT jsonb_array_elements_text($1::jsonb))`, list)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var ref, name string
		var doc, src []byte
		var seq int64
		if err := rows.Scan(&ref, &name, &doc, &src, &seq); err != nil {
			return err
		}
		id, err := kernel.ParseID[graph.ObjectKind](ref)
		if err != nil {
			return err
		}
		attrs, err := DecodeDoc(doc)
		if err != nil {
			return err
		}
		var refs []string
		if err := json.Unmarshal(src, &refs); err != nil {
			return err
		}
		out[id] = graph.ObjectRow{ID: id, TypeNo: typeNo, Name: name, Attrs: attrs, SourceRefs: refs, SeqFrom: seq}
	}
	return rows.Err()
}

// DecodeDoc reads the document of a row of a type table into attributes. Only the values are read (a number keeps the text it was written with).
func DecodeDoc(raw []byte) (map[int]graph.Attr, error) {
	var in map[string]struct {
		V json.RawMessage `json:"v"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, err
	}
	out := make(map[int]graph.Attr, len(in))
	for key, a := range in {
		no, err := strconv.Atoi(key)
		if err != nil {
			return nil, kernel.Errorf(kernel.CodeInternal, "a stored attribute has the key %q", key)
		}
		dec := json.NewDecoder(bytes.NewReader(a.V))
		dec.UseNumber()
		var v any
		if err := dec.Decode(&v); err != nil {
			return nil, err
		}
		out[no] = graph.Attr{Value: v}
	}
	return out, nil
}

// Identifiers reads the identifiers the objects hold now, by object.
func (ix *Index) Identifiers(ctx context.Context, ids []graph.ObjectID) (map[graph.ObjectID][]graph.IdentifierRecord, error) {
	out := map[graph.ObjectID][]graph.IdentifierRecord{}
	if len(ids) == 0 {
		return out, nil
	}
	schema, err := ix.schemaName(ctx)
	if err != nil {
		return nil, err
	}
	refs := make([]string, len(ids))
	for i, id := range ids {
		refs[i] = id.String()
	}
	err = ix.pool.Tx(ctx, pgconn.RoleAPIRead, true, func(tx *sql.Tx) error {
		rows, e := tx.QueryContext(ctx, `SELECT o.ref, i.scheme, i.value, i.scope FROM `+pgschema.Qualified(schema, pgschema.TableObjectIdentifier)+` i JOIN `+
			pgschema.Qualified(schema, pgschema.TableObject)+` o ON o.obj_no = i.obj_no WHERE i.seq_to IS NULL AND o.ref IN (SELECT jsonb_array_elements_text($1::jsonb))`, jsonText(refs))
		if e != nil {
			return e
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var ref string
			var r graph.IdentifierRecord
			if e := rows.Scan(&ref, &r.Scheme, &r.Value, &r.Scope); e != nil {
				return e
			}
			id, e := kernel.ParseID[graph.ObjectKind](ref)
			if e != nil {
				return e
			}
			r.Object = id
			out[id] = append(out[id], r)
		}
		return rows.Err()
	})
	return out, pgconn.DBErr(err, "read the identifiers of the objects")
}
