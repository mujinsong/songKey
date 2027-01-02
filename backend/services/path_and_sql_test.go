package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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

func TestSQLTriangleAllEdgesInOnAndDirectBidirectionalDedup(t *testing.T) {
	// 1. Triangle/diamond: t3 connects to BOTH t1 (a) and t2 (b).
	// When LEFT JOINing t3 last, both join edges with t1 and t2 must appear inside ON, NOT in WHERE.
	triangle := GenerateSQLFromPathResult([]int64{1}, []int64{6}, &domain.PathQueryResult{
		Paths: []domain.PathDetail{
			{
				Nodes: []domain.Node{
					{Id: 1, Label: "a", Name: "id"},
					{Id: 2, Label: "b", Name: "a_id"},
					{Id: 3, Label: "b", Name: "id"},
					{Id: 4, Label: "c", Name: "b_id"},
				},
				Relations: []domain.Relation{
					{Id: 10, FromNode: &domain.Node{Id: 1}, ToNode: &domain.Node{Id: 2}, Type: "FK"},
					{Id: 11, FromNode: &domain.Node{Id: 2}, ToNode: &domain.Node{Id: 3}, Type: "SAME_TABLE"},
					{Id: 12, FromNode: &domain.Node{Id: 3}, ToNode: &domain.Node{Id: 4}, Type: "FK"},
				},
			},
			{
				Nodes: []domain.Node{
					{Id: 1, Label: "a", Name: "id"},
					{Id: 5, Label: "c", Name: "a_id"},
					{Id: 6, Label: "c", Name: "val"},
				},
				Relations: []domain.Relation{
					{Id: 13, FromNode: &domain.Node{Id: 1}, ToNode: &domain.Node{Id: 5}, Type: "FK"},
					{Id: 14, FromNode: &domain.Node{Id: 5}, ToNode: &domain.Node{Id: 6}, Type: "SAME_TABLE"},
				},
			},
		},
	}, "LEFT")

	// When joining c as the 3rd table after a and b, wait: order is a (t0), b (t1), c (t2) or a, c, b depending on path order;
	// either way all bridge edges go into ON rather than WHERE.
	wherePart := ""
	if idx := strings.Index(triangle.SQL, "\nWHERE "); idx >= 0 {
		wherePart = triangle.SQL[idx:]
	}
	if strings.Contains(wherePart, "AND") {
		t.Fatalf("expected extra triangle join condition in ON, not leaked into WHERE:\n%s", triangle.SQL)
	}
	if !strings.Contains(triangle.SQL, " AND ") {
		t.Fatalf("expected combined ON ... AND ... condition for closing triangle:\n%s", triangle.SQL)
	}

	// 2. Direct Nodes/Relations fallback with bidirectional edges must not emit duplicate ON conditions
	directRes, err := GenerateSQLWithStore(context.Background(), memory.NewEmptyMemoryStore(), &domain.GenerateSQLRequest{
		JoinType: "LEFT",
		Nodes: []domain.Node{
			{Id: 1, Label: "users", Name: "id"},
			{Id: 2, Label: "orders", Name: "user_id"},
		},
		Relations: []domain.Relation{
			{Id: 1, FromNode: &domain.Node{Id: 1}, ToNode: &domain.Node{Id: 2}, Type: "FK"},
			{Id: 2, FromNode: &domain.Node{Id: 2}, ToNode: &domain.Node{Id: 1}, Type: "FK"},
		},
	})
	if err != nil {
		t.Fatalf("GenerateSQLWithStore failed: %v", err)
	}
	if strings.Contains(directRes.SQL, " AND ") {
		t.Fatalf("expected bidirectional edges in direct mode to deduplicate ON condition, got:\n%s", directRes.SQL)
	}
}

func TestMinimalCoveringPathsSmartPass2ExcludesUnrelatedDetour(t *testing.T) {
	p1 := domain.PathDetail{
		Nodes: []domain.Node{
			{Id: 1, Label: "s1", Name: "id", Degree: 1},
			{Id: 10, Label: "direct", Name: "s1_id", Degree: 1},
			{Id: 9, Label: "t", Name: "val", Degree: 1},
		},
		Relations: []domain.Relation{
			{Id: 101, FromNode: &domain.Node{Id: 1}, ToNode: &domain.Node{Id: 10}, Type: "FK"},
			{Id: 102, FromNode: &domain.Node{Id: 10}, ToNode: &domain.Node{Id: 9}, Type: "FK"},
		},
	}
	p2 := domain.PathDetail{
		Nodes: []domain.Node{
			{Id: 2, Label: "s2", Name: "id", Degree: 1},
			{Id: 5, Label: "c", Name: "k", Degree: 2},
			{Id: 9, Label: "t", Name: "val", Degree: 1},
		},
		Relations: []domain.Relation{
			{Id: 103, FromNode: &domain.Node{Id: 2}, ToNode: &domain.Node{Id: 5}, Type: "FK"},
			{Id: 104, FromNode: &domain.Node{Id: 5}, ToNode: &domain.Node{Id: 9}, Type: "FK"},
		},
	}
	pUnrelatedDetour := domain.PathDetail{
		Nodes: []domain.Node{
			{Id: 1, Label: "s1", Name: "id", Degree: 1},
			{Id: 3, Label: "detour", Name: "s1_id", Degree: 1},
			{Id: 9, Label: "t", Name: "val", Degree: 1},
		},
		Relations: []domain.Relation{
			{Id: 105, FromNode: &domain.Node{Id: 1}, ToNode: &domain.Node{Id: 3}, Type: "FK"},
			{Id: 106, FromNode: &domain.Node{Id: 3}, ToNode: &domain.Node{Id: 9}, Type: "FK"},
		},
	}
	pFeedC := domain.PathDetail{
		Nodes: []domain.Node{
			{Id: 1, Label: "s1", Name: "id", Degree: 1},
			{Id: 5, Label: "c", Name: "k", Degree: 2},
			{Id: 9, Label: "t", Name: "val", Degree: 1},
		},
		Relations: []domain.Relation{
			{Id: 107, FromNode: &domain.Node{Id: 1}, ToNode: &domain.Node{Id: 5}, Type: "FK"},
			{Id: 104, FromNode: &domain.Node{Id: 5}, ToNode: &domain.Node{Id: 9}, Type: "FK"},
		},
	}

	selected := SelectMinimalCoveringPaths([]int64{1, 2}, []domain.PathDetail{p1, p2, pUnrelatedDetour, pFeedC})
	if len(selected) != 3 {
		t.Fatalf("expected 3 paths (excluding unrelated detour), got %d", len(selected))
	}
	for _, p := range selected {
		for _, n := range p.Nodes {
			if n.Label == "detour" {
				t.Fatalf("smart Pass 2 should have skipped unrelated detour table")
			}
		}
	}
}

func TestMemoryStoreHardeningFixes(t *testing.T) {
	store := memory.NewEmptyMemoryStore()
	ctx := context.Background()

	n1Res, _ := store.CreateNode(ctx, &domain.Node{Label: "users", Name: "id", IsUnique: true})
	n2Res, _ := store.CreateNode(ctx, &domain.Node{Label: "orders", Name: "user_id"})
	n3Res, _ := store.CreateNode(ctx, &domain.Node{Label: "items", Name: "order_id"})
	id1 := n1Res.Nodes[0].Id
	id2 := n2Res.Nodes[0].Id
	id3 := n3Res.Nodes[0].Id

	relRes, _ := store.CreateRelation(ctx, &domain.Relation{
		FromNode:   &domain.Node{Id: id1},
		ToNode:     &domain.Node{Id: id2},
		Type:       "FK",
		Properties: map[string]string{"note": "orig"},
	})
	relID := relRes.Relations[0].Id
	_, _ = store.CreateRelation(ctx, &domain.Relation{
		FromNode: &domain.Node{Id: id2},
		ToNode:   &domain.Node{Id: id3},
		Type:     "FK",
	})

	// 1. Duplicate startIDs in QueryRawPaths must not duplicate paths
	paths, err := store.QueryRawPaths(ctx, []int64{id1, id1}, []int64{id2}, 1, 3, 10)
	if err != nil || len(paths) != 1 {
		t.Fatalf("expected 1 deduplicated path for duplicate startIDs, got %d (err=%v)", len(paths), err)
	}

	// 2. Cancelled context aborts QueryRawPaths
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := store.QueryRawPaths(canceledCtx, []int64{id1}, []int64{id2}, 1, 3, 10); err == nil {
		t.Fatalf("expected cancelled context error from QueryRawPaths")
	}

	// 3. SetNode and SetRelation are atomic on invalid property key
	if _, err := store.SetNode(ctx, &domain.Node{
		Id:         id1,
		Label:      "users",
		Properties: map[string]string{"good_key": "ok", "bad-key": "boom"},
	}); err == nil {
		t.Fatalf("expected validation error on bad-key")
	}
	checkN1, _ := store.MatchNode(ctx, &domain.Node{Id: id1})
	if _, leaked := checkN1.Nodes[0].Properties["good_key"]; leaked {
		t.Fatalf("SetNode partially mutated stored node properties on validation error")
	}

	if _, err := store.SetRelation(ctx, &domain.Relation{
		Id:         relID,
		Properties: map[string]string{"good_rel": "ok", "bad-key": "boom"},
	}); err == nil {
		t.Fatalf("expected validation error on relation bad-key")
	}
	checkR, _ := store.MatchRelation(ctx, &domain.Relation{Id: relID})
	if _, leaked := checkR.Relations[0].Properties["good_rel"]; leaked {
		t.Fatalf("SetRelation partially mutated stored relation properties on validation error")
	}

	// 4. MatchRelation uses live node metadata after SetNode and respects FromNode.Name / Degree selectors
	if _, err := store.SetNode(ctx, &domain.Node{Id: id1, Label: "users", Name: "account_id", Degree: 2}); err != nil {
		t.Fatalf("SetNode failed: %v", err)
	}
	liveMatch, err := store.MatchRelation(ctx, &domain.Relation{Id: -1, FromNode: &domain.Node{Id: -1, Name: "account_id"}})
	if err != nil || len(liveMatch.Relations) != 1 || liveMatch.Relations[0].Id != relID {
		t.Fatalf("expected MatchRelation by updated FromNode.Name to find rel %d only, got %+v (err=%v)", relID, liveMatch, err)
	}
	noneMatch, err := store.MatchRelation(ctx, &domain.Relation{Id: -1, FromNode: &domain.Node{Id: -1, Name: "nonexistent_field"}})
	if err != nil || len(noneMatch.Relations) != 0 {
		t.Fatalf("expected 0 relations matching FromNode.Name=nonexistent_field, got %d (err=%v)", len(noneMatch.Relations), err)
	}

	// 5. DeleteRelations with FromNode.Name selector deletes only the matching relation
	delRes, err := store.DeleteRelations(ctx, &domain.DeleteRelationsRequest{
		Relations: []*domain.Relation{{Id: -1, FromNode: &domain.Node{Id: -1, Name: "nonexistent_field"}}},
	})
	if err != nil || len(delRes.Relations) != 0 {
		t.Fatalf("expected 0 deleted relations for non-matching Name selector, got %d (err=%v)", len(delRes.Relations), err)
	}
}

