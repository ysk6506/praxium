package ingest

import (
	"slices"
	"sort"
	"strings"
	"unicode"

	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// Mapping suggestions (ingestion-extensions.md 4, REQ-227): for a dataset and an object type, which column may give which
// attribute, and which columns may identify the object. The rules are fixed and look at names only, so the same dataset and
// type give the same answer; nothing is applied, the person who writes the mapping takes what they want. Rules that look at
// values (how many cells are empty, how many are different, whether they look like an identifier) need the cells of the
// dataset and are not here: they belong to the sample and the statistics, which this answer does not have.

// The scores of the rules, from the surest to the least: a suggestion under SuggestMinScore is not made.
const (
	ScoreSameName     = 100
	ScoreAlias        = 90
	ScoreContains     = 60
	ScoreNear         = 50
	SuggestMinScore   = ScoreNear
	suggestMinContain = 4
)

// AttributeSuggestion says that a column may give an attribute of the object type, and why.
type AttributeSuggestion struct {
	Attribute string   `json:"attribute"`
	Column    string   `json:"column"`
	Score     int      `json:"score"`
	Reasons   []string `json:"reasons"`
}

// IdentityComponent is one property of a key and the column that may give it.
type IdentityComponent struct {
	Property string `json:"property"`
	Column   string `json:"column"`
}

// IdentitySuggestion says that the columns may identify the objects by one identity key of the type: a scheme with the column of its
// identifier, or the properties of a key with their columns. Score is the lowest of the scores of its columns.
type IdentitySuggestion struct {
	Key        string              `json:"key"`
	Scheme     string              `json:"scheme,omitempty"`
	Column     string              `json:"column,omitempty"`
	Components []IdentityComponent `json:"components,omitempty"`
	Score      int                 `json:"score"`
	Reasons    []string            `json:"reasons"`
}

// MappingSuggestion is what the rules suggest for one dataset and one object type. Unmatched are the columns that no suggestion uses.
type MappingSuggestion struct {
	Source     string                `json:"source"`
	Dataset    string                `json:"dataset"`
	ObjectType string                `json:"object_type"`
	Attributes []AttributeSuggestion `json:"attributes"`
	Identity   []IdentitySuggestion  `json:"identity"`
	Unmatched  []string              `json:"unmatched_columns"`
}

// SuggestMapping suggests how the columns of a dataset of the source map to an object type of the model. An object type or a dataset that
// does not exist is the error of the one the caller named (not_found for the dataset, invalid_value with the close names for the type).
func SuggestMapping(reg *model.Registry, src Source, datasetID, objectType string) (MappingSuggestion, error) {
	i := slices.IndexFunc(src.Datasets, func(d Dataset) bool { return d.ID == datasetID })
	if i < 0 {
		return MappingSuggestion{}, kernel.Errorf(kernel.CodeNotFound, "the source %q has no dataset %q", src.ID, datasetID)
	}
	ds := src.Datasets[i]
	typ, ok := reg.ObjectTypeByName(objectType)
	if !ok {
		return MappingSuggestion{}, kernel.Errorf(kernel.CodeInvalidValue, "%q is no object type of the model%s", objectType, didYouMeanNames(objectType, objectTypeNames(reg)))
	}
	out := MappingSuggestion{Source: src.ID, Dataset: ds.ID, ObjectType: typ.Name, Attributes: []AttributeSuggestion{}, Identity: []IdentitySuggestion{}, Unmatched: []string{}}
	best := map[string]AttributeSuggestion{}
	for _, p := range reg.EffectiveProperties(typ.ID) {
		if p.Status == model.StatusDeprecated {
			continue
		}
		if s, ok := bestColumn(ds.Columns, append([]string{p.Name}, p.Aliases...)); ok {
			s.Attribute = p.Name
			best[p.Name] = s
			out.Attributes = append(out.Attributes, s)
		}
	}
	sort.Slice(out.Attributes, func(i, j int) bool { return out.Attributes[i].Attribute < out.Attributes[j].Attribute })
	for _, k := range reg.IdentityKeys(typ.ID) {
		if s, ok := suggestKey(reg, k, ds.Columns, best); ok {
			out.Identity = append(out.Identity, s)
		}
	}
	out.Unmatched = out.unusedColumns(ds.Columns)
	return out, nil
}

// unusedColumns are the columns of the dataset that no suggestion of the answer uses.
func (m MappingSuggestion) unusedColumns(cols []Column) []string {
	used := map[string]bool{}
	for _, a := range m.Attributes {
		used[a.Column] = true
	}
	for _, s := range m.Identity {
		used[s.Column] = true
		for _, c := range s.Components {
			used[c.Column] = true
		}
	}
	out := []string{}
	for _, c := range cols {
		if !used[c.Name] {
			out = append(out, c.Name)
		}
	}
	return out
}

// suggestKey suggests a column for the identifier of a key that is a scheme, or the columns of a key that is made of properties; a
// key with a context or a set needs more than one dataset can say and is left out.
func suggestKey(reg *model.Registry, k model.IdentityKey, cols []Column, attrs map[string]AttributeSuggestion) (IdentitySuggestion, bool) {
	if len(k.Components) == 0 {
		scheme, ok := reg.IdentifierScheme(k.Scheme)
		if !ok {
			return IdentitySuggestion{}, false
		}
		s, ok := bestColumn(cols, append([]string{scheme.Name}, scheme.Aliases...))
		if !ok {
			return IdentitySuggestion{}, false
		}
		return IdentitySuggestion{Key: "scheme " + scheme.Name, Scheme: scheme.Name, Column: s.Column, Score: s.Score, Reasons: s.Reasons}, true
	}
	out := IdentitySuggestion{Score: ScoreSameName}
	var names []string
	for _, c := range k.Components {
		p, ok := reg.Property(c.Property)
		if c.Property.IsZero() || !ok {
			return IdentitySuggestion{}, false
		}
		a, found := attrs[p.Property.Name]
		if !found {
			return IdentitySuggestion{}, false
		}
		names = append(names, p.Property.Name)
		out.Components = append(out.Components, IdentityComponent{Property: p.Property.Name, Column: a.Column})
		out.Score = min(out.Score, a.Score)
		out.Reasons = append(out.Reasons, p.Property.Name+": "+strings.Join(a.Reasons, "; "))
	}
	out.Key = "properties " + strings.Join(names, " + ")
	return out, true
}

// bestColumn is the column whose name is closest to one of the names (the first is the name itself, the others its aliases), when any is
// close enough. Of two columns with the same score the one that comes first in the dataset wins.
func bestColumn(cols []Column, names []string) (AttributeSuggestion, bool) {
	var best AttributeSuggestion
	for _, c := range cols {
		for _, text := range columnTexts(c) {
			for i, name := range names {
				if score, why := nameScore(text, name, i > 0); score > best.Score {
					best = AttributeSuggestion{Column: c.Name, Score: score, Reasons: []string{why + " (" + text + " and " + name + ")"}}
				}
			}
		}
	}
	return best, best.Score >= SuggestMinScore
}

// columnTexts are the names a column goes by: its own and the last part of each path it is read from (cpu of instance.cpu).
func columnTexts(c Column) []string {
	out := []string{c.Name}
	for _, p := range c.Paths {
		if i := strings.LastIndexAny(p, "./"); i >= 0 {
			p = p[i+1:]
		}
		out = append(out, p)
	}
	return out
}

// nameScore is the score of two names and the reason for it: the same name once the case and everything that is no letter or digit are set
// aside, an alias, one that holds the other, or a few letters apart.
func nameScore(column, name string, isAlias bool) (int, string) {
	c, n := squash(column), squash(name)
	switch {
	case c == "" || n == "":
		return 0, ""
	case c == n && isAlias:
		return ScoreAlias, "the column has a name the attribute is also known by"
	case c == n:
		return ScoreSameName, "the column has the name of the attribute"
	case min(len(c), len(n)) >= suggestMinContain && (strings.Contains(c, n) || strings.Contains(n, c)):
		return ScoreContains, "the name of one holds the name of the other"
	case len(c) >= 4 && editDistance(c, n) <= 2:
		return ScoreNear, "the names are one or two letters apart"
	}
	return 0, ""
}

// squash lowers the case and drops everything that is no letter or digit: Serial_No, serial-no and SerialNo are one.
func squash(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, s)
}

