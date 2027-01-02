package services

import (
	"context"
	"os"
	"path/filepath"
	"songKey/dao/memory"
	"songKey/domain"
	"strings"
	"testing"
)

func TestParseAndImportRealInitSQL(t *testing.T) {
	initSQLPath := filepath.Join("..", "..", "docker", "mysql", "init.sql")
	raw, err := os.ReadFile(initSQLPath)
	if err != nil {
		t.Fatalf("read init.sql (%s): %v", initSQLPath, err)
	}

	store := memory.NewEmptyMemoryStore()
	ctx := context.Background()

	res, err := ImportDDLWithStore(ctx, store, &domain.ImportDDLRequest{
		DDL: string(raw),
	})
	if err != nil {
		t.Fatalf("ImportDDLWithStore failed: %v", err)
	}
	if len(res.SyncedTables) != 7 {
		t.Fatalf("expected 7 synced tables from init.sql, got %d (%v)", len(res.SyncedTables), res.SyncedTables)
	}

	// Verify composite PK inference on user_roles.granted_at
	grantedID := findDemoNodeID(t, store, "user_roles", "granted_at")
	grantedMatch, _ := store.MatchNode(ctx, &domain.Node{Id: grantedID})
	if len(grantedMatch.Nodes) == 0 || grantedMatch.Nodes[0].Degree != 2 {
		t.Fatalf("expected user_roles.granted_at Degree=2 from DDL composite PK, got %+v", grantedMatch.Nodes)
	}

	// Single start must NOT reach user_roles.granted_at
	failRes, err := QueryPathWithStore(ctx, store, &domain.RelationQuery{
		StartFields: []string{"users.id"},
		EndFields:   []string{"user_roles.granted_at"},
		Max:         6,
	})
	if err != nil {
		t.Fatalf("QueryPathWithStore failed: %v", err)
	}
	if len(failRes.Paths) != 0 {
		t.Fatalf("expected 0 paths for single start users.id -> user_roles.granted_at, got %d", len(failRes.Paths))
	}

	// Dual starts must satisfy degree=2
	okRes, err := QueryPathWithStore(ctx, store, &domain.RelationQuery{
		StartFields: []string{"users.id", "roles.id"},
		EndFields:   []string{"user_roles.granted_at"},
		Max:         6,
	})
	if err != nil {
		t.Fatalf("QueryPathWithStore failed: %v", err)
	}
	if len(okRes.Paths) != 2 {
		t.Fatalf("expected 2 paths for dual starts, got %d", len(okRes.Paths))
	}
}

func TestParseMySQLDDLEdgeCasesAndInference(t *testing.T) {
	ddl := `
-- line comment with ; and (
# hash comment
/* block comment CREATE TABLE fake (id INT); */
CREATE TABLE IF NOT EXISTS ` + "`mydb`" + `.` + "`accounts`" + ` (
  id BIGINT PRIMARY KEY AUTO_INCREMENT COMMENT '主键(含括号), 逗号',
  email VARCHAR(128) NOT NULL UNIQUE DEFAULT 'a,b',
  balance DECIMAL(10, 2) NOT NULL DEFAULT 0.00
);

CREATE TABLE invoices (
  id BIGINT PRIMARY KEY,
  account_id BIGINT NOT NULL COMMENT '关联账户',
  amount DECIMAL(12,2) NOT NULL
);
`
	store := memory.NewEmptyMemoryStore()
	ctx := context.Background()

	res, err := ImportDDLWithStore(ctx, store, &domain.ImportDDLRequest{
		DDL:            ddl,
		InferRelations: true,
	})
	if err != nil {
		t.Fatalf("ImportDDLWithStore failed: %v", err)
	}
	if len(res.SyncedTables) != 2 {
		t.Fatalf("expected 2 tables, got %d", len(res.SyncedTables))
	}

	// Verify account_id -> accounts.id inferred FK works in QueryPath
	qRes, err := QueryPathWithStore(ctx, store, &domain.RelationQuery{
		StartFields: []string{"accounts.email"},
		EndFields:   []string{"invoices.amount"},
		Max:         6,
	})
	if err != nil {
		t.Fatalf("QueryPathWithStore failed: %v", err)
	}
	if len(qRes.Paths) == 0 {
		t.Fatalf("expected inferred FK path accounts.email -> invoices.amount")
	}

	// Invalid / empty DDL returns clear error
	if _, err := ImportDDLWithStore(ctx, store, &domain.ImportDDLRequest{DDL: "SELECT 1;"}); err == nil {
		t.Fatalf("expected error when DDL has no CREATE TABLE")
	}
	if _, err := ImportDDLWithStore(ctx, store, &domain.ImportDDLRequest{DDL: "   "}); err == nil {
		t.Fatalf("expected error when DDL is empty")
	}
}

func TestSQLDialectsPostgresAndANSI(t *testing.T) {
	store := memory.NewMemoryStore()
	ctx := context.Background()

	pgRes, err := QueryPathWithStore(ctx, store, &domain.RelationQuery{
		StartFields: []string{"users.id", "roles.id"},
		EndFields:   []string{"user_roles.granted_at"},
		Max:         6,
		JoinType:    "INNER",
		Dialect:     "postgres",
	})
	if err != nil {
		t.Fatalf("postgres query failed: %v", err)
	}
	if pgRes.SQL == nil || pgRes.SQL.Dialect != "postgres" {
		t.Fatalf("expected dialect postgres, got %+v", pgRes.SQL)
	}
	pgSQL := pgRes.SQL.SQL
	if !strings.Contains(pgSQL, `"users" AS "t0"`) ||
		!strings.Contains(pgSQL, `INNER JOIN "user_roles" AS "t1"`) ||
		!strings.Contains(pgSQL, `"t0"."id" = $1`) ||
		!strings.Contains(pgSQL, `"t2"."id" = $2`) {
		t.Fatalf("unexpected PostgreSQL output:\n%s", pgSQL)
	}
	if strings.Contains(pgSQL, "`") {
		t.Fatalf("PostgreSQL output must not contain backticks:\n%s", pgSQL)
	}

	ansiRes, err := QueryPathWithStore(ctx, store, &domain.RelationQuery{
		StartFields: []string{"users.id"},
		EndFields:   []string{"orders.order_no"},
		Max:         6,
		Dialect:     "ansi",
	})
	if err != nil {
		t.Fatalf("ansi query failed: %v", err)
	}
	ansiSQL := ansiRes.SQL.SQL
	if ansiRes.SQL.Dialect != "ansi" || !strings.Contains(ansiSQL, `"users" AS "t0"`) || !strings.Contains(ansiSQL, `"t0"."id" = ?`) {
		t.Fatalf("unexpected ANSI SQL output:\n%s", ansiSQL)
	}
}

func TestImpactAnalysisDownstreamUpstreamAndBoth(t *testing.T) {
	store := memory.NewMemoryStore()
	ctx := context.Background()

	down, err := AnalyzeImpactWithStore(ctx, store, &domain.ImpactAnalysisRequest{
		Field:     "users.id",
		Direction: "downstream",
		MaxDepth:  3,
	})
	if err != nil {
		t.Fatalf("downstream impact analysis failed: %v", err)
	}
	if down.Origin.Label != "users" || down.Origin.DisplayName() != "id" {
		t.Fatalf("unexpected origin: %+v", down.Origin)
	}
	if len(down.ByDepth) == 0 || len(down.ImpactedTables) < 2 {
		t.Fatalf("expected multi-table downstream impact, got tables=%v byDepth=%d", down.ImpactedTables, len(down.ByDepth))
	}
	hasOrders := false
	for _, tbl := range down.ImpactedTables {
		if tbl == "orders" {
			hasOrders = true
			break
		}
	}
	if !hasOrders {
		t.Fatalf("expected orders in impacted tables of users.id, got %v", down.ImpactedTables)
	}

	up, err := AnalyzeImpactWithStore(ctx, store, &domain.ImpactAnalysisRequest{
		Field:     "categories.name",
		Direction: "upstream",
		MaxDepth:  4,
	})
	if err != nil {
		t.Fatalf("upstream impact analysis failed: %v", err)
	}
	if len(up.Nodes) <= 1 || len(up.Relations) == 0 {
		t.Fatalf("expected upstream ancestors for categories.name, got nodes=%d rels=%d", len(up.Nodes), len(up.Relations))
	}

	both, err := AnalyzeImpactWithStore(ctx, store, &domain.ImpactAnalysisRequest{
		Field:     "orders.id",
		Direction: "both",
		MaxDepth:  2,
	})
	if err != nil {
		t.Fatalf("both impact analysis failed: %v", err)
	}
	if len(both.Nodes) <= 2 {
		t.Fatalf("expected bidirectional impact nodes around orders.id, got %d", len(both.Nodes))
	}

	if _, err := AnalyzeImpactWithStore(ctx, store, &domain.ImpactAnalysisRequest{
		Field:     "users.id",
		Direction: "sideways",
	}); err == nil {
		t.Fatalf("expected error on invalid impact direction")
	}
}

func TestDDLInlineReferencesAlterTableAndPostgresDialect(t *testing.T) {
	ddl := `
CREATE TABLE "public"."orgs" (
  id SERIAL PRIMARY KEY,
  org_code CHARACTER VARYING(64) NOT NULL UNIQUE DEFAULT 'can''t',
  note TEXT CHECK (char_length(org_code) > 0)
);

CREATE TABLE "public"."members" (
  id BIGSERIAL PRIMARY KEY,
  org_id BIGINT NOT NULL REFERENCES orgs(id),
  mentor_org_id BIGINT CONSTRAINT fk_mentor_org REFERENCES "public"."orgs" ("id"),
  extra_ref BIGINT NOT NULL DEFAULT (1 + 2),
  nickname VARCHAR(64) CHARACTER SET utf8mb4
);

ALTER TABLE ONLY "public"."members"
  ADD CONSTRAINT "fk_members_extra" FOREIGN KEY (extra_ref) REFERENCES orgs(id);
`
	store := memory.NewEmptyMemoryStore()
	ctx := context.Background()

	res, err := ImportDDLWithStore(ctx, store, &domain.ImportDDLRequest{
		DDL: ddl,
	})
	if err != nil {
		t.Fatalf("ImportDDLWithStore failed: %v", err)
	}
	if len(res.SyncedTables) != 2 {
		t.Fatalf("expected 2 tables, got %d (%v)", len(res.SyncedTables), res.SyncedTables)
	}

	// Verify CHARACTER VARYING(64) and CHARACTER SET stripping
	orgCodeID := findDemoNodeID(t, store, "orgs", "org_code")
	orgCodeNode, _ := store.MatchNode(ctx, &domain.Node{Id: orgCodeID})
	if got := orgCodeNode.Nodes[0].Properties["type"]; got != "character varying(64)" {
		t.Fatalf("expected type character varying(64), got %q", got)
	}
	nickID := findDemoNodeID(t, store, "members", "nickname")
	nickNode, _ := store.MatchNode(ctx, &domain.Node{Id: nickID})
	if got := nickNode.Nodes[0].Properties["type"]; got != "varchar(64)" {
		t.Fatalf("expected type varchar(64), got %q", got)
	}

	// Verify inline REFERENCES (with & without space) + ALTER TABLE FKs all exist
	relsRes, err := store.MatchRelation(ctx, &domain.Relation{Id: -1, Type: "FK"})
	if err != nil {
		t.Fatalf("MatchRelation failed: %v", err)
	}
	if len(relsRes.Relations) != 6 {
		t.Fatalf("expected 6 bidirectional FK relations (3 constraints), got %d", len(relsRes.Relations))
	}

	// Verify path traversal via ALTER TABLE FK works
	extraID := findDemoNodeID(t, store, "members", "extra_ref")
	pathRes, err := QueryPathWithStore(ctx, store, &domain.RelationQuery{
		StartNode: []int64{extraID},
		EndNode:   []int64{orgCodeID},
		Max:       4,
	})
	if err != nil {
		t.Fatalf("QueryPathWithStore failed: %v", err)
	}
	if len(pathRes.Paths) == 0 {
		t.Fatalf("expected reachable path from members.extra_ref to orgs.org_code via ALTER TABLE FK")
	}

	// Verify standalone ALTER TABLE ADD FOREIGN KEY on already-imported tables works
	if _, err := ImportDDLWithStore(ctx, store, &domain.ImportDDLRequest{
		DDL: `ALTER TABLE orgs ADD FOREIGN KEY (id) REFERENCES members (id);`,
	}); err != nil {
		t.Fatalf("standalone ALTER TABLE DDL import failed: %v", err)
	}

	// Verify unquoteIdent handles doubled quotes cleanly
	if got := unquoteIdent(`"a""b"`); got != `a"b` {
		t.Fatalf("expected unquoteIdent doubled double-quote -> a\"b, got %q", got)
	}
	if got := unquoteIdent("`a``b`"); got != "a`b" {
		t.Fatalf("expected unquoteIdent doubled backtick -> a`b, got %q", got)
	}
}

