#!/usr/bin/env python3
"""Zero-dependency CLI wrapper for the songKey HTTP API."""

import argparse
import json
import os
import sys
import urllib.error
import urllib.parse
import urllib.request


DEFAULT_URL = os.environ.get("SONGKEY_URL", "http://127.0.0.1:8090")


def request_json(base_url, method, path, body=None):
    url = base_url.rstrip("/") + path
    data = None
    headers = {"Accept": "application/json"}
    if body is not None:
        data = json.dumps(body).encode("utf-8")
        headers["Content-Type"] = "application/json"

    req = urllib.request.Request(url, data=data, headers=headers, method=method)
    try:
        with urllib.request.urlopen(req, timeout=30) as resp:
            raw = resp.read().decode("utf-8")
    except urllib.error.HTTPError as exc:
        err_body = exc.read().decode("utf-8", errors="replace")
        try:
            parsed = json.loads(err_body)
            msg = parsed.get("status_msg") or parsed.get("message") or err_body
        except json.JSONDecodeError:
            msg = err_body
        raise RuntimeError(f"HTTP {exc.code}: {msg}") from exc
    except urllib.error.URLError as exc:
        raise RuntimeError(f"Connection failed ({url}): {exc.reason}") from exc

    parsed = json.loads(raw) if raw else {}
    status_code = parsed.get("status_code")
    if status_code is not None and status_code != 200:
        raise RuntimeError(parsed.get("status_msg") or f"API status_code={status_code}")
    return parsed


def parse_node_degree(n, props):
    raw = n.get("degree")
    if raw is None or raw == "":
        raw = props.get("degree")
    try:
        deg = int(raw) if raw not in (None, "") else 1
    except (TypeError, ValueError):
        deg = 1
    return max(1, deg)


def parse_props_json(raw):
    if not raw:
        return {}
    parsed = json.loads(raw)
    if not isinstance(parsed, dict):
        raise RuntimeError("--props must be a JSON object")
    return {str(k): "" if v is None else str(v) for k, v in parsed.items()}


def summarize_graph(graph_obj):
    nodes = graph_obj.get("Nodes") or []
    rels = graph_obj.get("Relations") or []
    tables = {}
    node_names = {}

    for n in nodes:
        props = n.get("properties") or {}
        lbl = n.get("label") or "default"
        col = n.get("name") or props.get("name") or f"node_{n.get('id')}"
        deg = parse_node_degree(n, props)
        node_names[n.get("id")] = f"{lbl}.{col}"
        tables.setdefault(lbl, []).append({
            "id": n.get("id"),
            "name": col,
            "type": props.get("type", ""),
            "unique": bool(n.get("unique")),
            "degree": deg,
            "comment": props.get("comment", ""),
        })

    for cols in tables.values():
        cols.sort(key=lambda c: c["id"])

    def _format_endpoint(ep):
        if not isinstance(ep, dict):
            return ""
        nid = ep.get("id")
        if nid in node_names:
            return node_names[nid]
        props = ep.get("properties") or {}
        lbl = (ep.get("label") or "").strip()
        col = (ep.get("name") or props.get("name") or "").strip()
        if lbl and col:
            return f"{lbl}.{col}"
        if lbl:
            return f"{lbl}.#{nid}"
        if col:
            return col
        return f"#{nid}"

    cross = []
    for r in rels:
        if r.get("type") == "SAME_TABLE":
            continue
        fn = r.get("from_node")
        tn = r.get("to_node")
        cross.append({
            "id": r.get("id"),
            "from": _format_endpoint(fn),
            "to": _format_endpoint(tn),
            "type": r.get("type"),
            "to_node_is_unique": bool(r.get("to_node_is_unique")),
            "constraint": (r.get("properties") or {}).get("constraint", ""),
        })

    cross.sort(key=lambda r: (r.get("id") if r.get("id") is not None else -1))

    return {
        "table_count": len(tables),
        "node_count": len(nodes),
        "relation_count": len(rels),
        "tables": tables,
        "cross_table_relations": cross,
    }


def split_csv_args(values):
    out = []
    seen = set()
    for v in values or []:
        for part in v.split(","):
            s = part.strip()
            if s and s not in seen:
                seen.add(s)
                out.append(s)
    return out


def cmd_health(args):
    res = request_json(args.url, "GET", "/health")
    print(json.dumps(res.get("attach", res), ensure_ascii=False, indent=2))


