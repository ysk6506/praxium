package pgstorerig

import (
	"github.com/ysk6506/praxium/backend/internal/pgstore"
)

// pxtOrgModelOn is the model m with the organisation property of pxtOrgModel.
func PxtOrgModelOn(t TB, m pgstore.SchemaModel) pgstore.SchemaModel {
	t.Helper()
	m.Registry = PxtOrgModel(t, m.Registry)
	return m
}