func TestPgDumpAlterTableAndCreateIndexParsing(t *testing.T) {
	ddl := `
CREATE TABLE public.accounts (
    account_id bigint NOT NULL,
    email character varying(128) NOT NULL,
    tenant_id bigint NOT NULL,
    code character varying(32)
);
ALTER TABLE ONLY public.accounts ADD CONSTRAINT accounts_pkey PRIMARY KEY (account_id);
ALTER TABLE ONLY public.accounts ADD CONSTRAINT accounts_code_key UNIQUE (code);
CREATE UNIQUE INDEX accounts_email_key ON public.accounts USING btree (email);
CREATE INDEX accounts_tenant_idx ON public.accounts USING btree (tenant_id);
`
	tables, _, err := ParseMySQLDDL(ddl)
	if err != nil {
		t.Fatalf("ParseMySQLDDL failed: %v", err)
	}
	if len(tables) != 1 || tables[0].Table != "accounts" {
		t.Fatalf("unexpected tables: %+v", tables)
	}
	fieldByName := make(map[string]domain.FieldInfo)
	for _, f := range tables[0].Fields {
		fieldByName[f.Field] = f
	}
	if fieldByName["account_id"].Key != "PRI" || fieldByName["account_id"].Null != "NO" {
		t.Fatalf("expected account_id PRI NOT NULL, got %+v", fieldByName["account_id"])
	}
	if fieldByName["email"].Key != "UNI" {
		t.Fatalf("expected email UNI from CREATE UNIQUE INDEX, got %+v", fieldByName["email"])
	}
	if fieldByName["code"].Key != "UNI" {
		t.Fatalf("expected code UNI from ALTER TABLE ADD CONSTRAINT UNIQUE, got %+v", fieldByName["code"])
	}
	if fieldByName["tenant_id"].Key != "MUL" {
		t.Fatalf("expected tenant_id MUL from CREATE INDEX, got %+v", fieldByName["tenant_id"])
	}

	store := memory.NewEmptyMemoryStore()
	ctx := context.Background()
	if _, err := ImportDDLWithStore(ctx, store, &domain.ImportDDLRequest{DDL: ddl}); err != nil {
		t.Fatalf("ImportDDLWithStore failed: %v", err)
	}
	acctID := findDemoNodeID(t, store, "accounts", "account_id")
	acctRes, _ := store.MatchNode(ctx, &domain.Node{Id: acctID})
	if len(acctRes.Nodes) != 1 || !acctRes.Nodes[0].IsUnique {
		t.Fatalf("expected accounts.account_id unique=true after import, got %+v", acctRes.Nodes)
	}
	emailID := findDemoNodeID(t, store, "accounts", "email")
	emailRes, _ := store.MatchNode(ctx, &domain.Node{Id: emailID})
	if len(emailRes.Nodes) != 1 || !emailRes.Nodes[0].IsUnique {
		t.Fatalf("expected accounts.email unique=true after import, got %+v", emailRes.Nodes)
	}
	codeID := findDemoNodeID(t, store, "accounts", "code")
	codeRes, _ := store.MatchNode(ctx, &domain.Node{Id: codeID})
	if len(codeRes.Nodes) != 1 || !codeRes.Nodes[0].IsUnique {
		t.Fatalf("expected accounts.code unique=true after import, got %+v", codeRes.Nodes)
	}
	tenantID := findDemoNodeID(t, store, "accounts", "tenant_id")
	tenantRes, _ := store.MatchNode(ctx, &domain.Node{Id: tenantID})
	if len(tenantRes.Nodes) != 1 || tenantRes.Nodes[0].IsUnique {
		t.Fatalf("expected accounts.tenant_id unique=false after import, got %+v", tenantRes.Nodes)
	}
}

func TestIncrementalInferRelationsAcrossDDLBatches(t *testing.T) {
	store := memory.NewEmptyMemoryStore()
	ctx := context.Background()

	if _, err := ImportDDLWithStore(ctx, store, &domain.ImportDDLRequest{
		DDL: `CREATE TABLE accounts (account_id BIGINT PRIMARY KEY, name VARCHAR(64));`,
	}); err != nil {
		t.Fatalf("batch 1 import failed: %v", err)
	}

	res2, err := ImportDDLWithStore(ctx, store, &domain.ImportDDLRequest{
		DDL:            `CREATE TABLE invoices (id BIGINT PRIMARY KEY, account_id BIGINT, amount INT);`,
		InferRelations: true,
	})
	if err != nil {
		t.Fatalf("batch 2 incremental import failed: %v", err)
	}

	inferredFound := false
	for _, r := range res2.Relations {
		if r.Type == "INFERRED_FK" {
			inferredFound = true
			break
		}
	}
	if !inferredFound {
		t.Fatalf("expected INFERRED_FK linking invoices.account_id to existing accounts.account_id, got %+v", res2.Relations)
	}

	invID := findDemoNodeID(t, store, "invoices", "id")
	acctName := findDemoNodeID(t, store, "accounts", "name")
	paths, err := QueryPathWithStore(ctx, store, &domain.RelationQuery{
		StartNode: []int64{invID},
		EndNode:   []int64{acctName},
		Max:       5,
	})
	if err != nil {
		t.Fatalf("QueryPathWithStore failed: %v", err)
	}
	if len(paths.Paths) == 0 {
		t.Fatalf("expected multi-hop path from invoices.id to accounts.name via incremental INFERRED_FK")
	}
}

func TestImportGraphEmptyDisplayNameNegativeID(t *testing.T) {
	store := memory.NewEmptyMemoryStore()
	ctx := context.Background()

	res, err := ImportGraphWithStore(ctx, store, &domain.GraphSnapshot{
		Nodes: []domain.Node{
			{Id: -1, Label: "logs", Name: "", IsUnique: false},
			{Id: -1, Label: "logs", Name: "", IsUnique: false},
		},
	})
	if err != nil {
		t.Fatalf("ImportGraphWithStore failed on negative id with empty name: %v", err)
	}
	if len(res.Nodes) != 2 {
		t.Fatalf("expected 2 imported nodes with distinct fallback names, got %d", len(res.Nodes))
	}
}

func TestAnalyzeImpactNegativeNodeIDReturnsError(t *testing.T) {
	store := memory.NewMemoryStore()
	ctx := context.Background()
	negID := int64(-1)
	if _, err := AnalyzeImpactWithStore(ctx, store, &domain.ImpactAnalysisRequest{
		NodeID: &negID,
	}); err == nil || !strings.Contains(err.Error(), "node_id must be >= 0") {
		t.Fatalf("expected node_id >= 0 error, got %v", err)
	}
}

func TestPgDumpDollarQuotingUnloggedCommentAndImplicitRefPK(t *testing.T) {
	ddl := `
CREATE FUNCTION public.fn_noop() RETURNS void LANGUAGE plpgsql AS $fn$
BEGIN
  PERFORM 1; -- semicolon inside dollar quote;
END;
$fn$;
CREATE UNLOGGED TABLE public.parents (
    parent_id bigint PRIMARY KEY,
    note text
);
CREATE TABLE public.children (
    id bigint PRIMARY KEY,
    parent_id bigint REFERENCES public.parents,
    status text,
    tenant_id bigint
);
CREATE UNIQUE INDEX idx_children_active_status ON public.children (status) WHERE tenant_id = 1;
COMMENT ON COLUMN public.parents.note IS E'parent\'s note';
`
	tables, fks, err := ParseMySQLDDL(ddl)
	if err != nil {
		t.Fatalf("ParseMySQLDDL failed: %v", err)
	}
	if len(tables) != 2 {
		t.Fatalf("expected 2 tables (parents, children), got %+v", tables)
	}
	tblFields := make(map[string]map[string]domain.FieldInfo)
	for _, ti := range tables {
		m := make(map[string]domain.FieldInfo, len(ti.Fields))
		for _, f := range ti.Fields {
			m[f.Field] = f
		}
		tblFields[ti.Table] = m
	}
	if got := tblFields["parents"]["note"].Comment; got != "parent's note" {
		t.Fatalf("expected COMMENT ON COLUMN 'parent's note', got %q", got)
	}
	if got := tblFields["children"]["status"].Key; got != "MUL" {
		t.Fatalf("expected partial unique index column status to be MUL (not UNI), got %q", got)
	}
	if len(fks) != 1 || fks[0].ReferencedTableName != "parents" || fks[0].ReferencedColumnName != "parent_id" {
		t.Fatalf("expected implicit REFERENCES parent to resolve to parent_id, got %+v", fks)
	}

	store := memory.NewEmptyMemoryStore()
	if _, err := ImportDDLWithStore(context.Background(), store, &domain.ImportDDLRequest{DDL: ddl}); err != nil {
		t.Fatalf("ImportDDLWithStore failed: %v", err)
	}
	fkRes, err := store.MatchRelation(context.Background(), &domain.Relation{Id: -1, Type: "FK"})
	if err != nil || len(fkRes.Relations) != 2 {
		t.Fatalf("expected 2 bidirectional FK edges, got %+v (err=%v)", fkRes, err)
	}
}

func TestOutOfOrderIncrementalSyncAndInference(t *testing.T) {
	// Case A: DDL out-of-order inference (child imported before parent)
	ddlStore := memory.NewEmptyMemoryStore()
	ctx := context.Background()
	if _, err := ImportDDLWithStore(ctx, ddlStore, &domain.ImportDDLRequest{
		DDL: `CREATE TABLE orders (id BIGINT PRIMARY KEY, customer_id BIGINT);`,
	}); err != nil {
		t.Fatalf("batch 1 failed: %v", err)
	}
	res2, err := ImportDDLWithStore(ctx, ddlStore, &domain.ImportDDLRequest{
		DDL:            `CREATE TABLE customers (customer_id BIGINT PRIMARY KEY, name VARCHAR(64));`,
		InferRelations: true,
	})
	if err != nil {
		t.Fatalf("batch 2 failed: %v", err)
	}
	hasInferred := false
	for _, r := range res2.Relations {
		if r.Type == "INFERRED_FK" {
			hasInferred = true
			break
		}
	}
	if !hasInferred {
		t.Fatalf("expected Pass B to infer FK from existing orders.customer_id to newly added customers.customer_id, got %+v", res2.Relations)
	}

	// Case B: MemoryStore GetForeignKeys includes incoming references
	rdsStore := memory.NewEmptyMemoryStore()
	fks, err := rdsStore.GetForeignKeys(ctx, []string{"users"})
	if err != nil {
		t.Fatalf("GetForeignKeys failed: %v", err)
	}
	hasIncoming := false
	for _, fk := range fks {
		if fk.TableName == "orders" && fk.ReferencedTableName == "users" {
			hasIncoming = true
			break
		}
	}
	if !hasIncoming {
		t.Fatalf("expected incoming FK orders.user_id -> users.id for table filter [users], got %+v", fks)
	}

	// Case C: SyncRDSToGraph out-of-order (orders first, then users) links declared FK
	if _, err := SyncRDSToGraphWithStore(ctx, rdsStore, rdsStore, &domain.SyncRDSRequest{Tables: []string{"orders"}}); err != nil {
		t.Fatalf("sync orders failed: %v", err)
	}
	if _, err := SyncRDSToGraphWithStore(ctx, rdsStore, rdsStore, &domain.SyncRDSRequest{Tables: []string{"users"}}); err != nil {
		t.Fatalf("sync users failed: %v", err)
	}
	fkRes, err := rdsStore.MatchRelation(ctx, &domain.Relation{Id: -1, Type: "FK"})
	if err != nil || len(fkRes.Relations) != 2 {
		t.Fatalf("expected 2 bidirectional FK edges after out-of-order RDS sync, got %+v (err=%v)", fkRes, err)
	}
}

func TestDDLAlterTableAddColumnMigrationAndBannerComments(t *testing.T) {
	// Batch 1: banner comment without trailing space + CREATE TABLE + ALTER TABLE ADD COLUMN ... AFTER ...
	ddl1 := `--====================================
CREATE TABLE users (
  id BIGINT PRIMARY KEY,
  name VARCHAR(64) NOT NULL
);
CREATE TABLE reviewers (
  id BIGINT PRIMARY KEY,
  name VARCHAR(64) NOT NULL
);
CREATE TABLE orders (
  id BIGINT PRIMARY KEY,
  user_id BIGINT NOT NULL REFERENCES users(id)
);
CREATE TABLE user_summary AS SELECT id FROM users WHERE id IN (1, 2);
CREATE TABLE orders_2026 PARTITION OF orders FOR VALUES FROM (1) TO (100);
ALTER TABLE orders ADD COLUMN status TINYINT DEFAULT 1 AFTER user_id;
--trailing comment without space`
	store := memory.NewEmptyMemoryStore()
	ctx := context.Background()
	res1, err := ImportDDLWithStore(ctx, store, &domain.ImportDDLRequest{DDL: ddl1})
	if err != nil {
		t.Fatalf("batch 1 DDL import failed: %v", err)
	}
	if len(res1.SyncedTables) != 3 {
		t.Fatalf("expected 3 tables in batch 1 (CTAS/PARTITION OF skipped), got %v", res1.SyncedTables)
	}
	statusID := findDemoNodeID(t, store, "orders", "status")
	statusRes, _ := store.MatchNode(ctx, &domain.Node{Id: statusID})
	if len(statusRes.Nodes) != 1 || statusRes.Nodes[0].Properties["type"] != "tinyint" {
		t.Fatalf("expected orders.status type tinyint (without AFTER leaking), got %+v", statusRes.Nodes)
	}

	// Batch 2: standalone incremental ALTER TABLE ADD COLUMN referencing existing reviewers.id
	ddl2 := `--migration-2
ALTER TABLE orders ADD COLUMN reviewer_id BIGINT REFERENCES reviewers(id) AFTER status;`
	if _, err := ImportDDLWithStore(ctx, store, &domain.ImportDDLRequest{DDL: ddl2}); err != nil {
		t.Fatalf("batch 2 incremental ALTER TABLE import failed: %v", err)
	}

	// Verify orders.id <-> orders.reviewer_id (SAME_TABLE) and orders.reviewer_id <-> reviewers.id (FK)
	revID := findDemoNodeID(t, store, "orders", "reviewer_id")
	ordersID := findDemoNodeID(t, store, "orders", "id")
	reviewerPK := findDemoNodeID(t, store, "reviewers", "id")
	sameRes, err := store.MatchRelation(ctx, &domain.Relation{
		Id:       -1,
		Type:     "SAME_TABLE",
		FromNode: &domain.Node{Id: ordersID},
		ToNode:   &domain.Node{Id: revID},
	})
	if err != nil || len(sameRes.Relations) != 1 {
		t.Fatalf("expected SAME_TABLE link orders.id -> orders.reviewer_id, got %+v (err=%v)", sameRes, err)
	}
	fkRes, err := store.MatchRelation(ctx, &domain.Relation{
		Id:       -1,
		Type:     "FK",
		FromNode: &domain.Node{Id: revID},
		ToNode:   &domain.Node{Id: reviewerPK},
	})
	if err != nil || len(fkRes.Relations) != 1 {
		t.Fatalf("expected FK link orders.reviewer_id -> reviewers.id, got %+v (err=%v)", fkRes, err)
	}

	// Path from orders.id to reviewers.name should traverse orders.reviewer_id
	pRes, err := QueryPathWithStore(ctx, store, &domain.RelationQuery{
		StartFields: []string{"orders.id"},
		EndFields:   []string{"reviewers.name"},
		Max:         5,
	})
	if err != nil || len(pRes.Paths) == 0 {
		t.Fatalf("expected reachable path from orders.id to reviewers.name (err=%v, paths=%d)", err, len(pRes.Paths))
	}
	if pRes.SQL == nil || !strings.Contains(pRes.SQL.SQL, "reviewer_id") {
		t.Fatalf("expected generated SQL to join via reviewer_id, got %+v", pRes.SQL)
	}
}

