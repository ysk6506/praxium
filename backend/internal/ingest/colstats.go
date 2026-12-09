package ingest

import (
	"sort"
	"strconv"
	"strings"
	"time"
)

// The statistics of a sample (REQ-227, ADR-0200): what the rows of a sample of a dataset say of each column, to help a person who writes a mapping choose the
// column of an attribute and the columns of a natural key. They are of the sample only, and say so: a column that is unique in a sample may repeat outside it.
// A column whose name is a secret's has no statistics (its values were left out of the sample), so the values of a secret are not described either.

// The shapes the values of a column look like.
const (
	LooksEmpty    = "empty"
	LooksInteger  = "integer"
	LooksNumber   = "number"
	LooksBoolean  = "boolean"
	LooksDateTime = "datetime"
	LooksText     = "text"
	LooksMixed    = "mixed"
)

// ColumnStat is what the rows of a sample say of one column. Rows is how many rows there are, Empty how many of them have no value in it, Distinct how many
// different values the others have, MaxLen the longest value in characters, and Looks what the values look like. Unique says that every row has a value and
// no two are the same, in a sample of two rows or more, so that the column may be a natural key.
type ColumnStat struct {
	Name     string `json:"name"`
	Rows     int    `json:"rows"`
	Empty    int    `json:"empty"`
	Distinct int    `json:"distinct"`
	MaxLen   int    `json:"max_length"`
	Looks    string `json:"looks"`
	Unique   bool   `json:"unique"`
}

// SampleStats describes the columns of a sample, in the order of the names given. A column with a sensitive name is left out.
func SampleStats(columns []string, rows []map[string]string) []ColumnStat {
	out := make([]ColumnStat, 0, len(columns))
	for _, name := range columns {
		if SensitiveName(name) {
			continue
		}
		st := ColumnStat{Name: name, Rows: len(rows)}
		seen := map[string]bool{}
		looks := ""
		for _, r := range rows {
			v := strings.TrimSpace(r[name])
			if v == "" {
				st.Empty++
				continue
			}
			seen[v] = true
			if n := len([]rune(v)); n > st.MaxLen {
				st.MaxLen = n
			}
			switch l := looksOf(v); {
			case looks == "":
				looks = l
			case looks != l:
				looks = widen(looks, l)
			}
		}
		st.Distinct = len(seen)
		st.Looks = looks
		if looks == "" {
			st.Looks = LooksEmpty
		}
		st.Unique = len(rows) >= 2 && st.Empty == 0 && st.Distinct == len(rows)
		out = append(out, st)
	}
	return out
}

// KeyCandidates are the columns of the statistics that are unique in the sample, which a natural key may be made of, in the order of the columns.
func KeyCandidates(stats []ColumnStat) []string {
	out := []string{}
	for _, s := range stats {
		if s.Unique {
			out = append(out, s.Name)
		}
	}
	return out
}

func looksOf(v string) string {
	switch strings.ToLower(v) {
	case "true", "false":
		return LooksBoolean
	}
	if _, err := strconv.ParseInt(v, 10, 64); err == nil {
		return LooksInteger
	}
	if _, err := strconv.ParseFloat(v, 64); err == nil {
		return LooksNumber
	}
	for _, layout := range []string{time.RFC3339, time.RFC3339Nano, "2006-01-02", "2006-01-02 15:04:05"} {
		if _, err := time.Parse(layout, v); err == nil {
			return LooksDateTime
		}
	}
	return LooksText
}

// widen is what two shapes make together: an integer and a number are numbers, anything else that differs is mixed.
func widen(a, b string) string {
	pair := []string{a, b}
	sort.Strings(pair)
	if pair[0] == LooksInteger && pair[1] == LooksNumber {
		return LooksNumber
	}
	return LooksMixed
}