def cmd_graph(args):
    path = "/graph"
    if args.label:
        path += "?" + urllib.parse.urlencode({"label": args.label})
    res = request_json(args.url, "GET", path)
    result = (res.get("attach") or {}).get("result", {})
    if args.summary:
        result = summarize_graph(result)
    print(json.dumps(result, ensure_ascii=False, indent=2))


def cmd_import_ddl(args):
    if args.file and args.file != "-":
        with open(args.file, "r", encoding="utf-8") as fh:
            ddl = fh.read()
    else:
        ddl = sys.stdin.read()

    if not ddl.strip():
        raise RuntimeError("empty DDL input; pass --file PATH or pipe SQL via stdin")

    payload = {
        "ddl": ddl,
        "import_foreign_keys": not args.no_fk,
        "link_table_fields": not args.no_same_table,
        "infer_relations": bool(args.infer),
    }
    if args.replace:
        payload["clear_existing"] = True
    res = request_json(args.url, "POST", "/importDdl", payload)
    print(json.dumps((res.get("attach") or {}).get("result", {}), ensure_ascii=False, indent=2))


def cmd_query_path(args):
    starts = split_csv_args(args.start)
    ends = split_csv_args(args.end)
    if not starts or not ends:
        raise RuntimeError("--start and --end are required (e.g. --start users.id --end orders.order_no)")

    payload = {
        "start_fields": starts,
        "end_fields": ends,
        "min": args.min,
        "max": args.max,
        "is_direct": bool(args.direct),
        "join_type": args.join,
        "dialect": args.dialect,
    }
    if args.limit and args.limit > 0:
        payload["limit"] = args.limit
    res = request_json(args.url, "POST", "/queryPath", payload)
    result = (res.get("attach") or {}).get("result", {})
    if args.sql_only:
        sql_obj = result.get("sql") or {}
        sql_text = sql_obj.get("sql", "")
        for warn in sql_obj.get("warnings") or []:
            print(f"warning: {warn}", file=sys.stderr)
        print(sql_text)
        return
    print(json.dumps(result, ensure_ascii=False, indent=2))


def cmd_generate_sql(args):
    starts = split_csv_args(args.start)
    ends = split_csv_args(args.end)
    if not starts or not ends:
        raise RuntimeError("--start and --end are required (e.g. --start users.id --end orders.order_no)")

    payload = {
        "start_fields": starts,
        "end_fields": ends,
        "min": args.min,
        "max": args.max,
        "is_direct": bool(args.direct),
        "join_type": args.join,
        "dialect": args.dialect,
    }
    if args.limit and args.limit > 0:
        payload["limit"] = args.limit
    res = request_json(args.url, "POST", "/generateSql", payload)
    sql_obj = (res.get("attach") or {}).get("result", {})
    if args.sql_only:
        for warn in sql_obj.get("warnings") or []:
            print(f"warning: {warn}", file=sys.stderr)
        print(sql_obj.get("sql", ""))
        return
    print(json.dumps(sql_obj, ensure_ascii=False, indent=2))


def cmd_impact(args):
    payload = {
        "field": args.field,
        "direction": args.direction,
        "max_depth": args.max_depth,
        "include_same_table": not args.no_same_table,
    }
    res = request_json(args.url, "POST", "/impactAnalysis", payload)
    print(json.dumps((res.get("attach") or {}).get("result", {}), ensure_ascii=False, indent=2))


def cmd_inspect_rds(args):
    if args.database:
        request_json(args.url, "GET", "/changeRdsDb?" + urllib.parse.urlencode({"dbName": args.database}))
    tbl_res = request_json(args.url, "GET", "/getTableMessage")
    attach = tbl_res.get("attach") or {}
    out = {
        "database": attach.get("database", ""),
        "tables": attach.get("result") or [],
    }
    req_tables = split_csv_args(args.tables)
    if req_tables:
        f_res = request_json(args.url, "POST", "/getFieldMessage", req_tables)
        out["fields"] = (f_res.get("attach") or {}).get("result") or {}
    print(json.dumps(out, ensure_ascii=False, indent=2))


