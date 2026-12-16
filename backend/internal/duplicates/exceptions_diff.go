package duplicates

// ChangedSameRows are the rows of the body that decide a pair to be the same and are new or different from the row the base has for the pair (another survivor, or another
// verdict before). They are the rows that merge two objects, so they are what an approver is asked to read both objects of.
func ChangedSameRows(base, body []byte) []ExceptionRow {
	next, problems := ParseExceptions(body)
	if len(problems) > 0 {
		return nil
	}
	before, _ := ParseExceptions(base)
	var out []ExceptionRow
	for _, r := range next.Rows {
		if r.Verdict != VerdictSame {
			continue
		}
		old, had := before.Row(r.Pair[0], r.Pair[1])
		if !had || old.Verdict != VerdictSame || old.Survivor != r.Survivor {
			out = append(out, r)
		}
	}
	return out
}
