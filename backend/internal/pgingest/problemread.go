package pgingest

import (
	"context"
	"database/sql"
	"strconv"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// RecordProblem is a problem a record of a source has (record_problem, ADR-0128): the dataset, the natural key of the record, the field
// and the kind of the problem, and why. Unlike the report of a run, it holds a value of the source (the key, and what the reason says);
// the command line shows it to the person who ran the source, as the ingestion always did (ADR-0139), and the REST route of the record
// problems to one who may read the KG (ADR-0154).
type RecordProblem = ingest.RecordProblem

// MaxSourceProblems is the most problems SourceProblems gives at once.
const MaxSourceProblems = ingest.MaxProblemPage

// SourceProblems gives the problems the records of a source of a KG have now, the first limit of them in the order of the dataset, the
// key, the field, the kind and the reason, and how many there are in all. The cleaning of a run replaces the problems of the records it
// computed and keeps the others (ADR-0128 decision 7), so after a run they are the problems of the source as the KG stands. A source
// that is not put to the KG has none. It is the first page of ReadSourceProblems, counted.
func (s *Store) SourceProblems(ctx context.Context, kg graph.KGID, source string, limit int) ([]RecordProblem, int, error) {
	if limit < 0 || limit > MaxSourceProblems {
		return nil, 0, kernel.Errorf(kernel.CodeInvalidValue, "the problems of a source are read at most %d at once", MaxSourceProblems)
	}
	page, err := s.ReadSourceProblems(ctx, kg, source, ingest.ProblemQuery{Limit: max(limit, 1), Count: true})
	if err != nil {
		return nil, 0, err
	}
	if limit == 0 {
		page.Problems = nil
	}
	return page.Problems, page.Total, nil
}

// ReadSourceProblems reads a page of the problems the records of a source of a KG have now, of the kinds the query names, in the order of
// the dataset, the key, the field, the kind and the reason (ingest.ProblemBefore: each in the collation "C", the bytes), from the place the
// query goes on from. It reads the datasets of the source in their order, and of each only the rows from where the page stands, by the
// index of the records of the problems (record_problem_record: the source, the dataset, the key): the rest of the problems of the key,
// field and kind the place ends in (skipping the ones given), then the ones after them. So a page reads its own rows, the one after its last
// and the rows of the key it ends in, and not the pages before it. The count, when asked, reads every problem of the kinds. A page after a
// run changed the problems goes on from its place without an error (the pages are not one moment's list). A source that is not put to the
// KG (or a KG that is not there) has no problem, and the page says it is not attached.
func (s *Store) ReadSourceProblems(ctx context.Context, kg graph.KGID, source string, q ingest.ProblemQuery) (ingest.ProblemPage, error) {
	if err := q.Validate(); err != nil {
		return ingest.ProblemPage{}, err
	}
	out := ingest.ProblemPage{Total: -1}
	if q.Count {
		out.Total = 0 // a source that is not put to the KG has none
	}
	err := s.read(ctx, func(tx *sql.Tx) error {
		kgNo, srcNo, ok, err := sourceNumbers(ctx, tx, kg, source)
		if err != nil || !ok {
			return err
		}
		out.Attached = true
		r := prbRead{ctx: ctx, tx: tx, table: pgschema.Qualified(pgschema.SchemaName(kgNo), pgschema.TableRecordProblem), src: srcNo, q: q, seen: s.prbSeen}
		if q.Count {
			if out.Total, err = r.count(); err != nil {
				return err
			}
		}
		out.Problems, out.Next, err = r.page()
		return err
	})
	return out, dbErr(err, "read the problems of the source")
}

// prbRead is the read of one page of the problems of a source, in a transaction.
type prbRead struct {
	ctx   context.Context
	tx    *sql.Tx
	table string
	src   int64
	q     ingest.ProblemQuery
	seen  identObserver
}

// kindsArg is the kinds the query names as an array, or NULL for every kind.
func (r prbRead) kindsArg() any {
	if len(r.q.Kinds) == 0 {
		return nil
	}
	return textArray(r.q.Kinds)
}

// count is how many problems of the kinds the source has whose dataset is one of its own (the ones a page can list), up to CountLimit when it is set.
func (r prbRead) count() (int, error) {
	var n int
	stop := ""
	args := []any{r.src, r.kindsArg()}
	if r.q.CountLimit > 0 {
		stop = " LIMIT $3"
		args = append(args, r.q.CountLimit)
	}
	err := r.tx.QueryRowContext(r.ctx, "SELECT count(*) FROM (SELECT 1 FROM "+r.table+" p JOIN "+pgschema.TableSourceDataset+" d ON d."+pgschema.ColDatasetNo+" = p."+
		pgschema.ColDatasetNo+" AND d."+pgschema.ColSrcNo+" = p."+pgschema.ColSrcNo+" WHERE p."+pgschema.ColSrcNo+" = $1 AND ($2::text[] IS NULL OR p."+
		pgschema.ColKind+" = ANY($2::text[]))"+stop+") x", args...).Scan(&n)
	return n, err
}

// prbDataset is a dataset of the source: its number and its id.
type prbDataset struct {
	no int64
	id string
}

// datasets is the datasets of the source from the one the page goes on in, in the order of their ids.
func (r prbRead) datasets() ([]prbDataset, error) {
	from := ""
	if r.q.After != nil {
		from = r.q.After.Dataset
	}
	rows, err := r.tx.QueryContext(r.ctx, "SELECT "+pgschema.ColDatasetNo+", "+pgschema.ColDatasetID+" FROM "+pgschema.TableSourceDataset+" WHERE "+
		pgschema.ColSrcNo+" = $1 AND "+pgschema.ColDatasetID+` >= $2 COLLATE "C" ORDER BY `+pgschema.ColDatasetID+` COLLATE "C"`, r.src, from)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []prbDataset
	for rows.Next() {
		var d prbDataset
		if err := rows.Scan(&d.no, &d.id); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// page reads the problems of the page, dataset after dataset, one more than the limit to tell whether more follow, and the place it ends.
func (r prbRead) page() ([]RecordProblem, *ingest.ProblemPlace, error) {
	datasets, err := r.datasets()
	if err != nil {
		return nil, nil, err
	}
	var out []RecordProblem
	for _, d := range datasets {
		got, err := r.ofDataset(d, r.q.Limit+1-len(out))
		if err != nil {
			return nil, nil, err
		}
		if out = append(out, got...); len(out) > r.q.Limit {
			out = out[:r.q.Limit]
			return out, r.placeOf(out), nil
		}
	}
	return out, nil, nil
}

// placeOf is the place a page ends at: its last problem's dataset, key, field and kind, and how many of those four the pages gave (the ones
// of this page, and the ones the place it went on from gave when they are the same four).
func (r prbRead) placeOf(page []RecordProblem) *ingest.ProblemPlace {
	last := page[len(page)-1]
	at := &ingest.ProblemPlace{Dataset: last.Dataset, Key: last.Key, Field: last.Field, Kind: last.Kind}
	for i := len(page) - 1; i >= 0 && prbSameGroup(page[i], at); i-- {
		at.Given++
	}
	if a := r.q.After; a != nil && a.Dataset == at.Dataset && a.Key == at.Key && a.Field == at.Field && a.Kind == at.Kind {
		at.Given += a.Given
	}
	return at
}

func prbSameGroup(p RecordProblem, at *ingest.ProblemPlace) bool {
	return p.Dataset == at.Dataset && p.Key == at.Key && p.Field == at.Field && p.Kind == at.Kind
}

// prbOrder is the order of the problems of a dataset, each text in the collation "C" (the key is in it already).
const prbOrder = `p.key, p.field COLLATE "C", p.kind COLLATE "C", p.reason COLLATE "C"`

// ofDataset reads at most n problems of a dataset in their order. In the dataset the page goes on in, they are the ones of the key, field
// and kind of the place after the ones given (they are few: the problems of one field of one record), then the ones after those three.
func (r prbRead) ofDataset(d prbDataset, n int) ([]RecordProblem, error) {
	a := r.q.After
	if a == nil || a.Dataset != d.id {
		return r.query(d, "", nil, 0, n)
	}
	same, err := r.query(d, " AND p."+pgschema.ColKey+` = $4 AND p.field COLLATE "C" = $5 AND p.kind COLLATE "C" = $6`, []any{a.Key, a.Field, a.Kind}, a.Given, n)
	if err != nil || len(same) == n {
		return same, err
	}
	// the key bounds the range of the index; the row compares the rest
	after, err := r.query(d, " AND p."+pgschema.ColKey+` >= $4 AND (p.key, p.field COLLATE "C", p.kind COLLATE "C") > ($4, $5, $6)`, []any{a.Key, a.Field, a.Kind}, 0, n-len(same))
	return append(same, after...), err
}

// query reads at most n problems of a dataset in their order, of the rows the condition picks (its arguments from $4), the first skip left
// out.
func (r prbRead) query(d prbDataset, cond string, condArgs []any, skip, n int) ([]RecordProblem, error) {
	args := append([]any{r.src, d.no, r.kindsArg()}, condArgs...)
	args = append(args, skip, n)
	query := "SELECT p." + pgschema.ColKey + ", p." + pgschema.ColField + ", p." + pgschema.ColKind + ", p." + pgschema.ColReason + " FROM " + r.table +
		" p WHERE p." + pgschema.ColSrcNo + " = $1 AND p." + pgschema.ColDatasetNo + " = $2 AND ($3::text[] IS NULL OR p." + pgschema.ColKind + " = ANY($3::text[]))" +
		cond + " ORDER BY " + prbOrder + " OFFSET $" + strconv.Itoa(len(args)-1) + " LIMIT $" + strconv.Itoa(len(args))
	if r.seen != nil {
		r.seen(r.tx, "read a page of the problems", query, args)
	}
	rows, err := r.tx.QueryContext(r.ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []RecordProblem
	for rows.Next() {
		p := RecordProblem{Dataset: d.id}
		if err := rows.Scan(&p.Key, &p.Field, &p.Kind, &p.Reason); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// sourceNumbers is the number of the KG and of the source in it; ok is false when the source is not put to the KG.
func sourceNumbers(ctx context.Context, tx *sql.Tx, kg graph.KGID, source string) (kgNo, srcNo int64, ok bool, err error) {
	err = tx.QueryRowContext(ctx, "SELECT c."+catalogKGNo+", s."+pgschema.ColSrcNo+" FROM "+catalogTable+" c JOIN "+pgschema.TableSourceState+
		" s ON s."+pgschema.ColKGID+" = c."+catalogKGID+" WHERE c."+catalogKGID+" = $1 AND s."+pgschema.ColSourceID+" = $2", kg.String(), source).Scan(&kgNo, &srcNo)
	if isNoRows(err) {
		return 0, 0, false, nil
	}
	return kgNo, srcNo, err == nil, err
}
