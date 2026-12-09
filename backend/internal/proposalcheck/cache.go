package proposalcheck

import (
	"sync"
	"time"
)

// Cache keeps the dry run of a change under the key it was computed for (REQ-221): the hash of the content of the branch, the
// hash of the main line and the hash of what stands outside the items. A change that is asked for again under the same key
// takes the answer that was kept; the main line moving, or the branch changing, makes another key. It lives in the memory of
// one process and holds at most Max answers.
type Cache struct {
	mu   sync.Mutex
	max  int
	data map[string]cached
	hits int
}

type cached struct {
	value any
	at    time.Time
}

// NewCache makes a cache of at most max answers (0 takes 256).
func NewCache(max int) *Cache {
	if max <= 0 {
		max = 256
	}
	return &Cache{max: max, data: map[string]cached{}}
}

// Key makes the key of a dry run.
func Key(branchHash, headHash, baseline string) string {
	return branchHash + "|" + headHash + "|" + baseline
}

// Get returns the answer kept under the key.
func (c *Cache) Get(key string) (any, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.data[key]
	if ok {
		c.hits++
	}
	return v.value, ok
}

// Put keeps an answer, and lets the oldest go when there are too many.
func (c *Cache) Put(key string, value any, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.data) >= c.max {
		oldest, first := "", true
		var at time.Time
		for k, v := range c.data {
			if first || v.at.Before(at) {
				oldest, at, first = k, v.at, false
			}
		}
		delete(c.data, oldest)
	}
	c.data[key] = cached{value: value, at: now}
}

// Hits is how many times an answer was taken from the cache.
func (c *Cache) Hits() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.hits
}

// Budget counts the dry runs one principal asked for in a day (UTC), so that one principal cannot use up the computation. A run
// that is answered from the cache is not counted.
type Budget struct {
	mu    sync.Mutex
	limit int
	day   string
	used  map[string]int
}

// DefaultDryRunsPerDay is the budget of one principal; an assumption until it is measured (defaults.md, section 6).
const DefaultDryRunsPerDay = 500

// NewBudget makes a budget of limit dry runs per principal and day (0 takes the default).
func NewBudget(limit int) *Budget {
	if limit <= 0 {
		limit = DefaultDryRunsPerDay
	}
	return &Budget{limit: limit, used: map[string]int{}}
}

// Spend takes one dry run from the budget of the principal; false when the day's budget is used up.
func (b *Budget) Spend(principal string, now time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	day := now.UTC().Format("2006-01-02")
	if day != b.day {
		b.day, b.used = day, map[string]int{}
	}
	if b.used[principal] >= b.limit {
		return false
	}
	b.used[principal]++
	return true
}

// Limit is the budget of one principal for a day.
func (b *Budget) Limit() int { return b.limit }
