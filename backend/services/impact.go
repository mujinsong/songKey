package services

import (
	"context"
	"fmt"
	"songKey/dao"
	"songKey/domain"
	"songKey/myUtils"
	"sort"
	"strings"
)

// AnalyzeImpactWithStore traces upstream, downstream, or bidirectional field dependencies
// from an origin node up to MaxDepth hops and summarizes impacted tables and depth groups.
func AnalyzeImpactWithStore(ctx context.Context, store dao.GraphStore, req *domain.ImpactAnalysisRequest) (*domain.ImpactAnalysisResult, error) {
	if store == nil {
		return nil, fmt.Errorf("graph store is not initialized")
	}
	if req == nil {
		return nil, fmt.Errorf("request payload is required")
	}

	direction := strings.ToLower(strings.TrimSpace(req.Direction))
	if direction == "" {
		direction = "downstream"
	}
	if direction != "downstream" && direction != "upstream" && direction != "both" {
		return nil, fmt.Errorf("invalid direction %q: must be downstream, upstream, or both", req.Direction)
	}

	maxDepth := req.MaxDepth
	if maxDepth < 0 {
		return nil, fmt.Errorf("max_depth must be non-negative")
	}
	if maxDepth == 0 {
		maxDepth = 3
	}
	if maxDepth > 10 {
		maxDepth = 10
	}

	includeSame := true
	if req.IncludeSameTable != nil {
		includeSame = *req.IncludeSameTable
	}

	graph, err := store.GetAllGraph(ctx)
	if err != nil {
		return nil, err
	}

	nodeByID := make(map[int64]domain.Node, len(graph.Nodes))
	for _, n := range graph.Nodes {
		n.Normalize()
		nodeByID[n.Id] = n
	}

	var origin domain.Node
	found := false
	if req.NodeID != nil {
		if *req.NodeID < 0 {
			return nil, fmt.Errorf("node_id must be >= 0 (got %d)", *req.NodeID)
		}
		if nd, ok := nodeByID[*req.NodeID]; ok {
			origin = nd
			found = true
		} else {
			return nil, fmt.Errorf("origin node id %d not found", *req.NodeID)
		}
	} else if strings.TrimSpace(req.Field) != "" {
		parts := strings.Split(strings.TrimSpace(req.Field), ".")
		if len(parts) != 2 || strings.TrimSpace(parts[0]) == "" || strings.TrimSpace(parts[1]) == "" {
			return nil, fmt.Errorf("invalid field %q: expected format \"table.field\"", req.Field)
		}
		table := strings.TrimSpace(parts[0])
		field := strings.TrimSpace(parts[1])
		if err := myUtils.ValidateIdentifier(table); err != nil {
			return nil, err
		}
		if err := myUtils.ValidateIdentifier(field); err != nil {
			return nil, err
		}
		for _, nd := range graph.Nodes {
			if nd.Label == table && nd.DisplayName() == field {
				nd.Normalize()
				origin = nd
				found = true
				break
			}
		}
		if !found {
			return nil, fmt.Errorf("origin field %q not found", req.Field)
		}
	} else {
		return nil, fmt.Errorf("node_id or field (table.field) is required")
	}

	type adjEdge struct {
		neighborID int64
		rel        domain.Relation
	}
	outAdj := make(map[int64][]adjEdge)
	inAdj := make(map[int64][]adjEdge)

	for _, rel := range graph.Relations {
		if rel.FromNode == nil || rel.ToNode == nil {
			continue
		}
		if !includeSame && rel.Type == "SAME_TABLE" {
			continue
		}
		outAdj[rel.FromNode.Id] = append(outAdj[rel.FromNode.Id], adjEdge{neighborID: rel.ToNode.Id, rel: rel})
		inAdj[rel.ToNode.Id] = append(inAdj[rel.ToNode.Id], adjEdge{neighborID: rel.FromNode.Id, rel: rel})
	}

	sortAdj := func(m map[int64][]adjEdge) {
		for k := range m {
			list := m[k]
			sort.Slice(list, func(i, j int) bool { return list[i].rel.Id < list[j].rel.Id })
			m[k] = list
		}
	}
	sortAdj(outAdj)
	sortAdj(inAdj)

	dist := map[int64]int{origin.Id: 0}
	queue := []int64{origin.Id}
	depthNodes := make(map[int][]domain.Node)
	nodesOut := []domain.Node{origin}
	relSeen := make(map[string]bool)
	relsOut := make([]domain.Relation, 0)
	tableSet := make(map[string]bool)

	neighborsOf := func(id int64) []adjEdge {
		switch direction {
		case "downstream":
			return outAdj[id]
		case "upstream":
			return inAdj[id]
		default:
			combined := make([]adjEdge, 0, len(outAdj[id])+len(inAdj[id]))
			combined = append(combined, outAdj[id]...)
			combined = append(combined, inAdj[id]...)
			return combined
		}
	}

	for len(queue) > 0 {
		currID := queue[0]
		queue = queue[1:]
		d := dist[currID]
		if d >= maxDepth {
			continue
		}

		for _, edge := range neighborsOf(currID) {
			nextID := edge.neighborID
			nextNode, ok := nodeByID[nextID]
			if !ok {
				continue
			}

			if _, seen := dist[nextID]; !seen {
				dist[nextID] = d + 1
				queue = append(queue, nextID)
				nodesOut = append(nodesOut, nextNode)
				depthNodes[d+1] = append(depthNodes[d+1], nextNode)
				if nextNode.Label != "" {
					tableSet[nextNode.Label] = true
				}
			}

			if dist[nextID] <= maxDepth && (direction == "both" || dist[nextID] > d) {
				k := edgeKey(edge.rel)
				if !relSeen[k] {
					relSeen[k] = true
					relsOut = append(relsOut, edge.rel)
				}
			}
		}
	}

	byDepth := make([]domain.ImpactDepthGroup, 0, len(depthNodes))
	for depth := 1; depth <= maxDepth; depth++ {
		if grp, ok := depthNodes[depth]; ok && len(grp) > 0 {
			sort.Slice(grp, func(i, j int) bool { return grp[i].Id < grp[j].Id })
			byDepth = append(byDepth, domain.ImpactDepthGroup{
				Depth: depth,
				Nodes: grp,
			})
		}
	}

	impactedTables := make([]string, 0, len(tableSet))
	for tbl := range tableSet {
		impactedTables = append(impactedTables, tbl)
	}
	sort.Strings(impactedTables)

	sort.SliceStable(relsOut, func(i, j int) bool { return relsOut[i].Id < relsOut[j].Id })

	return &domain.ImpactAnalysisResult{
		Origin:         origin,
		Direction:      direction,
		MaxDepth:       maxDepth,
		ImpactedTables: impactedTables,
		Nodes:          nodesOut,
		Relations:      relsOut,
		ByDepth:        byDepth,
	}, nil
}