func TestDDLUnnamedCompositeFKDollarQuotedDefaultAndIdentity(t *testing.T) {
	ddl := `
CREATE TABLE teams (
  org_id BIGINT NOT NULL,
  team_id BIGINT NOT NULL,
  uid TEXT DEFAULT gen_random_uuid(),
  note TEXT DEFAULT $$hello ) world$$,
  PRIMARY KEY (org_id, team_id)
);
CREATE TABLE audit_logs (
  seq_id BIGINT GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY,
  payload TEXT
);
CREATE TABLE memberships (
  id BIGINT PRIMARY KEY,
  org_id BIGINT NOT NULL,
  team_id BIGINT NOT NULL,
  FOREIGN KEY (org_id, team_id) REFERENCES teams
);
`
	tables, fks, err := ParseMySQLDDL(ddl)
	if err != nil {
		t.Fatalf("ParseMySQLDDL failed: %v", err)
	}
	if len(tables) != 3 {
		t.Fatalf("expected 3 tables, got %d", len(tables))
	}
	fieldsByName := make(map[string]domain.FieldInfo)
	for _, f := range tables[0].Fields {
		fieldsByName[f.Field] = f
	}
	if fieldsByName["uid"].Default != "gen_random_uuid()" {
		t.Fatalf("expected uid default gen_random_uuid(), got %q", fieldsByName["uid"].Default)
	}
	if fieldsByName["note"].Default != "$$hello ) world$$" {
		t.Fatalf("expected note dollar-quoted default preserved, got %q", fieldsByName["note"].Default)
	}
	auditFields := make(map[string]domain.FieldInfo)
	for _, f := range tables[1].Fields {
		auditFields[f.Field] = f
	}
	if auditFields["seq_id"].Extra != "identity" || auditFields["seq_id"].Key != "PRI" {
		t.Fatalf("expected seq_id identity PK, got %+v", auditFields["seq_id"])
	}

	if len(fks) != 2 {
		t.Fatalf("expected 2 composite FK column mappings, got %+v", fks)
	}
	if fks[0].ColumnName != "org_id" || fks[0].ReferencedColumnName != "org_id" ||
		fks[1].ColumnName != "team_id" || fks[1].ReferencedColumnName != "team_id" {
		t.Fatalf("expected unnamed composite FK to map org_id->org_id and team_id->team_id, got %+v", fks)
	}

	// ClearExisting must NOT clear existing graph when DDL fails to parse
	store := memory.NewMemoryStore()
	ctx := context.Background()
	before, _ := store.GetAllGraph(ctx)
	if _, err := ImportDDLWithStore(ctx, store, &domain.ImportDDLRequest{
		DDL:           "SELECT 1;",
		ClearExisting: true,
	}); err == nil {
		t.Fatalf("expected error on invalid DDL with ClearExisting=true")
	}
	afterFail, _ := store.GetAllGraph(ctx)
	if len(afterFail.Nodes) != len(before.Nodes) {
		t.Fatalf("invalid DDL with ClearExisting must preserve existing graph (%d != %d)", len(afterFail.Nodes), len(before.Nodes))
	}

	// Valid DDL with ClearExisting replaces graph cleanly
	res, err := ImportDDLWithStore(ctx, store, &domain.ImportDDLRequest{
		DDL:           ddl,
		ClearExisting: true,
	})
	if err != nil {
		t.Fatalf("valid DDL replace import failed: %v", err)
	}
	if len(res.SyncedTables) != 3 {
		t.Fatalf("expected 3 synced tables after replace DDL import, got %v", res.SyncedTables)
	}
	afterRep, _ := store.GetAllGraph(ctx)
	for _, nd := range afterRep.Nodes {
		if nd.Label == "users" {
			t.Fatalf("expected demo table users cleared by ClearExisting=true")
		}
	}
}

func TestTwoStagePgDumpAlterPKIndexCommentAndRoleQualifiedInference(t *testing.T) {
	store := memory.NewEmptyMemoryStore()
	ctx := context.Background()

	// Stage 1: CREATE TABLE without PK / unique index / comment
	stage1 := `
CREATE TABLE accounts (account_id BIGINT, email VARCHAR(128));
CREATE TABLE role_bindings (account_id BIGINT, role_code VARCHAR(32), granted_at TIMESTAMP);
CREATE TABLE orders (id BIGINT PRIMARY KEY, buyer_account_id BIGINT);
`
	if _, err := ImportDDLWithStore(ctx, store, &domain.ImportDDLRequest{DDL: stage1}); err != nil {
		t.Fatalf("stage 1 import failed: %v", err)
	}

	// Stage 2: standalone ALTER TABLE PK, CREATE UNIQUE INDEX, COMMENT ON COLUMN (no CREATE TABLE, no FK)
	stage2 := `
ALTER TABLE accounts ADD PRIMARY KEY (account_id);
CREATE UNIQUE INDEX uk_accounts_email ON accounts (email);
COMMENT ON COLUMN accounts.email IS 'login email';
ALTER TABLE role_bindings ADD PRIMARY KEY (account_id, role_code);
`
	if _, err := ImportDDLWithStore(ctx, store, &domain.ImportDDLRequest{DDL: stage2}); err != nil {
		t.Fatalf("stage 2 standalone constraint/index/comment import failed: %v", err)
	}

	acctID := findDemoNodeID(t, store, "accounts", "account_id")
	acctNode, _ := store.MatchNode(ctx, &domain.Node{Id: acctID})
	if len(acctNode.Nodes) != 1 || !acctNode.Nodes[0].IsUnique {
		t.Fatalf("expected accounts.account_id upgraded to unique=true, got %+v", acctNode.Nodes)
	}
	emailID := findDemoNodeID(t, store, "accounts", "email")
	emailNode, _ := store.MatchNode(ctx, &domain.Node{Id: emailID})
	if len(emailNode.Nodes) != 1 || !emailNode.Nodes[0].IsUnique || emailNode.Nodes[0].Properties["comment"] != "login email" {
		t.Fatalf("expected accounts.email unique=true and comment='login email', got %+v", emailNode.Nodes)
	}
	grantedID := findDemoNodeID(t, store, "role_bindings", "granted_at")
	grantedNode, _ := store.MatchNode(ctx, &domain.Node{Id: grantedID})
	if len(grantedNode.Nodes) != 1 || grantedNode.Nodes[0].Degree != 2 {
		t.Fatalf("expected role_bindings.granted_at upgraded to degree=2, got %+v", grantedNode.Nodes)
	}

	// Stage 3: role-qualified *_id inference (creator_account_id -> accounts.account_id)
	stage3 := `CREATE TABLE shipments (id BIGINT PRIMARY KEY, creator_account_id BIGINT);`
	if _, err := ImportDDLWithStore(ctx, store, &domain.ImportDDLRequest{
		DDL:            stage3,
		InferRelations: true,
	}); err != nil {
		t.Fatalf("stage 3 import failed: %v", err)
	}
	qRes, err := QueryPathWithStore(ctx, store, &domain.RelationQuery{
		StartFields: []string{"shipments.id"},
		EndFields:   []string{"accounts.email"},
		Max:         6,
	})
	if err != nil {
		t.Fatalf("QueryPathWithStore failed: %v", err)
	}
	if len(qRes.Paths) == 0 {
		t.Fatalf("expected path shipments.id -> accounts.email via role-qualified inferred FK creator_account_id")
	}
	if qRes.SQL == nil || !strings.Contains(qRes.SQL.SQL, "creator_account_id") {
		t.Fatalf("expected SQL joining on creator_account_id, got %+v", qRes.SQL)
	}
}

func TestCompositePKUpgradeBypassCleanupAndAlterModifyChangeType(t *testing.T) {
	store := memory.NewEmptyMemoryStore()
	ctx := context.Background()

	// Stage 1: user_id is UNI and role_id ends in _id -> creates user_id <-> role_id SAME_TABLE edges
	stage1 := `
CREATE TABLE users (id BIGINT PRIMARY KEY);
CREATE TABLE roles (id BIGINT PRIMARY KEY);
CREATE TABLE teams (user_id BIGINT NOT NULL, role_id BIGINT NOT NULL, title VARCHAR(64), PRIMARY KEY (user_id, role_id));
CREATE TABLE memberships (
  user_id BIGINT UNIQUE,
  role_id BIGINT,
  extra_id BIGINT,
  granted_at TIMESTAMP
);
`
	if _, err := ImportDDLWithStore(ctx, store, &domain.ImportDDLRequest{DDL: stage1}); err != nil {
		t.Fatalf("stage 1 import failed: %v", err)
	}

	// Stage 2: upgrade memberships to 2-column composite PK + FKs -> must clean stale user_id <-> role_id bypass edges
	stage2 := `
ALTER TABLE memberships
  ADD PRIMARY KEY (user_id, role_id),
  ADD FOREIGN KEY (user_id) REFERENCES users(id),
  ADD FOREIGN KEY (role_id) REFERENCES roles(id);
`
	if _, err := ImportDDLWithStore(ctx, store, &domain.ImportDDLRequest{DDL: stage2}); err != nil {
		t.Fatalf("stage 2 composite PK upgrade failed: %v", err)
	}
	failRes, err := QueryPathWithStore(ctx, store, &domain.RelationQuery{
		StartFields: []string{"users.id"},
		EndFields:   []string{"memberships.granted_at"},
		Max:         6,
	})
	if err != nil {
		t.Fatalf("single-start query failed: %v", err)
	}
	if len(failRes.Paths) != 0 {
		t.Fatalf("expected 0 paths from single start users.id after stale bypass cleanup, got %d", len(failRes.Paths))
	}
	okRes, err := QueryPathWithStore(ctx, store, &domain.RelationQuery{
		StartFields: []string{"users.id", "roles.id"},
		EndFields:   []string{"memberships.granted_at"},
		Max:         6,
	})
	if err != nil || len(okRes.Paths) != 2 {
		t.Fatalf("expected 2 paths with dual starts after composite PK upgrade, got %+v (err=%v)", okRes, err)
	}

	// Stage 3: upgrade memberships PK from 2 columns to 3 columns -> granted_at degree must upgrade 2 -> 3
	stage3 := `ALTER TABLE memberships ADD PRIMARY KEY (user_id, role_id, extra_id);`
	if _, err := ImportDDLWithStore(ctx, store, &domain.ImportDDLRequest{DDL: stage3}); err != nil {
		t.Fatalf("stage 3 composite PK expansion failed: %v", err)
	}
	grantedID := findDemoNodeID(t, store, "memberships", "granted_at")
	grantedMatch, _ := store.MatchNode(ctx, &domain.Node{Id: grantedID})
	if len(grantedMatch.Nodes) != 1 || grantedMatch.Nodes[0].Degree != 3 {
		t.Fatalf("expected memberships.granted_at upgraded to degree=3, got %+v", grantedMatch.Nodes)
	}

	// Stage 4: two-stage implicit composite FK against existing teams(user_id, role_id) + MODIFY / CHANGE / ALTER COLUMN TYPE
	stage4 := `
CREATE TABLE team_notes (
  id BIGINT PRIMARY KEY,
  user_id BIGINT NOT NULL,
  role_id BIGINT NOT NULL,
  score VARCHAR(16) NOT NULL,
  legacy_txt VARCHAR(32) COMMENT 'old note',
  FOREIGN KEY (user_id, role_id) REFERENCES teams
);
ALTER TABLE team_notes MODIFY COLUMN score BIGINT NOT NULL;
ALTER TABLE team_notes CHANGE COLUMN legacy_txt body TEXT;
ALTER TABLE team_notes ALTER COLUMN score SET DATA TYPE INTEGER USING score::integer;
`
	if _, err := ImportDDLWithStore(ctx, store, &domain.ImportDDLRequest{DDL: stage4}); err != nil {
		t.Fatalf("stage 4 implicit composite FK + MODIFY/CHANGE/ALTER TYPE failed: %v", err)
	}
	teamUserID := findDemoNodeID(t, store, "teams", "user_id")
	teamRoleID := findDemoNodeID(t, store, "teams", "role_id")
	noteUserID := findDemoNodeID(t, store, "team_notes", "user_id")
	noteRoleID := findDemoNodeID(t, store, "team_notes", "role_id")
	fk1, _ := store.MatchRelation(ctx, &domain.Relation{Id: -1, Type: "FK", FromNode: &domain.Node{Id: noteUserID}, ToNode: &domain.Node{Id: teamUserID}})
	fk2, _ := store.MatchRelation(ctx, &domain.Relation{Id: -1, Type: "FK", FromNode: &domain.Node{Id: noteRoleID}, ToNode: &domain.Node{Id: teamRoleID}})
	if len(fk1.Relations) != 1 || len(fk2.Relations) != 1 {
		t.Fatalf("expected two-stage implicit composite FK mapped to teams.user_id & teams.role_id, got fk1=%d fk2=%d", len(fk1.Relations), len(fk2.Relations))
	}
	scoreID := findDemoNodeID(t, store, "team_notes", "score")
	scoreMatch, _ := store.MatchNode(ctx, &domain.Node{Id: scoreID})
	if len(scoreMatch.Nodes) != 1 || scoreMatch.Nodes[0].Properties["type"] != "integer" {
		t.Fatalf("expected team_notes.score type=integer after ALTER COLUMN SET DATA TYPE USING, got %+v", scoreMatch.Nodes)
	}
	bodyID := findDemoNodeID(t, store, "team_notes", "body")
	bodyMatch, _ := store.MatchNode(ctx, &domain.Node{Id: bodyID})
	if len(bodyMatch.Nodes) != 1 || bodyMatch.Nodes[0].Properties["type"] != "text" || bodyMatch.Nodes[0].Properties["comment"] != "old note" {
		t.Fatalf("expected team_notes.body renamed from legacy_txt with type=text and preserved comment, got %+v", bodyMatch.Nodes)
	}
	oldLegacy, _ := store.MatchNode(ctx, &domain.Node{Id: -1, Label: "team_notes", Name: "legacy_txt", Properties: map[string]string{"name": "legacy_txt"}})
	if len(oldLegacy.Nodes) != 0 {
		t.Fatalf("expected legacy_txt replaced by body, got %+v", oldLegacy.Nodes)
	}
}

