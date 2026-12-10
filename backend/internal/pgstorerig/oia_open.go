package pgstorerig

import (
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
)

// oiaFixed is a provider that gives one model for every set.
func OiaFixed(m pgstore.SchemaModel) pgstore.ModelProvider {
	return func(kernel.Hash) (pgstore.SchemaModel, error) { return m, nil }
}