func TestFilterPathsByDegreeRejectsMutualCyclicBootstrapping(t *testing.T) {
	// S1 -> A(deg=2), S2 -> B(deg=2), A <-> B, A -> T, B -> T
	// Total raw in-degree of A and B is 2, but only 1 edge to each comes from start nodes {1, 5}.
	raw := []domain.RawPath{
		{
			Nodes: []domain.Node{
				{Id: 1, Label: "s1", Name: "id", Degree: 1},
				{Id: 2, Label: "a", Name: "k", Degree: 2},
				{Id: 3, Label: "b", Name: "k", Degree: 2},
				{Id: 4, Label: "t", Name: "val", Degree: 1},
			},
			Relations: []domain.Relation{
				{Id: 1, FromNode: &domain.Node{Id: 1}, ToNode: &domain.Node{Id: 2}, Type: "FK"},
				{Id: 2, FromNode: &domain.Node{Id: 2}, ToNode: &domain.Node{Id: 3}, Type: "FK"},
				{Id: 3, FromNode: &domain.Node{Id: 3}, ToNode: &domain.Node{Id: 4}, Type: "FK"},
			},
		},
		{
			Nodes: []domain.Node{
				{Id: 5, Label: "s2", Name: "id", Degree: 1},
				{Id: 3, Label: "b", Name: "k", Degree: 2},
				{Id: 2, Label: "a", Name: "k", Degree: 2},
				{Id: 4, Label: "t", Name: "val", Degree: 1},
			},
			Relations: []domain.Relation{
				{Id: 4, FromNode: &domain.Node{Id: 5}, ToNode: &domain.Node{Id: 3}, Type: "FK"},
				{Id: 5, FromNode: &domain.Node{Id: 3}, ToNode: &domain.Node{Id: 2}, Type: "FK"},
				{Id: 6, FromNode: &domain.Node{Id: 2}, ToNode: &domain.Node{Id: 4}, Type: "FK"},
			},
		},
	}

	filtered := FilterPathsByDegree([]int64{1, 5}, raw)
	if len(filtered.Paths) != 0 {
		t.Fatalf("expected forward reachability filter to reject mutually bootstrapping cycle, got %d paths", len(filtered.Paths))
	}
}

func TestSelfJoinSameColumnStartAndEndUsesDistinctAliases(t *testing.T) {
	empID := domain.Node{Id: 1, Label: "employees", Name: "id"}
	res := GenerateSQLWithDialect([]int64{1}, []int64{1}, &domain.PathQueryResult{
		Nodes: []domain.Node{empID},
		Paths: []domain.PathDetail{
			{
				Nodes: []domain.Node{empID, empID},
				Relations: []domain.Relation{
					{Id: 10, FromNode: &empID, ToNode: &empID, Type: "FK"},
				},
			},
		},
	}, "LEFT", "mysql")

	if !strings.Contains(res.SQL, "SELECT `t1`.`id`") {
		t.Fatalf("expected SELECT to target t1.id, got:\n%s", res.SQL)
	}
	if !strings.Contains(res.SQL, "FROM `employees` AS `t0`") || !strings.Contains(res.SQL, "LEFT JOIN `employees` AS `t1`") {
		t.Fatalf("expected distinct self-join aliases t0 and t1, got:\n%s", res.SQL)
	}
	if !strings.Contains(res.SQL, "WHERE `t0`.`id` = ?") {
		t.Fatalf("expected WHERE to filter start alias t0.id, got:\n%s", res.SQL)
	}
}

func TestPerPathSQLIncludesCompositeDegreeDependencies(t *testing.T) {
	store := memory.NewMemoryStore()
	res, err := QueryPathWithStore(context.Background(), store, &domain.RelationQuery{
		StartFields: []string{"users.id", "roles.id"},
		EndFields:   []string{"user_roles.granted_at"},
		Max:         6,
	})
	if err != nil {
		t.Fatalf("QueryPathWithStore failed: %v", err)
	}
	if len(res.Paths) != 2 {
		t.Fatalf("expected 2 paths, got %d", len(res.Paths))
	}
	for i, p := range res.Paths {
		for _, tbl := range []string{"`users`", "`roles`", "`user_roles`"} {
			if !strings.Contains(p.SQL, tbl) {
				t.Fatalf("expected per-path SQL [%d] to include composite dependency %s, got:\n%s", i, tbl, p.SQL)
			}
		}
	}
}

func TestGenerateSQLDirectFallbackResolvesFieldNames(t *testing.T) {
	res, err := GenerateSQLWithStore(context.Background(), nil, &domain.GenerateSQLRequest{
		StartFields: []string{"users.id"},
		EndFields:   []string{"orders.order_no"},
		JoinType:    "INNER",
		Nodes: []domain.Node{
			{Id: 1, Label: "users", Name: "id"},
			{Id: 2, Label: "orders", Name: "user_id"},
			{Id: 3, Label: "orders", Name: "order_no"},
		},
		Relations: []domain.Relation{
			{Id: 10, FromNode: &domain.Node{Id: 1}, ToNode: &domain.Node{Id: 2}, Type: "FK"},
			{Id: 11, FromNode: &domain.Node{Id: 2}, ToNode: &domain.Node{Id: 3}, Type: "SAME_TABLE"},
		},
	})
	if err != nil {
		t.Fatalf("GenerateSQLWithStore direct fallback failed: %v", err)
	}
	if !strings.Contains(res.SQL, "SELECT `t1`.`order_no`") || !strings.Contains(res.SQL, "WHERE `t0`.`id` = ?") {
		t.Fatalf("expected resolved start/end field names in direct SQL, got:\n%s", res.SQL)
	}
	if len(res.Steps) == 0 {
		t.Fatalf("expected populated derivation steps in direct SQL mode, got %+v", res)
	}
}

func TestZeroHopSameColumnQueryAndLegacyFromToNode(t *testing.T) {
	store := memory.NewMemoryStore()
	ctx := context.Background()

	// 1. Zero-hop query where start and end are the exact same column
	zeroRes, err := QueryPathWithStore(ctx, store, &domain.RelationQuery{
		StartFields: []string{"users.id"},
		EndFields:   []string{"users.id"},
		Max:         4,
	})
	if err != nil {
		t.Fatalf("zero-hop QueryPathWithStore failed: %v", err)
	}
	if len(zeroRes.Paths) == 0 {
		t.Fatalf("expected zero-hop path for users.id -> users.id")
	}
	if zeroRes.SQL == nil || !strings.Contains(zeroRes.SQL.SQL, "SELECT `t0`.`id`") ||
		!strings.Contains(zeroRes.SQL.SQL, "FROM `users` AS `t0`") ||
		!strings.Contains(zeroRes.SQL.SQL, "WHERE `t0`.`id` = ?;") {
		t.Fatalf("unexpected zero-hop SQL: %+v", zeroRes.SQL)
	}
	if len(zeroRes.Paths[0].Steps) == 0 || !strings.Contains(zeroRes.Paths[0].Steps[0], "起点即终点") {
		t.Fatalf("expected zero-hop step annotation, got %+v", zeroRes.Paths[0].Steps)
	}

	// 2. Legacy FromNode / ToNode selectors work seamlessly
	legacyRes, err := QueryPathWithStore(ctx, store, &domain.RelationQuery{
		FromNode: &domain.Node{Id: -1, Label: "users", Name: "id"},
		ToNode:   &domain.Node{Id: -1, Label: "orders", Name: "order_no"},
		Max:      6,
	})
	if err != nil {
		t.Fatalf("legacy FromNode/ToNode QueryPathWithStore failed: %v", err)
	}
	if len(legacyRes.Paths) == 0 {
		t.Fatalf("expected path via legacy FromNode/ToNode selectors")
	}
}

