package pgingest

import (
	"context"
	"database/sql"
	"strconv"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The reading of the pages of the fifth step. A page reads and changes nothing; the place says where it begins.

// IsolatePage reads the page the place says: see ingest.Isolator.
func (s *Store) IsolatePage(ctx context.Context, lease ingest.RunLease) (ingest.IsolatePage, error) {
	var page ingest.IsolatePage
	err := s.tx(ctx, roleBulk, func(tx *sql.Tx) error {
		r, err := s.mustIsolate(ctx, tx, lease, false)
		if err != nil {
			return err
		}
		st := r.st
		if st.Finished {
			return kernel.Errorf(ingest.CodeRunStage, "the fifth step of the run %d is done", lease.No)
		}
		page = ingest.IsolatePage{Unit: st.Unit, Phase: st.Phase, Schemes: st.Schemes}
		switch st.Phase {
		case ingest.IsolatePhaseIdents:
			return r.identPage(ctx, tx, &page)
		case ingest.IsolatePhaseEnds:
			return r.endsPage(ctx, tx, &page)
		}
		return r.seatPage(ctx, tx, &page)
	})
	return page, err
}

// identPage reads the identifiers of a page that more than one object has.
func (r *isoRun) identPage(ctx context.Context, tx *sql.Tx, page *ingest.IsolatePage) error {
	cur := r.st.Cur
	var end ingest.IsolateCursor
	q := r.q(isoIdentEndSQL)
	r.saw(tx, "find the end of the page of the identifiers", q, cur.Scheme, cur.Value, cur.Scope, r.st.Size-1)
	err := tx.QueryRowContext(ctx, q, cur.Scheme, cur.Value, cur.Scope, r.st.Size-1).Scan(&end.Scheme, &end.Value, &end.Scope)
	page.Last = isNoRows(err)
	if err != nil && !page.Last {
		return dbErr(err, "find the end of the page of the identifiers")
	}
	page.Through = end
	var key *ingest.IdentKey
	// the page is the lines up to the end of the identifier its last line is of: the lines before it and all the lines of that identifier
	args := []any{cur.Scheme, cur.Value, cur.Scope, r.st.Size}
	if !page.Last {
		var n int
		q := r.q(isoIdentRowsSQL)
		r.saw(tx, "count the lines of the last identifier of the page", q, end.Scheme, end.Value, end.Scope)
		if err := tx.QueryRowContext(ctx, q, end.Scheme, end.Value, end.Scope).Scan(&n); err != nil {
			return dbErr(err, "count the lines of the last identifier of the page")
		}
		args = append(args[:3], r.st.Size+n, end.Scheme, end.Value, end.Scope)
	}
	return r.query(ctx, tx, "read the identifiers that more than one object has", isoIdentKeysSQL(page.Last), func(rows *sql.Rows) error {
		var scheme, value, scope string
		var c ingest.IdentClaimant
		if err := rows.Scan(&scheme, &value, &scope, &c.ObjNo, &c.Ref, &c.Staged, &c.Holds); err != nil {
			return err
		}
		if key == nil || key.Scheme != scheme || key.Value != value || key.Scope != scope {
			page.Keys = append(page.Keys, ingest.IdentKey{Scheme: scheme, Value: value, Scope: scope})
			key = &page.Keys[len(page.Keys)-1]
		}
		key.Claimants = append(key.Claimants, c)
		return nil
	}, args...)
}

// endsPage reads where a page of the links by their number ends.
func (r *isoRun) endsPage(ctx context.Context, tx *sql.Tx, page *ingest.IsolatePage) error {
	var n int
	var last int64
	q := r.q(isoLinkExtentSQL)
	r.saw(tx, "find the end of the page of the links", q, r.st.Cur.No, r.st.Size)
	if err := tx.QueryRowContext(ctx, q, r.st.Cur.No, r.st.Size).Scan(&n, &last); err != nil {
		return dbErr(err, "find the end of the page of the links")
	}
	page.Last = n < r.st.Size
	page.Through = ingest.IsolateCursor{No: max(last, r.st.Cur.No)}
	return nil
}

// isoCardTypes are the link types that hold an end to one: all of them (the ones whose links the check looks at), the ones that hold the
// start, and the ones that hold the end.
func (r *isoRun) cardTypes() (all []string, out, in map[int]bool) {
	out, in = map[int]bool{}, map[int]bool{}
	for _, c := range r.st.Cards {
		all = append(all, strconv.Itoa(c.LinkTypeNo))
		out[c.LinkTypeNo], in[c.LinkTypeNo] = c.FromOne, c.ToOne
	}
	return all, out, in
}

// isoScan reads the columns of a link at a place (isoLinkCols), then whether the KG has it, then the rest.
func isoScan(rows *sql.Rows, l *ingest.SeatLink, rest ...any) error {
	return rows.Scan(append([]any{&l.LinkNo, &l.Ref, &l.TypeNo, &l.Src, &l.Dst, &l.SrcType, &l.DstType, &l.SrcName, &l.DstName, &l.Kept}, rest...)...)
}

// placeOf is the place of a source in the order of the sources of the run. A record of a source the order does not have is refused: the
// run's computation of the links was given no place for it, and no place is made up for it (ADR-0153).
func (r *isoRun) placeOf(src int64, link string) (int, error) {
	for _, s := range r.st.Order {
		if s.SrcNo == src {
			return s.Place, nil
		}
	}
	return 0, kernel.Errorf(kernel.CodeInternal, "the link %s stands on a record of the source %d, which the order of the sources of the run %d does not have", link, src, r.runNo)
}

// standing is the place of a link of the KG the run does not touch: the place first in the order of the sources of the records that stand
// under it (the numbers as a text, "" for none), or SeatNoSource when none does.
func (r *isoRun) standing(srcs, link string) (int, error) {
	place := ingest.SeatNoSource
	if srcs == "" {
		return place, nil
	}
	for _, text := range strings.Split(srcs, ",") {
		src, err := strconv.ParseInt(text, 10, 64)
		if err != nil {
			return 0, kernel.Wrap(kernel.CodeInternal, err, "read the sources under a link of the KG")
		}
		at, err := r.placeOf(src, link)
		if err != nil {
			return 0, err
		}
		if place == ingest.SeatNoSource || at < place {
			place = at
		}
	}
	return place, nil
}

// seatPage reads a page of the links of the run in the order of the check (calc_seatlink), the links of the KG the run does not touch at
// their ends that stay, and the places earlier pages took there with the links that took them.
func (r *isoRun) seatPage(ctx context.Context, tx *sql.Tx, page *ingest.IsolatePage) error {
	cur := r.st.Cur
	err := r.query(ctx, tx, "read the links of a page", isoSeatLinksSQL, func(rows *sql.Rows) error {
		var l ingest.SeatLink
		err := isoScan(rows, &l, &l.Place)
		page.Links = append(page.Links, l)
		return err
	}, cur.Place, cur.Fresh, cur.Ref, r.st.Size)
	if err != nil {
		return err
	}
	page.Last = len(page.Links) < r.st.Size
	page.Through = cur
	if n := len(page.Links); n > 0 {
		last := page.Links[n-1]
		page.Through = ingest.IsolateCursor{Place: last.Place, Fresh: !last.Kept, Ref: last.Ref}
	}
	page.Sources = r.st.Order
	return r.seatHeld(ctx, tx, page)
}

// seatHeld reads what holds the places at the ends of the links of a page: the links of the KG the run does not touch that stay, and the
// places earlier pages took with the links that took them.
func (r *isoRun) seatHeld(ctx context.Context, tx *sql.Tx, page *ingest.IsolatePage) error {
	_, out, in := r.cardTypes()
	var oT, oO, iT, iO, starts, ends []string
	seen := map[string]bool{}
	for _, l := range page.Links {
		src, dst, typ := strconv.FormatInt(l.Src, 10), strconv.FormatInt(l.Dst, 10), strconv.Itoa(l.TypeNo)
		if out[l.TypeNo] && !seen["o"+typ+"/"+src] {
			seen["o"+typ+"/"+src] = true
			oT, oO, starts = append(oT, typ), append(oO, src), append(starts, src)
		}
		if in[l.TypeNo] && !seen["i"+typ+"/"+dst] {
			seen["i"+typ+"/"+dst] = true
			iT, iO, ends = append(iT, typ), append(iO, dst), append(ends, dst)
		}
	}
	if len(starts)+len(ends) == 0 {
		return nil
	}
	err := r.query(ctx, tx, "read the links the KG keeps at the ends", isoFixedSQL, func(rows *sql.Rows) error {
		var l ingest.SeatLink
		var srcs string
		if err := isoScan(rows, &l, &srcs); err != nil {
			return err
		}
		place, err := r.standing(srcs, l.Ref)
		l.Place = place
		page.Fixed = append(page.Fixed, l)
		return err
	}, textArray(oT), textArray(oO), textArray(iT), textArray(iO))
	if err != nil {
		return err
	}
	held := map[int64]bool{}
	return r.query(ctx, tx, "read the places earlier pages took", isoTakenSQL, func(rows *sql.Rows) error {
		var t ingest.Seat
		var l ingest.SeatLink
		var src int64
		if err := rows.Scan(append([]any{&t.Side, &t.EndNo, &t.BindID, &t.LinkNo, &l.LinkNo, &l.Ref, &l.TypeNo, &l.Src, &l.Dst, &l.SrcType, &l.DstType,
			&l.SrcName, &l.DstName, &l.Kept}, &src)...); err != nil {
			return err
		}
		page.Taken = append(page.Taken, t)
		if held[l.LinkNo] {
			return nil
		}
		held[l.LinkNo] = true
		place, err := r.placeOf(src, l.Ref)
		l.Place = place
		page.Holders = append(page.Holders, l)
		return err
	}, textArray(starts), textArray(ends))
}
