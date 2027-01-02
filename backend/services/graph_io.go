package services

import (
	"context"
	"fmt"
	"songKey/dao"
	"songKey/domain"
	"songKey/myUtils"
	"sort"
	"strconv"
	"strings"
	"time"
)

// GetGraphFilteredWithStore returns the full graph, or a table-filtered subgraph when label is non-empty.
func GetGraphFilteredWithStore(ctx context.Context, store dao.GraphStore, label string) (*domain.Result, error) {
	if store == nil {
		return nil, fmt.Errorf("graph store is not initialized")
	}
	res, err := store.GetAllGraph(ctx)
	if err != nil {
		return nil, err
	}
	trimmed := strings.TrimSpace(label)
	if trimmed == "" {
		return res, nil
	}
	if err := myUtils.ValidateIdentifier(trimmed); err != nil {
		return nil, err
	}

	nodeInLabel := make(map[int64]bool)
	filteredNodes := make([]domain.Node, 0)
	for _, n := range res.Nodes {
		if n.Label == trimmed {
			nodeInLabel[n.Id] = true
			filteredNodes = append(filteredNodes, n)
		}
	}

	filteredRels := make([]domain.Relation, 0)
	for _, r := range res.Relations {
		fromMatch := r.FromNode != nil && (r.FromNode.Label == trimmed || nodeInLabel[r.FromNode.Id])
		toMatch := r.ToNode != nil && (r.ToNode.Label == trimmed || nodeInLabel[r.ToNode.Id])
		if fromMatch || toMatch {
			filteredRels = append(filteredRels, r)
		}
	}

	return &domain.Result{
		Nodes:     filteredNodes,
		Relations: filteredRels,
	}, nil
}

// ExportGraphWithStore exports all nodes and relations as a portable GraphSnapshot.
func ExportGraphWithStore(ctx context.Context, store dao.GraphStore) (*domain.GraphSnapshot, error) {
	if store == nil {
		return nil, fmt.Errorf("graph store is not initialized")
	}
	res, err := store.GetAllGraph(ctx)
	if err != nil {
		return nil, err
	}
	nodes := make([]domain.Node, len(res.Nodes))
	copy(nodes, res.Nodes)
	sort.Slice(nodes, func(i, j int) bool { return nodes[i].Id < nodes[j].Id })
	rels := make([]domain.Relation, len(res.Relations))
	copy(rels, res.Relations)
	sort.Slice(rels, func(i, j int) bool { return rels[i].Id < rels[j].Id })
	return &domain.GraphSnapshot{
		Version:    "1.0",
		ExportedAt: time.Now().UTC().Format(time.RFC3339),
		Nodes:      nodes,
		Relations:  rels,
	}, nil
}

// ClearGraphWithStore deletes all nodes and relationships from store and returns deleted counts.
func ClearGraphWithStore(ctx context.Context, store dao.GraphStore) (*domain.ClearGraphResult, error) {
	if store == nil {
		return nil, fmt.Errorf("graph store is not initialized")
	}
	cur, err := store.GetAllGraph(ctx)
	if err != nil {
		return nil, err
	}
	deletedNodes, deletedRels := 0, 0
	if cur != nil {
		deletedNodes = len(cur.Nodes)
		deletedRels = len(cur.Relations)
	}
	if err := store.ClearGraph(ctx); err != nil {
		return nil, err
	}
	return &domain.ClearGraphResult{
		DeletedNodes:     deletedNodes,
		DeletedRelations: deletedRels,
	}, nil
}

