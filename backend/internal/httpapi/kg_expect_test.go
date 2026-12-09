package httpapi_test

import "testing"

// [REQ-226]
func TestValueChecksAnswerVerdictsAndRefuseWhatIsNotAnExpectation(t *testing.T) {
	w := newKGWorldForPost(t)
	validator := contractValidator(t)
	rack := w.firstOf("Rack")
	r := w.post("/v1/kgs/main/value-checks", `{"object_id":"`+rack+`","expected":{"name":"nobody-calls-it-this"}}`)
	if r.status != 200 {
		t.Fatalf("value-checks = %d %s", r.status, r.body)
	}
	if err := validator.ValidateResponse("POST", "/v1/kgs/{kg}/value-checks", r.status, r.header.Get("Content-Type"), r.headers, r.body); err != nil {
		t.Fatal(err)
	}
	data := r.json(t)["data"].(map[string]any)
	// The fixture's names are not observed values, so they cannot confirm or contradict anything.
	if v := data["verdict"]; v != "unverifiable" {
		t.Errorf("verdict = %v in %s", v, r.body)
	}
	for name, body := range map[string]string{
		"no expectation":         `{"object_id":"` + rack + `"}`,
		"no object":              `{"expected":{"name":"x"}}`,
		"a view of the intent":   `{"object_id":"` + rack + `","expected":{"name":"x"},"view":"as_designed"}`,
		"a time that is not one": `{"object_id":"` + rack + `","expected":{"name":"x"},"since":"after lunch"}`,
		"an attribute not of it": `{"object_id":"` + rack + `","expected":{"colour":"red"}}`,
		"a field nobody knows":   `{"object_id":"` + rack + `","expected":{"name":"x"},"until":"2030-01-01T00:00:00Z"}`,
	} {
		if got := w.post("/v1/kgs/main/value-checks", body); got.status != 422 {
			t.Errorf("%s = %d %s", name, got.status, got.body)
		}
	}
	if got := w.post("/v1/kgs/main/value-checks", `{"object_id":"obj_00000000000000000000000000000000","expected":{"name":"x"}}`); got.status != 404 {
		t.Errorf("an object that is not there = %d %s", got.status, got.body)
	}
}
