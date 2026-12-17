package main

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

// One proposal with several type-overlay changes (ADR-0254, decision 7), over the real routes, the grades and the approvals, with made up people. Every helper starts with dse or rst.

const rstSiteChange = `{"op":"put","target":"ot.site","document":` + dseSite + `}`
const rstRackChange = `{"op":"put","target":"ot.rack","document":` + dseRack + `}`
const rstServerChange = `{"op":"put","target":"ot.physical_server","document":` + dseServerAdds + `}`

// rstPost sends a batch as a person and gives the status and the whole answer, the problem included.
func rstPost(t *testing.T, hs *httptest.Server, who, body string) (int, string) {
	t.Helper()
	return rstRaw(t, hs, who, http.MethodPost, "/v1/type-overlays:batch", body)
}

// rstRaw sends a request as a person and gives the status and the text of the answer.
func rstRaw(t *testing.T, hs *httptest.Server, who, method, path, body string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(method, hs.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	dseKeys++
	req.Header.Set("Authorization", "Bearer "+who)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", fmt.Sprintf("rst-%s-%06d", who, dseKeys))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(raw)
}

func rstBatch(changes ...string) string {
	return `{"title":"three overlays","changes":[` + strings.Join(changes, ",") + `]}`
}

// [REQ-1901]
// Three new overlays are one proposal: one grade, one approval path, and one merge that stores all of them together with their own property numbers; the same batch sent again is
// the same proposal (already_proposed), and a batch with a wrong member stores and proposes nothing and says where the wrong one is.
func TestRstBatchOfOverlaysIsOneProposalAndOneMerge(t *testing.T) {
	hs, dir := dseServe(t)
	body := rstBatch(rstServerChange, rstSiteChange, rstRackChange)
	if st, data := dseCall(t, hs, "writer", "POST", "/v1/type-overlays:batch", `{"dry_run":true,"changes":[`+rstSiteChange+`]}`); st != http.StatusOK || data["state"] != "checked" {
		t.Fatalf("a dry run: %d %v", st, data)
	}
	if held, _ := dseHeld(t, dir); len(held) != 0 {
		t.Fatalf("a dry run stored %v", held)
	}
	st, data := dseCall(t, hs, "writer", "POST", "/v1/type-overlays:batch", body)
	id, _ := data["proposal_id"].(string)
	if st != http.StatusAccepted || id == "" || data["risk_grade"] == nil {
		t.Fatalf("the batch: %d %v", st, data)
	}
	changes, _ := data["changes"].([]any)
	if len(changes) != 3 || changes[0].(map[string]any)["status"] != "added" {
		t.Errorf("the members: %v", data["changes"])
	}
	if held, _ := dseHeld(t, dir); len(held) != 0 {
		t.Fatalf("a proposal that is not merged stored %v", held)
	}
	if st, again := dseCall(t, hs, "writer", "POST", "/v1/type-overlays:batch", body); (st != http.StatusAccepted && st != http.StatusOK) || again["proposal_id"] != id || again["already_proposed"] != true {
		t.Errorf("the same batch again: %d %v", st, again)
	}
	open := 0
	for _, row := range dseRows(t, hs, "/v1/proposals?limit=100") {
		if row["state"] == "in_review" || row["state"] == "approved" {
			open++
		}
	}
	if open != 1 {
		t.Errorf("%d proposals are open, want 1", open)
	}
	if n := dseWalk(t, hs, "proposal "+id+" is in review"); n != 1 {
		t.Fatalf("walk: %d", n)
	}
	held, _ := dseHeld(t, dir)
	if len(held) != 3 {
		t.Fatalf("the merge stored %d overlays, want 3: %v", len(held), held)
	}
	numbers := map[string]bool{}
	for _, b := range held {
		for _, part := range strings.Split(b, `"attr_no":`)[1:] {
			no := strings.SplitN(part, ",", 2)[0]
			if numbers[no] {
				t.Errorf("the number %s is given twice", no)
			}
			numbers[no] = true
		}
	}
	if len(numbers) != 4 {
		t.Errorf("the numbers given: %v", numbers)
	}
}

// [REQ-1901]
// The grade of a batch is the highest of its members: a batch of an addition and a removal is R3 like the removal alone, and it takes the approvals of R3. A batch of which one member
// names a tag that is not the current one is refused as a whole.
func TestRstBatchGradeIsTheHighestAndAWrongMemberRefusesAll(t *testing.T) {
	hs, dir := dseServe(t)
	if st, data := dseCall(t, hs, "writer", "POST", "/v1/type-overlays:batch", rstBatch(rstSiteChange, rstRackChange)); st != http.StatusAccepted {
		t.Fatalf("setup: %d %v", st, data)
	} else if n := dseWalk(t, hs, "proposal "+data["proposal_id"].(string)+" is in review"); n != 1 {
		t.Fatalf("setup walk: %d", n)
	}
	rack := dseRows(t, hs, "/v1/type-overlays?limit=10")
	if len(rack) != 2 {
		t.Fatalf("the overlays: %v", rack)
	}
	tag := map[string]string{}
	for _, r := range rack {
		tag[r["item_id"].(string)], _ = r["etag"].(string)
	}
	removal := `{"op":"remove","target":"ot.site","if_match":` + strconv.Quote(tag["ov.ot.site"]) + `}`
	st, text := rstPost(t, hs, "writer", rstBatch(rstServerChange, removal))
	if st != http.StatusAccepted || !strings.Contains(text, `"risk_grade":"R3"`) {
		t.Fatalf("an addition with a removal: %d %s", st, text)
	}
	// a removal with the wrong tag
	bad := `{"op":"remove","target":"ot.rack","if_match":"\"1\""}`
	if st, data := dseCall(t, hs, "writer2", "POST", "/v1/type-overlays:batch", rstBatch(rstServerChange, bad)); st != http.StatusPreconditionFailed && st != http.StatusConflict {
		t.Errorf("a member with the wrong tag: %d %v", st, data)
	}
	// a document that is wrong is named by its place
	wrong := `{"op":"put","target":"ot.rack","document":{"type":"Rack","properties":[{"name":"no spaces allowed","value_type":"string"}]},"if_match":` + strconv.Quote(tag["ov.ot.rack"]) + `}`
	if st, text := rstPost(t, hs, "writer2", rstBatch(rstServerChange, wrong)); (st != http.StatusBadRequest && st != http.StatusUnprocessableEntity) || !strings.Contains(text, "/changes/1") {
		t.Errorf("a wrong document: %d %s", st, text)
	}
	if held, _ := dseHeld(t, dir); len(held) != 2 {
		t.Errorf("the refused batches stored %v", held)
	}
	open := 0
	for _, row := range dseRows(t, hs, "/v1/proposals?limit=100") {
		if row["state"] == "in_review" || row["state"] == "approved" {
			open++
		}
	}
	if open != 1 {
		t.Errorf("%d proposals are open after the refused batches, want only the one with the removal", open)
	}
}

// [REQ-1902]
// The revert of a batch is one proposal too: when the set the batch made is restored to the one before it, one approval takes back all the overlays the batch stored together.
func TestRstRevertOfABatchTakesBackAllItsMembers(t *testing.T) {
	hs, dir := dseServe(t)
	for _, changes := range [][]string{{rstSiteChange}, {rstServerChange, rstRackChange}} {
		st, data := dseCall(t, hs, "writer", "POST", "/v1/type-overlays:batch", rstBatch(changes...))
		if st != http.StatusAccepted {
			t.Fatalf("a batch: %d %v", st, data)
		}
		if n := dseWalk(t, hs, "proposal "+data["proposal_id"].(string)+" is in review"); n != 1 {
			t.Fatalf("walk: %d", n)
		}
	}
	if held, _ := dseHeld(t, dir); len(held) != 3 {
		t.Fatalf("the two batches store %v", held)
	}
	st, data := dseCall(t, hs, "writer", "POST", "/v1/definition-sets/1/restores", `{}`)
	prop, _ := data["proposal"].(map[string]any)
	if st != http.StatusCreated || prop == nil {
		t.Fatalf("the revert: %d %v", st, data)
	}
	if st, text := rstRaw(t, hs, "writer", http.MethodPost, "/v1/proposals/"+prop["proposal_id"].(string)+":request-review", `{}`); st != http.StatusOK {
		t.Fatalf("the review of the revert: %d %s", st, text)
	}
	if n := dseWalk(t, hs, "proposal "+prop["proposal_id"].(string)+" is in review"); n != 1 {
		t.Fatalf("walk of the revert: %d", n)
	}
	if held, _ := dseHeld(t, dir); len(held) != 1 || held["ov.ot.site"] == "" {
		t.Errorf("after the revert the folder holds %v, want the overlay of the first batch only", held)
	}
}

// [REQ-1901]
// A batch that was written on a base that another proposal changed first is told so at the review and at the approval, not blamed for breaking compatibility: the two sentences say the
// base is stale and how to go on (propose again from the current base), and the code is the one a stale branch has.
func TestRstBatchOnAStaleBaseIsToldSoAtReviewAndApproval(t *testing.T) {
	hs, _ := dseServe(t)
	rack := func(props ...string) string {
		list := make([]string, len(props))
		for i, p := range props {
			list[i] = `{"name":"` + p + `","value_type":"string"}`
		}
		return `{"type":"Rack","properties":[` + strings.Join(list, ",") + `]}`
	}
	st, data := dseCall(t, hs, "writer", "POST", "/v1/type-overlays:batch", rstBatch(`{"op":"put","target":"ot.rack","document":`+rack("org.rack_label")+`}`))
	if st != http.StatusAccepted {
		t.Fatalf("the first overlay: %d %v", st, data)
	}
	if n := dseWalk(t, hs, "proposal "+data["proposal_id"].(string)+" is in review"); n != 1 {
		t.Fatalf("walk: %d", n)
	}
	tag := ""
	for _, r := range dseRows(t, hs, "/v1/type-overlays?limit=10") {
		if r["item_id"] == "ov.ot.rack" {
			tag, _ = r["etag"].(string)
		}
	}
	put := func(who string, props ...string) (int, map[string]any) {
		return dseCall(t, hs, who, "POST", "/v1/type-overlays:batch", rstBatch(`{"op":"put","target":"ot.rack","if_match":`+strconv.Quote(tag)+`,"document":`+rack(props...)+`}`))
	}
	st, mine := put("writer", "org.rack_label", "org.rack_zone")
	if st != http.StatusAccepted {
		t.Fatalf("the batch that goes stale: %d %v", st, mine)
	}
	st, other := put("writer2", "org.rack_label", "org.rack_row")
	if st != http.StatusAccepted {
		t.Fatalf("the batch that goes first: %d %v", st, other)
	}
	if n := dseWalk(t, hs, "proposal "+other["proposal_id"].(string)+" is in review"); n != 1 {
		t.Fatalf("walk: %d", n)
	}
	id := mine["proposal_id"].(string)
	_, read := dseCall(t, hs, "author", "GET", "/v1/proposals/"+id, "")
	hash, _ := read["content_hash"].(string)
	for _, step := range []struct{ who, path, body string }{
		{"writer", "/v1/proposals/" + id + ":request-review", `{}`},
		{"approver", "/v1/proposals/" + id + ":approve", `{"content_hash":"` + hash + `"}`},
	} {
		code, text := rstRaw(t, hs, step.who, http.MethodPost, step.path, step.body)
		if code != http.StatusConflict || !strings.Contains(text, "stale.branch_behind_trunk") || strings.Contains(text, "breaks compatibility") || !strings.Contains(text, "stale") || !strings.Contains(text, `"fix"`) {
			t.Errorf("%s of a batch on a stale base: %d %s", step.path, code, text)
		}
	}
}
