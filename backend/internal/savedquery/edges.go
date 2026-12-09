package savedquery

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"github.com/ysk6506/praxium/backend/internal/queryexec"
)

// The edge definitions (REQ-600, saved-queries.md 7, ADR-0195): a SELECT that gives src and dst, kept as an item of the definition store, and made a view of the
// query schemas of every KG, so that the graph functions take its name as an edge. A KG whose schemas cannot hold the view (its model lacks a column the SELECT
// reads, the SELECT does not give src and dst) has the definition "unusable" with the reason, and no other KG is affected.

// EdgeDoc is an edge definition as a person writes it.
type EdgeDoc struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Description string `json:"description"`
	SQL         string `json:"sql"`
}

// The codes of the problems of an edge definition.
const (
	CodeEdgeSQL    = "edge_definition.sql.refused"
	CodeEdgeName   = "edge_definition.id.view_name"
	CodeEdgeShape  = "edge_definition.sql.shape"
	CodeEdgeExists = "edge_definition.view.name_taken"
)

// Validate is the check of an edge definition that needs no database: the fields, the name of the view and the screen of the text of the SELECT, which is the
// screen of the saved queries (nothing but a read, none of the functions that do harm, no schema but the grade's own).
func (d EdgeDoc) Validate() []Problem {
	var ps []Problem
	switch {
	case d.ID == "":
		ps = append(ps, problem("/id", CodeRequired, "the id is required"))
	default:
		if _, err := pgschema.EdgeViewName(d.ID); err != nil {
			ps = append(ps, problem("/id", CodeEdgeName, "%s", err.Error()))
		}
	}
	ps = append(ps, textProblem("/title", "the title is required", "the title", d.Title, maxTitleBytes)...)
	ps = append(ps, textProblem("/description", "the description is required: it says what an edge of it means", "the description", d.Description, maxDescription)...)
	if strings.TrimSpace(d.SQL) == "" {
		return append(ps, problem("/sql", CodeRequired, "the SQL is required: a SELECT that gives src and dst"))
	}
	if _, xe := queryexec.Screen(d.SQL, 0, queryexec.MaxSQLBytes); xe != nil {
		ps = append(ps, problem("/sql", CodeEdgeSQL, "%s", xe.Message))
	}
	return ps
}

// EdgeItemID is the ID of the item of an edge definition.
func EdgeItemID(id string) string { return definitions.EdgeItemPrefix + id }

// EdgeKG is what became of an edge definition in one KG.
type EdgeKG struct {
	KGNo      int64
	KG        string
	State     string
	MinGrade  string
	Reason    string
	CheckedAt time.Time
}

// The states of an edge definition in a KG.
const (
	EdgeOK       = "ok"
	EdgeUnusable = "unusable"
)

// EdgeRecord is an edge definition of the main line with its view and what became of it in each KG.
type EdgeRecord struct {
	Doc         EdgeDoc
	ItemID      string
	Revision    int64
	ContentHash string
	View        string
	KGs         []EdgeKG
}

// Edges lists the edge definitions of the main line, each with its state in every KG that has a row for it.
func (s *Service) Edges(ctx context.Context) ([]EdgeRecord, error) {
	if s.defs == nil {
		return []EdgeRecord{}, nil
	}
	items, err := s.defs.Items(ctx, definitions.KindEdgeDefinition)
	if err != nil {
		return nil, err
	}
	states, err := s.edgeStates(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]EdgeRecord, 0, len(items))
	for _, it := range items {
		var doc EdgeDoc
		if err := json.Unmarshal(it.Body, &doc); err != nil {
			continue
		}
		view, _ := pgschema.EdgeViewName(doc.ID)
		out = append(out, EdgeRecord{Doc: doc, ItemID: it.ItemID, Revision: it.RevNo, ContentHash: it.ContentHash, View: view, KGs: states[doc.ID]})
	}
	return out, nil
}

// Edge gives one edge definition of the main line.
func (s *Service) Edge(ctx context.Context, id string) (EdgeRecord, error) {
	all, err := s.Edges(ctx)
	if err != nil {
		return EdgeRecord{}, err
	}
	for _, e := range all {
		if e.Doc.ID == id {
			return e, nil
		}
	}
	return EdgeRecord{}, kernel.Errorf(kernel.CodeNotFound, "no edge definition %q", id)
}

type kgRef struct {
	no int64
	id string
}