func TestDDLRenameColumnPreservesFKsRenameTableDropColumnAndAutoincrement(t *testing.T) {
	// 1. Single-batch SQLite AUTOINCREMENT + RENAME COLUMN + DROP COLUMN + RENAME TO
	ddl := `
CREATE TABLE parents (
  id INTEGER AUTOINCREMENT PRIMARY KEY,
  code TEXT,
  obsolete TEXT
);
CREATE TABLE children (
  id INTEGER PRIMARY KEY,
  parent_id INTEGER REFERENCES parents(id)
);
ALTER TABLE parents RENAME COLUMN code TO ext_code;
ALTER TABLE parents DROP COLUMN obsolete;
ALTER TABLE parents RENAME TO org_parents;
`
	tables, fks, err := ParseMySQLDDL(ddl)
	if err != nil {
		t.Fatalf("ParseMySQLDDL failed: %v", err)
	}
	if len(tables) != 2 || tables[0].Table != "org_parents" {
		t.Fatalf("expected renamed table org_parents, got %+v", tables)
	}
	pFields := make(map[string]domain.FieldInfo)
	for _, f := range tables[0].Fields {
		pFields[f.Field] = f
	}
	if pFields["id"].Extra != "auto_increment" || pFields["id"].Key != "PRI" {
		t.Fatalf("expected SQLite AUTOINCREMENT mapped to auto_increment PRI, got %+v", pFields["id"])
	}
	if _, hasOld := pFields["code"]; hasOld {
		t.Fatalf("expected code renamed to ext_code")
	}
	if got := pFields["ext_code"].Type; got != "text" {
		t.Fatalf("expected ext_code to preserve type=text, got %q", got)
	}
	if _, hasDrop := pFields["obsolete"]; hasDrop {
		t.Fatalf("expected obsolete column dropped")
	}
	if len(fks) != 1 || fks[0].ReferencedTableName != "org_parents" || fks[0].ReferencedColumnName != "id" {
		t.Fatalf("expected FK rewritten to org_parents.id, got %+v", fks)
	}

	// 2. Two-stage incremental in-place column rename, drop column, and table rename preserving IDs & FKs
	store := memory.NewEmptyMemoryStore()
	ctx := context.Background()
	if _, err := ImportDDLWithStore(ctx, store, &domain.ImportDDLRequest{
		DDL: `
CREATE TABLE accounts (id BIGINT PRIMARY KEY, email VARCHAR(128) UNIQUE, legacy_col TEXT);
CREATE TABLE invoices (id BIGINT PRIMARY KEY, account_id BIGINT REFERENCES accounts(id));
`,
	}); err != nil {
		t.Fatalf("stage 1 import failed: %v", err)
	}
	origAcctID := findDemoNodeID(t, store, "accounts", "id")
	origEmailID := findDemoNodeID(t, store, "accounts", "email")

	stage2 := `
ALTER TABLE accounts RENAME COLUMN email TO contact_email;
ALTER TABLE accounts DROP COLUMN IF EXISTS legacy_col;
ALTER TABLE accounts RENAME TO customer_accounts;
`
	if _, err := ImportDDLWithStore(ctx, store, &domain.ImportDDLRequest{DDL: stage2}); err != nil {
		t.Fatalf("stage 2 migration failed: %v", err)
	}

	newAcctID := findDemoNodeID(t, store, "customer_accounts", "id")
	newEmailID := findDemoNodeID(t, store, "customer_accounts", "contact_email")
	if newAcctID != origAcctID || newEmailID != origEmailID {
		t.Fatalf("expected in-place renames to preserve node IDs: id %d->%d email %d->%d", origAcctID, newAcctID, origEmailID, newEmailID)
	}
	emailRes, _ := store.MatchNode(ctx, &domain.Node{Id: newEmailID})
	if len(emailRes.Nodes) != 1 || !emailRes.Nodes[0].IsUnique {
		t.Fatalf("expected contact_email to keep unique=true, got %+v", emailRes.Nodes)
	}
	oldDrop, _ := store.MatchNode(ctx, &domain.Node{Id: -1, Label: "customer_accounts", Name: "legacy_col", Properties: map[string]string{"name": "legacy_col"}})
	if len(oldDrop.Nodes) != 0 {
		t.Fatalf("expected legacy_col deleted, got %+v", oldDrop.Nodes)
	}

	qRes, err := QueryPathWithStore(ctx, store, &domain.RelationQuery{
		StartFields: []string{"invoices.id"},
		EndFields:   []string{"customer_accounts.contact_email"},
		Max:         6,
	})
	if err != nil || len(qRes.Paths) == 0 {
		t.Fatalf("expected FK path invoices.id -> customer_accounts.contact_email preserved after rename (err=%v, paths=%d)", err, len(qRes.Paths))
	}

	// 3. Standalone MySQL RENAME TABLE
	if _, err := ImportDDLWithStore(ctx, store, &domain.ImportDDLRequest{
		DDL: `RENAME TABLE customer_accounts TO accounts_v2;`,
	}); err != nil {
		t.Fatalf("standalone RENAME TABLE failed: %v", err)
	}
	v2ID := findDemoNodeID(t, store, "accounts_v2", "id")
	if v2ID != origAcctID {
		t.Fatalf("expected RENAME TABLE to preserve node ID %d, got %d", origAcctID, v2ID)
	}
}

func TestDDLDropTableDropForeignKeyMixedAlterAndDeferredRenameIndex(t *testing.T) {
	// 1. Single-batch: DROP TABLE removes staging, deferred COMMENT/INDEX follow RENAME COLUMN + RENAME TO,
	//    and DROP FOREIGN KEY removes fk_x.
	singleDDL := `
COMMENT ON COLUMN public.items.old_code IS 'item sku';
CREATE UNIQUE INDEX idx_items_code ON public.items (old_code);
CREATE TABLE staging (id BIGINT PRIMARY KEY);
DROP TABLE IF EXISTS staging CASCADE;
CREATE TABLE items (
  id BIGINT PRIMARY KEY,
  old_code VARCHAR(32)
);
CREATE TABLE item_tags (
  id BIGINT PRIMARY KEY,
  item_id BIGINT,
  CONSTRAINT fk_x FOREIGN KEY (item_id) REFERENCES items(id)
);
ALTER TABLE item_tags DROP FOREIGN KEY fk_x;
ALTER TABLE items RENAME COLUMN old_code TO sku;
ALTER TABLE items RENAME TO catalog_items;
`
	tables, fks, err := ParseMySQLDDL(singleDDL)
	if err != nil {
		t.Fatalf("ParseMySQLDDL failed: %v", err)
	}
	if len(fks) != 0 {
		t.Fatalf("expected fk_x dropped in single batch, got %+v", fks)
	}
	var catalogTbl *schemaTableInput
	for i := range tables {
		if tables[i].Table == "staging" {
			t.Fatalf("expected staging table dropped, got %+v", tables)
		}
		if tables[i].Table == "catalog_items" {
			catalogTbl = &tables[i]
		}
	}
	if catalogTbl == nil {
		t.Fatalf("expected catalog_items table, got %+v", tables)
	}
	foundSKU := false
	for _, f := range catalogTbl.Fields {
		if f.Field == "sku" {
			foundSKU = true
			if f.Key != "UNI" || f.Comment != "item sku" {
				t.Fatalf("expected deferred index UNI and comment propagated to catalog_items.sku, got %+v", f)
			}
		}
	}
	if !foundSKU {
		t.Fatalf("expected sku field on catalog_items, got %+v", catalogTbl.Fields)
	}

	// 2. Two-stage incremental: mixed ADD/MODIFY/RENAME ALTER, DROP CONSTRAINT, and DROP TABLE IF EXISTS
	store := memory.NewEmptyMemoryStore()
	ctx := context.Background()
	if _, err := ImportDDLWithStore(ctx, store, &domain.ImportDDLRequest{
		DDL: `
CREATE TABLE users (
  id BIGINT PRIMARY KEY,
  name VARCHAR(32) COMMENT '姓名',
  old_tag VARCHAR(32)
);
CREATE TABLE orders (
  id BIGINT PRIMARY KEY,
  user_id BIGINT,
  CONSTRAINT fk_ord_user FOREIGN KEY (user_id) REFERENCES users(id)
);
CREATE TABLE temp_logs (id BIGINT PRIMARY KEY);
`,
	}); err != nil {
		t.Fatalf("stage 1 import failed: %v", err)
	}
	origOldTagID := findDemoNodeID(t, store, "users", "old_tag")

	stage2 := `
ALTER TABLE users
  ADD COLUMN dept_id BIGINT,
  MODIFY COLUMN name VARCHAR(128),
  RENAME COLUMN old_tag TO tag;
ALTER TABLE orders DROP CONSTRAINT fk_ord_user;
DROP TABLE IF EXISTS temp_logs;
`
	if _, err := ImportDDLWithStore(ctx, store, &domain.ImportDDLRequest{DDL: stage2}); err != nil {
		t.Fatalf("stage 2 import failed: %v", err)
	}
	tagID := findDemoNodeID(t, store, "users", "tag")
	if tagID != origOldTagID {
		t.Fatalf("expected users.tag to keep old_tag node ID %d, got %d", origOldTagID, tagID)
	}
	nameID := findDemoNodeID(t, store, "users", "name")
	nameRes, _ := store.MatchNode(ctx, &domain.Node{Id: nameID})
	if len(nameRes.Nodes) != 1 || nameRes.Nodes[0].Properties["type"] != "varchar(128)" || nameRes.Nodes[0].Properties["comment"] != "姓名" {
		t.Fatalf("expected users.name updated to varchar(128) preserving comment '姓名', got %+v", nameRes.Nodes)
	}
	deptID := findDemoNodeID(t, store, "users", "dept_id")
	userID := findDemoNodeID(t, store, "users", "id")
	stRel, _ := store.MatchRelation(ctx, &domain.Relation{Id: -1, Type: "SAME_TABLE", FromNode: &domain.Node{Id: userID}, ToNode: &domain.Node{Id: deptID}})
	if len(stRel.Relations) != 1 {
		t.Fatalf("expected SAME_TABLE edge from users.id to newly added users.dept_id, got %d", len(stRel.Relations))
	}
	fkLeft, _ := store.MatchRelation(ctx, &domain.Relation{Id: -1, Type: "FK"})
	if len(fkLeft.Relations) != 0 {
		t.Fatalf("expected fk_ord_user bidirectional edges removed, got %+v", fkLeft.Relations)
	}
	tempLeft, _ := store.MatchNode(ctx, &domain.Node{Id: -1, Label: "temp_logs"})
	if len(tempLeft.Nodes) != 0 {
		t.Fatalf("expected temp_logs nodes deleted, got %+v", tempLeft.Nodes)
	}

	// 3. Stage 3: mysqldump-style DROP TABLE IF EXISTS orders; CREATE TABLE orders (...) with ClearExisting: false
	stage3 := `
DROP TABLE IF EXISTS orders;
CREATE TABLE orders (id BIGINT PRIMARY KEY, total DECIMAL(10,2));
`
	if _, err := ImportDDLWithStore(ctx, store, &domain.ImportDDLRequest{DDL: stage3}); err != nil {
		t.Fatalf("stage 3 import failed: %v", err)
	}
	staleOrderUserID, _ := store.MatchNode(ctx, &domain.Node{Id: -1, Label: "orders", Name: "user_id", Properties: map[string]string{"name": "user_id"}})
	if len(staleOrderUserID.Nodes) != 0 {
		t.Fatalf("expected stale orders.user_id removed after DROP+CREATE orders, got %+v", staleOrderUserID.Nodes)
	}
	_ = findDemoNodeID(t, store, "orders", "id")
	_ = findDemoNodeID(t, store, "orders", "total")

	// 4. Standalone idempotent DROP TABLE IF EXISTS on missing table succeeds cleanly
	if _, err := ImportDDLWithStore(ctx, store, &domain.ImportDDLRequest{DDL: `DROP TABLE IF EXISTS does_not_exist;`}); err != nil {
		t.Fatalf("expected standalone DROP TABLE IF EXISTS to succeed, got %v", err)
	}
}