def cmd_sync_rds(args):
    if args.database:
        request_json(args.url, "GET", "/changeRdsDb?" + urllib.parse.urlencode({"dbName": args.database}))
    payload = {
        "tables": split_csv_args(args.tables),
        "import_foreign_keys": not args.no_fk,
        "link_table_fields": not args.no_same_table,
        "infer_relations": bool(args.infer),
    }
    if args.replace:
        payload["clear_existing"] = True
    res = request_json(args.url, "POST", "/syncRdsToGraph", payload)
    print(json.dumps((res.get("attach") or {}).get("result", {}), ensure_ascii=False, indent=2))


def cmd_export(args):
    res = request_json(args.url, "GET", "/exportGraph")
    print(json.dumps((res.get("attach") or {}).get("result", {}), ensure_ascii=False, indent=2))


def cmd_clear_graph(args):
    res = request_json(args.url, "POST", "/clearGraph", {})
    print(json.dumps((res.get("attach") or {}).get("result", {}), ensure_ascii=False, indent=2))


def cmd_import_graph(args):
    if args.file and args.file != "-":
        with open(args.file, "r", encoding="utf-8") as fh:
            raw = fh.read()
    else:
        raw = sys.stdin.read()

    if not raw.strip():
        raise RuntimeError("empty snapshot JSON input; pass --file PATH or pipe JSON via stdin")

    payload = json.loads(raw)
    if not isinstance(payload, dict):
        raise RuntimeError("snapshot JSON must be a JSON object")
    if args.replace:
        payload["mode"] = "replace"
    res = request_json(args.url, "POST", "/importGraph", payload)
    print(json.dumps((res.get("attach") or {}).get("result", {}), ensure_ascii=False, indent=2))


def _split_field_arg(raw, flag_name):
    parts = [p.strip() for p in (raw or "").split(".")]
    if len(parts) != 2 or not parts[0] or not parts[1]:
        raise RuntimeError(f"{flag_name} must be formatted as table.column (got {raw!r})")
    return parts[0], parts[1]


def cmd_link(args):
    ft, fc = _split_field_arg(args.from_field, "--from")
    tt, tc = _split_field_arg(args.to_field, "--to")
    extra_props = parse_props_json(args.props)
    fwd_body = {
        "from_node": {"label": ft, "name": fc},
        "to_node": {"label": tt, "name": tc},
        "type": args.type,
    }
    if args.to_unique is not None:
        fwd_body["to_node_is_unique"] = bool(args.to_unique)
    if extra_props:
        fwd_body["properties"] = extra_props
    fwd = request_json(args.url, "POST", "/createRelation", fwd_body)
    fwd_res = (fwd.get("attach") or {}).get("result", {})
    if args.bidirectional and (ft, fc) != (tt, tc):
        rev_body = {
            "from_node": {"label": tt, "name": tc},
            "to_node": {"label": ft, "name": fc},
            "type": args.type,
        }
        if extra_props:
            rev_body["properties"] = extra_props
        rev = request_json(args.url, "POST", "/createRelation", rev_body)
        rev_res = (rev.get("attach") or {}).get("result", {})
        nodes_by_id = {}
        for n in (fwd_res.get("Nodes") or []) + (rev_res.get("Nodes") or []):
            nodes_by_id[n.get("id")] = n
        combined = {
            "Nodes": list(nodes_by_id.values()),
            "Relations": (fwd_res.get("Relations") or []) + (rev_res.get("Relations") or []),
        }
        print(json.dumps(combined, ensure_ascii=False, indent=2))
        return
    print(json.dumps(fwd_res, ensure_ascii=False, indent=2))


def cmd_unlink(args):
    payload = {}
    if args.id:
        for rid in args.id:
            if rid < 0:
                raise RuntimeError(f"--id must be >= 0 (got {rid})")
        payload["ids"] = list(args.id)

    rel_filter = {}
    from_pair = None
    to_pair = None
    if args.from_field:
        ft, fc = _split_field_arg(args.from_field, "--from")
        from_pair = (ft, fc)
        rel_filter["from_node"] = {"label": ft, "name": fc}
    if args.to_field:
        tt, tc = _split_field_arg(args.to_field, "--to")
        to_pair = (tt, tc)
        rel_filter["to_node"] = {"label": tt, "name": tc}
    if args.type:
        rel_filter["type"] = args.type.strip()

    if rel_filter:
        rels = [rel_filter]
        if args.bidirectional and from_pair and to_pair and from_pair != to_pair:
            rev = {
                "from_node": {"label": to_pair[0], "name": to_pair[1]},
                "to_node": {"label": from_pair[0], "name": from_pair[1]},
            }
            if args.type:
                rev["type"] = args.type.strip()
            rels.append(rev)
        payload["relations"] = rels

    if not payload:
        raise RuntimeError("specify --id or at least one of --from, --to, --type")

    res = request_json(args.url, "POST", "/deleteRelations", payload)
    print(json.dumps((res.get("attach") or {}).get("result", {}), ensure_ascii=False, indent=2))


