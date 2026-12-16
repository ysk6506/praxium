package main

import (
	"context"
	"encoding/json"

	"github.com/ysk6506/praxium/backend/internal/duplicates"
	"github.com/ysk6506/praxium/backend/internal/pgduplicates"
	"github.com/ysk6506/praxium/backend/internal/pgingest"
)

// The possible overlaps of a trial (ADR-0242 decision 6): the objects the run of the trial would make that the KG does not have yet are judged against the objects the KG
// has, by the judge and the lookup by value of the scan. What is kept with the trial is the number of the overlaps it found and the first maxTrialOverlaps of them, by the
// likeliest first; a name, a value or a hash is not kept: a name is read again when the trial is read, by what the caller may read.

// maxTrialOverlaps is how many overlaps a trial lists; the number it found is kept as well.
const maxTrialOverlaps = 50

// maxTrialJudged is how many new objects of a trial are judged. A trial that would make more says it was cut (truncated).
const maxTrialJudged = 2000

// trialOverlapItem is one overlap as it is kept.
type trialOverlapItem struct {
	Type              string   `json:"type"`
	TrialRef          string   `json:"trial_ref"`
	ExistingObjectID  string   `json:"existing_object_id"`
	Verdict           string   `json:"verdict"`
	Score             float64  `json:"score"`
	EvidenceKinds     []string `json:"evidence_kinds"`
	ExistingSourceIDs []string `json:"existing_source_ids"`
}

// trialOverlaps is the document kept with the trial.
type trialOverlaps struct {
	Items     []trialOverlapItem `json:"items"`
	Total     int                `json:"total"`
	Truncated bool               `json:"truncated"`
}

// overlapsOf judges the new objects of the run a trial left, and gives the document to keep. A server that has no scan has none to give: the document is empty.
func (d *trialDesk) overlapsOf(ctx context.Context, ran trialRan) (trialOverlaps, error) {
	none := trialOverlaps{Items: []trialOverlapItem{}}
	if d.dups == nil {
		return none, nil
	}
	news, more, err := pgduplicates.StagedNew(ctx, d.dups.pool, pgingest.TrialSchema(ran.no), maxTrialJudged)
	if err != nil || len(news) == 0 {
		return none, err
	}
	found, err := duplicates.Overlaps(ctx, d.dups.reg(), pgduplicates.NewIndex(d.dups.pool, ran.kg, d.dups.reg), ran.source, news, duplicates.DefaultOptions().MaxBlock)
	if err != nil {
		return none, err
	}
	return overlapDoc(found, more), nil
}

// overlapDoc keeps the first overlaps of those found.
func overlapDoc(found []duplicates.Overlap, more bool) trialOverlaps {
	doc := trialOverlaps{Items: []trialOverlapItem{}, Total: len(found), Truncated: more || len(found) > maxTrialOverlaps}
	for i, o := range found {
		if i == maxTrialOverlaps {
			break
		}
		doc.Items = append(doc.Items, trialOverlapItem{Type: o.Type, TrialRef: o.TrialRef, ExistingObjectID: o.Existing.String(), Verdict: o.Verdict, Score: o.Score,
			EvidenceKinds: listOf(o.Evidence), ExistingSourceIDs: listOf(o.SourceIDs)})
	}
	return doc
}

func listOf(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// emptyOverlaps is the document of a trial that found none (and of one that is not over).
func emptyOverlaps() json.RawMessage {
	return mustJSON(trialOverlaps{Items: []trialOverlapItem{}})
}