func TestDDLDropPrimaryKeySurrogateUpgradeAndFunctionalIndexFilter(t *testing.T) {
	// 1. Functional index DATE(created_at) must NOT mark a column named `date` as UNI;
	//    prefix length index email(64) MUST still mark `email` as UNI.
	funcDDL := `
CREATE TABLE events (
  id BIGINT PRIMARY KEY,
  date VARCHAR(16),
  created_at DATETIME,
  email VARCHAR(128),
  UNIQUE KEY uk_email_prefix (email(64))
);
CREATE UNIQUE INDEX idx_ev_func ON events (DATE(created_at));
`
	tables, _, err := ParseMySQLDDL(funcDDL)
	if err != nil {
		t.Fatalf("ParseMySQLDDL failed: %v", err)
	}
	if len(tables) != 1 {
		t.Fatalf("expected 1 table, got %+v", tables)
	}
	fMap := make(map[string]domain.FieldInfo)
	for _, f := range tables[0].Fields {
		fMap[f.Field] = f
	}
	if fMap["date"].Key == "UNI" {
		t.Fatalf("expected functional index DATE(created_at) not to mark column `date` UNI, got %+v", fMap["date"])
	}
	if fMap["email"].Key != "UNI" {
		t.Fatalf("expected prefix index email(64) to mark column `email` UNI, got %+v", fMap["email"])
	}

	// 2. Two-stage surrogate-PK migration: composite PK (user_id, role_id) -> single PK (id)
	store := memory.NewEmptyMemoryStore()
	ctx := context.Background()
	stage1 := `
CREATE TABLE users (id BIGINT PRIMARY KEY);
CREATE TABLE roles (id BIGINT PRIMARY KEY);
CREATE TABLE memberships (
  user_id BIGINT NOT NULL,
  role_id BIGINT NOT NULL,
  granted_at DATETIME,
  PRIMARY KEY (user_id, role_id),
  FOREIGN KEY (user_id) REFERENCES users(id),
  FOREIGN KEY (role_id) REFERENCES roles(id)
);
`
	if _, err := ImportDDLWithStore(ctx, store, &domain.ImportDDLRequest{DDL: stage1}); err != nil {
		t.Fatalf("stage 1 import failed: %v", err)
	}
	grantedID := findDemoNodeID(t, store, "memberships", "granted_at")
	grantedPre, _ := store.MatchNode(ctx, &domain.Node{Id: grantedID})
	if len(grantedPre.Nodes) != 1 || grantedPre.Nodes[0].Degree != 2 {
		t.Fatalf("expected memberships.granted_at Degree=2 before DROP PRIMARY KEY, got %+v", grantedPre.Nodes)
	}
	failPre, err := QueryPathWithStore(ctx, store, &domain.RelationQuery{
		StartFields: []string{"users.id"},
		EndFields:   []string{"memberships.granted_at"},
		Max:         6,
	})
	if err != nil || len(failPre.Paths) != 0 {
		t.Fatalf("expected 0 paths before surrogate PK upgrade, got %+v (err=%v)", failPre, err)
	}

	stage2 := `
ALTER TABLE memberships
  ADD COLUMN id BIGINT NOT NULL,
  DROP PRIMARY KEY,
  ADD PRIMARY KEY (id);
`
	if _, err := ImportDDLWithStore(ctx, store, &domain.ImportDDLRequest{DDL: stage2}); err != nil {
		t.Fatalf("stage 2 DROP PRIMARY KEY migration failed: %v", err)
	}
	newID := findDemoNodeID(t, store, "memberships", "id")
	newIDRes, _ := store.MatchNode(ctx, &domain.Node{Id: newID})
	if len(newIDRes.Nodes) != 1 || !newIDRes.Nodes[0].IsUnique || newIDRes.Nodes[0].Properties["key"] != "PRI" {
		t.Fatalf("expected memberships.id unique PRI, got %+v", newIDRes.Nodes)
	}
	for _, oldPKCol := range []string{"user_id", "role_id"} {
		cid := findDemoNodeID(t, store, "memberships", oldPKCol)
		cRes, _ := store.MatchNode(ctx, &domain.Node{Id: cid})
		if len(cRes.Nodes) != 1 || cRes.Nodes[0].Properties["key"] != "" {
			t.Fatalf("expected memberships.%s key cleared, got %+v", oldPKCol, cRes.Nodes)
		}
	}
	grantedPost, _ := store.MatchNode(ctx, &domain.Node{Id: grantedID})
	if len(grantedPost.Nodes) != 1 || grantedPost.Nodes[0].Degree != 1 {
		t.Fatalf("expected memberships.granted_at Degree reset to 1, got %+v", grantedPost.Nodes)
	}
	okPost, err := QueryPathWithStore(ctx, store, &domain.RelationQuery{
		StartFields: []string{"users.id"},
		EndFields:   []string{"memberships.granted_at"},
		Max:         6,
	})
	if err != nil || len(okPost.Paths) == 0 {
		t.Fatalf("expected single-start users.id -> memberships.granted_at to succeed after surrogate PK upgrade, got %+v (err=%v)", okPost, err)
	}
}

func TestDDLCompositeIndexMulArrayTypeAndNamedNotNullConstraint(t *testing.T) {
	ddl := `
CREATE TABLE orgs (id BIGINT PRIMARY KEY);
CREATE TABLE shipments (
  id BIGINT PRIMARY KEY,
  wh_code VARCHAR(16),
  order_code VARCHAR(32),
  tags VARCHAR(64)[] NOT NULL,
  org_id BIGINT CONSTRAINT nn_ship_org NOT NULL REFERENCES orgs(id),
  KEY idx_wh_order (wh_code, order_code)
);
`
	store := memory.NewEmptyMemoryStore()
	ctx := context.Background()
	if _, err := ImportDDLWithStore(ctx, store, &domain.ImportDDLRequest{DDL: ddl}); err != nil {
		t.Fatalf("ImportDDLWithStore failed: %v", err)
	}

	shipID := findDemoNodeID(t, store, "shipments", "id")
	orderCodeID := findDemoNodeID(t, store, "shipments", "order_code")
	orderCodeRes, _ := store.MatchNode(ctx, &domain.Node{Id: orderCodeID})
	if len(orderCodeRes.Nodes) != 1 || orderCodeRes.Nodes[0].Properties["key"] != "MUL" {
		t.Fatalf("expected shipments.order_code key=MUL from composite KEY, got %+v", orderCodeRes.Nodes)
	}
	backRel, _ := store.MatchRelation(ctx, &domain.Relation{
		Id:       -1,
		Type:     "SAME_TABLE",
		FromNode: &domain.Node{Id: orderCodeID},
		ToNode:   &domain.Node{Id: shipID},
	})
	if len(backRel.Relations) != 1 {
		t.Fatalf("expected reverse SAME_TABLE edge shipments.order_code -> shipments.id, got %d", len(backRel.Relations))
	}

	tagsID := findDemoNodeID(t, store, "shipments", "tags")
	tagsRes, _ := store.MatchNode(ctx, &domain.Node{Id: tagsID})
	if len(tagsRes.Nodes) != 1 || tagsRes.Nodes[0].Properties["type"] != "varchar(64)[]" {
		t.Fatalf("expected shipments.tags type=varchar(64)[], got %+v", tagsRes.Nodes)
	}

	orgFKID := findDemoNodeID(t, store, "shipments", "org_id")
	fkRes, _ := store.MatchRelation(ctx, &domain.Relation{
		Id:       -1,
		Type:     "FK",
		FromNode: &domain.Node{Id: orgFKID},
	})
	if len(fkRes.Relations) != 1 || fkRes.Relations[0].Properties["constraint"] != "fk_shipments_org_id" {
		t.Fatalf("expected FK constraint name fk_shipments_org_id (not nn_ship_org), got %+v", fkRes.Relations)
	}
}

func TestDDLPostgresAlterColumnNotNullDefaultAndIdentity(t *testing.T) {
	singleDDL := `
CREATE TABLE accounts (
  id BIGINT,
  email VARCHAR(128),
  status VARCHAR(32) DEFAULT 'new',
  temp_note TEXT NOT NULL
);
ALTER TABLE accounts
  ALTER COLUMN id SET NOT NULL,
  ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY;
ALTER TABLE accounts ALTER COLUMN email SET NOT NULL;
ALTER TABLE accounts ALTER COLUMN status SET DEFAULT 'active';
ALTER TABLE accounts ALTER COLUMN temp_note DROP NOT NULL;
`
	tables, _, err := ParseMySQLDDL(singleDDL)
	if err != nil {
		t.Fatalf("ParseMySQLDDL failed: %v", err)
	}
	if len(tables) != 1 {
		t.Fatalf("expected 1 table, got %+v", tables)
	}
	fm := make(map[string]domain.FieldInfo)
	for _, f := range tables[0].Fields {
		fm[f.Field] = f
	}
	if fm["id"].Null != "NO" || fm["id"].Extra != "identity" {
		t.Fatalf("expected id NOT NULL identity, got %+v", fm["id"])
	}
	if fm["email"].Null != "NO" {
		t.Fatalf("expected email NOT NULL, got %+v", fm["email"])
	}
	if fm["status"].Default != "active" {
		t.Fatalf("expected status default='active', got %+v", fm["status"])
	}
	if fm["temp_note"].Null != "YES" {
		t.Fatalf("expected temp_note nullable, got %+v", fm["temp_note"])
	}

	dropDefTables, _, err := ParseMySQLDDL(singleDDL + "\nALTER TABLE accounts ALTER COLUMN status DROP DEFAULT;")
	if err != nil {
		t.Fatalf("ParseMySQLDDL DROP DEFAULT failed: %v", err)
	}
	for _, f := range dropDefTables[0].Fields {
		if f.Field == "status" && f.Default != "" {
			t.Fatalf("expected status default cleared, got %+v", f)
		}
	}

	// Two-stage standalone ALTER COLUMN SET NOT NULL on existing graph succeeds cleanly
	store := memory.NewEmptyMemoryStore()
	ctx := context.Background()
	if _, err := ImportDDLWithStore(ctx, store, &domain.ImportDDLRequest{
		DDL: `CREATE TABLE accounts (id BIGINT PRIMARY KEY, email VARCHAR(128));`,
	}); err != nil {
		t.Fatalf("stage 1 import failed: %v", err)
	}
	if _, err := ImportDDLWithStore(ctx, store, &domain.ImportDDLRequest{
		DDL: `ALTER TABLE accounts ALTER COLUMN email SET NOT NULL;`,
	}); err != nil {
		t.Fatalf("stage 2 standalone ALTER COLUMN SET NOT NULL failed: %v", err)
	}
}

func TestDDLCreateTableLikeAndDropIndexMigration(t *testing.T) {
	// 1. Single-batch MySQL CREATE TABLE ... LIKE
	singleDDL := `
CREATE TABLE users (id BIGINT PRIMARY KEY, email VARCHAR(128) UNIQUE);
CREATE TABLE users_archive LIKE users;
`
	tables, _, err := ParseMySQLDDL(singleDDL)
	if err != nil {
		t.Fatalf("ParseMySQLDDL LIKE failed: %v", err)
	}
	if len(tables) != 2 || tables[1].Table != "users_archive" {
		t.Fatalf("expected users and users_archive tables, got %+v", tables)
	}
	afm := make(map[string]domain.FieldInfo)
	for _, f := range tables[1].Fields {
		afm[f.Field] = f
	}
	if afm["id"].Key != "PRI" || afm["email"].Key != "UNI" {
		t.Fatalf("expected users_archive to clone PRI/UNI metadata, got %+v", afm)
	}

	// 2. Two-stage PostgreSQL CREATE TABLE ... (LIKE ... INCLUDING ALL)
	store := memory.NewEmptyMemoryStore()
	ctx := context.Background()
	if _, err := ImportDDLWithStore(ctx, store, &domain.ImportDDLRequest{
		DDL: `CREATE TABLE users (id BIGINT PRIMARY KEY, email VARCHAR(128) UNIQUE);`,
	}); err != nil {
		t.Fatalf("stage 1 import failed: %v", err)
	}
	if _, err := ImportDDLWithStore(ctx, store, &domain.ImportDDLRequest{
		DDL: `CREATE TABLE users_staging (LIKE public.users INCLUDING ALL);`,
	}); err != nil {
		t.Fatalf("stage 2 PostgreSQL LIKE import failed: %v", err)
	}
	_ = findDemoNodeID(t, store, "users_staging", "id")
	stagingEmailID := findDemoNodeID(t, store, "users_staging", "email")
	stagingEmailRes, _ := store.MatchNode(ctx, &domain.Node{Id: stagingEmailID})
	if len(stagingEmailRes.Nodes) != 1 || !stagingEmailRes.Nodes[0].IsUnique {
		t.Fatalf("expected users_staging.email unique=true cloned from users, got %+v", stagingEmailRes.Nodes)
	}

	// 3. Standalone DROP INDEX and ALTER TABLE DROP INDEX succeed cleanly; SELECT 1 still fails
	if _, err := ImportDDLWithStore(ctx, store, &domain.ImportDDLRequest{DDL: `DROP INDEX IF EXISTS idx_users_email;`}); err != nil {
		t.Fatalf("expected standalone DROP INDEX to succeed, got %v", err)
	}
	if _, err := ImportDDLWithStore(ctx, store, &domain.ImportDDLRequest{DDL: `ALTER TABLE users DROP INDEX idx_users_email;`}); err != nil {
		t.Fatalf("expected standalone ALTER TABLE DROP INDEX to succeed, got %v", err)
	}
	if _, err := ImportDDLWithStore(ctx, store, &domain.ImportDDLRequest{DDL: `SELECT 1;`}); err == nil {
		t.Fatalf("expected SELECT 1; to still return error")
	}
}

