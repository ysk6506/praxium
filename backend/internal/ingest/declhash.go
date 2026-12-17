package ingest

import (
	"crypto/sha256"
	"encoding/json"
	"slices"
	"strings"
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
	// Transform is what the text read is passed through (ADR-0251): another transform is another cell.
	Transform []TransformStep `json:"transform,omitempty"`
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
	// Expand, Steps and Parent are what decides the values a dataset that reads through steps or a parent takes into its cells (ADR-0251): the
	// array it opens, and for each step the values it takes from the step before and what they are passed through. The records_path above is
	// the one of the step the dataset reads.
	Expand string     `json:"expand,omitempty"`
	Steps  []cellStep `json:"steps,omitempty"`
	Parent *cellFrom  `json:"parent,omitempty"`
}

// cellStep is a step of the steps a dataset reads, as far as it decides a cell; the first step takes no value.
type cellStep struct {
	ID   string    `json:"id"`
	From *cellFrom `json:"from,omitempty"`
}

// cellFrom is the values a step or a child takes from the step or the parent before it, and the transform of each.
type cellFrom struct {
	Values    map[string]string          `json:"values"`
	Transform map[string][]TransformStep `json:"transform,omitempty"`
}

func newCellFrom(values map[string]string, transform map[string][]TransformStep) *cellFrom {
	return &cellFrom{Values: values, Transform: transform}
}

// readsTaken says whether the cells of a dataset hold the values taken from the step or the parent before: a column that reads a path that
// begins with ^, or a transform of the values taken (which makes the values another). Where it does not, the values taken decide no cell, and
// they are left out of the declaration, so that a change of them alone does not raise the revision. (A dataset that reads steps gets another
// fingerprint all the same, as the items of its read step are in it now: one full read on its first run after the upgrade, ADR-0251.)
func readsTaken(d Dataset, transforms bool) bool {
	if transforms {
		return true
	}
	for _, col := range d.Columns {
		for _, path := range col.Paths {
			if strings.HasPrefix(path, "^") {
				return true
			}
		}
	}
	return false
}

// stepsDecl sets what a dataset that reads through steps or a parent decides of its cells: the records_path and the response form of the step it
// reads, and the values taken, with their transforms, along the steps.
func (p *Plan) stepsDecl(c *cellDecl, d Dataset) {
	switch {
	case d.UsesSteps() && p.Source.Adapter == AdapterHTTP:
		p.readStepsDecl(c, d)
	case d.Parent != nil && readsTaken(d, len(d.Parent.Transform) > 0):
		c.Parent = newCellFrom(d.Parent.Values, d.Parent.Transform)
	}
}

// readStepsDecl is stepsDecl for a dataset that reads a step of a line of steps.
func (p *Plan) readStepsDecl(c *cellDecl, d Dataset) {
	leaf, _, _ := p.Source.ExpandSteps(d)
	c.RecordsPath, c.ResponseFormat, c.MissingArray, c.MaxElements, c.Expand = leaf.RecordsPath, leaf.ResponseFormat, leaf.MissingArray, leaf.MaxElements, d.Expand
	line, _ := p.Source.stepsOf(d)
	steps := line.steps[:max(0, min(line.upto+1, len(line.steps)))]
	transforms := false
	for _, st := range steps {
		transforms = transforms || (st.From != nil && len(st.From.Transform) > 0)
	}
	if !readsTaken(d, transforms) {
		return
	}
	for _, st := range steps {
		cs := cellStep{ID: st.ID}
		if st.From != nil {
			cs.From = newCellFrom(st.From.Values, st.From.Transform)
		}
		c.Steps = append(c.Steps, cs)
	}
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
		c.Columns[j] = cellColumn{Name: col.Name, Paths: col.Paths, Optional: col.Optional, Value: col.Value, Transform: col.Transform}
	}
	p.stepsDecl(&c, d)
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