def cmd_update_relation(args):
    if args.id is not None and args.id < 0:
        raise RuntimeError(f"--id must be >= 0 (got {args.id})")
    selector = {}
    if args.id is not None:
        selector["id"] = args.id
    if args.from_field:
        ft, fc = _split_field_arg(args.from_field, "--from")
        selector["from_node"] = {"label": ft, "name": fc}
    if args.to_field:
        tt, tc = _split_field_arg(args.to_field, "--to")
        selector["to_node"] = {"label": tt, "name": tc}
    if args.type:
        selector["type"] = args.type.strip()
    if not selector:
        raise RuntimeError("specify --id >= 0 or at least one of --from, --to, --type")

    match_res = request_json(args.url, "POST", "/matchRelation", selector)
    matched = ((match_res.get("attach") or {}).get("result") or {}).get("Relations") or []
    if not matched:
        raise RuntimeError("matching relation not found")
    if len(matched) > 1:
        raise RuntimeError(f"selector matched multiple ({len(matched)}) relations; pass --id")

    existing = matched[0]
    props = parse_props_json(args.props)

    to_unique = bool(existing.get("to_node_is_unique")) if args.to_unique is None else bool(args.to_unique)
    payload = {
        "id": existing.get("id"),
        "to_node_is_unique": to_unique,
        "properties": props,
        "replace_properties": bool(args.replace_props),
    }
    res = request_json(args.url, "POST", "/setRelation", payload)
    print(json.dumps((res.get("attach") or {}).get("result", {}), ensure_ascii=False, indent=2))


def cmd_add_node(args):
    tbl, col = _split_field_arg(args.field, "--field")
    if args.degree < 1:
        raise RuntimeError(f"--degree must be >= 1 (got {args.degree})")
    props = parse_props_json(args.props)
    props["name"] = col
    if args.col_type:
        props["type"] = args.col_type
    if args.comment:
        props["comment"] = args.comment
    node = {
        "label": tbl,
        "name": col,
        "unique": bool(args.unique),
        "degree": args.degree,
        "properties": props,
    }
    res = request_json(args.url, "POST", "/createNode", [node])
    print(json.dumps((res.get("attach") or {}).get("result", {}), ensure_ascii=False, indent=2))


def cmd_update_node(args):
    if args.id is not None and args.id < 0:
        raise RuntimeError(f"--id must be >= 0 (got {args.id})")
    if args.degree != 0 and args.degree < 1:
        raise RuntimeError(f"--degree must be >= 1 (got {args.degree})")
    if args.id is not None:
        selector = {"id": args.id}
    elif args.field:
        tbl, col = _split_field_arg(args.field, "--field")
        selector = {"label": tbl, "name": col, "properties": {"name": col}}
    else:
        raise RuntimeError("specify --field table.column or --id >= 0")

    match_res = request_json(args.url, "POST", "/matchNode", selector)
    matched = ((match_res.get("attach") or {}).get("result") or {}).get("Nodes") or []
    if not matched:
        raise RuntimeError("node not found")
    if len(matched) > 1:
        raise RuntimeError(f"selector matched multiple ({len(matched)}) nodes; pass --id")

    existing = matched[0]
    existing_props = dict(existing.get("properties") or {})
    if args.replace_props:
        props = parse_props_json(args.props)
    else:
        props = dict(existing_props)
        props.update(parse_props_json(args.props))
    target_label = args.label.strip() if args.label else (existing.get("label") or "")
    target_name = args.name.strip() if args.name else (existing.get("name") or existing_props.get("name") or "")
    if target_name:
        props["name"] = target_name
    if args.col_type is not None:
        props["type"] = args.col_type
    if args.comment is not None:
        props["comment"] = args.comment
    target_unique = bool(existing.get("unique")) if args.unique is None else bool(args.unique)
    target_degree = args.degree if args.degree >= 1 else parse_node_degree(existing, existing_props)
    props["degree"] = str(target_degree)

    payload = {
        "id": existing.get("id"),
        "label": target_label,
        "name": target_name,
        "unique": target_unique,
        "degree": target_degree,
        "properties": props,
        "replace_properties": bool(args.replace_props),
    }
    res = request_json(args.url, "POST", "/setNode", [payload])
    print(json.dumps((res.get("attach") or {}).get("result", {}), ensure_ascii=False, indent=2))