func TestDDLCreateTableLikeOrderingAndIncrementalHydration(t *testing.T) {
	// 1. Single-batch forward-referenced CREATE TABLE ... LIKE with ALTER / INDEX / COMMENT before base table
	singleDDL := `
CREATE TABLE users_v2 LIKE users;
ALTER TABLE users_v2 ADD COLUMN tag VARCHAR(32);
CREATE UNIQUE INDEX idx_users_v2_tag ON users_v2 (tag);
COMMENT ON COLUMN users_v2.email IS 'cloned email';
CREATE TABLE users (
  id BIGINT PRIMARY KEY,
  email VARCHAR(128) UNIQUE
);
`
	tables, _, err := ParseMySQLDDL(singleDDL)
	if err != nil {
		t.Fatalf("ParseMySQLDDL forward LIKE failed: %v", err)
	}
	if len(tables) != 2 {
		t.Fatalf("expected 2 tables (users, users_v2), got %+v", tables)
	}
	store1 := memory.NewEmptyMemoryStore()
	ctx := context.Background()
	if _, err := ImportDDLWithStore(ctx, store1, &domain.ImportDDLRequest{DDL: singleDDL}); err != nil {
		t.Fatalf("ImportDDLWithStore forward LIKE failed: %v", err)
	}
	tagID := findDemoNodeID(t, store1, "users_v2", "tag")
	tagRes, _ := store1.MatchNode(ctx, &domain.Node{Id: tagID})
	if len(tagRes.Nodes) != 1 || !tagRes.Nodes[0].IsUnique || tagRes.Nodes[0].Properties["type"] != "varchar(32)" {
		t.Fatalf("expected users_v2.tag unique varchar(32), got %+v", tagRes.Nodes)
	}
	emailID := findDemoNodeID(t, store1, "users_v2", "email")
	emailRes, _ := store1.MatchNode(ctx, &domain.Node{Id: emailID})
	if len(emailRes.Nodes) != 1 || emailRes.Nodes[0].Properties["comment"] != "cloned email" {
		t.Fatalf("expected users_v2.email comment='cloned email', got %+v", emailRes.Nodes)
	}

	// 2. Two-stage incremental LIKE + ALTER + UNIQUE INDEX + COMMENT without duplicating users_v2
	store2 := memory.NewEmptyMemoryStore()
	if _, err := ImportDDLWithStore(ctx, store2, &domain.ImportDDLRequest{
		DDL: `CREATE TABLE users (id BIGINT PRIMARY KEY, email VARCHAR(128) UNIQUE, legacy_col INT);`,
	}); err != nil {
		t.Fatalf("stage 1 import failed: %v", err)
	}
	if _, err := ImportDDLWithStore(ctx, store2, &domain.ImportDDLRequest{
		DDL: `
CREATE TABLE users_v2 LIKE users;
ALTER TABLE users_v2 ADD COLUMN tag VARCHAR(32);
ALTER TABLE users_v2 MODIFY COLUMN email TEXT;
ALTER TABLE users_v2 DROP COLUMN legacy_col;
CREATE UNIQUE INDEX idx_users_v2_tag ON users_v2 (tag);
COMMENT ON COLUMN users_v2.email IS 'migrated email';
`,
	}); err != nil {
		t.Fatalf("stage 2 LIKE+ALTER import failed: %v", err)
	}
	v2Graph, err := GetGraphFilteredWithStore(ctx, store2, "users_v2")
	if err != nil {
		t.Fatalf("GetGraphFilteredWithStore users_v2 failed: %v", err)
	}
	if len(v2Graph.Nodes) != 3 {
		t.Fatalf("expected exactly 3 nodes on users_v2 (id, email, tag), got %d: %+v", len(v2Graph.Nodes), v2Graph.Nodes)
	}
	v2TagID := findDemoNodeID(t, store2, "users_v2", "tag")
	v2TagRes, _ := store2.MatchNode(ctx, &domain.Node{Id: v2TagID})
	if len(v2TagRes.Nodes) != 1 || !v2TagRes.Nodes[0].IsUnique {
		t.Fatalf("expected users_v2.tag unique=true, got %+v", v2TagRes.Nodes)
	}
	v2EmailID := findDemoNodeID(t, store2, "users_v2", "email")
	v2EmailRes, _ := store2.MatchNode(ctx, &domain.Node{Id: v2EmailID})
	if len(v2EmailRes.Nodes) != 1 || v2EmailRes.Nodes[0].Properties["type"] != "text" || v2EmailRes.Nodes[0].Properties["comment"] != "migrated email" {
		t.Fatalf("expected users_v2.email modified to text with comment, got %+v", v2EmailRes.Nodes)
	}
}

func TestDDLDropConstraintPKAndStaleSameTableCleanup(t *testing.T) {
	ctx := context.Background()

	// 1. Single-batch PostgreSQL DROP CONSTRAINT custom_pk + ADD PRIMARY KEY
	singleDDL := `
CREATE TABLE accounts (
  legacy_id BIGINT,
  account_uid VARCHAR(64),
  note TEXT,
  CONSTRAINT custom_accounts_pk PRIMARY KEY (legacy_id)
);
ALTER TABLE accounts DROP CONSTRAINT custom_accounts_pk;
ALTER TABLE accounts ADD CONSTRAINT accounts_new_pk PRIMARY KEY (account_uid);
`
	tables, _, err := ParseMySQLDDL(singleDDL)
	if err != nil {
		t.Fatalf("ParseMySQLDDL DROP CONSTRAINT PK failed: %v", err)
	}
	if len(tables) != 1 || tables[0].PKConstraint != "accounts_new_pk" {
		t.Fatalf("expected pkConstraint=accounts_new_pk, got %+v", tables)
	}
	fm := make(map[string]domain.FieldInfo)
	for _, f := range tables[0].Fields {
		fm[f.Field] = f
	}
	if fm["legacy_id"].Key != "" || fm["account_uid"].Key != "PRI" {
		t.Fatalf("expected legacy_id cleared and account_uid=PRI, got %+v", fm)
	}

	// 2. Two-stage custom composite PK drop resets degree, clears pk_constraint, and deletes stale SAME_TABLE edges
	store := memory.NewEmptyMemoryStore()
	if _, err := ImportDDLWithStore(ctx, store, &domain.ImportDDLRequest{
		DDL: `CREATE TABLE items (
  tenant_id BIGINT NOT NULL,
  item_id BIGINT NOT NULL,
  item_uid VARCHAR(64) NOT NULL,
  title VARCHAR(64),
  CONSTRAINT items_comp_pk PRIMARY KEY (tenant_id, item_id)
);`,
	}); err != nil {
		t.Fatalf("stage 1 custom composite PK import failed: %v", err)
	}
	if _, err := ImportDDLWithStore(ctx, store, &domain.ImportDDLRequest{
		DDL: `ALTER TABLE items DROP CONSTRAINT items_comp_pk CASCADE;
ALTER TABLE items ADD PRIMARY KEY (item_uid);`,
	}); err != nil {
		t.Fatalf("stage 2 DROP CONSTRAINT custom PK failed: %v", err)
	}
	tenantRes, _ := store.MatchNode(ctx, &domain.Node{Id: -1, Label: "items", Name: "tenant_id", Properties: map[string]string{"name": "tenant_id"}})
	titleRes, _ := store.MatchNode(ctx, &domain.Node{Id: -1, Label: "items", Name: "title", Properties: map[string]string{"name": "title"}})
	uidRes, _ := store.MatchNode(ctx, &domain.Node{Id: -1, Label: "items", Name: "item_uid", Properties: map[string]string{"name": "item_uid"}})
	if tenantRes.Nodes[0].IsUnique || tenantRes.Nodes[0].Properties["key"] != "" {
		t.Fatalf("expected tenant_id no longer PK/unique, got %+v", tenantRes.Nodes[0])
	}
	if _, hasPKC := tenantRes.Nodes[0].Properties["pk_constraint"]; hasPKC {
		t.Fatalf("expected pk_constraint removed from retired PK node, got %+v", tenantRes.Nodes[0].Properties)
	}
	if titleRes.Nodes[0].Degree != 1 {
		t.Fatalf("expected items.title degree reset to 1, got %+v", titleRes.Nodes[0])
	}
	if !uidRes.Nodes[0].IsUnique || uidRes.Nodes[0].Properties["key"] != "PRI" {
		t.Fatalf("expected items.item_uid promoted to unique PRI, got %+v", uidRes.Nodes[0])
	}
	oldEdge, _ := store.MatchRelation(ctx, &domain.Relation{
		Id:       -1,
		Type:     "SAME_TABLE",
		FromNode: &domain.Node{Id: tenantRes.Nodes[0].Id},
		ToNode:   &domain.Node{Id: titleRes.Nodes[0].Id},
	})
	if len(oldEdge.Relations) != 0 {
		t.Fatalf("expected stale SAME_TABLE edge tenant_id->title deleted, got %+v", oldEdge.Relations)
	}
	newEdge, _ := store.MatchRelation(ctx, &domain.Relation{
		Id:       -1,
		Type:     "SAME_TABLE",
		FromNode: &domain.Node{Id: uidRes.Nodes[0].Id},
		ToNode:   &domain.Node{Id: titleRes.Nodes[0].Id},
	})
	if len(newEdge.Relations) != 1 {
		t.Fatalf("expected new SAME_TABLE edge item_uid->title created, got %+v", newEdge.Relations)
	}

	// 3. Default PostgreSQL <table>_pkey drop & single-PK replacement stale SAME_TABLE cleanup
	storeDef := memory.NewEmptyMemoryStore()
	if _, err := ImportDDLWithStore(ctx, storeDef, &domain.ImportDDLRequest{
		DDL: `CREATE TABLE widgets (id BIGINT PRIMARY KEY, code VARCHAR(64), label VARCHAR(64));`,
	}); err != nil {
		t.Fatalf("widgets stage 1 failed: %v", err)
	}
	if _, err := ImportDDLWithStore(ctx, storeDef, &domain.ImportDDLRequest{
		DDL: `ALTER TABLE widgets DROP CONSTRAINT widgets_pkey;
ALTER TABLE widgets ADD PRIMARY KEY (code);`,
	}); err != nil {
		t.Fatalf("widgets stage 2 DROP CONSTRAINT widgets_pkey failed: %v", err)
	}
	wID := findDemoNodeID(t, storeDef, "widgets", "id")
	wCode := findDemoNodeID(t, storeDef, "widgets", "code")
	wLabel := findDemoNodeID(t, storeDef, "widgets", "label")
	wOldRes, _ := storeDef.MatchNode(ctx, &domain.Node{Id: wID})
	wCodeRes, _ := storeDef.MatchNode(ctx, &domain.Node{Id: wCode})
	if wOldRes.Nodes[0].IsUnique || wOldRes.Nodes[0].Properties["key"] != "" {
		t.Fatalf("expected widgets.id demoted, got %+v", wOldRes.Nodes[0])
	}
	if !wCodeRes.Nodes[0].IsUnique || wCodeRes.Nodes[0].Properties["key"] != "PRI" {
		t.Fatalf("expected widgets.code promoted to PRI, got %+v", wCodeRes.Nodes[0])
	}
	staleW, _ := storeDef.MatchRelation(ctx, &domain.Relation{
		Id:       -1,
		Type:     "SAME_TABLE",
		FromNode: &domain.Node{Id: wID},
		ToNode:   &domain.Node{Id: wLabel},
	})
	if len(staleW.Relations) != 0 {
		t.Fatalf("expected stale SAME_TABLE edge widgets.id->widgets.label removed, got %+v", staleW.Relations)
	}
	freshW, _ := storeDef.MatchRelation(ctx, &domain.Relation{
		Id:       -1,
		Type:     "SAME_TABLE",
		FromNode: &domain.Node{Id: wCode},
		ToNode:   &domain.Node{Id: wLabel},
	})
	if len(freshW.Relations) != 1 {
		t.Fatalf("expected new SAME_TABLE edge widgets.code->widgets.label, got %+v", freshW.Relations)
	}
}

