package ingest

import (
	"sync"

	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// CodeModelNotStandard is a run on a model that is not the standard one: its definitions add organization properties (overlays). A KG in
// the database is made from the standard model only for now, so the first closed beta takes the standard model only (ADR-0139). The
// command line (ingest run, local) and the run service give this code before anything is read.
const CodeModelNotStandard kernel.Code = "ingest_model_not_standard"

var standardHash = sync.OnceValues(func() (kernel.Hash, error) {
	reg, err := model.LoadStandard()
	if err != nil {
		return kernel.Hash{}, err
	}
	return reg.Hash(), nil
})

// RequireStandardModel refuses a model that is not the standard one (CodeModelNotStandard), in the words a person reads.
func RequireStandardModel(reg *model.Registry) error {
	want, err := standardHash()
	if err != nil {
		return err
	}
	if reg == nil || reg.Hash() == want {
		return nil
	}
	return kernel.Errorf(CodeModelNotStandard, "the model of the definitions has organization properties, and a KG in the database cannot be "+
		"made from such a model yet: the first closed beta uses the standard model only (praxium model show lists the organization properties)")
}
