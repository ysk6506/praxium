package model

import (
	"strconv"
	"strings"
	"time"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The expected freshness of a property (ADR-0199 decision 3, REQ-108): how old the last observation of a value may be before the value is
// stale. A property says it with fresh_within; one that does not gets the default of its change class (defaults.md). A property with
// no expected period is never stale, only as old as it is.
const (
	// MinFreshWithin and MaxFreshWithin bound a fresh_within.
	MinFreshWithin = time.Minute
	MaxFreshWithin = 366 * 24 * time.Hour

	// DefaultFreshSlow and DefaultFreshDynamic are the defaults of the change classes slow and dynamic; static has none.
	DefaultFreshSlow    = 7 * 24 * time.Hour
	DefaultFreshDynamic = time.Hour
)

// ParseFreshWithin reads a fresh_within: a duration as Go writes one ("90m", "36h") or a whole number of days ("7d").
func ParseFreshWithin(text string) (time.Duration, error) {
	t := strings.TrimSpace(text)
	var d time.Duration
	if days, ok := strings.CutSuffix(t, "d"); ok {
		n, err := strconv.Atoi(days)
		if err != nil || n < 1 {
			return 0, kernel.Errorf(CodeFreshWithin, "fresh_within %q is not a duration like 90m, 36h or 7d", text)
		}
		d = time.Duration(n) * 24 * time.Hour
	} else {
		var err error
		if d, err = time.ParseDuration(t); err != nil {
			return 0, kernel.Errorf(CodeFreshWithin, "fresh_within %q is not a duration like 90m, 36h or 7d", text)
		}
	}
	if d < MinFreshWithin || d > MaxFreshWithin {
		return 0, kernel.Errorf(CodeFreshWithin, "fresh_within %q is outside %s to %s", text, MinFreshWithin, MaxFreshWithin)
	}
	return d, nil
}

// EffectiveFreshness is the period within which a value of the property counts as fresh, and false when the property has no expected
// period (a static one that does not say). A fresh_within that cannot be read has no period; the check of the model refuses it earlier.
func (p Property) EffectiveFreshness() (time.Duration, bool) {
	if p.FreshWithin != "" {
		d, err := ParseFreshWithin(p.FreshWithin)
		return d, err == nil
	}
	switch p.ChangeClass {
	case ChangeSlow:
		return DefaultFreshSlow, true
	case ChangeDynamic:
		return DefaultFreshDynamic, true
	}
	return 0, false
}

func (c *checker) checkFreshWithin(what string, p *Property) {
	if p.FreshWithin == "" {
		return
	}
	if _, err := ParseFreshWithin(p.FreshWithin); err != nil {
		c.fail(CodeFreshWithin, "%s: %s", what, err.Error())
	}
}