func TestDDLDollarQuotesPartitionOfIndexesAndOrphanMaterialization(t *testing.T) {
	ctx := context.Background()

	// 1. Dollar-quoted & E'...' literals + PARTITION OF (forward-referenced) + double-paren functional / FULLTEXT indexes
	ddl := `
CREATE TABLE events_2026 PARTITION OF events FOR VALUES FROM ('2026-01-01') TO ('2027-01-01');
CREATE TABLE events (
  id BIGINT PRIMARY KEY,
  email VARCHAR(128) DEFAULT E'none@example.com',
  body TEXT COMMENT E'line1\nline2'
);
COMMENT ON COLUMN events.email IS $$user's primary email$$;
COMMENT ON COLUMN events.body IS $doc$event body text$doc$;
CREATE UNIQUE INDEX idx_events_email_lower ON events ((lower(email)));
CREATE FULLTEXT INDEX ft_events_body ON events (body);
`
	tables, _, err := ParseMySQLDDL(ddl)
	if err != nil {
		t.Fatalf("ParseMySQLDDL failed: %v", err)
	}
	if len(tables) != 1 || tables[0].Table != "events" {
		t.Fatalf("expected only parent table events (PARTITION OF skipped), got %+v", tables)
	}
	fm := make(map[string]domain.FieldInfo)
	for _, f := range tables[0].Fields {
		fm[f.Field] = f
	}
	if fm["email"].Default != "none@example.com" {
		t.Fatalf("expected E'...' default unquoted, got %+v", fm["email"])
	}
	if fm["email"].Comment != "user's primary email" {
		t.Fatalf("expected $$...$$ comment unquoted, got %+v", fm["email"])
	}
	if fm["body"].Comment != "event body text" {
		t.Fatalf("expected $doc$...$doc$ comment unquoted, got %+v", fm["body"])
	}
	if fm["email"].Key != "" {
		t.Fatalf("expected double-paren functional index not to mark email UNI/MUL, got %+v", fm["email"])
	}
	for _, f := range tables[0].Fields {
		if f.Field == "(" {
			t.Fatalf("functional index leaked '(' as column name")
		}
	}

	// 2. Two-stage incremental PARTITION OF + standalone functional/FULLTEXT indexes succeed
	store := memory.NewEmptyMemoryStore()
	if _, err := ImportDDLWithStore(ctx, store, &domain.ImportDDLRequest{
		DDL: `CREATE TABLE logs (id BIGINT PRIMARY KEY, payload TEXT);`,
	}); err != nil {
		t.Fatalf("stage 1 logs failed: %v", err)
	}
	if _, err := ImportDDLWithStore(ctx, store, &domain.ImportDDLRequest{
		DDL: `CREATE TABLE logs_2026 PARTITION OF public.logs FOR VALUES FROM ('2026-01-01') TO ('2027-01-01');`,
	}); err != nil {
		t.Fatalf("stage 2 PARTITION OF failed: %v", err)
	}
	logs2026Graph, err := GetGraphFilteredWithStore(ctx, store, "logs_2026")
	if err != nil || len(logs2026Graph.Nodes) != 0 {
		t.Fatalf("expected PARTITION OF logs_2026 skipped without adding nodes, got %+v (err=%v)", logs2026Graph, err)
	}
	if _, err := ImportDDLWithStore(ctx, store, &domain.ImportDDLRequest{
		DDL: `CREATE UNIQUE INDEX idx_logs_expr ON logs ((lower(payload)));`,
	}); err != nil {
		t.Fatalf("standalone functional index should succeed as no-op recognized DDL, got %v", err)
	}
	if _, err := ImportDDLWithStore(ctx, store, &domain.ImportDDLRequest{
		DDL: `CREATE FULLTEXT INDEX ft_logs_payload ON logs (payload);`,
	}); err != nil {
		t.Fatalf("standalone FULLTEXT index should succeed as no-op recognized DDL, got %v", err)
	}

	// 3. orphanIndexes + orphanComments applied to ALTER TABLE ADD COLUMN materialized tables (both ParseMySQLDDL and ClearExisting)
	orphanDDL := `
ALTER TABLE ghost_tbl ADD COLUMN id BIGINT PRIMARY KEY;
ALTER TABLE ghost_tbl ADD COLUMN code VARCHAR(32);
CREATE UNIQUE INDEX idx_ghost_code ON ghost_tbl (code);
COMMENT ON COLUMN ghost_tbl.code IS 'orphan code comment';
`
	oTables, _, err := ParseMySQLDDL(orphanDDL)
	if err != nil {
		t.Fatalf("ParseMySQLDDL orphan DDL failed: %v", err)
	}
	if len(oTables) != 1 {
		t.Fatalf("expected 1 materialized orphan table, got %+v", oTables)
	}
	ofm := make(map[string]domain.FieldInfo)
	for _, f := range oTables[0].Fields {
		ofm[f.Field] = f
	}
	if ofm["code"].Key != "UNI" || ofm["code"].Comment != "orphan code comment" {
		t.Fatalf("expected orphan index UNI and comment applied in ParseMySQLDDL, got %+v", ofm["code"])
	}

	clearStore := memory.NewEmptyMemoryStore()
	if _, err := ImportDDLWithStore(ctx, clearStore, &domain.ImportDDLRequest{
		DDL:           orphanDDL,
		ClearExisting: true,
	}); err != nil {
		t.Fatalf("ImportDDLWithStore ClearExisting orphan DDL failed: %v", err)
	}
	codeID := findDemoNodeID(t, clearStore, "ghost_tbl", "code")
	codeRes, _ := clearStore.MatchNode(ctx, &domain.Node{Id: codeID})
	if len(codeRes.Nodes) != 1 || !codeRes.Nodes[0].IsUnique || codeRes.Nodes[0].Properties["comment"] != "orphan code comment" {
		t.Fatalf("expected ClearExisting orphan index+comment persisted, got %+v", codeRes.Nodes)
	}
}

func TestInferRelationsIrregularAndSuffixPlurals(t *testing.T) {
	ctx := context.Background()
	store := memory.NewEmptyMemoryStore()
	ddl := `
CREATE TABLE people (id BIGINT PRIMARY KEY);
CREATE TABLE children (id BIGINT PRIMARY KEY);
CREATE TABLE shelves (id BIGINT PRIMARY KEY);
CREATE TABLE matrices (id BIGINT PRIMARY KEY);
CREATE TABLE assignments (
  id BIGINT PRIMARY KEY,
  contact_person_id BIGINT,
  parent_child_id BIGINT,
  storage_shelf_id BIGINT,
  weight_matrix_id BIGINT
);
`
	if _, err := ImportDDLWithStore(ctx, store, &domain.ImportDDLRequest{
		DDL:            ddl,
		InferRelations: true,
	}); err != nil {
		t.Fatalf("ImportDDLWithStore plural inference failed: %v", err)
	}
	for _, pair := range [][2]string{
		{"contact_person_id", "people"},
		{"parent_child_id", "children"},
		{"storage_shelf_id", "shelves"},
		{"weight_matrix_id", "matrices"},
	} {
		srcID := findDemoNodeID(t, store, "assignments", pair[0])
		dstID := findDemoNodeID(t, store, pair[1], "id")
		relRes, err := store.MatchRelation(ctx, &domain.Relation{
			Id:       -1,
			Type:     "INFERRED_FK",
			FromNode: &domain.Node{Id: srcID},
			ToNode:   &domain.Node{Id: dstID},
		})
		if err != nil || len(relRes.Relations) != 1 {
			t.Fatalf("expected INFERRED_FK assignments.%s -> %s.id, got %+v (err=%v)", pair[0], pair[1], relRes, err)
		}
	}
}

func TestImpactAnalysisExcludesBackwardCyclicEdges(t *testing.T) {
	ctx := context.Background()
	store := memory.NewMemoryStore()
	uID := findDemoNodeID(t, store, "users", "id")
	oUID := findDemoNodeID(t, store, "orders", "user_id")
	uName := findDemoNodeID(t, store, "users", "username")
	catID := findDemoNodeID(t, store, "categories", "id")
	catName := findDemoNodeID(t, store, "categories", "name")

	down, err := AnalyzeImpactWithStore(ctx, store, &domain.ImpactAnalysisRequest{
		Field:     "users.id",
		Direction: "downstream",
		MaxDepth:  2,
	})
	if err != nil {
		t.Fatalf("downstream impact failed: %v", err)
	}
	sawForward := false
	for _, r := range down.Relations {
		if r.FromNode != nil && r.ToNode != nil {
			if r.FromNode.Id == uID && r.ToNode.Id == oUID {
				sawForward = true
			}
			if r.ToNode.Id == uID && (r.FromNode.Id == oUID || r.FromNode.Id == uName) {
				t.Fatalf("downstream impact leaked backward edge into origin users.id: %+v", r)
			}
		}
	}
	if !sawForward {
		t.Fatalf("expected forward edge users.id -> orders.user_id in downstream impact")
	}

	up, err := AnalyzeImpactWithStore(ctx, store, &domain.ImpactAnalysisRequest{
		Field:     "categories.name",
		Direction: "upstream",
		MaxDepth:  2,
	})
	if err != nil {
		t.Fatalf("upstream impact failed: %v", err)
	}
	for _, r := range up.Relations {
		if r.FromNode != nil && r.ToNode != nil && r.FromNode.Id == catName && r.ToNode.Id == catID {
			t.Fatalf("upstream impact leaked opposite-direction edge categories.name -> categories.id: %+v", r)
		}
	}

	both, err := AnalyzeImpactWithStore(ctx, store, &domain.ImpactAnalysisRequest{
		Field:     "users.id",
		Direction: "both",
		MaxDepth:  1,
	})
	if err != nil {
		t.Fatalf("both impact failed: %v", err)
	}
	sawInto, sawOutOf := false, false
	for _, r := range both.Relations {
		if r.FromNode != nil && r.ToNode != nil {
			if r.FromNode.Id == uID && r.ToNode.Id == oUID {
				sawOutOf = true
			}
			if r.FromNode.Id == oUID && r.ToNode.Id == uID {
				sawInto = true
			}
		}
	}
	if !sawOutOf || !sawInto {
		t.Fatalf("expected both directions in direction=both impact (out=%v, in=%v)", sawOutOf, sawInto)
	}
}

func TestDDLRenameAsIndexAndConstraintMigrations(t *testing.T) {
	ctx := context.Background()

	// 1. Single-batch RENAME AS, shorthand RENAME, RENAME INDEX, ALTER INDEX RENAME TO, RENAME CONSTRAINT + DROP CONSTRAINT
	ddl := `
CREATE TABLE parents (id BIGINT PRIMARY KEY);
CREATE TABLE items_v1 (
  id BIGINT,
  parent_id BIGINT,
  CONSTRAINT old_items_pk PRIMARY KEY (id),
  CONSTRAINT old_fk_parent FOREIGN KEY (parent_id) REFERENCES parents(id)
);
ALTER TABLE items_v1 RENAME AS items_v2;
ALTER TABLE items_v2 RENAME items_v3;
ALTER TABLE items_v3 RENAME INDEX idx_a TO idx_b;
ALTER INDEX IF EXISTS idx_b RENAME TO idx_c;
ALTER TABLE items_v3 RENAME CONSTRAINT old_fk_parent TO new_fk_parent;
ALTER TABLE items_v3 RENAME CONSTRAINT old_items_pk TO new_items_pk;
ALTER TABLE items_v3 DROP CONSTRAINT new_fk_parent;
`
	tables, fks, err := ParseMySQLDDL(ddl)
	if err != nil {
		t.Fatalf("ParseMySQLDDL rename migrations failed: %v", err)
	}
	if len(tables) != 2 || tables[1].Table != "items_v3" || tables[1].PKConstraint != "new_items_pk" {
		t.Fatalf("expected renamed table items_v3 with PKConstraint=new_items_pk, got %+v", tables)
	}
	if len(fks) != 0 {
		t.Fatalf("expected renamed then dropped FK removed, got %+v", fks)
	}

	// 2. Two-stage incremental RENAME CONSTRAINT on FK and PK followed by DROP CONSTRAINT <new_name>
	store := memory.NewEmptyMemoryStore()
	if _, err := ImportDDLWithStore(ctx, store, &domain.ImportDDLRequest{
		DDL: `
CREATE TABLE orgs (id BIGINT PRIMARY KEY);
CREATE TABLE members (
  member_id BIGINT,
  org_id BIGINT,
  label VARCHAR(32),
  CONSTRAINT pk_members_old PRIMARY KEY (member_id),
  CONSTRAINT fk_members_org_old FOREIGN KEY (org_id) REFERENCES orgs(id)
);
`,
	}); err != nil {
		t.Fatalf("stage 1 import failed: %v", err)
	}
	if _, err := ImportDDLWithStore(ctx, store, &domain.ImportDDLRequest{
		DDL: `
ALTER TABLE members RENAME CONSTRAINT fk_members_org_old TO fk_members_org_new;
ALTER TABLE members RENAME CONSTRAINT pk_members_old TO pk_members_new;
ALTER INDEX idx_members_old RENAME TO idx_members_new;
`,
	}); err != nil {
		t.Fatalf("stage 2 rename constraint/index failed: %v", err)
	}
	fkRes, _ := store.MatchRelation(ctx, &domain.Relation{Id: -1, Type: "FK"})
	if len(fkRes.Relations) != 2 || fkRes.Relations[0].Properties["constraint"] != "fk_members_org_new" {
		t.Fatalf("expected FK constraint renamed to fk_members_org_new, got %+v", fkRes.Relations)
	}
	pkID := findDemoNodeID(t, store, "members", "member_id")
	pkRes, _ := store.MatchNode(ctx, &domain.Node{Id: pkID})
	if pkRes.Nodes[0].Properties["pk_constraint"] != "pk_members_new" {
		t.Fatalf("expected PK constraint renamed to pk_members_new, got %+v", pkRes.Nodes[0].Properties)
	}

	// Dropping renamed PK constraint demotes member_id
	if _, err := ImportDDLWithStore(ctx, store, &domain.ImportDDLRequest{
		DDL: `ALTER TABLE members DROP CONSTRAINT pk_members_new;`,
	}); err != nil {
		t.Fatalf("stage 3 drop renamed PK constraint failed: %v", err)
	}
	pkAfter, _ := store.MatchNode(ctx, &domain.Node{Id: pkID})
	if pkAfter.Nodes[0].IsUnique || pkAfter.Nodes[0].Properties["key"] != "" {
		t.Fatalf("expected members.member_id demoted after dropping renamed PK constraint, got %+v", pkAfter.Nodes[0])
	}
}