func didYouMeanNames(word string, names []string) string {
	if near := Similar(word, names); len(near) > 0 {
		return "; did you mean " + strings.Join(near, ", ") + "?"
	}
	return ""
}

// DatasetCandidate says that a dataset of a source may give an attribute: the column that may give it, the score and the reasons of the rules, and whether the
// dataset also has columns that may identify the objects of the type.
type DatasetCandidate struct {
	Dataset     string   `json:"dataset"`
	Column      string   `json:"column"`
	Score       int      `json:"score"`
	Reasons     []string `json:"reasons"`
	HasIdentity bool     `json:"has_identity"`
}

// DatasetCandidates is the datasets of a source that may give an attribute of an object type, the surest first.
type DatasetCandidates struct {
	Source     string             `json:"source"`
	ObjectType string             `json:"object_type"`
	Attribute  string             `json:"attribute"`
	Datasets   []DatasetCandidate `json:"datasets"`
}

// SuggestDatasets starts from an attribute of an object type that has no value yet and looks for the datasets of the source that may give it (REQ-227): for each
// dataset that has columns of its own, the rules of SuggestMapping, and the ones that find a column for the attribute are the candidates, ordered by the score
// and then by the id. It looks at the names only, as SuggestMapping does. A type or an attribute the model does not have is an invalid value.
func SuggestDatasets(reg *model.Registry, src Source, objectType, attribute string) (DatasetCandidates, error) {
	typ, ok := reg.ObjectTypeByName(objectType)
	if !ok {
		return DatasetCandidates{}, kernel.Errorf(kernel.CodeInvalidValue, "%q is no object type of the model%s", objectType, didYouMeanNames(objectType, objectTypeNames(reg)))
	}
	var names []string
	for _, p := range reg.EffectiveProperties(typ.ID) {
		if p.Status != model.StatusDeprecated {
			names = append(names, p.Name)
		}
	}
	if !slices.Contains(names, attribute) {
		return DatasetCandidates{}, kernel.Errorf(kernel.CodeInvalidValue, "%q is no attribute of %s%s", attribute, typ.Name, didYouMeanNames(attribute, names))
	}
	out := DatasetCandidates{Source: src.ID, ObjectType: typ.Name, Attribute: attribute, Datasets: []DatasetCandidate{}}
	for _, ds := range src.Datasets {
		if len(ds.Columns) == 0 {
			continue
		}
		sug, err := SuggestMapping(reg, src, ds.ID, typ.Name)
		if err != nil {
			return DatasetCandidates{}, err
		}
		for _, a := range sug.Attributes {
			if a.Attribute == attribute {
				out.Datasets = append(out.Datasets, DatasetCandidate{Dataset: ds.ID, Column: a.Column, Score: a.Score, Reasons: a.Reasons, HasIdentity: len(sug.Identity) > 0})
			}
		}
	}
	sort.SliceStable(out.Datasets, func(i, j int) bool {
		if a, b := out.Datasets[i], out.Datasets[j]; a.Score != b.Score {
			return a.Score > b.Score
		}
		return out.Datasets[i].Dataset < out.Datasets[j].Dataset
	})
	return out, nil
}
