package falkorsink

import (
	"context"

	"github.com/ysk6506/praxium/backend/internal/graph"
)

// What the changes after a change number touched (ADR-0172): the incremental copy writes these and nothing else.

// touched is what the changes after a change number name: the objects and links whose state may differ from what the graph has.
type touched struct{ objects, links map[string]bool }

func (x *pass) touchedAfter(ctx context.Context, after int64, info graph.SnapshotInfo) (touched, error) {
	t := touched{objects: map[string]bool{}, links: map[string]bool{}}
	if err := x.touchedByChanges(ctx, after, info, t); err != nil {
		return t, err
	}
	return t, x.touchedByLines(ctx, after, info, t)
}

// touchedByChanges names what the entries of the applied changes after a change number touched.
func (x *pass) touchedByChanges(ctx context.Context, after int64, info graph.SnapshotInfo, t touched) error {
	from := after
	for {
		page, err := x.e.Source.AppliedChanges(ctx, x.kg.ID, from, 100)
		if err != nil {
			return err
		}
		past := false
		for _, c := range page {
			from = max(from, c.Batch.Seq)
			if c.Batch.Seq > info.Seq {
				past = true // not readable in the snapshot: the next copy has it
				continue
			}
			for _, en := range c.Entries {
				switch en.Entity {
				case "object":
					t.objects[en.ID] = true
				case "link":
					t.links[en.ID] = true
				}
			}
		}
		if len(page) < 100 || past {
			return nil
		}
	}
}

// touchedByLines names the objects the light lines of the changes after a change number touched.
func (x *pass) touchedByLines(ctx context.Context, after int64, info graph.SnapshotInfo, t touched) error {
	const lightPage = 10000
	from := after
	for {
		page, err := x.e.Source.LightChanges(ctx, x.kg.ID, from, lightPage)
		if err != nil {
			return err
		}
		for _, l := range page {
			if l.Seq <= info.Seq {
				t.objects[l.Object.String()] = true
			}
		}
		if len(page) < lightPage {
			return nil
		}
		next := page[len(page)-1].Seq - 1 // lines of the last change number may go on in the next page
		if next <= from {
			next = page[len(page)-1].Seq
		}
		from = next
	}
}