def cmd_delete_node(args):
    if args.id is not None and args.id < 0:
        raise RuntimeError(f"--id must be >= 0 (got {args.id})")
    if args.id is not None:
        selector = {"id": args.id}
    elif args.field:
        tbl, col = _split_field_arg(args.field, "--field")
        selector = {"label": tbl, "name": col}
    elif args.table.strip():
        tbl = args.table.strip()
        if "." in tbl:
            raise RuntimeError(f"--table must be a table label without '.' (got {args.table!r})")
        selector = {"label": tbl}
    else:
        raise RuntimeError("specify --field table.column, --table table_name, or --id >= 0")
    res = request_json(args.url, "POST", "/deleteNodes", [selector])
    print(json.dumps((res.get("attach") or {}).get("result", {}), ensure_ascii=False, indent=2))


def build_parser():
    common = argparse.ArgumentParser(add_help=False)
    common.add_argument("--url", dest="sub_url", default=None, help=f"songKey server URL (default: {DEFAULT_URL})")

    parser = argparse.ArgumentParser(
        description="CLI helper for querying and modeling schemas with songKey.",
    )
    parser.add_argument("--url", dest="url", default=DEFAULT_URL, help=f"songKey server URL (default: {DEFAULT_URL})")
    sub = parser.add_subparsers(dest="command", required=True)

    p_health = sub.add_parser("health", parents=[common], help="Check /health connectivity")
    p_health.set_defaults(func=cmd_health)

    p_graph = sub.add_parser("graph", parents=[common], help="Inspect loaded graph nodes and edges")
    p_graph.add_argument("--label", default="", help="Optional table label filter")
    p_graph.add_argument("--summary", action="store_true", help="Print compact table/column/FK summary")
    p_graph.set_defaults(func=cmd_graph)

    p_ddl = sub.add_parser("import-ddl", parents=[common], help="Import CREATE TABLE / ALTER TABLE DDL")
    p_ddl.add_argument("--file", default="", help="Path to SQL DDL file (reads stdin if omitted or '-')")
    p_ddl.add_argument("--infer", action="store_true", help="Infer logical *_id foreign keys")
    p_ddl.add_argument("--no-fk", action="store_true", help="Skip declared FOREIGN KEY edges")
    p_ddl.add_argument("--no-same-table", action="store_true", help="Skip intra-table SAME_TABLE edges")
    p_ddl.add_argument("--replace", action="store_true", help="Clear existing graph after parsing DDL, before importing")
    p_ddl.set_defaults(func=cmd_import_ddl)

    p_qp = sub.add_parser("query-path", parents=[common], help="Find degree-validated paths and synthesize SQL")
    p_qp.add_argument("--start", action="append", required=True, help="Start column(s) as table.column (repeatable or comma-separated)")
    p_qp.add_argument("--end", action="append", required=True, help="Target column(s) as table.column (repeatable or comma-separated)")
    p_qp.add_argument("--join", choices=["LEFT", "INNER"], default="LEFT", help="JOIN type")
    p_qp.add_argument("--dialect", choices=["mysql", "postgres", "ansi"], default="mysql", help="SQL dialect")
    p_qp.add_argument("--min", type=int, default=1, help="Min hops")
    p_qp.add_argument("--max", type=int, default=8, help="Max hops (<= 15)")
    p_qp.add_argument("--direct", action="store_true", help="Restrict to direct 1-hop edges")
    p_qp.add_argument("--limit", type=int, default=0, help="Max candidate paths (1..1000)")
    p_qp.add_argument("--sql-only", action="store_true", help="Print only synthesized SQL text")
    p_qp.set_defaults(func=cmd_query_path)

    p_gsql = sub.add_parser("generate-sql", parents=[common], help="Synthesize JOIN SQL via POST /generateSql")
    p_gsql.add_argument("--start", action="append", required=True, help="Start column(s) as table.column (repeatable or comma-separated)")
    p_gsql.add_argument("--end", action="append", required=True, help="Target column(s) as table.column (repeatable or comma-separated)")
    p_gsql.add_argument("--join", choices=["LEFT", "INNER"], default="LEFT", help="JOIN type")
    p_gsql.add_argument("--dialect", choices=["mysql", "postgres", "ansi"], default="mysql", help="SQL dialect")
    p_gsql.add_argument("--min", type=int, default=1, help="Min hops")
    p_gsql.add_argument("--max", type=int, default=8, help="Max hops (<= 15)")
    p_gsql.add_argument("--direct", action="store_true", help="Restrict to direct 1-hop edges")
    p_gsql.add_argument("--limit", type=int, default=0, help="Max candidate paths (1..1000)")
    p_gsql.add_argument("--sql-only", action="store_true", help="Print only synthesized SQL text")
    p_gsql.set_defaults(func=cmd_generate_sql)

    p_imp = sub.add_parser("impact", parents=[common], help="Analyze upstream/downstream column change impact")
    p_imp.add_argument("field", help="Origin column formatted as table.column")
    p_imp.add_argument("--direction", choices=["downstream", "upstream", "both"], default="downstream")
    p_imp.add_argument("--max-depth", type=int, default=3)
    p_imp.add_argument("--no-same-table", action="store_true", help="Exclude SAME_TABLE links during trace")
    p_imp.set_defaults(func=cmd_impact)

    p_insp = sub.add_parser("inspect-rds", parents=[common], help="List active RDS tables and optionally inspect column metadata")
    p_insp.add_argument("--database", default="", help="Switch RDS database before inspecting")
    p_insp.add_argument("--tables", action="append", help="Specific table names to fetch columns for (comma-separated or repeatable)")
    p_insp.set_defaults(func=cmd_inspect_rds)

    p_sync = sub.add_parser("sync-rds", parents=[common], help="Sync connected MySQL/RDS schema into graph")
    p_sync.add_argument("--database", default="", help="Switch RDS database before syncing")
    p_sync.add_argument("--tables", action="append", help="Specific table names (comma-separated or repeatable)")
    p_sync.add_argument("--infer", action="store_true", help="Infer logical *_id foreign keys")
    p_sync.add_argument("--no-fk", action="store_true", help="Skip declared FK edges")
    p_sync.add_argument("--no-same-table", action="store_true", help="Skip SAME_TABLE edges")
    p_sync.add_argument("--replace", action="store_true", help="Clear existing graph after fetching metadata, before syncing")
    p_sync.set_defaults(func=cmd_sync_rds)

    p_exp = sub.add_parser("export", parents=[common], help="Export GraphSnapshot JSON")
    p_exp.set_defaults(func=cmd_export)

    p_clear = sub.add_parser("clear-graph", parents=[common], help="Clear all nodes and relations from the graph")
    p_clear.set_defaults(func=cmd_clear_graph)

    p_imp_g = sub.add_parser("import-graph", parents=[common], help="Import GraphSnapshot JSON")
    p_imp_g.add_argument("--file", default="", help="Path to GraphSnapshot JSON file (reads stdin if omitted or '-')")
    p_imp_g.add_argument("--replace", action="store_true", help="Clear existing graph before importing snapshot")
    p_imp_g.set_defaults(func=cmd_import_graph)

    p_link = sub.add_parser("link", parents=[common], help="Create a relation between two table.column fields")
    p_link.add_argument("--from", dest="from_field", required=True, help="Start column formatted as table.column")
    p_link.add_argument("--to", dest="to_field", required=True, help="Target column formatted as table.column")
    p_link.add_argument("--type", default="FK", help="Relationship type (default: FK)")
    p_link.add_argument("--bidirectional", action="store_true", help="Also create the reverse directed edge")
    uniq_link_grp = p_link.add_mutually_exclusive_group()
    uniq_link_grp.add_argument("--to-unique", dest="to_unique", action="store_true", default=None, help="Explicitly set to_node_is_unique=true")
    uniq_link_grp.add_argument("--not-to-unique", dest="to_unique", action="store_false", help="Explicitly set to_node_is_unique=false")
    p_link.add_argument("--props", default="", help="Optional JSON object of relation properties")
    p_link.set_defaults(func=cmd_link)

    p_unlink = sub.add_parser("unlink", parents=[common], help="Delete relation(s) by ID or table.column selector")
    p_unlink.add_argument("--id", type=int, action="append", help="Relation numeric ID(s) to delete")
    p_unlink.add_argument("--from", dest="from_field", default="", help="Start column formatted as table.column")
    p_unlink.add_argument("--to", dest="to_field", default="", help="Target column formatted as table.column")
    p_unlink.add_argument("--type", default="", help="Relationship type filter")
    p_unlink.add_argument("--bidirectional", action="store_true", help="Also delete the reverse directed edge")
    p_unlink.set_defaults(func=cmd_unlink)

    p_upd_r = sub.add_parser("update-relation", parents=[common], help="Update a relation by ID or table.column selector")
    p_upd_r.add_argument("--id", type=int, default=None, help="Numeric relation ID selector")
    p_upd_r.add_argument("--from", dest="from_field", default="", help="Start column formatted as table.column")
    p_upd_r.add_argument("--to", dest="to_field", default="", help="Target column formatted as table.column")
    p_upd_r.add_argument("--type", default="", help="Relationship type filter")
    uniq_rel_grp = p_upd_r.add_mutually_exclusive_group()
    uniq_rel_grp.add_argument("--to-unique", dest="to_unique", action="store_true", default=None, help="Set to_node_is_unique=true")
    uniq_rel_grp.add_argument("--not-to-unique", dest="to_unique", action="store_false", help="Set to_node_is_unique=false")
    p_upd_r.add_argument("--props", default="", help="Optional JSON object of relation properties")
    p_upd_r.add_argument("--replace-props", action="store_true", help="Replace all existing custom properties instead of merging")
    p_upd_r.set_defaults(func=cmd_update_relation)

    p_add_n = sub.add_parser("add-node", parents=[common], help="Create a field node (table.column)")
    p_add_n.add_argument("--field", required=True, help="Column formatted as table.column")
    p_add_n.add_argument("--unique", action="store_true", help="Mark column as unique / primary key")
    p_add_n.add_argument("--degree", type=int, default=1, help="Required incoming degree (>= 1)")
    p_add_n.add_argument("--type", dest="col_type", default="", help="Optional column data type")
    p_add_n.add_argument("--comment", default="", help="Optional column comment")
    p_add_n.add_argument("--props", default="", help="Optional JSON object of custom node properties")
    p_add_n.set_defaults(func=cmd_add_node)

    p_upd_n = sub.add_parser("update-node", parents=[common], help="Update an existing field node by table.column or numeric ID")
    p_upd_n.add_argument("--field", default="", help="Column selector formatted as table.column")
    p_upd_n.add_argument("--id", type=int, default=None, help="Numeric node ID selector")
    p_upd_n.add_argument("--label", default="", help="Optional new table label")
    p_upd_n.add_argument("--name", default="", help="Optional new column name")
    p_upd_n.add_argument("--degree", type=int, default=0, help="Optional new required incoming degree (>= 1)")
    uniq_grp = p_upd_n.add_mutually_exclusive_group()
    uniq_grp.add_argument("--unique", dest="unique", action="store_true", default=None, help="Set unique=true")
    uniq_grp.add_argument("--not-unique", dest="unique", action="store_false", help="Set unique=false")
    p_upd_n.add_argument("--type", dest="col_type", default=None, help="Optional column data type")
    p_upd_n.add_argument("--comment", default=None, help="Optional column comment")
    p_upd_n.add_argument("--props", default="", help="Optional JSON object of custom node properties")
    p_upd_n.add_argument("--replace-props", action="store_true", help="Replace all existing custom properties instead of merging")
    p_upd_n.set_defaults(func=cmd_update_node)

    p_del_n = sub.add_parser("delete-node", parents=[common], help="Delete field node(s) by table.column, table label, or numeric ID")
    p_del_n.add_argument("--field", default="", help="Column formatted as table.column")
    p_del_n.add_argument("--table", default="", help="Delete all field nodes belonging to this table label")
    p_del_n.add_argument("--id", type=int, default=None, help="Numeric node ID")
    p_del_n.set_defaults(func=cmd_delete_node)

    return parser


def main():
    parser = build_parser()
    args = parser.parse_args()
    if getattr(args, "sub_url", None):
        args.url = args.sub_url
    try:
        args.func(args)
    except Exception as exc:
        print(f"error: {exc}", file=sys.stderr)
        sys.exit(1)


if __name__ == "__main__":
    main()
