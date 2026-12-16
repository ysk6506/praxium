package ingest

import (
	"crypto/sha256"
	"encoding/json"
	"slices"
)

// The fingerprint of the declaration of a dataset (ADR-0237). The cells kept for a record are the values of the declared columns in their order,
// as the declaration reads them, so a record kept under one declaration is not read by another that has other columns, paths, a parser or an
// option that decides what a cell is. The store keeps the fingerprint with the revision of the declaration (decl_rev) and raises the revision
// when the fingerprint of the dataset in a plan is not the one it has kept. What does not decide a cell (names, notes, the connection, the
// schedule, the expectations, the deletion rule, the key) is left out, so changing it does not make every record of the dataset be received again.

// cellColumn is a declared column as far as it decides the cell: its name, where it reads and the value it has in every row.
type cellColumn struct {
	Name     string   `json:"name"`
	Paths    []string `json:"paths,omitempty"`
	Optional bool     `json:"optional,omitempty"`
	Value    *string  `json:"value,omitempty"`
}

// cellDecl is what decides the cells of the records of a dataset.
type cellDecl struct {
	Parser         string        `json:"parser,omitempty"`
	Columns        []cellColumn  `json:"columns"`
	Delimiter      string        `json:"delimiter,omitempty"`
	LineTemplate   string        `json:"line_template,omitempty"`
	Sheet          *SheetOptions `json:"sheet,omitempty"`
	RecordsPath    string        `json:"records_path,omitempty"`
	ResponseFormat string        `json:"response_format,omitempty"`
	MissingArray   string        `json:"missing_array,omitempty"`
	MaxElements    int           `json:"max_elements,omitempty"`
	Table          string        `json:"table,omitempty"`
	SQL            string        `json:"sql,omitempty"`
	// Derived is what a derived dataset is made of: the operation, and the datasets and columns of its inputs.
	Derived *derivedDecl `json:"derived,omitempty"`
}

type derivedDecl struct {
	Ref    string        `json:"ref"`
	Op     Op            `json:"op"`
	Inputs []derivedFrom `json:"inputs"`
	Out    []string      `json:"out"`
	Pair   bool          `json:"pair,omitempty"`
}

type derivedFrom struct {
	ID   string   `json:"id"`
	Root string   `json:"root"`
	Cols []string `json:"cols"`
}

// DeclarationHash is the fingerprint of the declaration of the dataset in the plan, and false for a dataset the plan does not have or one that
// has no records of its own (a helper that is read only for the values of its children).
func (p *Plan) DeclarationHash(dataset string) ([]byte, bool) {
	i := slices.IndexFunc(p.Source.Datasets, func(d Dataset) bool { return d.ID == dataset })
	if i < 0 || p.Source.Datasets[i].Helper() {
		return nil, false
	}
	d := p.Source.Datasets[i]
	c := cellDecl{Parser: d.Parser, Columns: make([]cellColumn, len(d.Columns)), Delimiter: d.Delimiter, LineTemplate: d.LineTemplate, Sheet: d.Sheet,
		RecordsPath: d.RecordsPath, ResponseFormat: d.ResponseFormat, MissingArray: d.MissingArray, MaxElements: d.MaxElements, Table: d.Table, SQL: d.SQL}
	for j, col := range d.Columns {
		c.Columns[j] = cellColumn{Name: col.Name, Paths: col.Paths, Optional: col.Optional, Value: col.Value}
	}
	if spec := p.derived[dataset]; spec != nil {
		dd := &derivedDecl{Ref: spec.ref, Op: spec.op, Out: spec.out, Pair: spec.pair != nil}
		for _, in := range spec.inputs {
			dd.Inputs = append(dd.Inputs, derivedFrom{ID: in.id, Root: in.root, Cols: in.cols})
		}
		c.Derived = dd
	}
	text, err := json.Marshal(c)
	if err != nil {
		return nil, false // a declaration of text, numbers and lists cannot fail to be written
	}
	sum := sha256.Sum256(text)
	return sum[:], true
}