// ImportGraphWithStore idempotently merges (or atomically replaces when Mode=="replace") a GraphSnapshot
// into store, remapping old node IDs to target IDs after validating the entire snapshot upfront.
func ImportGraphWithStore(ctx context.Context, store dao.GraphStore, snapshot *domain.GraphSnapshot) (*domain.ImportGraphResult, error) {
	if store == nil {
		return nil, fmt.Errorf("graph store is not initialized")
	}
	if snapshot == nil {
		return nil, fmt.Errorf("graph snapshot is required")
	}

	mode := strings.ToLower(strings.TrimSpace(snapshot.Mode))
	if mode != "" && mode != "merge" && mode != "replace" {
		return nil, fmt.Errorf("invalid import mode %q: must be merge or replace", snapshot.Mode)
	}

	normNodes := make([]domain.Node, len(snapshot.Nodes))
	for i, nd := range snapshot.Nodes {
		if nd.Degree < 0 {
			return nil, fmt.Errorf("invalid imported node degree %d: node degree must be >= 1", nd.Degree)
		}
		if rawDeg := strings.TrimSpace(nd.Properties["degree"]); rawDeg != "" {
			if parsedDeg, err := strconv.Atoi(rawDeg); err == nil && parsedDeg < 0 {
				return nil, fmt.Errorf("invalid imported node degree %d: node degree must be >= 1", parsedDeg)
			}
		}
		nd.Normalize()
		if nd.Label == "" {
			return nil, fmt.Errorf("imported node (id=%d) is missing label", nd.Id)
		}
		if err := myUtils.ValidateIdentifier(nd.Label); err != nil {
			return nil, fmt.Errorf("invalid imported node label %q: %w", nd.Label, err)
		}
		if nd.DisplayName() == "" {
			if nd.Id >= 0 {
				nd.Name = fmt.Sprintf("field_%d", nd.Id)
			} else {
				nd.Name = fmt.Sprintf("field_idx_%d", i)
			}
			nd.Normalize()
		}
		if err := myUtils.ValidateIdentifier(nd.DisplayName()); err != nil {
			return nil, fmt.Errorf("invalid imported node name %q: %w", nd.DisplayName(), err)
		}
		for k := range nd.Properties {
			if k == "unique" || k == "degree" {
				continue
			}
			if err := myUtils.ValidateIdentifier(k); err != nil {
				return nil, fmt.Errorf("invalid imported node property key %q: %w", k, err)
			}
		}
		normNodes[i] = nd
	}

	normRelTypes := make([]string, len(snapshot.Relations))
	for i, rel := range snapshot.Relations {
		relType := strings.TrimSpace(rel.Type)
		if relType == "" {
			relType = "FK"
		}
		if err := myUtils.ValidateIdentifier(relType); err != nil {
			return nil, fmt.Errorf("invalid imported relation type %q: %w", relType, err)
		}
		for k := range rel.Properties {
			if k == "unique" {
				continue
			}
			if err := myUtils.ValidateIdentifier(k); err != nil {
				return nil, fmt.Errorf("invalid imported relation property key %q: %w", k, err)
			}
		}
		normRelTypes[i] = relType
	}

	if mode == "replace" {
		if err := store.ClearGraph(ctx); err != nil {
			return nil, fmt.Errorf("clear graph for replace import: %w", err)
		}
	}

	oldToNewID := make(map[int64]int64, len(normNodes))
	keyToNewID := make(map[string]int64, len(normNodes))
	uniqueByNewID := make(map[int64]bool, len(normNodes))
	nodeIdxByID := make(map[int64]int, len(normNodes))
	importedNodes := make([]domain.Node, 0, len(normNodes))

	for _, nd := range normNodes {
		merged, err := store.MergeFieldNode(ctx, &nd)
		if err != nil {
			return nil, fmt.Errorf("merge node %s.%s: %w", nd.Label, nd.DisplayName(), err)
		}
		if nd.Id >= 0 {
			oldToNewID[nd.Id] = merged.Id
		}
		keyToNewID[nd.Label+"."+nd.DisplayName()] = merged.Id
		uniqueByNewID[merged.Id] = merged.IsUnique
		if idx, seen := nodeIdxByID[merged.Id]; seen {
			importedNodes[idx] = *merged
		} else {
			nodeIdxByID[merged.Id] = len(importedNodes)
			importedNodes = append(importedNodes, *merged)
		}
	}

	resolveEndpoint := func(ep *domain.Node) (int64, bool) {
		if ep == nil {
			return -1, false
		}
		if ep.Id >= 0 {
			if newID, ok := oldToNewID[ep.Id]; ok {
				return newID, true
			}
		}
		if ep.Label != "" {
			ep.Normalize()
			col := ep.DisplayName()
			if col != "" {
				if newID, ok := keyToNewID[ep.Label+"."+col]; ok {
					return newID, true
				}
				if mode != "replace" && myUtils.ValidateIdentifier(ep.Label) == nil && myUtils.ValidateIdentifier(col) == nil {
					mRes, mErr := store.MatchNode(ctx, &domain.Node{
						Id:         -1,
						Label:      ep.Label,
						Name:       col,
						Properties: map[string]string{"name": col},
					})
					if mErr == nil && mRes != nil && len(mRes.Nodes) == 1 {
						keyToNewID[ep.Label+"."+col] = mRes.Nodes[0].Id
						uniqueByNewID[mRes.Nodes[0].Id] = mRes.Nodes[0].IsUnique
						return mRes.Nodes[0].Id, true
					}
				}
			}
		}
		return -1, false
	}

	relIdxByID := make(map[int64]int, len(snapshot.Relations))
	importedRels := make([]domain.Relation, 0, len(snapshot.Relations))
	skipped := 0
	for i, rel := range snapshot.Relations {
		fromID, okFrom := resolveEndpoint(rel.FromNode)
		toID, okTo := resolveEndpoint(rel.ToNode)
		if !okFrom || !okTo {
			skipped++
			continue
		}
		relType := normRelTypes[i]
		toUnique := rel.ToNodeIsUnique
		if rel.ToUniqueOmitted() && !rel.HasExplicitToUnique() {
			if rel.ToNode != nil && !rel.ToNode.UniqueOmitted() && rel.ToNode.IsUnique {
				toUnique = true
			} else {
				toUnique = uniqueByNewID[toID]
			}
		}
		mergedRel, err := store.MergeRelation(ctx, fromID, toID, relType, rel.Properties, toUnique)
		if err != nil {
			return nil, fmt.Errorf("merge relation (%d)-[%s]->(%d): %w", fromID, relType, toID, err)
		}
		if idx, seen := relIdxByID[mergedRel.Id]; seen {
			importedRels[idx] = *mergedRel
		} else {
			relIdxByID[mergedRel.Id] = len(importedRels)
			importedRels = append(importedRels, *mergedRel)
		}
	}

	return &domain.ImportGraphResult{
		ImportedNodes:     len(importedNodes),
		ImportedRelations: len(importedRels),
		SkippedRelations:  skipped,
		Nodes:             importedNodes,
		Relations:         importedRels,
	}, nil
}
