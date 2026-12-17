package pgingest

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The records of the hash key moves and of the requests to delete a KG (ADR-0254): one job running and one request open for a KG, the end that came first holds, and a server
// that starts again ends the jobs its earlier run left.
var rstNow = time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)

// [REQ-1893]
func TestRstOneMoveRunsForAKGAndTheFirstEndHolds(t *testing.T) {
	e, kg := pgiOpenKG(t)
	job, err := e.st.OpenRekeyJob(e.ctx, kg.ID, "server-a", "person-1", rstNow)
	if err != nil || job.State != RekeyRunning || job.No == 0 {
		t.Fatalf("open: %+v %v", job, err)
	}
	if _, err := e.st.OpenRekeyJob(e.ctx, kg.ID, "server-b", "person-2", rstNow); kernel.CodeOf(err) != kernel.CodeConflict {
		t.Errorf("a second job of the KG: %v", err)
	}
	if asked, err := e.st.RekeyCancelAsked(e.ctx, job.No); err != nil || asked {
		t.Errorf("no cancel was asked: %v %v", asked, err)
	}
	if ok, err := e.st.AskRekeyCancel(e.ctx, kg.ID, job.No, rstNow); err != nil || !ok {
		t.Fatalf("ask the cancel: %v %v", ok, err)
	}
	if asked, _ := e.st.RekeyCancelAsked(e.ctx, job.No); !asked {
		t.Error("the cancel was asked and is not read")
	}
	if err := e.st.EndRekeyJob(e.ctx, job.No, RekeyEnd{State: RekeyCanceled}, rstNow.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := e.st.EndRekeyJob(e.ctx, job.No, RekeyEnd{State: RekeySucceeded, Objects: 9}, rstNow.Add(2*time.Second)); err != nil {
		t.Fatal(err)
	}
	got, err := e.st.ReadRekeyJob(e.ctx, kg.ID, job.No)
	if err != nil || got.State != RekeyCanceled || got.Objects != 0 || got.EndedAt.IsZero() {
		t.Errorf("the end that came first holds: %+v %v", got, err)
	}
	if ok, _ := e.st.AskRekeyCancel(e.ctx, kg.ID, job.No, rstNow); ok {
		t.Error("a job that is over was asked to cancel")
	}
	if _, err := e.st.ReadRekeyJob(e.ctx, kg.ID, job.No+100); kernel.CodeOf(err) != kernel.CodeNotFound {
		t.Errorf("a job that is not there: %v", err)
	}
	next, err := e.st.OpenRekeyJob(e.ctx, kg.ID, "server-a", "person-1", rstNow.Add(time.Minute))
	if err != nil {
		t.Fatalf("a new job after the end: %v", err)
	}
	if n, err := e.st.FailOwnRekeyJobs(e.ctx, "server-b", rstNow); err != nil || n != 0 {
		t.Errorf("the jobs of another server: %d %v", n, err)
	}
	if n, err := e.st.FailOwnRekeyJobs(e.ctx, "server-a", rstNow.Add(time.Hour)); err != nil || n != 1 {
		t.Errorf("the jobs a stopped server left: %d %v", n, err)
	}
	if left, _ := e.st.ReadRekeyJob(e.ctx, kg.ID, next.No); left.State != RekeyFailed || left.ErrorCode != "server_stopped" {
		t.Errorf("the job a stopped server left: %+v", left)
	}
	list, err := e.st.ListRekeyJobs(e.ctx, kg.ID, 0, 10)
	if err != nil || len(list) != 2 || list[0].No != next.No {
		t.Errorf("the list is newest first: %+v %v", list, err)
	}
}

// [REQ-1891]
func TestRstOneRequestToDeleteIsOpenForAKGAndItsCauseIsCleaned(t *testing.T) {
	e, kg := pgiOpenKG(t)
	req, err := e.st.OpenDeletionRequest(e.ctx, DeletionAsk{KG: kg.ID, Name: "main", By: "person-1", Reason: "the copy is not used", ContentHash: "hash-1"}, rstNow)
	if err != nil || req.State != DeletionAwaiting || req.KGName != "main" {
		t.Fatalf("open: %+v %v", req, err)
	}
	if _, err := e.st.OpenDeletionRequest(e.ctx, DeletionAsk{KG: kg.ID, Name: "main", By: "person-2", ContentHash: "hash-1"}, rstNow); kernel.CodeOf(err) != kernel.CodeConflict {
		t.Errorf("a second request of the KG: %v", err)
	}
	if open, found, err := e.st.OpenDeletionOf(e.ctx, kg.ID); err != nil || !found || open.No != req.No {
		t.Errorf("the open request: %+v %v %v", open, found, err)
	}
	approvals := json.RawMessage(`[{"by":"person-3"}]`)
	if err := e.st.MoveDeletion(e.ctx, DeletionMove{No: req.No, From: DeletionAwaiting, To: DeletionDeleting, Approvals: approvals, Solo: true}, rstNow); err != nil {
		t.Fatal(err)
	}
	// a step from a state the request is not in any more is a conflict
	if err := e.st.MoveDeletion(e.ctx, DeletionMove{No: req.No, From: DeletionAwaiting, To: DeletionCanceled}, rstNow); kernel.CodeOf(err) != kernel.CodeConflict {
		t.Errorf("a step from an old state: %v", err)
	}
	end := &DeletionEnd{Code: "kg_deletion_failed", Text: "the step\nfailed"}
	if err := e.st.MoveDeletion(e.ctx, DeletionMove{No: req.No, From: DeletionDeleting, To: DeletionFailed, Approvals: approvals, Solo: true, End: end}, rstNow.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	got, err := e.st.ReadDeletionRequest(e.ctx, req.No)
	if err != nil || got.State != DeletionFailed || !got.Solo || strings.ContainsAny(got.ErrorText, "\n\r") || got.EndedAt.IsZero() {
		t.Errorf("the request after its end: %+v %v", got, err)
	}
	if _, found, _ := e.st.OpenDeletionOf(e.ctx, kg.ID); found {
		t.Error("a request that is over is open")
	}
	if _, err := e.st.OpenDeletionRequest(e.ctx, DeletionAsk{KG: kg.ID, Name: "main", By: "person-1", ContentHash: "hash-1"}, rstNow.Add(time.Minute)); err != nil {
		t.Errorf("a new request after the end: %v", err)
	}
	if list, err := e.st.ListDeletionRequests(e.ctx, DeletionFailed, 0, 10); err != nil || len(list) != 1 || list[0].No != req.No {
		t.Errorf("the list of one state: %+v %v", list, err)
	}
	if _, err := e.st.ReadDeletionRequest(e.ctx, 999); kernel.CodeOf(err) != kernel.CodeNotFound {
		t.Errorf("a request that is not there: %v", err)
	}
}
