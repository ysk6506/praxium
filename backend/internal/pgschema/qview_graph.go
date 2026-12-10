package pgschema

import "strconv"

// The graph functions (REQ-577 to REQ-580, query-execution.md 3): two general operations that follow named edges from an object. They
// know nothing of what an edge means. Each runs with the rights of the caller (SECURITY INVOKER) and reads the views of the query
// schema that the search path of the caller shows, never a table of the storage schema; it writes nothing, makes no temporary table and
// takes no sequence, so it runs in a read-only transaction and on a replica. The edges are names, never text of a query: every name is
// checked to be a view of a query schema that has the two columns src and dst, and the statement that follows is made of the names
// with quote_ident and quote_literal alone.
const (
	// FuncReachable and FuncShortestPath are the names of the graph functions.
	FuncReachable    = "reachable"
	FuncShortestPath = "shortest_path"
	// GraphDefaultDepth, GraphDefaultNodes and GraphHardNodes are the default depth, the default node budget and the budget that
	// no call can raise (REQ-579).
	GraphDefaultDepth = 12
	GraphDefaultNodes = 200000
	GraphHardNodes    = 1000000
	// CodeBudgetSpent is the SQLSTATE of a call that visited more nodes than its budget. The message is fixed; the detail has the number
	// of nodes and the depth reached, and nothing of the data.
	CodeBudgetSpent = "PXBUD"
	// maxGraphEdges is how many names one call may give.
	maxGraphEdges = 64
)

// graphEdgeStatement makes the statement of the edges in a direction: target is the plpgsql variable that takes it and dir the plpgsql
// expression of the direction. v_out is the statement of the edges in the direction of src to dst (graphChecks).
func graphEdgeStatement(target, dir string) string {
	return "  " + target + " := CASE " + dir + " WHEN 'out' THEN v_out\n" +
		"    WHEN 'in' THEN 'SELECT dst AS src, src AS dst, via FROM (' || v_out || ') z'\n" +
		"    ELSE 'SELECT src, dst, via FROM (' || v_out || ') z UNION ALL SELECT dst, src, via FROM (' || v_out || ') z' END;\n"
}

// graphChecks checks the arguments and turns the names of the edges into the statement v_out, which gives src, dst and via (the name
// of the view) for every edge in the direction src to dst.
func graphChecks() string {
	return "  IF direction IS NULL OR direction NOT IN ('out', 'in', 'both') THEN\n" +
		"    RAISE EXCEPTION 'direction is out, in or both' USING ERRCODE = '22023';\n  END IF;\n" +
		"  IF v_depth < 0 OR v_nodes < 1 THEN\n    RAISE EXCEPTION 'max_depth and max_nodes cannot be negative' USING ERRCODE = '22023';\n  END IF;\n" +
		"  IF edges IS NULL OR cardinality(edges) = 0 OR cardinality(edges) > " + itoa(maxGraphEdges) + " THEN\n" +
		"    RAISE EXCEPTION 'edges takes one to " + itoa(maxGraphEdges) + " names of views' USING ERRCODE = '22023';\n  END IF;\n" +
		"  FOREACH v_name IN ARRAY edges LOOP\n" +
		"    IF v_name IS NULL OR v_name !~ '^[a-z_][a-z0-9_]{0,62}$' THEN\n      RAISE EXCEPTION 'an edge is the name of a view' USING ERRCODE = '22023';\n    END IF;\n" +
		"    IF NOT EXISTS (SELECT 1 FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace s ON s.oid = c.relnamespace\n" +
		"        WHERE c.relkind = 'v' AND c.relname = v_name AND s.nspname ~ '^q_[0-9]+_(open|restricted|confidential)(_r)?(_w)?$'\n" +
		"        AND s.nspname = ANY (pg_catalog.current_schemas(false))\n" +
		"        AND (SELECT count(*) FROM pg_catalog.pg_attribute a WHERE a.attrelid = c.oid AND a.attname IN ('src', 'dst')\n" +
		"             AND a.attnum > 0 AND NOT a.attisdropped) = 2) THEN\n" +
		"      RAISE EXCEPTION 'no such edge' USING ERRCODE = '42704';\n    END IF;\n" +
		"    v_parts := v_parts || format('SELECT e.src, e.dst, %L::text AS via FROM %I e', v_name, v_name);\n  END LOOP;\n" +
		"  v_out := array_to_string(v_parts, ' UNION ALL ');\n"
}

func itoa(n int) string { return strconv.Itoa(n) }