func TestDuplicateNodePreventionIdempotentCreateRelationAndReplaceProperties(t *testing.T) {
	store := memory.NewMemoryStore()
	ctx := context.Background()

	// 1. Duplicate (label, name) CreateNode rejected with ErrDuplicateNode
	if _, err := store.CreateNode(ctx, &domain.Node{Label: "users", Name: "email"}); !errors.Is(err, domain.ErrDuplicateNode) {
		t.Fatalf("expected ErrDuplicateNode on duplicate users.email, got %v", err)
	}

	// 2. Invalid column name rejected
	if _, err := store.CreateNode(ctx, &domain.Node{Label: "users", Name: "bad-col"}); err == nil {
		t.Fatalf("expected validation error on invalid column name bad-col")
	}

	// 3. SetNode rename collision rejected without mutating stored node
	emailID := findDemoNodeID(t, store, "users", "email")
	if _, err := store.SetNode(ctx, &domain.Node{Id: emailID, Label: "users", Name: "username"}); !errors.Is(err, domain.ErrDuplicateNode) {
		t.Fatalf("expected ErrDuplicateNode renaming users.email -> users.username, got %v", err)
	}
	checkEmail, _ := store.MatchNode(ctx, &domain.Node{Id: emailID})
	if len(checkEmail.Nodes) != 1 || checkEmail.Nodes[0].DisplayName() != "email" {
		t.Fatalf("expected users.email unchanged after rejected rename, got %+v", checkEmail.Nodes)
	}

	// 4. CreateRelation is idempotent on identical (from, to, type)
	ordersID := findDemoNodeID(t, store, "orders", "order_no")
	r1, err := store.CreateRelation(ctx, &domain.Relation{
		FromNode:   &domain.Node{Id: emailID},
		ToNode:     &domain.Node{Id: ordersID},
		Type:       "CUSTOM_FK",
		Properties: map[string]string{"note": "first"},
	})
	if err != nil || len(r1.Relations) != 1 {
		t.Fatalf("first CreateRelation failed: %+v (err=%v)", r1, err)
	}
	r2, err := store.CreateRelation(ctx, &domain.Relation{
		FromNode:   &domain.Node{Id: emailID},
		ToNode:     &domain.Node{Id: ordersID},
		Type:       "CUSTOM_FK",
		Properties: map[string]string{"note": "second", "extra": "v"},
	})
	if err != nil || len(r2.Relations) != 1 || r2.Relations[0].Id != r1.Relations[0].Id {
		t.Fatalf("expected idempotent CreateRelation returning same edge id %d, got %+v (err=%v)", r1.Relations[0].Id, r2, err)
	}
	if r2.Relations[0].Properties["note"] != "second" || r2.Relations[0].Properties["extra"] != "v" {
		t.Fatalf("expected merged properties on idempotent CreateRelation, got %+v", r2.Relations[0].Properties)
	}

	// 5. SetNode / SetRelation ReplaceProperties: false merges, ReplaceProperties: true deletes omitted keys
	if _, err := store.SetNode(ctx, &domain.Node{Id: emailID, Label: "users", Name: "email", Properties: map[string]string{"k1": "v1", "k2": "v2"}}); err != nil {
		t.Fatalf("SetNode merge failed: %v", err)
	}
	if _, err := store.SetNode(ctx, &domain.Node{Id: emailID, Label: "users", Name: "email", Properties: map[string]string{"k3": "v3"}}); err != nil {
		t.Fatalf("SetNode merge 2 failed: %v", err)
	}
	afterMerge, _ := store.MatchNode(ctx, &domain.Node{Id: emailID})
	if afterMerge.Nodes[0].Properties["k1"] != "v1" || afterMerge.Nodes[0].Properties["k3"] != "v3" {
		t.Fatalf("expected merge to preserve k1 and add k3, got %+v", afterMerge.Nodes[0].Properties)
	}
	afterRep, err := store.SetNode(ctx, &domain.Node{
		Id:                emailID,
		Label:             "users",
		Name:              "email",
		ReplaceProperties: true,
		Properties:        map[string]string{"only_key": "yes"},
	})
	if err != nil {
		t.Fatalf("SetNode replace failed: %v", err)
	}
	if _, hasOld := afterRep.Nodes[0].Properties["k1"]; hasOld || afterRep.Nodes[0].Properties["only_key"] != "yes" {
		t.Fatalf("expected ReplaceProperties to remove k1 and keep only_key, got %+v", afterRep.Nodes[0].Properties)
	}

	relID := r1.Relations[0].Id
	afterRelMerge, err := store.SetRelation(ctx, &domain.Relation{
		Id:         relID,
		Properties: map[string]string{"keep_merge": "1"},
	})
	if err != nil || afterRelMerge.Relations[0].Properties["note"] != "second" || afterRelMerge.Relations[0].Properties["keep_merge"] != "1" {
		t.Fatalf("expected SetRelation merge to keep note=second, got %+v (err=%v)", afterRelMerge, err)
	}
	afterRelRep, err := store.SetRelation(ctx, &domain.Relation{
		Id:                relID,
		ReplaceProperties: true,
		Properties:        map[string]string{"fresh": "2"},
	})
	if err != nil {
		t.Fatalf("SetRelation replace failed: %v", err)
	}
	if _, hasOld := afterRelRep.Relations[0].Properties["note"]; hasOld || afterRelRep.Relations[0].Properties["fresh"] != "2" {
		t.Fatalf("expected SetRelation ReplaceProperties to remove note and keep fresh, got %+v", afterRelRep.Relations[0].Properties)
	}
}

func TestIsDirectEnforcesOneHopEvenWithExplicitMinMax(t *testing.T) {
	store := memory.NewMemoryStore()
	ctx := context.Background()

	// Multi-hop users.id -> categories.name must return 0 paths when IsDirect is true even if Min/Max are explicit
	multiRes, err := QueryPathWithStore(ctx, store, &domain.RelationQuery{
		StartFields: []string{"users.id"},
		EndFields:   []string{"categories.name"},
		Min:         1,
		Max:         8,
		IsDirect:    true,
	})
	if err != nil {
		t.Fatalf("unexpected error for IsDirect multi-hop query: %v", err)
	}
	if len(multiRes.Paths) != 0 {
		t.Fatalf("expected 0 paths for IsDirect=true multi-hop query, got %d", len(multiRes.Paths))
	}

	// 1-hop orders.user_id -> users.id succeeds when IsDirect is true
	oneHop, err := QueryPathWithStore(ctx, store, &domain.RelationQuery{
		StartFields: []string{"orders.user_id"},
		EndFields:   []string{"users.id"},
		Min:         1,
		Max:         8,
		IsDirect:    true,
	})
	if err != nil || len(oneHop.Paths) != 1 || len(oneHop.Paths[0].Relations) != 1 {
		t.Fatalf("expected 1 direct path for orders.user_id -> users.id, got %+v (err=%v)", oneHop, err)
	}

	// Min > 1 with IsDirect=true returns validation error
	if _, err := QueryPathWithStore(ctx, store, &domain.RelationQuery{
		StartFields: []string{"orders.user_id"},
		EndFields:   []string{"users.id"},
		Min:         2,
		Max:         4,
		IsDirect:    true,
	}); err == nil {
		t.Fatalf("expected error when min > 1 with is_direct=true")
	}
}

func TestQueryRawPathsPrunesAlreadyVisitedTargets(t *testing.T) {
	store := memory.NewMemoryStore()
	ctx := context.Background()
	usersID := findDemoNodeID(t, store, "users", "id")

	// start == end: visited target already visited at depth 0, so no >=1 hop simple path exists
	paths, err := store.QueryRawPaths(ctx, []int64{usersID}, []int64{usersID}, 1, 15, 200)
	if err != nil {
		t.Fatalf("QueryRawPaths start==end failed: %v", err)
	}
	if len(paths) != 0 {
		t.Fatalf("expected 0 non-zero-hop simple paths when start==end, got %d", len(paths))
	}

	// Non-existent end ID returns empty immediately
	missingPaths, err := store.QueryRawPaths(ctx, []int64{usersID}, []int64{999999}, 1, 10, 200)
	if err != nil || len(missingPaths) != 0 {
		t.Fatalf("expected 0 paths for missing end ID, got %d (err=%v)", len(missingPaths), err)
	}
}

func TestClearGraphAndAtomicReplaceImport(t *testing.T) {
	store := memory.NewMemoryStore()
	ctx := context.Background()

	before, err := store.GetAllGraph(ctx)
	if err != nil || len(before.Nodes) == 0 || len(before.Relations) == 0 {
		t.Fatalf("expected pre-seeded demo graph, got err=%v nodes=%d rels=%d", err, len(before.Nodes), len(before.Relations))
	}
	var maxPreID int64
	for _, nd := range before.Nodes {
		if nd.Id > maxPreID {
			maxPreID = nd.Id
		}
	}
	for _, rel := range before.Relations {
		if rel.Id > maxPreID {
			maxPreID = rel.Id
		}
	}

	// Malformed replace snapshot must fail atomically WITHOUT clearing existing data
	if _, err := ImportGraphWithStore(ctx, store, &domain.GraphSnapshot{
		Mode: "replace",
		Nodes: []domain.Node{
			{Id: 1, Label: "good_tbl", Name: "id"},
			{Id: 2, Label: "bad;tbl", Name: "id"},
		},
	}); err == nil {
		t.Fatalf("expected invalid identifier error on malformed replace snapshot")
	}
	afterFail, _ := store.GetAllGraph(ctx)
	if len(afterFail.Nodes) != len(before.Nodes) || len(afterFail.Relations) != len(before.Relations) {
		t.Fatalf("malformed replace snapshot must not clear existing graph: before=%d/%d after=%d/%d",
			len(before.Nodes), len(before.Relations), len(afterFail.Nodes), len(afterFail.Relations))
	}

	// Valid replace snapshot replaces graph cleanly
	impRes, err := ImportGraphWithStore(ctx, store, &domain.GraphSnapshot{
		Mode: "replace",
		Nodes: []domain.Node{
			{Id: 10, Label: "alpha", Name: "id", IsUnique: true},
			{Id: 11, Label: "beta", Name: "alpha_id"},
		},
		Relations: []domain.Relation{
			{FromNode: &domain.Node{Id: 11}, ToNode: &domain.Node{Id: 10}, Type: "FK", ToNodeIsUnique: true},
		},
	})
	if err != nil {
		t.Fatalf("replace import failed: %v", err)
	}
	if impRes.ImportedNodes != 2 || impRes.ImportedRelations != 1 {
		t.Fatalf("unexpected replace import result: %+v", impRes)
	}
	afterRep, _ := store.GetAllGraph(ctx)
	if len(afterRep.Nodes) != 2 || len(afterRep.Relations) != 1 {
		t.Fatalf("expected 2 nodes and 1 relation after replace import, got %d/%d", len(afterRep.Nodes), len(afterRep.Relations))
	}
	for _, nd := range afterRep.Nodes {
		if nd.Id <= maxPreID {
			t.Fatalf("expected monotonic node ID > %d after ClearGraph, got %d", maxPreID, nd.Id)
		}
	}

	// ClearGraphWithStore deletes everything and reports exact counts
	clrRes, err := ClearGraphWithStore(ctx, store)
	if err != nil {
		t.Fatalf("ClearGraphWithStore failed: %v", err)
	}
	if clrRes.DeletedNodes != 2 || clrRes.DeletedRelations != 1 {
		t.Fatalf("unexpected clear counts: %+v", clrRes)
	}
	afterClear, _ := store.GetAllGraph(ctx)
	if len(afterClear.Nodes) != 0 || len(afterClear.Relations) != 0 {
		t.Fatalf("expected empty graph after clear, got %d/%d", len(afterClear.Nodes), len(afterClear.Relations))
	}

	// Invalid mode rejected
	if _, err := ImportGraphWithStore(ctx, store, &domain.GraphSnapshot{Mode: "overwrite"}); err == nil {
		t.Fatalf("expected error on invalid import mode")
	}
}

func TestMultiStartLeftJoinEmitsNullFilterWarning(t *testing.T) {
	store := memory.NewMemoryStore()
	ctx := context.Background()

	leftRes, err := QueryPathWithStore(ctx, store, &domain.RelationQuery{
		StartFields: []string{"users.id", "roles.id"},
		EndFields:   []string{"user_roles.granted_at"},
		Max:         6,
		JoinType:    "LEFT",
	})
	if err != nil {
		t.Fatalf("LEFT query failed: %v", err)
	}
	if leftRes.SQL == nil || len(leftRes.SQL.Warnings) == 0 {
		t.Fatalf("expected LEFT JOIN multi-start WHERE warning, got %+v", leftRes.SQL)
	}
	foundWarn := false
	for _, w := range leftRes.SQL.Warnings {
		if strings.Contains(w, "LEFT JOIN") && strings.Contains(w, "roles.id") {
			foundWarn = true
			break
		}
	}
	if !foundWarn {
		t.Fatalf("expected warning mentioning roles.id in LEFT JOIN, got %v", leftRes.SQL.Warnings)
	}

	innerRes, err := QueryPathWithStore(ctx, store, &domain.RelationQuery{
		StartFields: []string{"users.id", "roles.id"},
		EndFields:   []string{"user_roles.granted_at"},
		Max:         6,
		JoinType:    "INNER",
	})
	if err != nil {
		t.Fatalf("INNER query failed: %v", err)
	}
	if innerRes.SQL != nil && len(innerRes.SQL.Warnings) != 0 {
		t.Fatalf("expected no LEFT JOIN warning for INNER JOIN, got %v", innerRes.SQL.Warnings)
	}
}

