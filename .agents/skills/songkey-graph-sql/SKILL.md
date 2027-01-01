---
name: songkey-graph-sql
description: >-
  Use this skill when the user wants to inspect database table relationships,
  find multi-hop foreign-key JOIN paths, synthesize SQL queries (MySQL,
  PostgreSQL, ANSI), analyze upstream/downstream column change impact, or import
  SQL DDL / MySQL schemas into songKey.
---

# songKey Graph Foreign Key & SQL Skill

Use songKey as an application-layer schema graph engine instead of guessing JOIN keys or foreign-key dependencies from memory.

## Connection Priority

1. **Prefer MCP Tools (`songkey_*`)** whenever the `songkey` MCP server is connected (via Streamable HTTP `POST /mcp` or local Stdio `songkey --mcp`).
2. **CLI Fallback**: If MCP tools are unavailable in the current harness, call [scripts/songkey_cli.py](./scripts/songkey_cli.py) against a running songKey HTTP server (`SONGKEY_URL`, default `http://127.0.0.1:8090`).

---

## Core Workflows

### 1. Discover & Ingest Schema
- **Inspect existing graph first**: Call `songkey_get_graph` with `{"summary_only": true}` (or read resource `songkey://graph/summary`; CLI: `python3 scripts/songkey_cli.py graph --summary`) to see loaded tables, columns, `unique` keys, `degree >= 2` requirements, and cross-table links.
- **Offline SQL DDL**: Call `songkey_import_ddl` (`import-ddl --file schema.sql [--infer] [--replace]`) to parse `CREATE TABLE`, `DROP TABLE [IF EXISTS]`, inline `REFERENCES`, `ALTER TABLE ... ADD / MODIFY / CHANGE / RENAME / DROP [COLUMN / FOREIGN KEY / CONSTRAINT]`, `RENAME TABLE`, `CREATE [UNIQUE] INDEX`, `COMMENT ON COLUMN`, and composite-PK degrees idempotently (pass `clear_existing: true` / `--replace` to clear existing graph after DDL parses cleanly).
- **Live MySQL / RDS**: Call `songkey_inspect_rds` (CLI: `inspect-rds [--database ...] [--tables ...]`) first, then `songkey_sync_rds` (`sync-rds [--tables ...] [--infer] [--replace]`).

### 2. Compute JOIN Paths & Executable SQL
1. Choose exact `table.column` names for `start_fields` and `end_fields`.
2. Call `songkey_query_path` (or `songkey_generate_sql`; CLI: `query-path` or `generate-sql [--sql-only]`) with `dialect` (`"mysql"`, `"postgres"`, `"ansi"`), `join_type` (`"LEFT"` or `"INNER"`), and hop bounds (`max`: `6`–`10`).
3. **Handling composite in-degree (`degree > 1`) failures**:
   - If `paths` is empty and the target or intermediate column requires `degree >= 2` (for example a composite primary key table such as `user_roles`), inspect incoming cross-table edges via `songkey_get_graph` (`summary_only: true`).
   - Supply **all** required upstream columns together in `start_fields` (e.g., `["users.id", "roles.id"]`) and re-run `songkey_query_path`.

### 3. Pre-Migration Column Impact Analysis
- Before renaming, typing, or dropping a column, call `songkey_impact_analysis` (`impact <table.column> --direction both --max-depth 4`).
- Review `impacted_tables` and `by_depth` hops to identify downstream foreign keys, dependent queries, and upstream sources.

### 4. Custom Logical Links & Snapshots
- Use `songkey_manage_node` and `songkey_manage_relation` (with `from_field` / `to_field` and `bidirectional: true`), or `scripts/songkey_cli.py` (`add-node`, `update-node`, `delete-node [--field ... | --table ... | --id ...]`, `link --from <table>.<col> --to <table>.<col> [--bidirectional] [--to-unique|--not-to-unique]`, `update-relation`, `unlink`), to model undocumented application-level joins without adding database foreign keys.
- Use `songkey_graph_snapshot` (`action: "export"` / `"import"` / `"clear"`, with optional `mode: "replace"` on import), `scripts/songkey_cli.py export`, `scripts/songkey_cli.py import-graph --file snapshot.json [--replace]`, or `scripts/songkey_cli.py clear-graph` to back up, replace, clear, or transfer graph state across environments.

---

## Reference & Verification

- Detailed parameter schemas for all 10 MCP tools, 3 resources + 1 template (`songkey://graph/table/{label}`), 3 prompts, and client config examples: [references/api-and-mcp.md](./references/api-and-mcp.md)
- Always verify server readiness first (`songkey://health` or `python3 scripts/songkey_cli.py health`) and confirm every generated SQL table/column appears in the returned `paths` or `sql.tables`.