func TestDDLStage2RenamePropagationPostAlterLikeGeneratedAndTruncate(t *testing.T) {
	ctx := context.Background()
	store := memory.NewEmptyMemoryStore()
	linkFalse := false

	// Stage 1: base table
	if _, err := ImportDDLWithStore(ctx, store, &domain.ImportDDLRequest{
		DDL: `CREATE TABLE users (id BIGINT PRIMARY KEY, email VARCHAR(128));`,
	}); err != nil {
		t.Fatalf("stage 1 import failed: %v", err)
	}

	// Stage 2: index + comment referencing old table/col names, column rename, table rename,
	// post-rename LIKE, and shorthand generated column on the cloned table, with LinkTableFields=false.
	if _, err := ImportDDLWithStore(ctx, store, &domain.ImportDDLRequest{
		LinkTableFields: &linkFalse,
		DDL: `
CREATE UNIQUE INDEX idx_users_email ON users (email);
COMMENT ON COLUMN users.email IS 'Primary contact';
ALTER TABLE users RENAME COLUMN email TO primary_email;
ALTER TABLE users RENAME TO accounts;
CREATE TABLE accounts_archive LIKE accounts;
ALTER TABLE accounts_archive ADD COLUMN total AS (1 + 1) STORED;
`,
	}); err != nil {
		t.Fatalf("stage 2 import failed: %v", err)
	}

	accEmailID := findDemoNodeID(t, store, "accounts", "primary_email")
	accEmailRes, _ := store.MatchNode(ctx, &domain.Node{Id: accEmailID})
	if len(accEmailRes.Nodes) != 1 || !accEmailRes.Nodes[0].IsUnique || accEmailRes.Nodes[0].Properties["comment"] != "Primary contact" {
		t.Fatalf("expected accounts.primary_email unique with comment='Primary contact', got %+v", accEmailRes.Nodes)
	}

	sameRels, _ := store.MatchRelation(ctx, &domain.Relation{Id: -1, Type: "SAME_TABLE"})
	if len(sameRels.Relations) == 0 {
		t.Fatalf("expected existing SAME_TABLE relations preserved")
	}
	for _, r := range sameRels.Relations {
		if r.Properties["table"] != "accounts" {
			t.Fatalf("expected SAME_TABLE table property updated to 'accounts', got %+v", r)
		}
	}

	archGraph, err := GetGraphFilteredWithStore(ctx, store, "accounts_archive")
	if err != nil {
		t.Fatalf("GetGraphFilteredWithStore accounts_archive failed: %v", err)
	}
	archCols := make(map[string]domain.Node)
	for _, n := range archGraph.Nodes {
		n.Normalize()
		archCols[n.DisplayName()] = n
	}
	if _, ok := archCols["id"]; !ok {
		t.Fatalf("expected accounts_archive.id cloned, got %+v", archCols)
	}
	if _, ok := archCols["primary_email"]; !ok {
		t.Fatalf("expected accounts_archive.primary_email cloned from renamed accounts, got %+v", archCols)
	}
	if _, ok := archCols["total"]; !ok {
		t.Fatalf("expected accounts_archive.total added, got %+v", archCols)
	}

	// Verify standalone TRUNCATE TABLE is accepted as a no-op DDL migration.
	if _, err := ImportDDLWithStore(ctx, store, &domain.ImportDDLRequest{
		DDL: `TRUNCATE TABLE accounts_archive RESTART IDENTITY CASCADE;`,
	}); err != nil {
		t.Fatalf("standalone TRUNCATE TABLE failed: %v", err)
	}

	// Verify single-batch SQLite typeless generated column and shorthand AS (...) STORED Extra parsing.
	tables, _, err := ParseMySQLDDL(`
CREATE TABLE items (id BIGINT PRIMARY KEY, qty INT);
ALTER TABLE items ADD COLUMN computed GENERATED ALWAYS AS (qty * 2) VIRTUAL;
ALTER TABLE items ADD COLUMN total AS (qty * 3) STORED;
`)
	if err != nil {
		t.Fatalf("ParseMySQLDDL generated columns failed: %v", err)
	}
	fm := make(map[string]domain.FieldInfo)
	for _, f := range tables[0].Fields {
		fm[f.Field] = f
	}
	if fm["computed"].Extra != "virtual generated" {
		t.Fatalf("expected computed Extra='virtual generated', got %+v", fm["computed"])
	}
	if fm["total"].Extra != "stored generated" {
		t.Fatalf("expected total Extra='stored generated', got %+v", fm["total"])
	}
}

func TestDDLDropCompositePKColumnResetsInferredDegreeAndExpressionUniqueIndex(t *testing.T) {
	ctx := context.Background()

	// 1. Two-stage 2-col composite PK dropping one PK column resets inferred degree=2 -> 1 while preserving custom degree=4
	store := memory.NewEmptyMemoryStore()
	if _, err := ImportDDLWithStore(ctx, store, &domain.ImportDDLRequest{
		DDL: `
CREATE TABLE user_roles (
  user_id BIGINT NOT NULL,
  role_id BIGINT NOT NULL,
  granted_at TIMESTAMP,
  audit_note TEXT,
  PRIMARY KEY (user_id, role_id)
);`,
	}); err != nil {
		t.Fatalf("stage 1 import failed: %v", err)
	}
	auditID := findDemoNodeID(t, store, "user_roles", "audit_note")
	if _, err := store.SetNode(ctx, &domain.Node{Id: auditID, Label: "user_roles", Name: "audit_note", Degree: 4}); err != nil {
		t.Fatalf("set custom degree=4 failed: %v", err)
	}
	if _, err := ImportDDLWithStore(ctx, store, &domain.ImportDDLRequest{
		DDL: `ALTER TABLE user_roles DROP COLUMN role_id;`,
	}); err != nil {
		t.Fatalf("stage 2 drop PK column failed: %v", err)
	}
	uidID := findDemoNodeID(t, store, "user_roles", "user_id")
	uidRes, _ := store.MatchNode(ctx, &domain.Node{Id: uidID})
	if len(uidRes.Nodes) != 1 || !uidRes.Nodes[0].IsUnique {
		t.Fatalf("expected user_roles.user_id promoted to unique=true, got %+v", uidRes.Nodes)
	}
	grantedID := findDemoNodeID(t, store, "user_roles", "granted_at")
	grantedRes, _ := store.MatchNode(ctx, &domain.Node{Id: grantedID})
	if len(grantedRes.Nodes) != 1 || grantedRes.Nodes[0].Degree != 1 {
		t.Fatalf("expected user_roles.granted_at degree reset to 1, got %+v", grantedRes.Nodes)
	}
	auditRes, _ := store.MatchNode(ctx, &domain.Node{Id: auditID})
	if len(auditRes.Nodes) != 1 || auditRes.Nodes[0].Degree != 4 {
		t.Fatalf("expected user_roles.audit_note custom degree=4 preserved, got %+v", auditRes.Nodes)
	}
	pathRes, err := QueryPathWithStore(ctx, store, &domain.RelationQuery{
		StartFields: []string{"user_roles.user_id"},
		EndFields:   []string{"user_roles.granted_at"},
		Max:         4,
	})
	if err != nil || len(pathRes.Paths) == 0 {
		t.Fatalf("expected user_roles.granted_at reachable from user_roles.user_id after dropping role_id, got %+v (err=%v)", pathRes, err)
	}

	// 2. Three-column composite PK (a, b, c) dropping c resets val from degree=3 to degree=2
	store3 := memory.NewEmptyMemoryStore()
	if _, err := ImportDDLWithStore(ctx, store3, &domain.ImportDDLRequest{
		DDL: `CREATE TABLE tri (a INT NOT NULL, b INT NOT NULL, c INT NOT NULL, val TEXT, PRIMARY KEY (a, b, c));`,
	}); err != nil {
		t.Fatalf("tri stage 1 failed: %v", err)
	}
	if _, err := ImportDDLWithStore(ctx, store3, &domain.ImportDDLRequest{
		DDL: `ALTER TABLE tri DROP COLUMN c;`,
	}); err != nil {
		t.Fatalf("tri stage 2 failed: %v", err)
	}
	valID := findDemoNodeID(t, store3, "tri", "val")
	valRes, _ := store3.MatchNode(ctx, &domain.Node{Id: valID})
	if len(valRes.Nodes) != 1 || valRes.Nodes[0].Degree != 2 {
		t.Fatalf("expected tri.val degree reset from 3 to 2, got %+v", valRes.Nodes)
	}

	// 3. Composite expression unique index, operator expression unique indexes, quoted func call, and valid COLLATE modifier
	idxDDL := `
CREATE TABLE users (
  id BIGINT PRIMARY KEY,
  tenant_id BIGINT NOT NULL,
  email VARCHAR(128),
  first_name VARCHAR(64),
  last_name VARCHAR(64)
);
CREATE TABLE orders (
  id BIGINT PRIMARY KEY,
  total_amount DECIMAL(10,2),
  tax_amount DECIMAL(10,2)
);
CREATE UNIQUE INDEX uk_users_tenant_email ON users (tenant_id, lower(email));
CREATE UNIQUE INDEX uk_users_fullname ON users ("first_name" || ' ' || "last_name");
CREATE UNIQUE INDEX uk_users_quoted_fn ON users ("lower"(email));
CREATE UNIQUE INDEX uk_email_coll ON users (email COLLATE "C" DESC NULLS LAST);
CREATE UNIQUE INDEX idx_orders_expr ON orders (total_amount + tax_amount);
`
	tables, _, err := ParseMySQLDDL(idxDDL)
	if err != nil {
		t.Fatalf("ParseMySQLDDL expression unique indexes failed: %v", err)
	}
	if len(tables) != 2 {
		t.Fatalf("expected 2 tables, got %+v", tables)
	}
	uf := make(map[string]domain.FieldInfo)
	for _, f := range tables[0].Fields {
		uf[f.Field] = f
	}
	of := make(map[string]domain.FieldInfo)
	for _, f := range tables[1].Fields {
		of[f.Field] = f
	}
	if uf["tenant_id"].Key != "MUL" {
		t.Fatalf("expected tenant_id in (tenant_id, lower(email)) marked MUL (not UNI), got %+v", uf["tenant_id"])
	}
	if uf["first_name"].Key == "UNI" {
		t.Fatalf("expected concat expression index not to mark first_name UNI, got %+v", uf["first_name"])
	}
	if uf["email"].Key != "UNI" {
		t.Fatalf("expected valid COLLATE/DESC/NULLS LAST unique index to mark email UNI, got %+v", uf["email"])
	}
	if of["total_amount"].Key == "UNI" {
		t.Fatalf("expected arithmetic expression index not to mark total_amount UNI, got %+v", of["total_amount"])
	}
}

func TestDDLSequentialMultiActionAlterAndColumnStorageModifiers(t *testing.T) {
	ctx := context.Background()

	// 1. Single-batch sequential multi-action ALTER TABLE + storage/visibility options + ON UPDATE CURRENT_TIMESTAMP
	ddl := `
CREATE TABLE users (
  id BIGINT PRIMARY KEY,
  email VARCHAR(128),
  nick VARCHAR(64)
);
ALTER TABLE users DROP COLUMN email, ADD COLUMN email TEXT NOT NULL;
ALTER TABLE users RENAME COLUMN nick TO display_name, MODIFY COLUMN display_name VARCHAR(128) UNIQUE;
ALTER TABLE users
  RENAME TO accounts,
  ADD COLUMN secret VARCHAR(64) INVISIBLE,
  ADD COLUMN payload JSONB COMPRESSION lz4,
  ADD COLUMN updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP;
`
	tables, _, err := ParseMySQLDDL(ddl)
	if err != nil {
		t.Fatalf("ParseMySQLDDL sequential ALTER failed: %v", err)
	}
	if len(tables) != 1 || tables[0].Table != "accounts" {
		t.Fatalf("expected single renamed table accounts, got %+v", tables)
	}
	fm := make(map[string]domain.FieldInfo, len(tables[0].Fields))
	for _, f := range tables[0].Fields {
		fm[f.Field] = f
	}
	if fm["email"].Type != "text" || fm["email"].Null != "NO" {
		t.Fatalf("expected re-added email TEXT NOT NULL, got %+v", fm["email"])
	}
	if _, hasNick := fm["nick"]; hasNick {
		t.Fatalf("expected nick renamed to display_name, got %+v", fm)
	}
	if fm["display_name"].Type != "varchar(128)" || fm["display_name"].Key != "UNI" {
		t.Fatalf("expected display_name varchar(128) UNI, got %+v", fm["display_name"])
	}
	if fm["secret"].Type != "varchar(64)" {
		t.Fatalf("expected secret type varchar(64) without INVISIBLE leak, got %+v", fm["secret"])
	}
	if fm["payload"].Type != "jsonb" {
		t.Fatalf("expected payload type jsonb without COMPRESSION leak, got %+v", fm["payload"])
	}
	if fm["updated_at"].Extra != "on update CURRENT_TIMESTAMP" {
		t.Fatalf("expected updated_at Extra='on update CURRENT_TIMESTAMP', got %+v", fm["updated_at"])
	}

	// 2. Two-stage sequential multi-action ALTER TABLE in ImportDDLWithStore
	store := memory.NewEmptyMemoryStore()
	if _, err := ImportDDLWithStore(ctx, store, &domain.ImportDDLRequest{
		DDL: `CREATE TABLE users (id BIGINT PRIMARY KEY, email VARCHAR(128), nick VARCHAR(64));`,
	}); err != nil {
		t.Fatalf("stage 1 import failed: %v", err)
	}
	if _, err := ImportDDLWithStore(ctx, store, &domain.ImportDDLRequest{
		DDL: `
ALTER TABLE users DROP COLUMN email, ADD COLUMN email TEXT NOT NULL;
ALTER TABLE users RENAME COLUMN nick TO display_name, MODIFY COLUMN display_name VARCHAR(128) UNIQUE;
ALTER TABLE users RENAME TO accounts, ADD COLUMN secret VARCHAR(64) INVISIBLE;
`,
	}); err != nil {
		t.Fatalf("stage 2 sequential ALTER import failed: %v", err)
	}
	accGraph, err := GetGraphFilteredWithStore(ctx, store, "accounts")
	if err != nil {
		t.Fatalf("GetGraphFilteredWithStore accounts failed: %v", err)
	}
	byCol := make(map[string]domain.Node, len(accGraph.Nodes))
	for _, n := range accGraph.Nodes {
		n.Normalize()
		byCol[n.DisplayName()] = n
	}
	if len(byCol) != 4 {
		t.Fatalf("expected 4 unique columns on accounts (id, email, display_name, secret), got %+v", byCol)
	}
	if byCol["email"].Properties["type"] != "text" {
		t.Fatalf("expected accounts.email type=text, got %+v", byCol["email"])
	}
	if !byCol["display_name"].IsUnique || byCol["display_name"].Properties["type"] != "varchar(128)" {
		t.Fatalf("expected accounts.display_name unique varchar(128), got %+v", byCol["display_name"])
	}
	if byCol["secret"].Properties["type"] != "varchar(64)" {
		t.Fatalf("expected accounts.secret type=varchar(64), got %+v", byCol["secret"])
	}
}
