package ingest

import (
	"context"
	"iter"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The targeted refresh (ingestion-extensions.md 2, REQ-225): some records of a source are read again, and only those, and applied through
// the runner as any run is. The reader of the source is narrowed to the keys that were named; where the source cannot read one record by its
// key the narrowest read it has is made (the whole dataset) and the rows of the other records are left out of what it gives. What it gives
// is what was seen: a record that is not among them is not said to be gone, so a refresh never makes a deletion.

// MaxRefreshKeys is the most records one refresh names.
const MaxRefreshKeys = 1000

// RefreshTarget names the records of one dataset of a source by their natural keys, a key of several columns written with a vertical bar
// between its parts (the form the problems of the records show).
type RefreshTarget struct {
	Dataset string   `json:"dataset_id"`
	Keys    []string `json:"keys"`
}

// CheckRefresh says whether the targets name something that can be read: at least one record, no more than MaxRefreshKeys, and only
// datasets the source has.
func CheckRefresh(src Source, targets []RefreshTarget) error {
	if len(targets) == 0 {
		return kernel.Errorf(kernel.CodeInvalidValue, "a refresh names the records to read again")
	}
	total := 0
	has := map[string]bool{}
	for _, d := range src.Datasets {
		has[d.ID] = true
	}
	seen := map[string]bool{}
	for _, t := range targets {
		switch {
		case !has[t.Dataset]:
			return kernel.Errorf(kernel.CodeInvalidValue, "the source %q has no dataset %q", src.ID, clip(t.Dataset, idClipAt))
		case seen[t.Dataset]:
			return kernel.Errorf(kernel.CodeInvalidValue, "the dataset %q is named twice", t.Dataset)
		case len(t.Keys) == 0:
			return kernel.Errorf(kernel.CodeInvalidValue, "the dataset %q is named with no key", t.Dataset)
		}
		seen[t.Dataset] = true
		for _, k := range t.Keys {
			if strings.TrimSpace(k) == "" {
				return kernel.Errorf(kernel.CodeInvalidValue, "a key of the dataset %q is empty", t.Dataset)
			}
		}
		total += len(t.Keys)
	}
	if total > MaxRefreshKeys {
		return kernel.Errorf(kernel.CodeInvalidValue, "a refresh names at most %d records, not %d", MaxRefreshKeys, total)
	}
	return nil
}

// KeyFilter is the PageReader of a refresh: the reader of the source, giving only the rows whose keys the targets name, and only the
// datasets they name (any other dataset is not given, which is no failure). The last page says what was seen, never the whole dataset.
type KeyFilter struct {
	Inner   PageReader
	targets map[string]map[string]bool
}

// NewKeyFilter makes the reader of a refresh of the targets.
func NewKeyFilter(inner PageReader, targets []RefreshTarget) *KeyFilter {
	f := &KeyFilter{Inner: inner, targets: map[string]map[string]bool{}}
	for _, t := range targets {
		keys := map[string]bool{}
		for _, k := range t.Keys {
			keys[strings.TrimSpace(k)] = true
		}
		f.targets[t.Dataset] = keys
	}
	return f
}

// ReadPages implements PageReader.
func (f *KeyFilter) ReadPages(ctx context.Context, source string, ds Dataset, opts PageOptions) iter.Seq2[Page, error] {
	return func(yield func(Page, error) bool) {
		keys, named := f.targets[ds.ID]
		if !named {
			yield(Page{}, kernel.Errorf(kernel.CodeNotFound, "the refresh does not name the dataset %s", ds.ID))
			return
		}
		for page, err := range f.Inner.ReadPages(ctx, source, ds, opts) {
			if err != nil {
				yield(Page{}, err)
				return
			}
			rows := page.Rows[:0:0]
			for _, r := range page.Rows {
				if keys[KeyText(r.Key)] {
					rows = append(rows, r)
				}
			}
			page.Rows, page.Unreadable, page.Skipped, page.Bytes = rows, nil, nil, rowsBytes(rows)
			if page.Last {
				// what was seen is true and says nothing of the records that were not named; a read that did not reach its end stays as it is
				if page.End.Complete || page.End.SeenOnly {
					page.End = Completeness{SeenOnly: true, Reason: "a refresh of some records of the dataset"}
				}
			}
			if !yield(page, nil) {
				return
			}
		}
	}
}

// Check implements PageReader: the check of the source is the check of a refresh of it.
func (f *KeyFilter) Check(ctx context.Context, source string, ds Dataset) CheckResult {
	return f.Inner.Check(ctx, source, ds)
}