func TestDirectSubgraphSelfJoinAndLabelNameCreateRelationAndNegativeIDGuard(t *testing.T) {
	// 1. Direct-subgraph SQL generation for self-join FK -> SAME_TABLE emits distinct t0 / t1 aliases
	directSelf, err := GenerateSQLWithStore(context.Background(), nil, &domain.GenerateSQLRequest{
		StartNode: []int64{1},
		EndNode:   []int64{3},
		JoinType:  "LEFT",
		Nodes: []domain.Node{
			{Id: 1, Label: "employees", Name: "manager_id"},
			{Id: 2, Label: "employees", Name: "id"},
			{Id: 3, Label: "employees", Name: "name"},
		},
		Relations: []domain.Relation{
			{Id: 10, FromNode: &domain.Node{Id: 1}, ToNode: &domain.Node{Id: 2}, Type: "FK"},
			{Id: 11, FromNode: &domain.Node{Id: 2}, ToNode: &domain.Node{Id: 3}, Type: "SAME_TABLE"},
		},
	})
	if err != nil {
		t.Fatalf("direct self-join GenerateSQLWithStore failed: %v", err)
	}
	if !strings.Contains(directSelf.SQL, "LEFT JOIN `employees` AS `t1`") ||
		!strings.Contains(directSelf.SQL, "SELECT `t1`.`name`") ||
		!strings.Contains(directSelf.SQL, "ON `t0`.`manager_id` = `t1`.`id`") {
		t.Fatalf("unexpected direct self-join SQL:\n%s", directSelf.SQL)
	}

	// 2. CreateRelationWithStore resolves (Label, Name) endpoints when Id < 0 and rejects missing fields
	store := memory.NewMemoryStore()
	ctx := context.Background()
	relRes, err := CreateRelationWithStore(ctx, store, &domain.Relation{
		FromNode: &domain.Node{Id: -1, Label: "orders", Name: "order_no"},
		ToNode:   &domain.Node{Id: -1, Label: "users", Name: "email"},
		Type:     "CUSTOM_LINK",
	})
	if err != nil || len(relRes.Relations) != 1 {
		t.Fatalf("expected (label, name) CreateRelationWithStore to succeed, got %+v (err=%v)", relRes, err)
	}
	if _, err := CreateRelationWithStore(ctx, store, &domain.Relation{
		FromNode: &domain.Node{Id: -1, Label: "orders", Name: "missing_col"},
		ToNode:   &domain.Node{Id: -1, Label: "users", Name: "email"},
		Type:     "CUSTOM_LINK",
	}); err == nil {
		t.Fatalf("expected error for missing (label, name) endpoint")
	}

	// 3. Negative IDs rejected explicitly in QueryPathWithStore and GenerateSQLWithStore
	if _, err := QueryPathWithStore(ctx, store, &domain.RelationQuery{
		StartNode: []int64{-5},
		EndNode:   []int64{1},
	}); err == nil || !strings.Contains(err.Error(), "node id must be >= 0") {
		t.Fatalf("expected negative start_node error in QueryPathWithStore, got %v", err)
	}
	if _, err := GenerateSQLWithStore(ctx, nil, &domain.GenerateSQLRequest{
		StartNode: []int64{-5},
		EndNode:   []int64{1},
		Nodes:     []domain.Node{{Id: 1, Label: "users", Name: "id"}},
	}); err == nil || !strings.Contains(err.Error(), "node id must be >= 0") {
		t.Fatalf("expected negative start_node error in GenerateSQLWithStore, got %v", err)
	}
}

func TestMultiStartFairQuotaPreventsDegreeStarvation(t *testing.T) {
	// 1. Built-in demo graph: even with Limit=1, fair per-start quota ensures both users.id and roles.id
	// contribute paths to user_roles.granted_at (degree=2).
	demo := memory.NewMemoryStore()
	ctx := context.Background()
	demoRes, err := QueryPathWithStore(ctx, demo, &domain.RelationQuery{
		StartFields: []string{"users.id", "roles.id"},
		EndFields:   []string{"user_roles.granted_at"},
		Max:         6,
		Limit:       1,
	})
	if err != nil {
		t.Fatalf("QueryPathWithStore demo failed: %v", err)
	}
	if len(demoRes.Paths) != 2 {
		t.Fatalf("expected 2 converging paths with Limit=1 fair multi-start quota, got %d", len(demoRes.Paths))
	}

	// 2. Synthetic store: s1 has 20 short 2-hop paths to other_target plus 1 path to comp.val (degree=2);
	// s2 only has a 3-hop path to comp.val (degree=2). With Limit=10, comp.val must NOT be starved.
	store := memory.NewEmptyMemoryStore()
	s1, _ := store.MergeFieldNode(ctx, &domain.Node{Label: "s1", Name: "id", IsUnique: true})
	s2, _ := store.MergeFieldNode(ctx, &domain.Node{Label: "s2", Name: "id", IsUnique: true})
	other, _ := store.MergeFieldNode(ctx, &domain.Node{Label: "other", Name: "val"})
	comp, _ := store.MergeFieldNode(ctx, &domain.Node{Label: "comp", Name: "val", Degree: 2})
	hopA, _ := store.MergeFieldNode(ctx, &domain.Node{Label: "hop", Name: "a"})
	hopB, _ := store.MergeFieldNode(ctx, &domain.Node{Label: "hop", Name: "b"})

	for i := 0; i < 20; i++ {
		mid, _ := store.MergeFieldNode(ctx, &domain.Node{Label: "mid", Name: string(rune('a' + i))})
		_, _ = store.MergeRelation(ctx, s1.Id, mid.Id, "FK", nil, false)
		_, _ = store.MergeRelation(ctx, mid.Id, other.Id, "FK", nil, false)
	}
	_, _ = store.MergeRelation(ctx, s1.Id, comp.Id, "FK", nil, false)
	_, _ = store.MergeRelation(ctx, s2.Id, hopA.Id, "FK", nil, false)
	_, _ = store.MergeRelation(ctx, hopA.Id, hopB.Id, "FK", nil, false)
	_, _ = store.MergeRelation(ctx, hopB.Id, comp.Id, "FK", nil, false)

	res, err := QueryPathWithStore(ctx, store, &domain.RelationQuery{
		StartNode: []int64{s1.Id, s2.Id},
		EndNode:   []int64{other.Id, comp.Id},
		Max:       6,
		Limit:     10,
	})
	if err != nil {
		t.Fatalf("synthetic QueryPathWithStore failed: %v", err)
	}
	reachedComp := false
	for _, p := range res.Paths {
		if len(p.Nodes) > 0 && p.Nodes[len(p.Nodes)-1].Id == comp.Id {
			reachedComp = true
			break
		}
	}
	if !reachedComp {
		t.Fatalf("expected fair multi-start quota to preserve degree=2 target comp.val, got %d paths", len(res.Paths))
	}
}

func TestIncrementalSnapshotMergeLinksExistingNodesAndDeduplicates(t *testing.T) {
	store := memory.NewEmptyMemoryStore()
	ctx := context.Background()

	if _, err := store.MergeFieldNode(ctx, &domain.Node{Label: "users", Name: "id", IsUnique: true}); err != nil {
		t.Fatalf("seed users.id failed: %v", err)
	}

	// Partial snapshot: duplicate invoices.user_id node entries + edge referencing existing users.id (absent from snapshot.Nodes)
	res, err := ImportGraphWithStore(ctx, store, &domain.GraphSnapshot{
		Mode: "merge",
		Nodes: []domain.Node{
			{Id: 100, Label: "invoices", Name: "user_id", Properties: map[string]string{"note": "v1"}},
			{Id: 101, Label: "invoices", Name: "user_id", Properties: map[string]string{"note": "v2"}},
		},
		Relations: []domain.Relation{
			{
				FromNode:       &domain.Node{Id: 100, Label: "invoices", Name: "user_id"},
				ToNode:         &domain.Node{Id: 999, Label: "users", Name: "id"},
				Type:           "FK",
				ToNodeIsUnique: true,
			},
			{
				FromNode:       &domain.Node{Id: 101, Label: "invoices", Name: "user_id"},
				ToNode:         &domain.Node{Id: 999, Label: "users", Name: "id"},
				Type:           "FK",
				ToNodeIsUnique: true,
			},
		},
	})
	if err != nil {
		t.Fatalf("incremental merge import failed: %v", err)
	}
	if res.ImportedNodes != 1 || res.ImportedRelations != 1 || res.SkippedRelations != 0 {
		t.Fatalf("expected deduplicated 1 node, 1 relation, 0 skipped; got %+v", res)
	}

	qRes, err := QueryPathWithStore(ctx, store, &domain.RelationQuery{
		StartFields: []string{"invoices.user_id"},
		EndFields:   []string{"users.id"},
		Max:         3,
	})
	if err != nil || len(qRes.Paths) != 1 {
		t.Fatalf("expected reachable path invoices.user_id -> users.id after incremental merge, got %+v (err=%v)", qRes, err)
	}
}

