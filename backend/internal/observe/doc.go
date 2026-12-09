// Package observe is the observability of the data of the product (ADR-0203, data-observability.md): the signals the runs give, the health of the sources,
// datasets, feeds and types that follows the lineage of the definitions, the numbers of the quality of a KG kept for each point it was measured at, and the
// objectives that are declared as definitions and judged against them.
//
// It is made of what exists. A signal is the count or the code of a run report (ADR-0129, ADR-0183) written under a name and dimensions of a closed list;
// nothing is measured again. The health reads the signals and the lineage, and the quality reads a snapshot of the KG once for each measure. It holds no
// value of a source: a signal has a number, an id of a definition and a code, and the checks of the closed lists refuse any other text.
//
// The unit knows no network, no database and no account. The adapters keep the rows (the Store port), core.kgread gives the scope a caller may read, and
// the alerts that come after this unit read the same rows through Store and the Transition list (ADR-0203 decision 9).
package observe