// edgeStates are the rows of edge_view by edge, with the KG each is of, in the order of the KG number.
func (s *Service) edgeStates(ctx context.Context) (map[string][]EdgeKG, error) {
	out := map[string][]EdgeKG{}
	err := s.pool.Tx(ctx, pgconn.RoleAPIRead, true, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT v.kg_no, c.kg_id, v.edge_id, v.state, v.min_grade, v.reason, v.checked_at
			FROM edge_view v JOIN kg_catalog c ON c.kg_no = v.kg_no ORDER BY v.edge_id, v.kg_no`)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var k EdgeKG
			var edge string
			if err := rows.Scan(&k.KGNo, &k.KG, &edge, &k.State, &k.MinGrade, &k.Reason, &k.CheckedAt); err != nil {
				return err
			}
			k.CheckedAt = k.CheckedAt.UTC()
			out[edge] = append(out[edge], k)
		}
		return rows.Err()
	})
	return out, err
}

// kgsOf lists the KGs that have a query schema to put a view into: not the ones that are being made or deleted.
func (s *Service) kgsOf(ctx context.Context) ([]kgRef, error) {
	var out []kgRef
	err := s.pool.Tx(ctx, pgconn.RoleAPIRead, true, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT c.kg_no, c.kg_id FROM kg_catalog c WHERE c.kg_id NOT IN (SELECT kg_id FROM kg_deleting)
			AND c.kg_id NOT IN (SELECT kg_id FROM kg_making) ORDER BY c.kg_no`)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var k kgRef
			if err := rows.Scan(&k.no, &k.id); err != nil {
				return err
			}
			out = append(out, k)
		}
		return rows.Err()
	})
	return out, err
}

// edgeMark is the comment a view of an edge definition carries: only a view that has it is replaced or dropped by the server, so that an edge definition never
// takes the place of a view of the model.
func edgeMark(id, hash string) string { return "praxium:edge:" + id + ":" + hash }

// ReconcileEdges makes the query schemas of every KG hold the views of the edge definitions of the main line, and takes away the views of those that are gone.
// It runs when the server starts, when it follows a head with other items, and every minute (a KG that was made after the definition, or whose query schemas were
// made again by a change of the model, has no view until it does). A KG that is already as the definitions say it is not touched.
func (s *Service) ReconcileEdges(ctx context.Context) error {
	if s.defs == nil {
		return nil
	}
	items, err := s.defs.Items(ctx, definitions.KindEdgeDefinition)
	if err != nil {
		return err
	}
	kgs, err := s.kgsOf(ctx)
	if err != nil {
		return err
	}
	states, err := s.edgeStates(ctx)
	if err != nil {
		return err
	}
	want, hash := wantedEdges(items)
	var failed []error
	for _, kg := range kgs {
		failed = append(failed, s.reconcileKG(ctx, kg, want, hash, states)...)
	}
	return errors.Join(failed...)
}

// wantedEdges reads the documents of the items by id, with the hash of the content each was stored with.
func wantedEdges(items []DefItem) (map[string]EdgeDoc, map[string]string) {
	want, hash := map[string]EdgeDoc{}, map[string]string{}
	for _, it := range items {
		var doc EdgeDoc
		if json.Unmarshal(it.Body, &doc) == nil && doc.ID != "" {
			want[doc.ID], hash[doc.ID] = doc, it.ContentHash
		}
	}
	return want, hash
}

// reconcileKG puts the views of the wanted definitions into one KG and takes away the views of those that are gone. The failures are told, and none of them
// keeps the others from being made.
func (s *Service) reconcileKG(ctx context.Context, kg kgRef, want map[string]EdgeDoc, hash map[string]string, states map[string][]EdgeKG) []error {
	have := map[string]EdgeKG{}
	for edge, ks := range states {
		for _, k := range ks {
			if k.KGNo == kg.no {
				have[edge] = k
			}
		}
	}
	var failed []error
	for id, doc := range want {
		if err := s.reconcileOne(ctx, kg, doc, hash[id], have[id]); err != nil {
			failed = append(failed, err)
			s.log.Warn("an edge definition could not be put into a KG", slog.String("edge", id), slog.String("kg", kg.id), slog.String("error", err.Error()))
		}
	}
	for id := range have {
		if _, kept := want[id]; kept {
			continue
		}
		if err := s.dropEdge(ctx, kg, id); err != nil {
			failed = append(failed, err)
		}
	}
	return failed
}

// reconcileOne makes the view of one edge definition in the query schemas of one KG, unless they hold it already.
func (s *Service) reconcileOne(ctx context.Context, kg kgRef, doc EdgeDoc, hash string, have EdgeKG) error {
	view, err := pgschema.EdgeViewName(doc.ID)
	if err != nil {
		return nil // a definition that was stored without the check of its name stands as unusable nowhere: the merge check refuses it
	}
	if have.State != "" && s.edgeInPlace(ctx, kg, view, doc.ID, hash, have) {
		return nil
	}
	state := EdgeKG{KGNo: kg.no, State: EdgeUnusable}
	scr, xe := queryexec.Screen(doc.SQL, 0, queryexec.MaxSQLBytes)
	if xe != nil {
		state.Reason = xe.Message
		return s.keepEdgeState(ctx, kg, doc.ID, hash, state)
	}
	token, err := s.token(ctx)
	if err != nil {
		return err
	}
	v := edgeView{kg: kg, view: view, id: doc.ID, hash: hash, text: scr.Text, token: token}
	min, lastErr, err := s.tryGrades(ctx, v)
	if err != nil {
		return err
	}
	state.MinGrade = min
	if min != "" {
		state.State = EdgeOK
	} else {
		state.Reason = lastErr
	}
	return s.keepEdgeState(ctx, kg, doc.ID, hash, state)
}