func TestPartialUnreachableEndpointWarningsZeroHopSQLStepsAndSetNodeByLabelName(t *testing.T) {
	store := memory.NewMemoryStore()
	ctx := context.Background()

	// 1. Partial unreachable endpoint emits warning naming omitted user_roles.granted_at
	partialRes, err := QueryPathWithStore(ctx, store, &domain.RelationQuery{
		StartFields: []string{"users.id"},
		EndFields:   []string{"orders.order_no", "user_roles.granted_at"},
		Max:         6,
	})
	if err != nil {
		t.Fatalf("partial QueryPathWithStore failed: %v", err)
	}
	if partialRes.SQL == nil || !strings.Contains(partialRes.SQL.SQL, "order_no") {
		t.Fatalf("expected valid SQL for reachable orders.order_no, got %+v", partialRes.SQL)
	}
	foundOmitted := false
	for _, w := range partialRes.SQL.Warnings {
		if strings.Contains(w, "user_roles.granted_at") {
			foundOmitted = true
			break
		}
	}
	if !foundOmitted {
		t.Fatalf("expected warning mentioning omitted user_roles.granted_at, got %v", partialRes.SQL.Warnings)
	}

	// 2. Zero-hop query populates SQL.Steps
	zeroRes, err := QueryPathWithStore(ctx, store, &domain.RelationQuery{
		StartFields: []string{"users.id"},
		EndFields:   []string{"users.id"},
		Max:         4,
	})
	if err != nil {
		t.Fatalf("zero-hop query failed: %v", err)
	}
	if zeroRes.SQL == nil || len(zeroRes.SQL.Steps) == 0 || !strings.Contains(zeroRes.SQL.Steps[0], "起点即终点") {
		t.Fatalf("expected non-empty zero-hop SQL.Steps, got %+v", zeroRes.SQL)
	}

	// 3. SetNodeWithStore resolves (Label, Name) when Id < 0 and rejects missing fields
	updated, err := SetNodeWithStore(ctx, store, &domain.Node{
		Id:     -1,
		Label:  "orders",
		Name:   "total_amount",
		Degree: 3,
	})
	if err != nil || len(updated.Nodes) != 1 || updated.Nodes[0].Degree != 3 {
		t.Fatalf("expected SetNodeWithStore by (label, name) to set degree=3, got %+v (err=%v)", updated, err)
	}
	if _, err := SetNodeWithStore(ctx, store, &domain.Node{
		Id:    -1,
		Label: "orders",
		Name:  "nonexistent_col",
	}); err == nil {
		t.Fatalf("expected error for missing (label, name) in SetNodeWithStore")
	}

	// 4. Negative degree rejected on CreateNode and SetNode
	if _, err := store.CreateNode(ctx, &domain.Node{Label: "orders", Name: "neg_deg", Degree: -2}); err == nil {
		t.Fatalf("expected error on negative degree in CreateNode")
	}
	if _, err := store.SetNode(ctx, &domain.Node{Id: updated.Nodes[0].Id, Label: "orders", Name: "total_amount", Degree: -2}); err == nil {
		t.Fatalf("expected error on negative degree in SetNode")
	}
}

func TestIntermediateNodeDoesNotLeakIntoSelectOrWhereAndDirectMultiColSelfJoin(t *testing.T) {
	// 1. Path-query mode: intermediate nodes orders.id (end) and orders.user_id (start)
	//    that lack any >=9-hop valid path must NOT leak into SELECT or WHERE.
	store := memory.NewMemoryStore()
	ctx := context.Background()
	res, err := QueryPathWithStore(ctx, store, &domain.RelationQuery{
		StartFields: []string{"users.id", "orders.user_id"},
		EndFields:   []string{"orders.id", "categories.name"},
		Min:         9,
		Max:         10,
	})
	if err != nil {
		t.Fatalf("QueryPathWithStore failed: %v", err)
	}
	if len(res.Paths) == 0 || res.SQL == nil {
		t.Fatalf("expected at least one >=9-hop path users.id -> categories.name, got %+v", res)
	}
	sqlText := res.SQL.SQL
	selectLine := strings.Split(sqlText, "\n")[0]
	if strings.Contains(selectLine, ".`id`") {
		t.Fatalf("expected intermediate orders.id omitted from SELECT, got:\n%s", sqlText)
	}
	if strings.Contains(sqlText, "`user_id` = ?") {
		t.Fatalf("expected unused start orders.user_id omitted from WHERE, got:\n%s", sqlText)
	}
	joinedWarn := strings.Join(res.SQL.Warnings, "\n")
	if !strings.Contains(joinedWarn, "orders.id") || !strings.Contains(joinedWarn, "orders.user_id") {
		t.Fatalf("expected warnings naming omitted orders.id and orders.user_id, got %v", res.SQL.Warnings)
	}

	// 2. Direct-subgraph multi-column bidirectional self-join
	directSelf, err := GenerateSQLWithStore(ctx, nil, &domain.GenerateSQLRequest{
		StartNode: []int64{2},
		EndNode:   []int64{3},
		JoinType:  "LEFT",
		Nodes: []domain.Node{
			{Id: 1, Label: "employees", Name: "manager_id"},
			{Id: 2, Label: "employees", Name: "id"},
			{Id: 3, Label: "employees", Name: "name"},
		},
		Relations: []domain.Relation{
			{Id: 10, FromNode: &domain.Node{Id: 2}, ToNode: &domain.Node{Id: 1}, Type: "SAME_TABLE"},
			{Id: 11, FromNode: &domain.Node{Id: 1}, ToNode: &domain.Node{Id: 2}, Type: "FK"},
			{Id: 12, FromNode: &domain.Node{Id: 2}, ToNode: &domain.Node{Id: 1}, Type: "FK"},
			{Id: 13, FromNode: &domain.Node{Id: 2}, ToNode: &domain.Node{Id: 3}, Type: "SAME_TABLE"},
		},
	})
	if err != nil {
		t.Fatalf("direct multi-col self-join failed: %v", err)
	}
	if !strings.Contains(directSelf.SQL, "SELECT `t1`.`name`") ||
		!strings.Contains(directSelf.SQL, "FROM `employees` AS `t0`") ||
		!strings.Contains(directSelf.SQL, "LEFT JOIN `employees` AS `t1` ON `t0`.`manager_id` = `t1`.`id`") ||
		!strings.Contains(directSelf.SQL, "WHERE `t0`.`id` = ?") ||
		strings.Contains(directSelf.SQL, "`t2`") ||
		strings.Contains(directSelf.SQL, "AND `t0`.`id` = `t1`.`manager_id`") {
		t.Fatalf("unexpected direct multi-col self-join SQL:\n%s", directSelf.SQL)
	}
}

func TestReSyncCompositePKTableToSinglePKResetsInferredDegreePreservesCustomDegree(t *testing.T) {
	store := memory.NewEmptyMemoryStore()
	ctx := context.Background()

	if _, err := ImportDDLWithStore(ctx, store, &domain.ImportDDLRequest{
		DDL: `CREATE TABLE memberships (
			user_id BIGINT NOT NULL,
			role_id BIGINT NOT NULL,
			granted_at DATETIME,
			audit_note TEXT,
			PRIMARY KEY (user_id, role_id)
		);`,
	}); err != nil {
		t.Fatalf("initial composite-PK import failed: %v", err)
	}

	// Manually raise audit_note degree to 4; granted_at keeps inferred degree 2.
	auditRes, err := SetNodeWithStore(ctx, store, &domain.Node{
		Id:     -1,
		Label:  "memberships",
		Name:   "audit_note",
		Degree: 4,
	})
	if err != nil || len(auditRes.Nodes) != 1 || auditRes.Nodes[0].Degree != 4 {
		t.Fatalf("failed to set custom degree=4 on memberships.audit_note: %+v (err=%v)", auditRes, err)
	}

	// Re-import updated single-PK schema without ClearExisting.
	if _, err := ImportDDLWithStore(ctx, store, &domain.ImportDDLRequest{
		DDL: `CREATE TABLE memberships (
			id BIGINT PRIMARY KEY,
			user_id BIGINT NOT NULL,
			role_id BIGINT NOT NULL,
			granted_at DATETIME,
			audit_note TEXT
		);`,
	}); err != nil {
		t.Fatalf("re-import single-PK schema failed: %v", err)
	}

	grantedMatch, _ := store.MatchNode(ctx, &domain.Node{Id: -1, Label: "memberships", Name: "granted_at", Properties: map[string]string{"name": "granted_at"}})
	if len(grantedMatch.Nodes) != 1 || grantedMatch.Nodes[0].Degree != 1 {
		t.Fatalf("expected memberships.granted_at inferred degree reset from 2 to 1, got %+v", grantedMatch.Nodes)
	}
	auditMatch, _ := store.MatchNode(ctx, &domain.Node{Id: -1, Label: "memberships", Name: "audit_note", Properties: map[string]string{"name": "audit_note"}})
	if len(auditMatch.Nodes) != 1 || auditMatch.Nodes[0].Degree != 4 {
		t.Fatalf("expected memberships.audit_note custom degree=4 preserved, got %+v", auditMatch.Nodes)
	}
}

