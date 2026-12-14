package services

import (
	"context"
	"fmt"
	"songKey/dao"
	"songKey/domain"
	"songKey/global"
	"songKey/myUtils"
	"strings"
)

// QueryPath queries valid field paths and generates SQL using global.Graph.
func QueryPath(query *domain.RelationQuery) (*domain.PathQueryResult, error) {
	return QueryPathWithStore(context.Background(), global.Graph, query)
}

func resolveFieldSelectors(ctx context.Context, store dao.GraphStore, ids []int64, fields []string) ([]int64, error) {
	seen := make(map[int64]bool, len(ids)+len(fields))
	out := make([]int64, 0, len(ids)+len(fields))
	for _, id := range ids {
		if id >= 0 && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}

	for _, raw := range fields {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		parts := strings.Split(trimmed, ".")
		if len(parts) != 2 || strings.TrimSpace(parts[0]) == "" || strings.TrimSpace(parts[1]) == "" {
			return nil, fmt.Errorf("invalid field selector %q: expected format \"table.field\"", raw)
		}
		table := strings.TrimSpace(parts[0])
		field := strings.TrimSpace(parts[1])
		if err := myUtils.ValidateIdentifier(table); err != nil {
			return nil, err
		}
		if err := myUtils.ValidateIdentifier(field); err != nil {
			return nil, err
		}

		res, err := store.MatchNode(ctx, &domain.Node{
			Id:         -1,
			Label:      table,
			Name:       field,
			Properties: map[string]string{"name": field},
		})
		if err != nil {
			return nil, err
		}
		if res == nil || len(res.Nodes) == 0 {
			return nil, fmt.Errorf("field node %q not found", trimmed)
		}
		for _, nd := range res.Nodes {
			if !seen[nd.Id] {
				seen[nd.Id] = true
				out = append(out, nd.Id)
			}
		}
	}
	return out, nil
}

// QueryPathWithStore queries paths between StartNode/StartFields and EndNode/EndFields,
// enforces degree constraints, and generates both comprehensive and per-path SQL JOIN statements.
func QueryPathWithStore(ctx context.Context, store dao.GraphStore, query *domain.RelationQuery) (*domain.PathQueryResult, error) {
	if store == nil {
		return nil, fmt.Errorf("graph store is not initialized")
	}
	if query == nil {
		return nil, fmt.Errorf("query payload is required")
	}
	if (len(query.StartNode) == 0 && len(query.StartFields) == 0) ||
		(len(query.EndNode) == 0 && len(query.EndFields) == 0) {
		return nil, fmt.Errorf("start_node/start_fields and end_node/end_fields must both be non-empty")
	}

	startIDs, err := resolveFieldSelectors(ctx, store, query.StartNode, query.StartFields)
	if err != nil {
		return nil, err
	}
	endIDs, err := resolveFieldSelectors(ctx, store, query.EndNode, query.EndFields)
	if err != nil {
		return nil, err
	}
	if len(startIDs) == 0 || len(endIDs) == 0 {
		return nil, fmt.Errorf("start_node and end_node resolved to empty sets")
	}

	if query.Min < 0 || query.Max < 0 {
		return nil, fmt.Errorf("min and max hop counts must be non-negative")
	}
	if query.Max > 0 && query.Min > query.Max {
		return nil, fmt.Errorf("min (%d) cannot exceed max (%d)", query.Min, query.Max)
	}

	minHops := query.Min
	maxHops := query.Max
	if query.IsDirect && minHops == 0 && maxHops == 0 {
		minHops = 1
		maxHops = 1
	} else {
		if minHops <= 0 {
			minHops = 1
		}
		if maxHops <= 0 {
			maxHops = 6
		}
	}
	if maxHops > 15 {
		return nil, fmt.Errorf("max hops (%d) exceeds limit of 15", maxHops)
	}
	if minHops > maxHops {
		return nil, fmt.Errorf("min (%d) cannot exceed max (%d)", minHops, maxHops)
	}

	limit := query.Limit
	if limit <= 0 {
		limit = 200
	} else if limit > 1000 {
		limit = 1000
	}

	rawPaths, err := store.QueryRawPaths(ctx, startIDs, endIDs, minHops, maxHops, limit)
	if err != nil {
		return nil, err
	}

	filtered := FilterPathsByDegree(startIDs, rawPaths)
	filtered.SQL = GenerateSQLWithDialect(startIDs, endIDs, filtered, query.JoinType, query.Dialect)

	// Populate dedicated SQL for each individual valid path
	for i := range filtered.Paths {
		p := filtered.Paths[i]
		if len(p.Nodes) == 0 {
			continue
		}
		singleStart := []int64{p.Nodes[0].Id}
		singleEnd := []int64{p.Nodes[len(p.Nodes)-1].Id}
		singleRes := GenerateSQLWithDialect(singleStart, singleEnd, &domain.PathQueryResult{
			Nodes:     p.Nodes,
			Relations: p.Relations,
			Paths:     []domain.PathDetail{p},
		}, query.JoinType, query.Dialect)
		if singleRes != nil {
			filtered.Paths[i].SQL = singleRes.SQL
		}
	}

	return filtered, nil
}

// GenerateSQLWithStore generates SQL either from a path query or directly from provided nodes/relations.
func GenerateSQLWithStore(ctx context.Context, store dao.GraphStore, req *domain.GenerateSQLRequest) (*domain.SQLResult, error) {
	if req == nil {
		return nil, fmt.Errorf("request payload is required")
	}
	hasStarts := len(req.StartNode) > 0 || len(req.StartFields) > 0
	hasEnds := len(req.EndNode) > 0 || len(req.EndFields) > 0
	if hasStarts && hasEnds {
		res, err := QueryPathWithStore(ctx, store, &domain.RelationQuery{
			StartNode:   req.StartNode,
			EndNode:     req.EndNode,
			StartFields: req.StartFields,
			EndFields:   req.EndFields,
			Min:         req.Min,
			Max:         req.Max,
			IsDirect:    req.IsDirect,
			JoinType:    req.JoinType,
			Dialect:     req.Dialect,
		})
		if err != nil {
			return nil, err
		}
		return res.SQL, nil
	}

	if len(req.Nodes) == 0 && len(req.Relations) == 0 {
		return nil, fmt.Errorf("provide either start_node/end_node (or start_fields/end_fields) or nodes/relations")
	}

	pqr := &domain.PathQueryResult{
		Nodes:     req.Nodes,
		Relations: req.Relations,
	}
	return GenerateSQLWithDialect(req.StartNode, req.EndNode, pqr, req.JoinType, req.Dialect), nil
}
