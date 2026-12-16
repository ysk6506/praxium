package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"testing"
)

// [REQ-1469]
// A server on a PostgreSQL store says in GET /v1/server-info how long it keeps the history and, for each KG, the floors and what the rounds did (none yet: a
// KG that has had no round has floors of 0 and no times).
func TestHrtTheServerInfoOfAServerOnPostgresSaysTheRetention(t *testing.T) {
	dsn, _ := hldMainKG(t, "hrtinfo")
	_, _, _, endpoint := hldServe(t, dsn, "-dev-roles", "operator", "-history-retention-days", "30")
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, endpoint+"/v1/server-info", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+fakeToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	var body struct {
		Data struct {
			Retention struct {
				History int `json:"history_days"`
				Light   int `json:"light_change_days"`
				KGs     []struct {
					Name  string  `json:"name"`
					Floor int64   `json:"history_floor"`
					At    *string `json:"history_floor_at"`
					Last  *string `json:"last_run_at"`
					Total int64   `json:"removed_total"`
				} `json:"kgs"`
			} `json:"history_retention"`
		} `json:"data"`
	}
	if resp.StatusCode != http.StatusOK || json.Unmarshal(raw, &body) != nil {
		t.Fatalf("%d %s", resp.StatusCode, raw)
	}
	r := body.Data.Retention
	if r.History != 30 || r.Light != 7 || len(r.KGs) != 1 || r.KGs[0].Name != "main" || r.KGs[0].Floor != 0 || r.KGs[0].At != nil || r.KGs[0].Last != nil || r.KGs[0].Total != 0 {
		t.Errorf("the retention: %s", raw)
	}
}