func TestRolePlayingForeignKeysGenerateDistinctTableAliases(t *testing.T) {
	store := memory.NewEmptyMemoryStore()
	ctx := context.Background()
	ddl := `
CREATE TABLE departments (
  id BIGINT PRIMARY KEY,
  dept_name VARCHAR(64) NOT NULL
);
CREATE TABLE users (
  id BIGINT PRIMARY KEY,
  username VARCHAR(64) NOT NULL,
  dept_id BIGINT REFERENCES departments(id)
);
CREATE TABLE transfers (
  id BIGINT PRIMARY KEY,
  from_user_id BIGINT NOT NULL REFERENCES users(id),
  to_user_id BIGINT NOT NULL REFERENCES users(id),
  amount DECIMAL(10,2)
);
`
	if _, err := ImportDDLWithStore(ctx, store, &domain.ImportDDLRequest{DDL: ddl}); err != nil {
		t.Fatalf("ImportDDLWithStore failed: %v", err)
	}

	// Case A: outgoing role-playing FKs (transfers.from_user_id & transfers.to_user_id -> users.username)
	outRes, err := QueryPathWithStore(ctx, store, &domain.RelationQuery{
		StartFields: []string{"transfers.from_user_id", "transfers.to_user_id"},
		EndFields:   []string{"users.username"},
		Max:         4,
	})
	if err != nil {
		t.Fatalf("outgoing role-playing query failed: %v", err)
	}
	if outRes.SQL == nil ||
		!strings.Contains(outRes.SQL.SQL, "LEFT JOIN `users` AS `t1` ON `t0`.`from_user_id` = `t1`.`id`") ||
		!strings.Contains(outRes.SQL.SQL, "LEFT JOIN `users` AS `t2` ON `t0`.`to_user_id` = `t2`.`id`") ||
		!strings.Contains(outRes.SQL.SQL, "`t1`.`username` AS `users_username`") ||
		!strings.Contains(outRes.SQL.SQL, "`t2`.`username` AS `users_t2_username`") {
		t.Fatalf("expected distinct role-playing aliases for outgoing FKs, got:\n%+v", outRes.SQL)
	}

	// Case B: incoming role-playing FKs (users.id -> transfers.from_user_id & transfers.to_user_id)
	inRes, err := QueryPathWithStore(ctx, store, &domain.RelationQuery{
		StartFields: []string{"users.id"},
		EndFields:   []string{"transfers.from_user_id", "transfers.to_user_id"},
		Max:         4,
	})
	if err != nil {
		t.Fatalf("incoming role-playing query failed: %v", err)
	}
	if inRes.SQL == nil ||
		!strings.Contains(inRes.SQL.SQL, "LEFT JOIN `transfers` AS `t1` ON `t0`.`id` = `t1`.`from_user_id`") ||
		!strings.Contains(inRes.SQL.SQL, "LEFT JOIN `transfers` AS `t2` ON `t0`.`id` = `t2`.`to_user_id`") {
		t.Fatalf("expected distinct role-playing aliases for incoming FKs, got:\n%+v", inRes.SQL)
	}

	// Case C: multi-hop role-playing FKs (transfers -> users -> departments) keep distinct department aliases
	mhRes, err := QueryPathWithStore(ctx, store, &domain.RelationQuery{
		StartFields: []string{"transfers.from_user_id", "transfers.to_user_id"},
		EndFields:   []string{"departments.dept_name"},
		Max:         6,
	})
	if err != nil {
		t.Fatalf("multi-hop role-playing query failed: %v", err)
	}
	whereIdx := strings.Index(mhRes.SQL.SQL, "\nWHERE ")
	wherePart := ""
	if whereIdx >= 0 {
		wherePart = mhRes.SQL.SQL[whereIdx:]
	}
	if mhRes.SQL == nil ||
		strings.Count(mhRes.SQL.SQL, "JOIN `users`") != 2 ||
		strings.Count(mhRes.SQL.SQL, "JOIN `departments`") != 2 ||
		strings.Contains(wherePart, "dept_id") {
		t.Fatalf("expected 2 users joins and 2 departments joins without dept_id leaked to WHERE, got:\n%s", mhRes.SQL.SQL)
	}

	// Case D: direct-subgraph mode (Nodes + Relations, no Paths) with bidirectional role-playing FKs
	tID := domain.Node{Id: 1, Label: "transfers", Name: "id", IsUnique: true}
	tFrom := domain.Node{Id: 2, Label: "transfers", Name: "from_user_id"}
	tTo := domain.Node{Id: 3, Label: "transfers", Name: "to_user_id"}
	uID := domain.Node{Id: 4, Label: "users", Name: "id", IsUnique: true}
	uName := domain.Node{Id: 5, Label: "users", Name: "username"}
	directRoleSQL, err := GenerateSQLWithStore(ctx, nil, &domain.GenerateSQLRequest{
		StartNode: []int64{tID.Id},
		EndNode:   []int64{uName.Id},
		Nodes:     []domain.Node{tID, tFrom, tTo, uID, uName},
		Relations: []domain.Relation{
			{Id: 10, FromNode: &tID, ToNode: &tFrom, Type: "SAME_TABLE"},
			{Id: 11, FromNode: &tID, ToNode: &tTo, Type: "SAME_TABLE"},
			{Id: 12, FromNode: &tFrom, ToNode: &uID, Type: "FK"},
			{Id: 13, FromNode: &uID, ToNode: &tFrom, Type: "FK"},
			{Id: 14, FromNode: &tTo, ToNode: &uID, Type: "FK"},
			{Id: 15, FromNode: &uID, ToNode: &tTo, Type: "FK"},
			{Id: 16, FromNode: &uID, ToNode: &uName, Type: "SAME_TABLE"},
		},
	})
	if err != nil {
		t.Fatalf("direct-subgraph role-playing SQL generation failed: %v", err)
	}
	if strings.Count(directRoleSQL.SQL, "LEFT JOIN `users`") != 2 ||
		!strings.Contains(directRoleSQL.SQL, "ON `t0`.`from_user_id` = `t1`.`id`") ||
		!strings.Contains(directRoleSQL.SQL, "ON `t0`.`to_user_id` = `t2`.`id`") ||
		!strings.Contains(directRoleSQL.SQL, "`t1`.`username` AS `users_username`") ||
		!strings.Contains(directRoleSQL.SQL, "`t2`.`username` AS `users_t2_username`") {
		t.Fatalf("expected direct-subgraph role-playing aliases t1/t2 and aliased SELECT columns, got:\n%s", directRoleSQL.SQL)
	}
}

func TestRelationsOnlyDirectSQLSelectAliasCollisionAndMultiStartTopUp(t *testing.T) {
	ctx := context.Background()

	// 1. Relations-only GenerateSQLWithStore with embedded endpoint metadata
	uID := domain.Node{Id: 1, Label: "users", Name: "id", IsUnique: true}
	oUID := domain.Node{Id: 2, Label: "orders", Name: "user_id"}
	relOnlyRes, err := GenerateSQLWithStore(ctx, nil, &domain.GenerateSQLRequest{
		StartNode: []int64{1},
		EndNode:   []int64{2},
		Relations: []domain.Relation{
			{Id: 10, FromNode: &uID, ToNode: &oUID, Type: "FK"},
		},
	})
	if err != nil || !strings.Contains(relOnlyRes.SQL, "FROM `users` AS `t0`") ||
		!strings.Contains(relOnlyRes.SQL, "LEFT JOIN `orders` AS `t1` ON `t0`.`id` = `t1`.`user_id`") {
		t.Fatalf("expected valid relations-only SQL with embedded nodes, got %+v (err=%v)", relOnlyRes, err)
	}

	// 2. Relations-only GenerateSQLWithStore with ID-only endpoints hydrated from store
	demo := memory.NewMemoryStore()
	demoUID := findDemoNodeID(t, demo, "users", "id")
	demoOUID := findDemoNodeID(t, demo, "orders", "user_id")
	hydratedRes, err := GenerateSQLWithStore(ctx, demo, &domain.GenerateSQLRequest{
		StartFields: []string{"users.id"},
		EndFields:   []string{"orders.user_id"},
		Relations: []domain.Relation{
			{Id: 99, FromNode: &domain.Node{Id: demoUID}, ToNode: &domain.Node{Id: demoOUID}, Type: "FK"},
		},
	})
	if err != nil || !strings.Contains(hydratedRes.SQL, "FROM `users` AS `t0`") ||
		!strings.Contains(hydratedRes.SQL, "LEFT JOIN `orders` AS `t1` ON `t0`.`id` = `t1`.`user_id`") {
		t.Fatalf("expected valid hydrated relations-only SQL, got %+v (err=%v)", hydratedRes, err)
	}

	// 3. GenerateSQLFromPathResult with Relations only
	fromPathRes := GenerateSQLFromPathResult([]int64{1}, []int64{2}, &domain.PathQueryResult{
		Relations: []domain.Relation{
			{Id: 10, FromNode: &uID, ToNode: &oUID, Type: "FK"},
		},
	}, "INNER")
	if !strings.Contains(fromPathRes.SQL, "INNER JOIN `orders` AS `t1`") {
		t.Fatalf("expected INNER JOIN for relations-only PathQueryResult, got:\n%s", fromPathRes.SQL)
	}

	// 4. Three-way SELECT column alias collision appends numeric suffix (_2)
	exprs := buildSelectColumns(
		[]boundNodeInstance{
			{node: domain.Node{Id: 1, Label: "users", Name: "col"}, instKey: "users#0"},
			{node: domain.Node{Id: 2, Label: "users", Name: "col"}, instKey: "users#1"},
			{node: domain.Node{Id: 3, Label: "other", Name: "users_col"}, instKey: "other#0"},
			{node: domain.Node{Id: 4, Label: "other", Name: "users_t1_col"}, instKey: "other#1"},
		},
		map[string]string{
			"users#0": "t0",
			"users#1": "t1",
			"other#0": "t2",
			"other#1": "t3",
		},
		[]tableInstance{
			{key: "users#0", table: "users", alias: "t0"},
			{key: "users#1", table: "users", alias: "t1"},
			{key: "other#0", table: "other", alias: "t2"},
			{key: "other#1", table: "other", alias: "t3"},
		},
		func(s string) string { return "`" + s + "`" },
	)
	joined := strings.Join(exprs, ", ")
	if !strings.Contains(joined, "`users_t1_col_2`") {
		t.Fatalf("expected collision-proof _2 alias suffix, got: %s", joined)
	}

	// 5. Multi-start budget top-up uses full Limit when one start has fewer paths than Limit/2
	topStore := memory.NewEmptyMemoryStore()
	s1, _ := topStore.MergeFieldNode(ctx, &domain.Node{Label: "s1", Name: "id", IsUnique: true})
	s2, _ := topStore.MergeFieldNode(ctx, &domain.Node{Label: "s2", Name: "id", IsUnique: true})
	dst, _ := topStore.MergeFieldNode(ctx, &domain.Node{Label: "dst", Name: "val"})
	for i := 0; i < 10; i++ {
		mid, _ := topStore.MergeFieldNode(ctx, &domain.Node{Label: "mid", Name: fmt.Sprintf("c%d", i)})
		_, _ = topStore.MergeRelation(ctx, s1.Id, mid.Id, "FK", nil, false)
		_, _ = topStore.MergeRelation(ctx, mid.Id, dst.Id, "FK", nil, false)
	}
	oneMid, _ := topStore.MergeFieldNode(ctx, &domain.Node{Label: "mid2", Name: "only"})
	_, _ = topStore.MergeRelation(ctx, s2.Id, oneMid.Id, "FK", nil, false)
	_, _ = topStore.MergeRelation(ctx, oneMid.Id, dst.Id, "FK", nil, false)

	topRes, err := QueryPathWithStore(ctx, topStore, &domain.RelationQuery{
		StartNode: []int64{s1.Id, s2.Id},
		EndNode:   []int64{dst.Id},
		Max:       4,
		Limit:     10,
	})
	if err != nil {
		t.Fatalf("multi-start top-up query failed: %v", err)
	}
	if len(topRes.Paths) != 10 {
		t.Fatalf("expected full limit=10 paths via multi-start top-up (9 from s1 + 1 from s2), got %d", len(topRes.Paths))
	}
}

type mutableRDSStore struct {
	db     string
	tables []string
	fields map[string][]domain.FieldInfo
	fks    []domain.ForeignKeyInfo
}

func (m *mutableRDSStore) Ping(ctx context.Context) error  { return nil }
func (m *mutableRDSStore) CurrentDB() string               { return m.db }
func (m *mutableRDSStore) ChangeDB(ctx context.Context, db string) error {
	m.db = db
	return nil
}
func (m *mutableRDSStore) GetTables(ctx context.Context) ([]string, error) {
	return append([]string(nil), m.tables...), nil
}
func (m *mutableRDSStore) GetFields(ctx context.Context, table string) ([]domain.FieldInfo, error) {
	return append([]domain.FieldInfo(nil), m.fields[table]...), nil
}
func (m *mutableRDSStore) GetForeignKeys(ctx context.Context, tables []string) ([]domain.ForeignKeyInfo, error) {
	return append([]domain.ForeignKeyInfo(nil), m.fks...), nil
}

