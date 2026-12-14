package services

import (
	"context"
	"songKey/dao/memory"
	"songKey/domain"
	"strings"
	"testing"
)

func findDemoNodeID(t *testing.T, store *memory.MemoryStore, label, field string) int64 {
	t.Helper()
	res, err := store.MatchNode(context.Background(), &domain.Node{
		Id:         -1,
		Label:      label,
		Name:       field,
		Properties: map[string]string{"name": field},
	})
	if err != nil || len(res.Nodes) == 0 {
		t.Fatalf("failed to find node %s.%s (err=%v)", label, field, err)
	}
	return res.Nodes[0].Id
}

func TestQueryPathMultiHopAndSQL(t *testing.T) {
	store := memory.NewMemoryStore()
	startID := findDemoNodeID(t, store, "users", "id")
	endID := findDemoNodeID(t, store, "categories", "name")

	res, err := QueryPathWithStore(context.Background(), store, &domain.RelationQuery{
		StartNode: []int64{startID},
		EndNode:   []int64{endID},
		Min:       1,
		Max:       10,
		JoinType:  "INNER",
	})
	if err != nil {
		t.Fatalf("QueryPathWithStore failed: %v", err)
	}
	if len(res.Paths) == 0 {
		t.Fatalf("expected at least one path from users.id to categories.name")
	}
	if res.SQL == nil || !strings.Contains(res.SQL.SQL, "INNER JOIN") {
		t.Fatalf("expected INNER JOIN SQL, got: %+v", res.SQL)
	}
	for _, tbl := range []string{"users", "orders", "order_items", "products", "categories"} {
		if !strings.Contains(res.SQL.SQL, "`"+tbl+"`") {
			t.Fatalf("expected table %s in generated SQL:\n%s", tbl, res.SQL.SQL)
		}
	}
}

