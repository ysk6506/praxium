package main

import (
	"context"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The inputs of `praxium ingest run`: what the flags say about them, and the first look at the files.

// inputNotes checks the -input and -credential flags against the adapter of the source and gives the notes about the inputs: a file source needs inputs
// and no credential, any other source takes no input.
func inputNotes(f ingestFlags, src ingest.Source) ([]string, error) {
	if src.Adapter != ingest.AdapterFile {
		if len(f.inputs) > 0 {
			return nil, inputProblem{"-input is for the datasets of a file source; source " + src.ID + " reads from " + src.Adapter}
		}
		return nil, nil
	}
	if len(f.inputs) == 0 || len(f.credentials) > 0 {
		return nil, inputProblem{"ingest run of a file source needs at least one -input <dataset>=<file>, and takes no -credential"}
	}
	return checkInputs(src, f.inputs)
}

// codeFileNotRead is a file of a dataset that cannot be read as the dataset says (it cannot be opened, or is not UTF-8).
const codeFileNotRead kernel.Code = "ingest_file_not_read"

// checkFiles reads the first page of the file of every dataset given, before anything is opened or stored: a file that cannot be read
// stops the command with what the reader says (the encoding and what to do about it), and a file whose header lacks a column the dataset
// declares is a note with the columns the header has (and a delimiter it seems to use): the run leaves that dataset out.
func checkFiles(ctx context.Context, src ingest.Source, reader ingest.PageReader, inputs inputList) ([]string, error) {
	var notes []string
	for _, ds := range src.Datasets {
		if _, given := inputs[ds.ID]; !given {
			continue
		}
		res := ingest.CheckFirstPage(ctx, reader, src.ID, ds)
		switch {
		case res.Kind == ingest.CheckOK:
		case res.Kind == ingest.CheckConfig && strings.HasPrefix(res.Message, "the file lacks the columns"):
			notes = append(notes, "note: dataset "+ds.ID+" is not read in this run (shape_changed): "+res.Message)
		default:
			return nil, kernel.Errorf(codeFileNotRead, "dataset %s: %s", ds.ID, strings.TrimPrefix(res.Message, "dataset "+ds.ID+": "))
		}
	}
	return notes, nil
}