func TestSyncRDSToGraphPrunesDroppedColumnsAndDroppedForeignKeys(t *testing.T) {
	ctx := context.Background()
	graphStore := memory.NewEmptyMemoryStore()
	rds := &mutableRDSStore{
		db:     "shop",
		tables: []string{"users", "orders"},
		fields: map[string][]domain.FieldInfo{
			"users": {
				{Field: "id", Type: "bigint", Key: "PRI"},
			},
			"orders": {
				{Field: "id", Type: "bigint", Key: "PRI"},
				{Field: "user_id", Type: "bigint", Key: "MUL"},
				{Field: "legacy_col", Type: "varchar(32)"},
				{Field: "note", Type: "text"},
			},
		},
		fks: []domain.ForeignKeyInfo{
			{TableName: "orders", ColumnName: "user_id", ReferencedTableName: "users", ReferencedColumnName: "id", ConstraintName: "fk_orders_user"},
		},
	}

	if _, err := SyncRDSToGraphWithStore(ctx, rds, graphStore, &domain.SyncRDSRequest{}); err != nil {
		t.Fatalf("initial sync failed: %v", err)
	}
	// Add manual CUSTOM_LINK edge and custom degree=3 on orders.note
	oNoteID := findDemoNodeID(t, graphStore, "orders", "note")
	uID := findDemoNodeID(t, graphStore, "users", "id")
	if _, err := graphStore.SetNode(ctx, &domain.Node{Id: oNoteID, Label: "orders", Name: "note", Degree: 3}); err != nil {
		t.Fatalf("set custom degree failed: %v", err)
	}
	if _, err := graphStore.MergeRelation(ctx, oNoteID, uID, "CUSTOM_LINK", map[string]string{"owner": "team"}, true); err != nil {
		t.Fatalf("create CUSTOM_LINK failed: %v", err)
	}

	// Drop legacy_col and fk_orders_user in RDS, then re-sync without InferRelations
	rds.fields["orders"] = []domain.FieldInfo{
		{Field: "id", Type: "bigint", Key: "PRI"},
		{Field: "user_id", Type: "bigint", Key: "MUL"},
		{Field: "note", Type: "text"},
	}
	rds.fks = nil
	if _, err := SyncRDSToGraphWithStore(ctx, rds, graphStore, &domain.SyncRDSRequest{InferRelations: false}); err != nil {
		t.Fatalf("second sync (prune) failed: %v", err)
	}

	legacyRes, _ := graphStore.MatchNode(ctx, &domain.Node{Id: -1, Label: "orders", Name: "legacy_col", Properties: map[string]string{"name": "legacy_col"}})
	if len(legacyRes.Nodes) != 0 {
		t.Fatalf("expected dropped orders.legacy_col pruned, got %+v", legacyRes.Nodes)
	}
	fkRes, _ := graphStore.MatchRelation(ctx, &domain.Relation{Id: -1, Type: "FK"})
	if len(fkRes.Relations) != 0 {
		t.Fatalf("expected dropped fk_orders_user pruned, got %+v", fkRes.Relations)
	}
	customRelRes, _ := graphStore.MatchRelation(ctx, &domain.Relation{Id: -1, Type: "CUSTOM_LINK"})
	if len(customRelRes.Relations) != 1 {
		t.Fatalf("expected manual CUSTOM_LINK preserved, got %+v", customRelRes.Relations)
	}
	noteRes, _ := graphStore.MatchNode(ctx, &domain.Node{Id: oNoteID})
	if len(noteRes.Nodes) != 1 || noteRes.Nodes[0].Degree != 3 {
		t.Fatalf("expected custom degree=3 preserved on orders.note, got %+v", noteRes.Nodes)
	}

	// Re-sync with InferRelations=true replaces dropped physical FK with INFERRED_FK
	if _, err := SyncRDSToGraphWithStore(ctx, rds, graphStore, &domain.SyncRDSRequest{InferRelations: true}); err != nil {
		t.Fatalf("third sync (infer) failed: %v", err)
	}
	infRes, _ := graphStore.MatchRelation(ctx, &domain.Relation{Id: -1, Type: "INFERRED_FK"})
	if len(infRes.Relations) != 2 {
		t.Fatalf("expected bidirectional INFERRED_FK orders.user_id <-> users.id after physical FK drop, got %+v", infRes.Relations)
	}
}

func TestParallelEdgesFromSinglePredecessorCannotBypassCompositeDegree(t *testing.T) {
	ctx := context.Background()
	store := memory.NewMemoryStore()
	urUID := findDemoNodeID(t, store, "user_roles", "user_id")
	urGranted := findDemoNodeID(t, store, "user_roles", "granted_at")

	// Add a parallel CUSTOM_LINK edge alongside existing SAME_TABLE (user_roles.user_id -> user_roles.granted_at).
	if _, err := store.MergeRelation(ctx, urUID, urGranted, "CUSTOM_LINK", map[string]string{"note": "parallel"}, false); err != nil {
		t.Fatalf("failed to create parallel edge: %v", err)
	}

	// Single-start query must still fail because both edges come from the same predecessor node.
	failRes, err := QueryPathWithStore(ctx, store, &domain.RelationQuery{
		StartFields: []string{"users.id"},
		EndFields:   []string{"user_roles.granted_at"},
		Min:         1,
		Max:         6,
	})
	if err != nil {
		t.Fatalf("single-start query failed unexpectedly: %v", err)
	}
	if len(failRes.Paths) != 0 {
		t.Fatalf("expected parallel edges from single predecessor not to bypass degree=2, got %d paths", len(failRes.Paths))
	}

	// Both start columns together must still succeed.
	okRes, err := QueryPathWithStore(ctx, store, &domain.RelationQuery{
		StartFields: []string{"users.id", "roles.id"},
		EndFields:   []string{"user_roles.granted_at"},
		Min:         1,
		Max:         6,
	})
	if err != nil {
		t.Fatalf("dual-start query failed unexpectedly: %v", err)
	}
	if len(okRes.Paths) == 0 {
		t.Fatalf("expected dual-start query to succeed")
	}

	// Direct FilterPathsByDegree check with parallel edges between identical (fromID, toID).
	nS := domain.Node{Id: 1, Label: "s", Name: "id", Degree: 1}
	nU := domain.Node{Id: 2, Label: "u", Name: "a", Degree: 1}
	nG := domain.Node{Id: 3, Label: "u", Name: "g", Degree: 2}
	nT := domain.Node{Id: 4, Label: "t", Name: "v", Degree: 1}
	nR := domain.Node{Id: 5, Label: "r", Name: "b", Degree: 1}
	parallelRaw := []domain.RawPath{
		{
			Nodes: []domain.Node{nS, nU, nG},
			Relations: []domain.Relation{
				{Id: 10, FromNode: &nS, ToNode: &nU, Type: "FK"},
				{Id: 11, FromNode: &nU, ToNode: &nG, Type: "SAME_TABLE"},
			},
		},
		{
			Nodes: []domain.Node{nS, nU, nG},
			Relations: []domain.Relation{
				{Id: 10, FromNode: &nS, ToNode: &nU, Type: "FK"},
				{Id: 12, FromNode: &nU, ToNode: &nG, Type: "CUSTOM_LINK"},
			},
		},
	}
	if filtered := FilterPathsByDegree([]int64{1}, parallelRaw); len(filtered.Paths) != 0 {
		t.Fatalf("FilterPathsByDegree allowed parallel edges to satisfy degree=2: %+v", filtered.Paths)
	}

	// SelectMinimalCoveringPaths Pass 2 must skip the parallel edge path and pick the distinct predecessor path.
	p1 := domain.PathDetail{
		Nodes: []domain.Node{nS, nU, nG, nT},
		Relations: []domain.Relation{
			{Id: 10, FromNode: &nS, ToNode: &nU, Type: "FK"},
			{Id: 11, FromNode: &nU, ToNode: &nG, Type: "SAME_TABLE"},
			{Id: 13, FromNode: &nG, ToNode: &nT, Type: "FK"},
		},
	}
	p2 := domain.PathDetail{
		Nodes: []domain.Node{nS, nU, nG, nT},
		Relations: []domain.Relation{
			{Id: 10, FromNode: &nS, ToNode: &nU, Type: "FK"},
			{Id: 12, FromNode: &nU, ToNode: &nG, Type: "CUSTOM_LINK"},
			{Id: 13, FromNode: &nG, ToNode: &nT, Type: "FK"},
		},
	}
	p3 := domain.PathDetail{
		Nodes: []domain.Node{nS, nR, nG, nT},
		Relations: []domain.Relation{
			{Id: 14, FromNode: &nS, ToNode: &nR, Type: "FK"},
			{Id: 15, FromNode: &nR, ToNode: &nG, Type: "SAME_TABLE"},
			{Id: 13, FromNode: &nG, ToNode: &nT, Type: "FK"},
		},
	}
	picked := SelectMinimalCoveringPaths([]int64{1}, []domain.PathDetail{p1, p2, p3})
	if len(picked) != 2 {
		t.Fatalf("expected 2 covering paths (p1 + p3), got %d", len(picked))
	}
	hasR := false
	for _, p := range picked {
		for _, nd := range p.Nodes {
			if nd.Id == nR.Id {
				hasR = true
			}
		}
	}
	if !hasR {
		t.Fatalf("expected SelectMinimalCoveringPaths to select distinct-predecessor path with node r (id=5), got %+v", picked)
	}
}

