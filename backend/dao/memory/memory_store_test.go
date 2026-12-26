package memory

import (
	"context"
	"errors"
	"fmt"
	"songKey/domain"
	"sync"
	"testing"
)

func TestMemoryStoreMonotonicIDsAndDuplicateGuard(t *testing.T) {
	ctx := context.Background()
	store := NewEmptyMemoryStore()

	n1Res, err := store.CreateNode(ctx, &domain.Node{Label: "alpha", Name: "id", IsUnique: true, Degree: 1})
	if err != nil || len(n1Res.Nodes) != 1 {
		t.Fatalf("CreateNode alpha.id failed: %v %+v", err, n1Res)
	}
	id1 := n1Res.Nodes[0].Id

	// Duplicate CreateNode must return ErrDuplicateNode
	if _, err := store.CreateNode(ctx, &domain.Node{Label: "alpha", Name: "id"}); !errors.Is(err, domain.ErrDuplicateNode) {
		t.Fatalf("expected ErrDuplicateNode on CreateNode, got %v", err)
	}

	n2Res, err := store.CreateNode(ctx, &domain.Node{Label: "alpha", Name: "code"})
	if err != nil || len(n2Res.Nodes) != 1 {
		t.Fatalf("CreateNode alpha.code failed: %v %+v", err, n2Res)
	}
	id2 := n2Res.Nodes[0].Id

	// Duplicate SetNode rename must return ErrDuplicateNode
	if _, err := store.SetNode(ctx, &domain.Node{Id: id2, Label: "alpha", Name: "id"}); !errors.Is(err, domain.ErrDuplicateNode) {
		t.Fatalf("expected ErrDuplicateNode on SetNode rename, got %v", err)
	}

	// Delete node and clear graph; subsequent IDs must remain strictly monotonic
	if _, err := store.DeleteNodes(ctx, []*domain.Node{{Id: id1}}); err != nil {
		t.Fatalf("DeleteNodes failed: %v", err)
	}
	n3Res, err := store.CreateNode(ctx, &domain.Node{Label: "alpha", Name: "v3"})
	if err != nil || n3Res.Nodes[0].Id <= id2 {
		t.Fatalf("expected id > %d after DeleteNodes, got %+v (err=%v)", id2, n3Res, err)
	}
	id3 := n3Res.Nodes[0].Id

	if err := store.ClearGraph(ctx); err != nil {
		t.Fatalf("ClearGraph failed: %v", err)
	}
	n4Res, err := store.CreateNode(ctx, &domain.Node{Label: "beta", Name: "id"})
	if err != nil || n4Res.Nodes[0].Id <= id3 {
		t.Fatalf("expected id > %d after ClearGraph, got %+v (err=%v)", id3, n4Res, err)
	}
}

func TestMemoryStoreConcurrentAccess(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()

	usersRes, err := store.MatchNode(ctx, &domain.Node{Id: -1, Label: "users", Name: "id"})
	if err != nil || len(usersRes.Nodes) == 0 {
		t.Fatalf("lookup users.id failed: %v", err)
	}
	catsRes, err := store.MatchNode(ctx, &domain.Node{Id: -1, Label: "categories", Name: "name"})
	if err != nil || len(catsRes.Nodes) == 0 {
		t.Fatalf("lookup categories.name failed: %v", err)
	}
	startID := usersRes.Nodes[0].Id
	endID := catsRes.Nodes[0].Id

	var wg sync.WaitGroup
	errCh := make(chan error, 64)

	// Writers creating/updating nodes & relations concurrently
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for j := 0; j < 15; j++ {
				colA := fmt.Sprintf("w%d_c%d", worker, j)
				colB := fmt.Sprintf("w%d_d%d", worker, j)
				na, err := store.MergeFieldNode(ctx, &domain.Node{
					Label:      "stress_tbl",
					Name:       colA,
					Properties: map[string]string{"name": colA, "iter": fmt.Sprintf("%d", j)},
				})
				if err != nil {
					errCh <- err
					return
				}
				nb, err := store.MergeFieldNode(ctx, &domain.Node{
					Label:      "stress_tbl",
					Name:       colB,
					Properties: map[string]string{"name": colB},
				})
				if err != nil {
					errCh <- err
					return
				}
				if _, err := store.SetNode(ctx, &domain.Node{
					Id:         na.Id,
					Label:      "stress_tbl",
					Name:       colA,
					Degree:     1,
					Properties: map[string]string{"name": colA, "updated": "yes"},
				}); err != nil {
					errCh <- err
					return
				}
				rel, err := store.MergeRelation(ctx, na.Id, nb.Id, "STRESS_REL", map[string]string{"k": "v"}, false)
				if err != nil {
					errCh <- err
					return
				}
				if _, err := store.SetRelation(ctx, &domain.Relation{
					Id:         rel.Id,
					Properties: map[string]string{"k": "v2"},
				}); err != nil {
					errCh <- err
					return
				}
			}
		}(i)
	}

	// Readers hammering graph queries, BFS paths, and RDS metadata
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			dbs := []string{"songkey_demo", "analytics_demo"}
			for j := 0; j < 20; j++ {
				if _, err := store.QueryRawPaths(ctx, []int64{startID}, []int64{endID}, 1, 8, 20); err != nil {
					errCh <- err
					return
				}
				if _, err := store.GetAllGraph(ctx); err != nil {
					errCh <- err
					return
				}
				if _, err := store.MatchNode(ctx, &domain.Node{Id: -1, Label: "stress_tbl"}); err != nil {
					errCh <- err
					return
				}
				if _, err := store.MatchRelation(ctx, &domain.Relation{Id: -1, Type: "STRESS_REL"}); err != nil {
					errCh <- err
					return
				}
				if worker%2 == 0 {
					_ = store.ChangeDB(ctx, dbs[j%len(dbs)])
				}
				tables, err := store.GetTables(ctx)
				if err != nil {
					errCh <- err
					return
				}
				if len(tables) > 0 {
					_, _ = store.GetFields(ctx, tables[0])
					_, _ = store.GetForeignKeys(ctx, tables)
				}
			}
		}(i)
	}

	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent MemoryStore error: %v", err)
	}
}
