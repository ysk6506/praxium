package defkinds

// stepRules are the sentences of the fields of the steps of a read (ADR-0239).
func stepRules() map[string]rule {
	return map[string]rule{
		"ingest.From.values":          {Describe: "Which values this step takes from the records of the step before it: a name for each, and the path of the value in a record. A path with [*] gives a value for each element of an array; a path that begins with ^. reads a value the step before was asked with, ^.^. the one before that."},
		"ingest.From.batch":           {Describe: "Puts several values in one request, as the batch of a parent does."},
		"ingest.From.transform":       {Describe: "For a name of values, the operations (at most three, as the transform of a column) the value is passed through before a request uses it: last_segment takes the id out of a link, for example. The result is a text."},
		"ingest.Parent.transform":     {Describe: "For a name of values, the operations (at most three, as the transform of a column) the value is passed through before the request uses it: last_segment takes the id out of a link, for example. The result is a text."},
		"ingest.Step.response_format": {Describe: "How the response of the step is read: json (the default) or json_lines."},
		"ingest.Step.missing_array":   {Describe: "What a record with no array where items opens one is, as the field of a dataset says."},
		"ingest.Step.max_elements":    {Describe: "The most elements one record of the step may have where items opens an array in each record."},
		"ingest.Dataset.read":         {Describe: "The id of a read of the source whose records the dataset reads; the dataset has no request of its own then."},
		"ingest.Dataset.step":         {Describe: "The id of the step of the read, or of its own steps, whose records the dataset reads; the last step when it is left out."},
		"ingest.Dataset.expand":       {Describe: "The array inside each record of the step whose elements are the records of the dataset."},
		"ingest.Read.id":              {Describe: "The name of the read, which datasets of the source name in read."},
		"ingest.Read.steps":           {Describe: "The steps of the read, from the first; at most five."},
		"ingest.Read.max_seconds":     {Describe: "The longest, in seconds, one read of its steps may take, all steps together."},
	}
}