func TestSyncRDSToGraphDeduplicatesTablesAndDeclaredFKPrunesInferredFK(t *testing.T) {
	ctx := context.Background()
	graphStore := memory.NewEmptyMemoryStore()
	rds := &mutableRDSStore{
		db:     "shop",
		tables: []string{"users", "orders"},
		fields: map[string][]domain.FieldInfo{
			"users": {
				{Field: "id", Type: "bigint", Key: "PRI"},
			},
			"orders": {
				{Field: "id", Type: "bigint", Key: "PRI"},
				{Field: "user_id", Type: "bigint", Key: "MUL"},
			},
		},
		fks: nil,
	}

	// GetFieldMesWithStore deduplicates repeated table names.
	fieldMap, err := GetFieldMesWithStore(ctx, rds, []string{"users", " users ", "orders"})
	if err != nil {
		t.Fatalf("GetFieldMesWithStore failed: %v", err)
	}
	if len(fieldMap) != 2 {
		t.Fatalf("expected 2 entries in fieldMap, got %d", len(fieldMap))
	}

	// Initial sync with InferRelations=true and duplicate table names in request.
	res1, err := SyncRDSToGraphWithStore(ctx, rds, graphStore, &domain.SyncRDSRequest{
		Tables:         []string{"users", " orders ", "users"},
		InferRelations: true,
	})
	if err != nil {
		t.Fatalf("initial dedup sync failed: %v", err)
	}
	if len(res1.SyncedTables) != 2 || res1.SyncedTables[0] != "users" || res1.SyncedTables[1] != "orders" {
		t.Fatalf("expected deduplicated SyncedTables [users orders], got %+v", res1.SyncedTables)
	}
	if len(res1.Nodes) != 3 {
		t.Fatalf("expected 3 unique synced nodes, got %d", len(res1.Nodes))
	}
	infBefore, _ := graphStore.MatchRelation(ctx, &domain.Relation{Id: -1, Type: "INFERRED_FK"})
	if len(infBefore.Relations) != 2 {
		t.Fatalf("expected 2 INFERRED_FK edges before declared FK, got %+v", infBefore.Relations)
	}

	// Add physical FK and re-sync; declared FK must supersede and prune INFERRED_FK edges.
	rds.fks = []domain.ForeignKeyInfo{
		{TableName: "orders", ColumnName: "user_id", ReferencedTableName: "users", ReferencedColumnName: "id", ConstraintName: "fk_orders_user"},
	}
	if _, err := SyncRDSToGraphWithStore(ctx, rds, graphStore, &domain.SyncRDSRequest{
		Tables:         []string{"users", "orders"},
		InferRelations: false,
	}); err != nil {
		t.Fatalf("second sync with declared FK failed: %v", err)
	}
	fkAfter, _ := graphStore.MatchRelation(ctx, &domain.Relation{Id: -1, Type: "FK"})
	if len(fkAfter.Relations) != 2 {
		t.Fatalf("expected 2 declared FK edges after re-sync, got %+v", fkAfter.Relations)
	}
	infAfter, _ := graphStore.MatchRelation(ctx, &domain.Relation{Id: -1, Type: "INFERRED_FK"})
	if len(infAfter.Relations) != 0 {
		t.Fatalf("expected superseded INFERRED_FK edges pruned, got %+v", infAfter.Relations)
	}
}

func TestImportGraphJSONOmittedToNodeIsUniqueInheritsTargetUniqueness(t *testing.T) {
	ctx := context.Background()
	store := memory.NewEmptyMemoryStore()

	rawJSON := `{
		"version": "1.0",
		"mode": "replace",
		"nodes": [
			{"id": 1, "label": "users", "name": "id", "unique": true, "degree": 1, "properties": {"name": "id"}},
			{"id": 2, "label": "orders", "name": "user_id", "unique": false, "degree": 1, "properties": {"name": "user_id"}},
			{"id": 3, "label": "invoices", "name": "user_id", "unique": false, "degree": 1, "properties": {"name": "user_id"}}
		],
		"relations": [
			{"from_node": {"id": 2}, "to_node": {"id": 1}, "type": "FK", "properties": {}},
			{"from_node": {"id": 3}, "to_node": {"id": 1}, "type": "CUSTOM_REF", "to_node_is_unique": false, "properties": {}}
		]
	}`
	var snap domain.GraphSnapshot
	if err := json.Unmarshal([]byte(rawJSON), &snap); err != nil {
		t.Fatalf("unmarshal snapshot failed: %v", err)
	}
	if _, err := ImportGraphWithStore(ctx, store, &snap); err != nil {
		t.Fatalf("ImportGraphWithStore failed: %v", err)
	}

	fkRes, _ := store.MatchRelation(ctx, &domain.Relation{Id: -1, Type: "FK"})
	if len(fkRes.Relations) != 1 || !fkRes.Relations[0].ToNodeIsUnique {
		t.Fatalf("expected omitted to_node_is_unique to inherit target unique=true, got %+v", fkRes.Relations)
	}
	customRes, _ := store.MatchRelation(ctx, &domain.Relation{Id: -1, Type: "CUSTOM_REF"})
	if len(customRes.Relations) != 1 || customRes.Relations[0].ToNodeIsUnique {
		t.Fatalf("expected explicit to_node_is_unique=false to be preserved, got %+v", customRes.Relations)
	}
}

func TestSyncRDSDropCompositePKColumnResetsDegreeAndLabelNameDirectSQL(t *testing.T) {
	ctx := context.Background()
	graphStore := memory.NewEmptyMemoryStore()
	rds := &mutableRDSStore{
		db:     "auth",
		tables: []string{"user_roles"},
		fields: map[string][]domain.FieldInfo{
			"user_roles": {
				{Field: "user_id", Type: "bigint", Key: "PRI"},
				{Field: "role_id", Type: "bigint", Key: "PRI"},
				{Field: "granted_at", Type: "timestamp"},
				{Field: "audit_note", Type: "text"},
			},
		},
	}

	if _, err := SyncRDSToGraphWithStore(ctx, rds, graphStore, &domain.SyncRDSRequest{}); err != nil {
		t.Fatalf("initial composite PK sync failed: %v", err)
	}
	auditID := findDemoNodeID(t, graphStore, "user_roles", "audit_note")
	if _, err := graphStore.SetNode(ctx, &domain.Node{Id: auditID, Label: "user_roles", Name: "audit_note", Degree: 4}); err != nil {
		t.Fatalf("set custom degree=4 failed: %v", err)
	}

	// Drop role_id from RDS and re-sync; granted_at must reset from degree=2 to 1 while audit_note stays 4
	rds.fields["user_roles"] = []domain.FieldInfo{
		{Field: "user_id", Type: "bigint", Key: "PRI"},
		{Field: "granted_at", Type: "timestamp"},
		{Field: "audit_note", Type: "text"},
	}
	if _, err := SyncRDSToGraphWithStore(ctx, rds, graphStore, &domain.SyncRDSRequest{}); err != nil {
		t.Fatalf("second sync after dropping role_id failed: %v", err)
	}
	grantedID := findDemoNodeID(t, graphStore, "user_roles", "granted_at")
	grantedRes, _ := graphStore.MatchNode(ctx, &domain.Node{Id: grantedID})
	if len(grantedRes.Nodes) != 1 || grantedRes.Nodes[0].Degree != 1 {
		t.Fatalf("expected user_roles.granted_at degree reset from 2 to 1, got %+v", grantedRes.Nodes)
	}
	auditRes, _ := graphStore.MatchNode(ctx, &domain.Node{Id: auditID})
	if len(auditRes.Nodes) != 1 || auditRes.Nodes[0].Degree != 4 {
		t.Fatalf("expected user_roles.audit_note custom degree=4 preserved, got %+v", auditRes.Nodes)
	}

	// Direct-subgraph GenerateSQLWithStore with omitted-ID (Id=-1) label+name endpoints (store == nil)
	noStoreSQL, err := GenerateSQLWithStore(ctx, nil, &domain.GenerateSQLRequest{
		StartFields: []string{"users.id"},
		EndFields:   []string{"orders.order_no"},
		Relations: []domain.Relation{
			{
				Id:       -1,
				FromNode: &domain.Node{Id: -1, Label: "users", Name: "id", IsUnique: true},
				ToNode:   &domain.Node{Id: -1, Label: "orders", Name: "user_id"},
				Type:     "FK",
			},
			{
				Id:       -1,
				FromNode: &domain.Node{Id: -1, Label: "orders", Name: "user_id"},
				ToNode:   &domain.Node{Id: -1, Label: "orders", Name: "order_no"},
				Type:     "SAME_TABLE",
			},
		},
	})
	if err != nil || !strings.Contains(noStoreSQL.SQL, "FROM `users` AS `t0`") ||
		!strings.Contains(noStoreSQL.SQL, "LEFT JOIN `orders` AS `t1` ON `t0`.`id` = `t1`.`user_id`") ||
		!strings.Contains(noStoreSQL.SQL, "`t1`.`order_no`") {
		t.Fatalf("expected valid direct SQL with omitted-ID nodes (store=nil), got %+v (err=%v)", noStoreSQL, err)
	}

	// Direct-subgraph GenerateSQLWithStore with omitted-ID (Id=-1) label+name endpoints (store != nil)
	demo := memory.NewMemoryStore()
	withStoreSQL, err := GenerateSQLWithStore(ctx, demo, &domain.GenerateSQLRequest{
		StartFields: []string{"users.id"},
		EndFields:   []string{"orders.order_no"},
		Relations: []domain.Relation{
			{
				Id:       -1,
				FromNode: &domain.Node{Id: -1, Label: "users", Name: "id"},
				ToNode:   &domain.Node{Id: -1, Label: "orders", Name: "user_id"},
				Type:     "FK",
			},
		},
	})
	if err != nil || !strings.Contains(withStoreSQL.SQL, "FROM `users` AS `t0`") ||
		!strings.Contains(withStoreSQL.SQL, "LEFT JOIN `orders` AS `t1` ON `t0`.`id` = `t1`.`user_id`") {
		t.Fatalf("expected valid direct SQL with omitted-ID nodes (store!=nil), got %+v (err=%v)", withStoreSQL, err)
	}
}

func TestImportGraphRejectsNegativeDegreeAtomically(t *testing.T) {
	ctx := context.Background()
	store := memory.NewMemoryStore()
	before, err := store.GetAllGraph(ctx)
	if err != nil || len(before.Nodes) == 0 || len(before.Relations) == 0 {
		t.Fatalf("expected seeded demo graph, got err=%v nodes=%d rels=%d", err, len(before.Nodes), len(before.Relations))
	}

	if _, err := ImportGraphWithStore(ctx, store, &domain.GraphSnapshot{
		Mode: "replace",
		Nodes: []domain.Node{
			{Id: 1, Label: "bad", Name: "col", Degree: -2},
		},
	}); err == nil {
		t.Fatalf("expected error on replace import with negative Degree")
	}

	if _, err := ImportGraphWithStore(ctx, store, &domain.GraphSnapshot{
		Mode: "replace",
		Nodes: []domain.Node{
			{Id: 1, Label: "bad", Name: "col", Properties: map[string]string{"degree": "-3"}},
		},
	}); err == nil {
		t.Fatalf("expected error on replace import with negative properties.degree")
	}

	after, _ := store.GetAllGraph(ctx)
	if len(after.Nodes) != len(before.Nodes) || len(after.Relations) != len(before.Relations) {
		t.Fatalf("expected graph untouched after rejected replace import: before=%d/%d after=%d/%d",
			len(before.Nodes), len(before.Relations), len(after.Nodes), len(after.Relations))
	}
}
