package pgschema

import "strings"

// The merge of an object that never was (ADR-0266 decision 10): the identification of a run made one object of what a decision of same joins, so the history has no event
// that says so, and a decision of different would have nothing to take back.

// BornMergeSQL records that the object with the id $2 is one with the live object $1 of a storage schema: the registry holds $2 as an object retired at the change number $3
// (made when it never was) and the identity history says it went into $1, for the cause $4, with the representative record $5 (its hash) and $6 (its feed) and the keys $7 of the absorbed object (empty when none are known). The same
// statement records that an old id is told as another one than the merges that are there lead to (cause redirect, ADR-0266 decision 10). It writes nothing when $2 is a live object of its own or when $1 is not a live object.
func BornMergeSQL(schema string) string {
	return strings.NewReplacer("{object}", Qualified(schema, TableObject), "{event}", Qualified(schema, TableIdentityEvent)).Replace(
		`WITH x AS (SELECT obj_no, type_no, name, min_grade FROM {object} WHERE ref = $1 AND retired_seq IS NULL AND ref <> $2
				AND NOT EXISTS (SELECT 1 FROM {object} o WHERE o.ref = $2 AND o.retired_seq IS NULL)),
			made AS (INSERT INTO {object} (obj_no, ref, type_no, name, min_grade, seq_from, retired_seq, first_key)
				SELECT n.no, $2, x.type_no, x.name, x.min_grade, $3, $3, NULL FROM x, public.praxium_next_obj_nos(1) AS n(no)
				WHERE NOT EXISTS (SELECT 1 FROM {object} o WHERE o.ref = $2) RETURNING obj_no),
			y AS (SELECT obj_no FROM made UNION ALL SELECT o.obj_no FROM {object} o, x WHERE o.ref = $2)
		INSERT INTO {event} (change_seq, ord, event_kind, retired_obj_no, into_obj_no, link_ref_map, cause, rep_hash, rep_feed, absorbed_keys)
			SELECT $3, (SELECT COALESCE(MAX(ord) + 1, 0) FROM {event} WHERE change_seq = $3), 'merge', y.obj_no, x.obj_no, '[]'::jsonb, $4::text, $5::bytea, $6::integer, NULLIF($7::text, '')::jsonb FROM y, x`)
}
