package model_test

import (
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/model"
)

// [REQ-108]
func TestFreshWithinReadsDurationsAndDays(t *testing.T) {
	for text, want := range map[string]time.Duration{"90m": 90 * time.Minute, "36h": 36 * time.Hour, "7d": 7 * 24 * time.Hour, " 1h ": time.Hour} {
		if got, err := model.ParseFreshWithin(text); err != nil || got != want {
			t.Errorf("ParseFreshWithin(%q) = %v, %v; want %v", text, got, err, want)
		}
	}
	for _, text := range []string{"", "soon", "0d", "-1d", "30s", "400d", "1.5d", "d"} {
		if _, err := model.ParseFreshWithin(text); err == nil {
			t.Errorf("ParseFreshWithin(%q) was accepted", text)
		}
	}
}

// [REQ-108]
func TestEffectiveFreshnessFollowsTheChangeClassUnlessSet(t *testing.T) {
	cases := []struct {
		name string
		p    model.Property
		want time.Duration
		ok   bool
	}{
		{"static has none", model.Property{ChangeClass: model.ChangeStatic}, 0, false},
		{"slow default", model.Property{ChangeClass: model.ChangeSlow}, model.DefaultFreshSlow, true},
		{"dynamic default", model.Property{ChangeClass: model.ChangeDynamic}, model.DefaultFreshDynamic, true},
		{"set wins over the class", model.Property{ChangeClass: model.ChangeDynamic, FreshWithin: "15m"}, 15 * time.Minute, true},
		{"static can say", model.Property{ChangeClass: model.ChangeStatic, FreshWithin: "30d"}, 30 * 24 * time.Hour, true},
	}
	for _, c := range cases {
		if got, ok := c.p.EffectiveFreshness(); got != c.want || ok != c.ok {
			t.Errorf("%s: EffectiveFreshness() = %v, %v; want %v, %v", c.name, got, ok, c.want, c.ok)
		}
	}
}

// [REQ-108] [REQ-999]
func TestFreshWithinIsInTheHashOnlyWhenSetAndMustBeValid(t *testing.T) {
	build := func(fresh string) (*model.Registry, []error) {
		p := orgProp("server.dept", "dept", "vt.string", 100001)
		p.FreshWithin = fresh
		r, errs := model.ComposeRegistry(baseline(), []model.Overlay{serverOverlay(p)})
		out := make([]error, len(errs))
		for i, e := range errs {
			out[i] = e
		}
		return r, out
	}
	plain, errs := build("")
	if len(errs) != 0 {
		t.Fatalf("ComposeRegistry() = %v", errs)
	}
	set, errs := build("2d")
	if len(errs) != 0 {
		t.Fatalf("ComposeRegistry() = %v", errs)
	}
	if set.Hash() == plain.Hash() {
		t.Errorf("a fresh_within that is set does not change the model hash")
	}
	if _, errs := build("often"); len(errs) == 0 {
		t.Errorf("a fresh_within that is not a duration was accepted")
	}
	// The standard model says none, so its hash is the one it always had (overlay_hash_test.go holds the number).
	std, err := model.StandardDefinitions()
	if err != nil {
		t.Fatalf("StandardDefinitions() = %v", err)
	}
	r, errs2 := model.ComposeRegistry(std, nil)
	if len(errs2) != 0 || r.Hash().String() != standardModelHash {
		t.Errorf("the standard model hash moved: %v", r.Hash())
	}
}
