# songKey MCP & HTTP Reference

songKey exposes native **MCP (spec `2025-03-26`)** over both **Streamable HTTP** (`POST /mcp`) and **Stdio** (`songkey --mcp`), alongside its REST API (`http://localhost:8090`).

---

## MCP Tools (10)

| Tool | Safety Hint | Key Inputs | Description |
|---|---|---|---|
| `songkey_get_graph` | Read-only | `label`, `summary_only` | Fetch full graph or compact table/column/cross-edge summary |
| `songkey_query_path` | Read-only | `start_fields`, `end_fields`, `start_node`, `end_node`, `min`, `max`, `is_direct`, `join_type`, `dialect`, `limit` | Degree-validated shortest paths + combined & per-path SQL |
| `songkey_generate_sql` | Read-only | Same selectors or `nodes`/`relations`, `join_type`, `dialect` | Synthesize `mysql`, `postgres`, or `ansi` JOIN SQL |
| `songkey_impact_analysis` | Read-only | `field` (`table.column`) or `node_id`, `direction`, `max_depth`, `include_same_table` | Downstream/upstream/bidirectional dependency trace |
| `songkey_import_ddl` | Idempotent | `ddl`, `import_foreign_keys`, `link_table_fields`, `infer_relations`, `clear_existing` | Offline parse `CREATE TABLE` (incl. `LIKE`), `DROP TABLE [IF EXISTS]`, `DROP INDEX [IF EXISTS]`, `ALTER INDEX ... RENAME TO`, `TRUNCATE [TABLE]` and `CREATE TABLE ... PARTITION OF` (skipped as no-op), `ALTER TABLE ADD / MODIFY / CHANGE / RENAME [AS / INDEX / KEY / CONSTRAINT / COLUMN] / DROP [COLUMN / PRIMARY KEY / FOREIGN KEY / CONSTRAINT / INDEX]`, `GENERATED ... AS (...)` / shorthand `AS (...)` generated columns, `RENAME TABLE`, `CREATE [UNIQUE / FULLTEXT / SPATIAL] INDEX`, `COMMENT ON COLUMN`, and SQLite `AUTOINCREMENT` (optional `clear_existing` after parse succeeds) |
| `songkey_sync_rds` | Idempotent | `database`, `tables`, `import_foreign_keys`, `link_table_fields`, `infer_relations`, `clear_existing` | Sync MySQL/RDS metadata into graph store (prunes dropped columns & dropped declared FKs on re-sync while preserving custom metadata; optional `clear_existing`) |
| `songkey_inspect_rds` | Read-only | `database`, `tables` | List tables & inspect column metadata in active RDS DB |
| `songkey_manage_node` | Mutating | `action` (`create`/`match`/`update`/`delete`), `id`, `field`, `label`, `name`, `unique`, `degree`, `properties`, `replace_properties` | Manage column vertices cleanly (enforcing `(label, name)` uniqueness; supports full property replacement on update) |
| `songkey_manage_relation` | Mutating | `action` (`create`/`match`/`update`/`delete`), `id`, `ids`, `from_node_id`/`from_field`, `to_node_id`/`to_field`, `type`, `to_node_is_unique`, `bidirectional`, `properties`, `replace_properties` | Manage directed edges by node ID or `table.column` selector (supports bidirectional create/delete, selector-based update & full property replacement) |
| `songkey_graph_snapshot` | Idempotent | `action` (`export`/`import`/`clear`), `mode` (`merge`/`replace`), `snapshot` | Export, idempotently merge/atomically replace via `GraphSnapshot`, or clear the entire graph |

## MCP Resources (3 + 1 Template)

| URI | MIME Type | Purpose |
|---|---|---|
| `songkey://graph/summary` | `application/json` | Compact schema map: table counts, columns (`unique`, `degree`, `type`), and cross-table relations |
| `songkey://graph/snapshot` | `application/json` | Complete portable `GraphSnapshot` JSON |
| `songkey://health` | `application/json` | Storage mode (`memory`/`neo4j`), connectivity status, active RDS DB, and uptime |
| `songkey://graph/table/{label}` | `application/json` | Resource template returning compact schema summary and FK links for a single table |

## MCP Prompts (3)

| Prompt | Required Args | Optional Args | Purpose |
|---|---|---|---|
| `join_tables_sql` | `start_fields`, `end_fields` | `dialect`, `join_type` | Guided JOIN path discovery & composite-degree satisfaction |
| `analyze_column_change` | `field` | `direction`, `max_depth` | Guided schema impact check before column changes |
| `model_schema_from_ddl` | `ddl` | `infer_relations`, `clear_existing` | Guided DDL ingestion + graph verification |

---

## Client Configuration Examples

### Option A: Streamable HTTP (Recommended when songKey runs as a service / Docker container)

Start songKey HTTP server (default port `8888`, Docker Compose maps `8090:8888`):

```json
{
  "mcpServers": {
    "songkey": {
      "url": "http://127.0.0.1:8090/mcp"
    }
  }
}
```

### Option B: Local Stdio Transport (Antigravity / Claude Code / Cursor / Codex / Windsurf)

Using a compiled binary:

```json
{
  "mcpServers": {
    "songkey": {
      "command": "/path/to/songkey",
      "args": ["--mcp"],
      "env": {
        "SONGKEY_STORAGE_MODE": "memory"
      }
    }
  }
}
```

Using Docker image directly in Stdio mode (`--mcp` logs to `stderr`, JSON-RPC on `stdout`):

```json
{
  "mcpServers": {
    "songkey": {
      "command": "docker",
      "args": ["run", "-i", "--rm", "-e", "SONGKEY_STORAGE_MODE=memory", "songkey:local", "--mcp"]
    }
  }
}
```