func TestQueryPathDegreeRequirementAndCascadePruning(t *testing.T) {
	store := memory.NewMemoryStore()
	userID := findDemoNodeID(t, store, "users", "id")
	roleID := findDemoNodeID(t, store, "roles", "id")
	grantedAt := findDemoNodeID(t, store, "user_roles", "granted_at")

	// Single start node cannot satisfy degree=2 on user_roles.granted_at
	resFail, err := QueryPathWithStore(context.Background(), store, &domain.RelationQuery{
		StartNode: []int64{userID},
		EndNode:   []int64{grantedAt},
		Max:       6,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(resFail.Paths) != 0 {
		t.Fatalf("expected 0 valid paths with single start node for degree=2 target, got %d", len(resFail.Paths))
	}

	// Both start nodes satisfy degree=2 on user_roles.granted_at
	resOK, err := QueryPathWithStore(context.Background(), store, &domain.RelationQuery{
		StartNode: []int64{userID, roleID},
		EndNode:   []int64{grantedAt},
		Max:       6,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(resOK.Paths) != 2 {
		t.Fatalf("expected 2 converging paths with dual starts, got %d", len(resOK.Paths))
	}
	if resOK.SQL == nil || !strings.Contains(resOK.SQL.SQL, "`user_roles`") || !strings.Contains(resOK.SQL.SQL, "`roles`") {
		t.Fatalf("expected SQL joining users, user_roles, and roles, got:\n%+v", resOK.SQL)
	}

	// Cascading fixed-point pruning test:
	// S1 -> X(deg=2) -> C(deg=2) -> T, and S2 -> C(deg=2) -> T
	// X fails degree=2, which drops X->C, which causes C to drop too!
	raw := []domain.RawPath{
		{
			Nodes: []domain.Node{
				{Id: 1, Label: "s1", Name: "id", Degree: 1},
				{Id: 2, Label: "x", Name: "k", Degree: 2},
				{Id: 3, Label: "c", Name: "k", Degree: 2},
				{Id: 4, Label: "t", Name: "val", Degree: 1},
			},
			Relations: []domain.Relation{
				{Id: 101, FromNode: &domain.Node{Id: 1}, ToNode: &domain.Node{Id: 2}, Type: "FK"},
				{Id: 102, FromNode: &domain.Node{Id: 2}, ToNode: &domain.Node{Id: 3}, Type: "FK"},
				{Id: 103, FromNode: &domain.Node{Id: 3}, ToNode: &domain.Node{Id: 4}, Type: "FK"},
			},
		},
		{
			Nodes: []domain.Node{
				{Id: 5, Label: "s2", Name: "id", Degree: 1},
				{Id: 3, Label: "c", Name: "k", Degree: 2},
				{Id: 4, Label: "t", Name: "val", Degree: 1},
			},
			Relations: []domain.Relation{
				{Id: 104, FromNode: &domain.Node{Id: 5}, ToNode: &domain.Node{Id: 3}, Type: "FK"},
				{Id: 103, FromNode: &domain.Node{Id: 3}, ToNode: &domain.Node{Id: 4}, Type: "FK"},
			},
		},
	}
	cascaded := FilterPathsByDegree([]int64{1, 5}, raw)
	if len(cascaded.Paths) != 0 {
		t.Fatalf("expected cascading fixed-point filter to drop all paths, got %d", len(cascaded.Paths))
	}
}

func TestQueryPathEmptyStartOrEndValidation(t *testing.T) {
	store := memory.NewMemoryStore()
	if _, err := QueryPathWithStore(context.Background(), store, &domain.RelationQuery{
		StartNode: []int64{},
		EndNode:   []int64{1},
	}); err == nil {
		t.Fatalf("expected error on empty start_node")
	}
	if _, err := QueryPathWithStore(context.Background(), store, &domain.RelationQuery{
		StartNode: []int64{1},
		EndNode:   []int64{},
	}); err == nil {
		t.Fatalf("expected error on empty end_node")
	}
}

func TestSQLGeneratorEdgeCases(t *testing.T) {
	// 1. Single-table query (no JOIN)
	single := GenerateSQLFromPathResult([]int64{1}, []int64{2}, &domain.PathQueryResult{
		Paths: []domain.PathDetail{
			{
				Nodes: []domain.Node{
					{Id: 1, Label: "users", Name: "id"},
					{Id: 2, Label: "users", Name: "email"},
				},
				Relations: []domain.Relation{
					{Id: 10, FromNode: &domain.Node{Id: 1}, ToNode: &domain.Node{Id: 2}, Type: "SAME_TABLE"},
				},
			},
		},
	}, "LEFT")
	if strings.Contains(single.SQL, "JOIN") || !strings.Contains(single.SQL, "FROM `users`") {
		t.Fatalf("expected single-table SELECT without JOIN, got:\n%s", single.SQL)
	}

	// 2. Multiple edges between the same two tables merge into ON cond1 AND cond2
	multiCond := GenerateSQLFromPathResult([]int64{1, 2}, []int64{4}, &domain.PathQueryResult{
		Paths: []domain.PathDetail{
			{
				Nodes: []domain.Node{
					{Id: 1, Label: "tenants", Name: "id"},
					{Id: 3, Label: "members", Name: "tenant_id"},
					{Id: 4, Label: "members", Name: "role"},
				},
				Relations: []domain.Relation{
					{Id: 11, FromNode: &domain.Node{Id: 1}, ToNode: &domain.Node{Id: 3}, Type: "FK"},
					{Id: 12, FromNode: &domain.Node{Id: 3}, ToNode: &domain.Node{Id: 4}, Type: "SAME_TABLE"},
				},
			},
			{
				Nodes: []domain.Node{
					{Id: 2, Label: "tenants", Name: "region"},
					{Id: 5, Label: "members", Name: "region"},
					{Id: 4, Label: "members", Name: "role"},
				},
				Relations: []domain.Relation{
					{Id: 13, FromNode: &domain.Node{Id: 2}, ToNode: &domain.Node{Id: 5}, Type: "FK"},
					{Id: 14, FromNode: &domain.Node{Id: 5}, ToNode: &domain.Node{Id: 4}, Type: "SAME_TABLE"},
				},
			},
		},
	}, "LEFT")
	if strings.Count(multiCond.SQL, "JOIN") != 1 || !strings.Contains(multiCond.SQL, " AND ") {
		t.Fatalf("expected single merged JOIN with ON cond1 AND cond2, got:\n%s", multiCond.SQL)
	}

	// 3. Self-join assigns distinct aliases t0 and t1
	selfJoin := GenerateSQLFromPathResult([]int64{1}, []int64{3}, &domain.PathQueryResult{
		Paths: []domain.PathDetail{
			{
				Nodes: []domain.Node{
					{Id: 1, Label: "employees", Name: "manager_id"},
					{Id: 2, Label: "employees", Name: "id"},
					{Id: 3, Label: "employees", Name: "name"},
				},
				Relations: []domain.Relation{
					{Id: 21, FromNode: &domain.Node{Id: 1}, ToNode: &domain.Node{Id: 2}, Type: "FK"},
					{Id: 22, FromNode: &domain.Node{Id: 2}, ToNode: &domain.Node{Id: 3}, Type: "SAME_TABLE"},
				},
			},
		},
	}, "LEFT")
	if !strings.Contains(selfJoin.SQL, "`t0`") || !strings.Contains(selfJoin.SQL, "`t1`") {
		t.Fatalf("expected self-join distinct aliases t0 and t1, got:\n%s", selfJoin.SQL)
	}
}

func TestSyncRDSToGraphIdempotency(t *testing.T) {
	store := memory.NewMemoryStore()
	ctx := context.Background()

	before, _ := store.GetAllGraph(ctx)
	res1, err := SyncRDSToGraphWithStore(ctx, store, store, &domain.SyncRDSRequest{
		InferRelations: true,
	})
	if err != nil {
		t.Fatalf("first sync failed: %v", err)
	}
	if len(res1.SyncedTables) != 7 {
		t.Fatalf("expected 7 synced tables, got %d", len(res1.SyncedTables))
	}

	mid, _ := store.GetAllGraph(ctx)
	if len(mid.Nodes) != len(before.Nodes) {
		t.Fatalf("expected idempotent node count (%d == %d)", len(mid.Nodes), len(before.Nodes))
	}

	// Verify custom degree=2 on user_roles.granted_at was preserved
	grantedNode := findDemoNodeID(t, store, "user_roles", "granted_at")
	match, _ := store.MatchNode(ctx, &domain.Node{Id: grantedNode})
	if len(match.Nodes) == 0 || match.Nodes[0].Degree != 2 {
		t.Fatalf("expected user_roles.granted_at degree=2 to be preserved after sync, got %+v", match.Nodes)
	}

	// Second sync should yield identical totals
	if _, err := SyncRDSToGraphWithStore(ctx, store, store, &domain.SyncRDSRequest{InferRelations: true}); err != nil {
		t.Fatalf("second sync failed: %v", err)
	}
	after, _ := store.GetAllGraph(ctx)
	if len(after.Nodes) != len(mid.Nodes) || len(after.Relations) != len(mid.Relations) {
		t.Fatalf("expected idempotent second sync, before=%d/%d after=%d/%d",
			len(mid.Nodes), len(mid.Relations), len(after.Nodes), len(after.Relations))
	}
}

func TestMemoryBFSReturnsShortestPathFirst(t *testing.T) {
	store := memory.NewEmptyMemoryStore()
	ctx := context.Background()

	nS, _ := store.MergeFieldNode(ctx, &domain.Node{Label: "a", Name: "id", IsUnique: true})
	nM1, _ := store.MergeFieldNode(ctx, &domain.Node{Label: "m1", Name: "a_id"})
	nM2, _ := store.MergeFieldNode(ctx, &domain.Node{Label: "m2", Name: "m1_id"})
	nT, _ := store.MergeFieldNode(ctx, &domain.Node{Label: "b", Name: "val"})

	// Add 3-hop detour BEFORE 1-hop direct link to verify BFS order regardless of edge ID order
	_, _ = store.MergeRelation(ctx, nS.Id, nM1.Id, "FK", nil, false)
	_, _ = store.MergeRelation(ctx, nM1.Id, nM2.Id, "FK", nil, false)
	_, _ = store.MergeRelation(ctx, nM2.Id, nT.Id, "FK", nil, false)
	_, _ = store.MergeRelation(ctx, nS.Id, nT.Id, "FK", nil, false)

	paths, err := store.QueryRawPaths(ctx, []int64{nS.Id}, []int64{nT.Id}, 1, 6, 1)
	if err != nil {
		t.Fatalf("QueryRawPaths failed: %v", err)
	}
	if len(paths) != 1 || len(paths[0].Relations) != 1 {
		t.Fatalf("expected BFS with limit=1 to return 1-hop shortest path, got %+v", paths)
	}
}

func TestMinimalCoveringPathsExcludesDetoursAndPopulatesPerPathSQL(t *testing.T) {
	store := memory.NewEmptyMemoryStore()
	ctx := context.Background()

	aID, _ := store.MergeFieldNode(ctx, &domain.Node{Label: "a", Name: "id", IsUnique: true})
	dAid, _ := store.MergeFieldNode(ctx, &domain.Node{Label: "detour", Name: "a_id"})
	bID, _ := store.MergeFieldNode(ctx, &domain.Node{Label: "b", Name: "id", IsUnique: true})
	bVal, _ := store.MergeFieldNode(ctx, &domain.Node{Label: "b", Name: "val"})

	_, _ = store.MergeRelation(ctx, aID.Id, bID.Id, "FK", nil, true)
	_, _ = store.MergeRelation(ctx, bID.Id, bVal.Id, "SAME_TABLE", nil, false)
	_, _ = store.MergeRelation(ctx, aID.Id, dAid.Id, "FK", nil, false)
	_, _ = store.MergeRelation(ctx, dAid.Id, bID.Id, "FK", nil, true)

	res, err := QueryPathWithStore(ctx, store, &domain.RelationQuery{
		StartFields: []string{"a.id"},
		EndFields:   []string{"b.val"},
		Max:         6,
	})
	if err != nil {
		t.Fatalf("QueryPathWithStore failed: %v", err)
	}
	if len(res.Paths) != 2 {
		t.Fatalf("expected 2 valid paths, got %d", len(res.Paths))
	}
	for i, p := range res.Paths {
		if p.SQL == "" {
			t.Fatalf("expected path %d to carry per-path SQL", i)
		}
	}
	if strings.Contains(res.SQL.SQL, "`detour`") {
		t.Fatalf("expected top-level minimal covering SQL to exclude detour table, got:\n%s", res.SQL.SQL)
	}
}

func TestCompositePKSyncInfersDegreeAndBlocksBypass(t *testing.T) {
	store := memory.NewEmptyMemoryStore()
	ctx := context.Background()

	if _, err := SyncRDSToGraphWithStore(ctx, store, store, &domain.SyncRDSRequest{}); err != nil {
		t.Fatalf("sync failed: %v", err)
	}

	grantedID := findDemoNodeID(t, store, "user_roles", "granted_at")
	grantedMatch, _ := store.MatchNode(ctx, &domain.Node{Id: grantedID})
	if len(grantedMatch.Nodes) == 0 || grantedMatch.Nodes[0].Degree != 2 {
		t.Fatalf("expected user_roles.granted_at auto-inferred degree=2, got %+v", grantedMatch.Nodes)
	}

	// Single start must NOT reach granted_at (no user_id <-> role_id bypass link)
	failRes, err := QueryPathWithStore(ctx, store, &domain.RelationQuery{
		StartFields: []string{"users.id"},
		EndFields:   []string{"user_roles.granted_at"},
		Max:         6,
	})
	if err != nil {
		t.Fatalf("QueryPathWithStore failed: %v", err)
	}
	if len(failRes.Paths) != 0 {
		t.Fatalf("expected 0 paths when starting only from users.id, got %d", len(failRes.Paths))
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
		t.Fatalf("expected 2 paths with dual starts after fresh RDS sync, got %d", len(okRes.Paths))
	}
	if okRes.SQL == nil || !strings.Contains(okRes.SQL.SQL, "FROM `users` AS `t0`") ||
		!strings.Contains(okRes.SQL.SQL, "LEFT JOIN `user_roles` AS `t1`") ||
		!strings.Contains(okRes.SQL.SQL, "LEFT JOIN `roles` AS `t2`") {
		t.Fatalf("expected sequential SQL aliases t0 -> t1 -> t2, got:\n%s", okRes.SQL.SQL)
	}
}

func TestExportAndImportGraphRoundTrip(t *testing.T) {
	src := memory.NewMemoryStore()
	dst := memory.NewEmptyMemoryStore()
	ctx := context.Background()

	snap, err := ExportGraphWithStore(ctx, src)
	if err != nil {
		t.Fatalf("ExportGraphWithStore failed: %v", err)
	}
	imp, err := ImportGraphWithStore(ctx, dst, snap)
	if err != nil {
		t.Fatalf("ImportGraphWithStore failed: %v", err)
	}
	if imp.ImportedNodes != len(snap.Nodes) || imp.ImportedRelations != len(snap.Relations) || imp.SkippedRelations != 0 {
		t.Fatalf("mismatch after import: %+v vs snap nodes=%d rels=%d", imp, len(snap.Nodes), len(snap.Relations))
	}

	// Verify degree=2 was preserved across export/import
	grantedID := findDemoNodeID(t, dst, "user_roles", "granted_at")
	match, _ := dst.MatchNode(ctx, &domain.Node{Id: grantedID})
	if len(match.Nodes) == 0 || match.Nodes[0].Degree != 2 {
		t.Fatalf("expected degree=2 preserved after import, got %+v", match.Nodes)
	}
}
