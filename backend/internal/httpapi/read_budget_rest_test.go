package httpapi_test

import (
	"strconv"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/kgread"
)

// [REQ-1237] The objects an account reads in an hour are counted once for every entry: what MCP (or any other entry that holds the same limits) has read counts
// against the same account over REST, and a read over the budget gets 429 with Retry-After and the code of the budget, whatever the route (the built-in reads,
// the saved and free queries, the diff). Another account is not slowed, and a server with no limits reads as before.
func TestTheHourlyBudgetOfObjectsIsSharedByTheRESTReads(t *testing.T) {
	clock := kernel.NewManualClock(time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC))
	limits := kgread.NewAccountLimits(kgread.LimitSettings{ObjectsPerHour: 5}, clock)
	w := buildKGWorld(t, kgOptions{limits: limits})
	find := func() reply {
		return w.post("/v1/kgs/main/objects:search", `{"object_type":"Rack","limit":3,"shape":"items"}`)
	}
	if r := find(); r.status != 200 {
		t.Fatalf("the first read: %d %s", r.status, r.body)
	}
	if r := find(); r.status != 200 {
		t.Fatalf("the second read (a read is counted when it is made): %d %s", r.status, r.body)
	}
	r := find()
	if r.status != 429 || r.json(t)["code"] != "rate_limited.compute_budget" {
		t.Fatalf("over the budget: %d %s", r.status, r.body)
	}
	if n, err := strconv.Atoi(r.header.Get("Retry-After")); err != nil || n < 1 {
		t.Errorf("Retry-After = %q", r.header.Get("Retry-After"))
	}
	for _, target := range []string{"/v1/kgs/main/objects/obj_00000000000000000000000000000000", "/v1/kgs/main/objects/obj_00000000000000000000000000000000/links"} {
		if r := w.get(target); r.status != 429 {
			t.Errorf("%s: %d %s", target, r.status, r.body)
		}
	}
	if r := w.post("/v1/kgs/main/objects:search", `{"object_type":"Rack","limit":2}`); r.status != 429 {
		t.Errorf("objects:search: %d %s", r.status, r.body)
	}
	if r := w.get("/v1/kgs/main"); r.status != 200 {
		t.Errorf("a route that reads no object is not counted: %d", r.status)
	}
	clock.Advance(time.Hour + time.Second)
	if r := find(); r.status != 200 {
		t.Errorf("the hour has passed: %d %s", r.status, r.body)
	}

	// what another entry reads counts here: MCP holds the same limits in one server
	limits.Read("test-user", 5)
	if r := find(); r.status != 429 {
		t.Errorf("the reads of another entry are not counted: %d %s", r.status, r.body)
	}

	free := buildKGWorld(t, kgOptions{})
	for i := 0; i < 5; i++ {
		if r := free.post("/v1/kgs/main/objects:search", `{"object_type":"Rack","limit":3,"shape":"items"}`); r.status != 200 {
			t.Fatalf("a server with no limits: %d %s", r.status, r.body)
		}
	}
}