// reachableFunction is reachable(start, edges, direction, max_depth, max_nodes): the objects that can be reached from start by the
// edges, each once, with the depth it was first reached at. The start is not in the result. The search goes a level at a time and cuts a
// level at the budget before it makes the next, so the budget bounds the memory; a call that would visit more than max_nodes is an
// error and not a shorter answer.
func (g qGen) reachableFunction() qObject {
	body := "#variable_conflict use_column\nDECLARE\n" +
		"  v_nodes integer := least(coalesce(max_nodes, " + itoa(GraphDefaultNodes) + "), " + itoa(GraphHardNodes) + ");\n" +
		"  v_depth integer := coalesce(max_depth, " + itoa(GraphDefaultDepth) + ");\n" +
		"  v_parts text[] := '{}'; v_name text; v_out text; v_sql text;\n" +
		"  v_frontier bigint[]; v_visited bigint[]; v_next bigint[]; v_level integer := 0;\nBEGIN\n" +
		graphChecks() + graphEdgeStatement("v_sql", "direction") +
		"  IF start IS NULL THEN\n    RETURN;\n  END IF;\n" +
		"  v_visited := ARRAY[start]; v_frontier := v_visited;\n" +
		"  WHILE v_level < v_depth LOOP\n    v_level := v_level + 1;\n" +
		"    EXECUTE 'SELECT COALESCE(array_agg(n.id ORDER BY n.id), ''{}''::bigint[]) FROM (SELECT DISTINCT x.dst AS id FROM unnest($1::bigint[]) f(id) JOIN (' || v_sql || ') x ON x.src = f.id\n" +
		"      WHERE NOT EXISTS (SELECT 1 FROM unnest($2::bigint[]) v(id) WHERE v.id = x.dst) LIMIT $3) n'\n" +
		"      INTO v_next USING v_frontier, v_visited, v_nodes - cardinality(v_visited) + 1;\n" +
		"    IF cardinality(v_next) = 0 THEN\n      EXIT;\n    END IF;\n" +
		"    IF cardinality(v_visited) + cardinality(v_next) > v_nodes THEN\n" +
		"      RAISE EXCEPTION 'the budget of nodes is spent' USING ERRCODE = '" + CodeBudgetSpent + "',\n" +
		"        DETAIL = format('visited=%s depth=%s', cardinality(v_visited) + cardinality(v_next), v_level);\n    END IF;\n" +
		"    v_visited := v_visited || v_next;\n" +
		"    RETURN QUERY SELECT u.n, v_level FROM unnest(v_next) u(n);\n" +
		"    v_frontier := v_next;\n  END LOOP;\nEND"
	return qObject{What: WhatFunction, Name: FuncReachable, Language: "plpgsql", Invoker: true,
		Sig: "(start bigint, edges text[], direction text DEFAULT 'out', max_depth integer DEFAULT " + itoa(GraphDefaultDepth) +
			", max_nodes integer DEFAULT " + itoa(GraphDefaultNodes) + ") RETURNS TABLE(id bigint, depth integer)",
		Body: body, Comment: "The objects reached from start by the edges, each once, with the depth it was first reached at (the start itself is not in it). " +
			"edges are names of views that have src and dst: link types or edge definitions. direction is out, in or both. The search stops at max_depth " +
			"(default 12) with a normal answer. max_nodes (default 200000, never more than 1000000) is a budget: a call that visits more fails with the code PXBUD."}
}

