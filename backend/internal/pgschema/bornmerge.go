package pgschema

import "strings"

// The record of a merge that no object was moved by (ADR-0265): the identification of a run made one object of the two keys a decision of same joins. The apply of a run writes it
// in the transaction that binds the key (adapter.pgstore), and the mending of an earlier release writes it for the objects that release joined without a record
// (adapter.pgduplicates); the two do not import each other, so the statement is here.

// BornMergeSQL records that the object with the id $2 is one with the live object $1 of a storage schema: the registry holds $2 as an object retired at the change number $4, the
// identity history says it went into $1, and the ledger of the merges has the merge as born (dup_merge.born), its range computed. $3 is the id of the KG and $5 the id of the
// type. A merge that says $1 went into another is over, since $1 is live: it is closed, so that no two merges go the two ways round. It writes nothing, and changes no row of the ledger, when $2 is a live object of its own, when a merge of $2 stands, or when $1 is not a live object.
func BornMergeSQL(schema string) string {
	return strings.NewReplacer("{object}", Qualified(schema, TableObject), "{event}", Qualified(schema, TableIdentityEvent)).Replace(
		`WITH x AS (SELECT obj_no, type_no, name, min_grade FROM {object} WHERE ref = $1 AND retired_seq IS NULL AND ref <> $2
				AND NOT EXISTS (SELECT 1 FROM dup_merge m WHERE m.kg_id = $3 AND m.absorbed = $2 AND m.state = 'merged')
				AND NOT EXISTS (SELECT 1 FROM {object} o WHERE o.ref = $2 AND o.retired_seq IS NULL)),
			made AS (INSERT INTO {object} (obj_no, ref, type_no, name, min_grade, seq_from, retired_seq, first_key)
				SELECT n.no, $2, x.type_no, x.name, x.min_grade, $4, $4, NULL FROM x, public.praxium_next_obj_nos(1) AS n(no)
				WHERE NOT EXISTS (SELECT 1 FROM {object} o WHERE o.ref = $2) RETURNING obj_no),
			y AS (SELECT obj_no FROM made UNION ALL SELECT o.obj_no FROM {object} o, x WHERE o.ref = $2),
			told AS (INSERT INTO {event} (change_seq, ord, event_kind, retired_obj_no, into_obj_no, link_ref_map)
				SELECT $4, (SELECT COALESCE(MAX(ord) + 1, 0) FROM {event} WHERE change_seq = $4), 'merge', y.obj_no, x.obj_no, '[]'::jsonb FROM y, x RETURNING 1),
			undone AS (UPDATE dup_merge SET state = 'split', split_seq = $4, moves = '[]'::jsonb, collisions = NULL, recomputed = true
				WHERE kg_id = $3 AND absorbed = $1 AND state = 'merged' AND EXISTS (SELECT 1 FROM told) RETURNING 1)
		INSERT INTO dup_merge (kg_id, type_id, survivor, absorbed, state, merge_seq, keys, identifiers, moves, recomputed, born, applied_at)
			SELECT $3, $5, $1, $2, 'merged', $4, '[]', '[]', '[]', true, true, now() FROM told
			ON CONFLICT (kg_id, absorbed) DO UPDATE SET type_id = EXCLUDED.type_id, survivor = EXCLUDED.survivor, state = 'merged', merge_seq = EXCLUDED.merge_seq, split_seq = NULL,
				keys = '[]', identifiers = '[]', moves = '[]', collisions = NULL, cause = NULL, recomputed = true, born = true, applied_at = now()`)
}