// shortestPathFunction is shortest_path(from_id, to_id, edges, direction, max_depth, max_nodes): one shortest path, found from both ends
// at once (the end with the smaller frontier goes first), as the steps from from_id to to_id. There is no row when there is no path
// within max_depth.
func (g qGen) shortestPathFunction() qObject {
	side := func(me, other, sql string) string {
		return "" +
			"      EXECUTE 'SELECT COALESCE(array_agg(t.id ORDER BY t.id), ''{}''::bigint[]), COALESCE(array_agg(t.par ORDER BY t.id), ''{}''::bigint[]), COALESCE(array_agg(t.via ORDER BY t.id), ''{}''::text[])\n" +
			"        FROM (SELECT DISTINCT ON (x.dst) x.dst AS id, x.src AS par, x.via FROM unnest($1::bigint[]) f(id) JOIN (' || " + sql + " || ') x ON x.src = f.id\n" +
			"        WHERE NOT EXISTS (SELECT 1 FROM unnest($2::bigint[]) v(id) WHERE v.id = x.dst) ORDER BY x.dst, x.src, x.via LIMIT $3) t'\n" +
			"        INTO n_ids, n_par, n_via USING " + me + "_front, " + me + "_ids, v_nodes - cardinality(a_ids) - cardinality(b_ids) + 1;\n" +
			"      IF cardinality(a_ids) + cardinality(b_ids) + cardinality(n_ids) > v_nodes THEN\n" +
			"        RAISE EXCEPTION 'the budget of nodes is spent' USING ERRCODE = '" + CodeBudgetSpent + "',\n" +
			"          DETAIL = format('visited=%s depth=%s', cardinality(a_ids) + cardinality(b_ids) + cardinality(n_ids), a_depth + b_depth + 1);\n      END IF;\n" +
			"      " + me + "_ids := " + me + "_ids || n_ids; " + me + "_par := " + me + "_par || n_par; " + me + "_via := " + me + "_via || n_via;\n" +
			"      " + me + "_front := n_ids; " + me + "_depth := " + me + "_depth + 1;\n" +
			"      SELECT m.n INTO v_meet FROM unnest(n_ids) m(n) JOIN unnest(" + other + "_ids) o(n) ON o.n = m.n ORDER BY m.n LIMIT 1;\n" +
			"      EXIT WHEN v_meet IS NOT NULL;\n"
	}
	body := "#variable_conflict use_column\nDECLARE\n" +
		"  v_nodes integer := least(coalesce(max_nodes, " + itoa(GraphDefaultNodes) + "), " + itoa(GraphHardNodes) + ");\n" +
		"  v_depth integer := coalesce(max_depth, " + itoa(GraphDefaultDepth) + ");\n" +
		"  v_parts text[] := '{}'; v_name text; v_out text; v_sqlf text; v_sqlb text;\n" +
		"  a_ids bigint[]; a_par bigint[]; a_via text[]; a_front bigint[]; a_depth integer := 0;\n" +
		"  b_ids bigint[]; b_par bigint[]; b_via text[]; b_front bigint[]; b_depth integer := 0;\n" +
		"  n_ids bigint[]; n_par bigint[]; n_via text[];\n" +
		"  v_meet bigint; v_pos integer; v_cur bigint; p_ids bigint[] := '{}'; p_via text[] := '{}';\nBEGIN\n" +
		graphChecks() + graphEdgeStatement("v_sqlf", "direction") +
		graphEdgeStatement("v_sqlb", "CASE direction WHEN 'out' THEN 'in' WHEN 'in' THEN 'out' ELSE 'both' END") +
		"  IF from_id IS NULL OR to_id IS NULL THEN\n    RETURN;\n  END IF;\n" +
		"  IF from_id = to_id THEN\n    RETURN QUERY SELECT 0, from_id, NULL::text;\n    RETURN;\n  END IF;\n" +
		"  a_ids := ARRAY[from_id]; a_par := ARRAY[NULL::bigint]; a_via := ARRAY[NULL::text]; a_front := a_ids;\n" +
		"  b_ids := ARRAY[to_id]; b_par := ARRAY[NULL::bigint]; b_via := ARRAY[NULL::text]; b_front := b_ids;\n" +
		"  WHILE a_depth + b_depth < v_depth AND cardinality(a_front) > 0 AND cardinality(b_front) > 0 LOOP\n" +
		"    IF cardinality(a_front) <= cardinality(b_front) THEN\n" + side("a", "b", "v_sqlf") + "    ELSE\n" + side("b", "a", "v_sqlb") + "    END IF;\n" +
		"  END LOOP;\n" +
		"  IF v_meet IS NULL THEN\n    RETURN;\n  END IF;\n" +
		"  v_cur := v_meet;\n  LOOP\n    v_pos := array_position(a_ids, v_cur);\n    p_ids := v_cur || p_ids;\n    p_via := a_via[v_pos] || p_via;\n" +
		"    v_cur := a_par[v_pos];\n    EXIT WHEN v_cur IS NULL;\n  END LOOP;\n" +
		"  v_cur := v_meet;\n  LOOP\n    v_pos := array_position(b_ids, v_cur);\n    v_cur := b_par[v_pos];\n    EXIT WHEN v_cur IS NULL;\n" +
		"    p_ids := p_ids || v_cur;\n    p_via := p_via || b_via[v_pos];\n  END LOOP;\n" +
		"  RETURN QUERY SELECT (i - 1)::integer, p_ids[i], p_via[i] FROM generate_subscripts(p_ids, 1) i ORDER BY i;\nEND"
	return qObject{What: WhatFunction, Name: FuncShortestPath, Language: "plpgsql", Invoker: true,
		Sig: "(from_id bigint, to_id bigint, edges text[], direction text DEFAULT 'out', max_depth integer DEFAULT " + itoa(GraphDefaultDepth) +
			", max_nodes integer DEFAULT " + itoa(GraphDefaultNodes) + ") RETURNS TABLE(step integer, id bigint, via text)",
		Body: body, Comment: "One shortest path from from_id to to_id, one row for each step: step (0 for from_id), the object id, and via, the name of the edge view that was followed to it. " +
			"It has no row when there is no path within max_depth. edges, direction, max_depth and max_nodes are those of reachable; max_nodes is a budget and a call that spends it fails with the code PXBUD."}
}
