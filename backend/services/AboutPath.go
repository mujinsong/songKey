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
		if id < 0 {
			return nil, fmt.Errorf("node id must be >= 0 (got %d)", id)
		}
		if !seen[id] {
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

func hasEndpointSelector(ids []int64, fields []string, legacy *domain.Node) bool {
	return len(ids) > 0 || len(fields) > 0 || (legacy != nil && legacy.HasSelector())
}

func resolveQueryEndpoints(ctx context.Context, store dao.GraphStore, ids []int64, fields []string, legacy *domain.Node) ([]int64, error) {
	out, err := resolveFieldSelectors(ctx, store, ids, fields)
	if err != nil {
		return nil, err
	}
	if legacy != nil && legacy.HasSelector() {
		seen := make(map[int64]bool, len(out))
		for _, id := range out {
			seen[id] = true
		}
		res, err := store.MatchNode(ctx, legacy)
		if err != nil {
			return nil, err
		}
		if res == nil || len(res.Nodes) == 0 {
			return nil, fmt.Errorf("endpoint selector matched no nodes")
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

// QueryPathWithStore queries paths between StartNode/StartFields/FromNode and EndNode/EndFields/ToNode,
// enforces degree constraints, supports zero-hop same-column queries, and generates comprehensive and per-path SQL JOIN statements.
func QueryPathWithStore(ctx context.Context, store dao.GraphStore, query *domain.RelationQuery) (*domain.PathQueryResult, error) {
	if store == nil {
		return nil, fmt.Errorf("graph store is not initialized")
	}
	if query == nil {
		return nil, fmt.Errorf("query payload is required")
	}
	if !hasEndpointSelector(query.StartNode, query.StartFields, query.FromNode) ||
		!hasEndpointSelector(query.EndNode, query.EndFields, query.ToNode) {
		return nil, fmt.Errorf("start_node/start_fields and end_node/end_fields must both be non-empty")
	}

	startIDs, err := resolveQueryEndpoints(ctx, store, query.StartNode, query.StartFields, query.FromNode)
	if err != nil {
		return nil, err
	}
	endIDs, err := resolveQueryEndpoints(ctx, store, query.EndNode, query.EndFields, query.ToNode)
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
	if query.IsDirect {
		if query.Min > 1 {
			return nil, fmt.Errorf("min (%d) cannot exceed 1 when is_direct is true", query.Min)
		}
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

	var rawPaths []domain.RawPath
	if len(startIDs) <= 1 {
		var err error
		rawPaths, err = store.QueryRawPaths(ctx, startIDs, endIDs, minHops, maxHops, limit)
		if err != nil {
			return nil, err
		}
	} else {
		remaining := limit
		rawPaths = make([]domain.RawPath, 0, limit)
		seenRaw := make(map[string]bool, limit)
		quotas := make([]int, len(startIDs))
		saturated := make([]bool, len(startIDs))
		for i, sid := range startIDs {
			remStarts := len(startIDs) - i
			quota := 1
			if remaining > 0 {
				quota = (remaining + remStarts - 1) / remStarts
				if quota < 1 {
					quota = 1
				}
			}
			part, err := store.QueryRawPaths(ctx, []int64{sid}, endIDs, minHops, maxHops, quota)
			if err != nil {
				return nil, err
			}
			quotas[i] = quota
			saturated[i] = len(part) == quota && quota < 1000
			added := 0
			for _, rp := range part {
				sig := rawPathSignature(rp)
				if !seenRaw[sig] {
					seenRaw[sig] = true
					rawPaths = append(rawPaths, rp)
					added++
				}
			}
			if remaining > added {
				remaining -= added
			} else {
				remaining = 0
			}
		}
		for remaining > 0 {
			satCount := 0
			for _, sat := range saturated {
				if sat {
					satCount++
				}
			}
			if satCount == 0 {
				break
			}
			addedAny := false
			for i, sid := range startIDs {
				if !saturated[i] || remaining <= 0 {
					continue
				}
				extra := (remaining + satCount - 1) / satCount
				satCount--
				newQuota := quotas[i] + extra
				if newQuota > 1000 {
					newQuota = 1000
				}
				if newQuota <= quotas[i] {
					saturated[i] = false
					continue
				}
				part, err := store.QueryRawPaths(ctx, []int64{sid}, endIDs, minHops, maxHops, newQuota)
				if err != nil {
					return nil, err
				}
				quotas[i] = newQuota
				saturated[i] = len(part) == newQuota && newQuota < 1000
				for _, rp := range part {
					if remaining == 0 {
						break
					}
					sig := rawPathSignature(rp)
					if !seenRaw[sig] {
						seenRaw[sig] = true
						rawPaths = append(rawPaths, rp)
						remaining--
						addedAny = true
					}
				}
			}
			if !addedAny {
				break
			}
		}
	}

	// Support zero-hop queries where the exact same column appears in both start and end selectors.
	if !query.IsDirect && query.Min <= 1 {
		endSet := make(map[int64]bool, len(endIDs))
		for _, id := range endIDs {
			endSet[id] = true
		}
		for _, sid := range startIDs {
			if !endSet[sid] {
				continue
			}
			exists := false
			for _, rp := range rawPaths {
				if len(rp.Nodes) > 0 && rp.Nodes[0].Id == sid && rp.Nodes[len(rp.Nodes)-1].Id == sid {
					exists = true
					break
				}
			}
			if exists {
				continue
			}
			mRes, mErr := store.MatchNode(ctx, &domain.Node{Id: sid})
			if mErr != nil {
				return nil, mErr
			}
			if mRes != nil && len(mRes.Nodes) > 0 {
				rawPaths = append(rawPaths, domain.RawPath{Nodes: []domain.Node{mRes.Nodes[0]}})
			}
		}
	}

	filtered := FilterPathsByDegree(startIDs, rawPaths)
	filtered.SQL = GenerateSQLWithDialect(startIDs, endIDs, filtered, query.JoinType, query.Dialect)
	if len(filtered.Paths) > 0 && filtered.SQL != nil {
		usedStarts := make(map[int64]bool, len(startIDs))
		reachedEnds := make(map[int64]bool, len(endIDs))
		for _, p := range filtered.Paths {
			if len(p.Nodes) == 0 {
				continue
			}
			usedStarts[p.Nodes[0].Id] = true
			reachedEnds[p.Nodes[len(p.Nodes)-1].Id] = true
		}
		nodeLabelByID := make(map[int64]string, len(filtered.Nodes))
		for _, nd := range filtered.Nodes {
			nd.Normalize()
			nodeLabelByID[nd.Id] = formatNodeLabel(nd)
		}
		describeID := func(id int64) string {
			if lbl, ok := nodeLabelByID[id]; ok {
				return lbl
			}
			if mRes, mErr := store.MatchNode(ctx, &domain.Node{Id: id}); mErr == nil && mRes != nil && len(mRes.Nodes) > 0 {
				nd := mRes.Nodes[0]
				nd.Normalize()
				lbl := formatNodeLabel(nd)
				nodeLabelByID[id] = lbl
				return lbl
			}
			return fmt.Sprintf("node#%d", id)
		}

		missingEndSeen := make(map[int64]bool)
		var missingEnds []string
		for _, eid := range endIDs {
			if !reachedEnds[eid] && !missingEndSeen[eid] {
				missingEndSeen[eid] = true
				missingEnds = append(missingEnds, describeID(eid))
			}
		}
		if len(missingEnds) > 0 {
			filtered.SQL.Warnings = append(filtered.SQL.Warnings, fmt.Sprintf("部分终点字段未找到满足入度条件的可达路径，已从 SELECT 中省略: %s", strings.Join(missingEnds, ", ")))
		}

		unusedStartSeen := make(map[int64]bool)
		var unusedStarts []string
		for _, sid := range startIDs {
			if !usedStarts[sid] && !unusedStartSeen[sid] {
				unusedStartSeen[sid] = true
				unusedStarts = append(unusedStarts, describeID(sid))
			}
		}
		if len(unusedStarts) > 0 {
			filtered.SQL.Warnings = append(filtered.SQL.Warnings, fmt.Sprintf("部分起点字段未参与任何有效可达路径，已从 WHERE 中省略: %s", strings.Join(unusedStarts, ", ")))
		}
	}

	// Populate dedicated SQL for each individual valid path (pulling in sibling paths
	// when a path traverses degree > 1 composite-key nodes).
	for i := range filtered.Paths {
		p := filtered.Paths[i]
		if len(p.Nodes) == 0 {
			continue
		}
		subStarts, subPaths := supportingPathsForSingle(startIDs, i, filtered.Paths)
		subNodes := make([]domain.Node, 0)
		subRels := make([]domain.Relation, 0)
		seenNode := make(map[int64]bool)
		seenRel := make(map[string]bool)
		for _, sp := range subPaths {
			for _, nd := range sp.Nodes {
				if !seenNode[nd.Id] {
					seenNode[nd.Id] = true
					subNodes = append(subNodes, nd)
				}
			}
			for _, r := range sp.Relations {
				rk := edgeKey(r)
				if !seenRel[rk] {
					seenRel[rk] = true
					subRels = append(subRels, r)
				}
			}
		}
		singleEnd := []int64{p.Nodes[len(p.Nodes)-1].Id}
		singleRes := GenerateSQLWithDialect(subStarts, singleEnd, &domain.PathQueryResult{
			Nodes:     subNodes,
			Relations: subRels,
			Paths:     subPaths,
		}, query.JoinType, query.Dialect)
		if singleRes != nil {
			filtered.Paths[i].SQL = singleRes.SQL
		}
	}

	return filtered, nil
}

func rawPathSignature(p domain.RawPath) string {
	var b strings.Builder
	for _, n := range p.Nodes {
		b.WriteString(fmt.Sprintf("%d,", n.Id))
	}
	b.WriteByte('|')
	for _, r := range p.Relations {
		b.WriteString(edgeKey(r))
		b.WriteByte(',')
	}
	return b.String()
}

func pathSignature(p domain.PathDetail) string {
	var b strings.Builder
	for _, n := range p.Nodes {
		b.WriteString(fmt.Sprintf("%d,", n.Id))
	}
	b.WriteByte('|')
	for _, r := range p.Relations {
		b.WriteString(edgeKey(r))
		b.WriteByte(',')
	}
	return b.String()
}

func supportingPathsForSingle(allStarts []int64, targetIdx int, allPaths []domain.PathDetail) ([]int64, []domain.PathDetail) {
	target := allPaths[targetIdx]
	solo := FilterPathsByDegree([]int64{target.Nodes[0].Id}, []domain.RawPath{{
		Nodes:     target.Nodes,
		Relations: target.Relations,
	}})
	if len(solo.Paths) > 0 {
		return []int64{target.Nodes[0].Id}, []domain.PathDetail{target}
	}

	targetSig := pathSignature(target)
	startSet := make(map[int64]bool, len(allStarts))
	for _, id := range allStarts {
		startSet[id] = true
	}

	selected := []domain.PathDetail{target}
	used := map[int]bool{targetIdx: true}

	for len(selected) < len(allPaths) {
		rawSub := make([]domain.RawPath, 0, len(selected))
		seenPairs := make(map[string]bool)
		inCount := make(map[int64]int)
		selectedNodes := make(map[int64]domain.Node)
		for _, sp := range selected {
			rawSub = append(rawSub, domain.RawPath{Nodes: sp.Nodes, Relations: sp.Relations})
			for _, nd := range sp.Nodes {
				nd.Normalize()
				selectedNodes[nd.Id] = nd
			}
			for idx, rel := range sp.Relations {
				var fromID, toID int64 = -1, -1
				if rel.FromNode != nil {
					fromID = rel.FromNode.Id
				} else if idx < len(sp.Nodes) {
					fromID = sp.Nodes[idx].Id
				}
				if rel.ToNode != nil {
					toID = rel.ToNode.Id
				} else if idx+1 < len(sp.Nodes) {
					toID = sp.Nodes[idx+1].Id
				}
				if fromID < 0 || toID < 0 {
					continue
				}
				pairKey := fmt.Sprintf("%d->%d", fromID, toID)
				if seenPairs[pairKey] {
					continue
				}
				seenPairs[pairKey] = true
				inCount[toID]++
			}
		}

		subFiltered := FilterPathsByDegree(allStarts, rawSub)
		survived := false
		for _, fp := range subFiltered.Paths {
			if pathSignature(fp) == targetSig {
				survived = true
				break
			}
		}
		if survived {
			break
		}

		underSatisfied := make(map[int64]bool)
		for id, nd := range selectedNodes {
			if !startSet[id] && inCount[id] < nd.EffectiveDegree() {
				underSatisfied[id] = true
			}
		}

		chosen := -1
		if len(underSatisfied) > 0 {
			for i, cand := range allPaths {
				if used[i] {
					continue
				}
				for idx, rel := range cand.Relations {
					var fromID, toID int64 = -1, -1
					if rel.FromNode != nil {
						fromID = rel.FromNode.Id
					} else if idx < len(cand.Nodes) {
						fromID = cand.Nodes[idx].Id
					}
					if rel.ToNode != nil {
						toID = rel.ToNode.Id
					} else if idx+1 < len(cand.Nodes) {
						toID = cand.Nodes[idx+1].Id
					}
					if fromID >= 0 && toID >= 0 && !seenPairs[fmt.Sprintf("%d->%d", fromID, toID)] && underSatisfied[toID] {
						chosen = i
						break
					}
				}
				if chosen >= 0 {
					break
				}
			}
		}
		if chosen < 0 {
			for i := range allPaths {
				if !used[i] {
					chosen = i
					break
				}
			}
		}
		if chosen < 0 {
			break
		}
		used[chosen] = true
		selected = append(selected, allPaths[chosen])
	}

	subStartSet := make(map[int64]bool)
	for _, sp := range selected {
		if len(sp.Nodes) > 0 {
			subStartSet[sp.Nodes[0].Id] = true
		}
	}
	subStarts := make([]int64, 0, len(subStartSet))
	added := make(map[int64]bool, len(subStartSet))
	for _, id := range allStarts {
		if subStartSet[id] && !added[id] {
			added[id] = true
			subStarts = append(subStarts, id)
		}
	}
	for _, sp := range selected {
		if len(sp.Nodes) > 0 && !added[sp.Nodes[0].Id] {
			added[sp.Nodes[0].Id] = true
			subStarts = append(subStarts, sp.Nodes[0].Id)
		}
	}
	return subStarts, selected
}

func resolveFieldsFromNodesOrStore(ctx context.Context, store dao.GraphStore, nodes []domain.Node, ids []int64, fields []string) ([]int64, error) {
	seen := make(map[int64]bool, len(ids)+len(fields))
	out := make([]int64, 0, len(ids)+len(fields))
	for _, id := range ids {
		if id < 0 {
			return nil, fmt.Errorf("node id must be >= 0 (got %d)", id)
		}
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}

	var unmatched []string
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
		matched := false
		for _, n := range nodes {
			if n.Label == table && n.DisplayName() == field {
				matched = true
				if !seen[n.Id] {
					seen[n.Id] = true
					out = append(out, n.Id)
				}
			}
		}
		if !matched {
			unmatched = append(unmatched, trimmed)
		}
	}

	if len(unmatched) > 0 {
		if store == nil {
			return nil, fmt.Errorf("field node %q not found", unmatched[0])
		}
		resolved, err := resolveFieldSelectors(ctx, store, nil, unmatched)
		if err != nil {
			return nil, err
		}
		for _, id := range resolved {
			if !seen[id] {
				seen[id] = true
				out = append(out, id)
			}
		}
	}
	return out, nil
}

// GenerateSQLWithStore generates SQL either from a path query or directly from provided nodes/relations.
func GenerateSQLWithStore(ctx context.Context, store dao.GraphStore, req *domain.GenerateSQLRequest) (*domain.SQLResult, error) {
	if req == nil {
		return nil, fmt.Errorf("request payload is required")
	}
	hasStarts := len(req.StartNode) > 0 || len(req.StartFields) > 0
	hasEnds := len(req.EndNode) > 0 || len(req.EndFields) > 0
	if hasStarts && hasEnds && len(req.Nodes) == 0 && len(req.Relations) == 0 {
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
			Limit:       req.Limit,
		})
		if err != nil {
			return nil, err
		}
		return res.SQL, nil
	}

	if len(req.Nodes) == 0 && len(req.Relations) == 0 {
		return nil, fmt.Errorf("provide either start_node/end_node (or start_fields/end_fields) or nodes/relations")
	}

	maxID := int64(0)
	for _, n := range req.Nodes {
		if n.Id > maxID {
			maxID = n.Id
		}
	}
	for _, rel := range req.Relations {
		if rel.FromNode != nil && rel.FromNode.Id > maxID {
			maxID = rel.FromNode.Id
		}
		if rel.ToNode != nil && rel.ToNode.Id > maxID {
			maxID = rel.ToNode.Id
		}
	}
	nextSynthID := maxID + 1
	allocSynth := func() int64 {
		id := nextSynthID
		nextSynthID++
		return id
	}

	combinedNodes := make([]domain.Node, 0, len(req.Nodes)+2*len(req.Relations))
	seenNodeID := make(map[int64]bool, len(req.Nodes))
	idByTableCol := make(map[string]int64, len(req.Nodes))
	ensureSubgraphNode := func(raw domain.Node) (domain.Node, bool) {
		raw.Normalize()
		lbl := strings.TrimSpace(raw.Label)
		col := strings.TrimSpace(raw.DisplayName())
		if raw.Id >= 0 {
			if lbl == "" && store != nil {
				if mRes, mErr := store.MatchNode(ctx, &domain.Node{Id: raw.Id}); mErr == nil && mRes != nil && len(mRes.Nodes) > 0 {
					raw = mRes.Nodes[0]
					raw.Normalize()
					lbl = strings.TrimSpace(raw.Label)
					col = strings.TrimSpace(raw.DisplayName())
				}
			}
			if lbl != "" && col != "" {
				idByTableCol[lbl+"\x00"+col] = raw.Id
			}
			if !seenNodeID[raw.Id] {
				seenNodeID[raw.Id] = true
				combinedNodes = append(combinedNodes, raw)
			}
			return raw, true
		}
		if lbl == "" || col == "" {
			return raw, false
		}
		tcKey := lbl + "\x00" + col
		if existingID, ok := idByTableCol[tcKey]; ok {
			raw.Id = existingID
			return raw, true
		}
		if store != nil && myUtils.ValidateIdentifier(lbl) == nil && myUtils.ValidateIdentifier(col) == nil {
			mRes, mErr := store.MatchNode(ctx, &domain.Node{
				Id:         -1,
				Label:      lbl,
				Name:       col,
				Properties: map[string]string{"name": col},
			})
			if mErr == nil && mRes != nil && len(mRes.Nodes) == 1 {
				matched := mRes.Nodes[0]
				matched.Normalize()
				raw.Id = matched.Id
				if !raw.IsUnique {
					raw.IsUnique = matched.IsUnique
				}
				if raw.Degree <= 0 {
					raw.Degree = matched.Degree
				}
				for k, v := range matched.Properties {
					if _, has := raw.Properties[k]; !has {
						raw.Properties[k] = v
					}
				}
				raw.Normalize()
			}
		}
		if raw.Id < 0 {
			raw.Id = allocSynth()
		}
		idByTableCol[tcKey] = raw.Id
		if !seenNodeID[raw.Id] {
			seenNodeID[raw.Id] = true
			combinedNodes = append(combinedNodes, raw)
		}
		return raw, true
	}

	for _, n := range req.Nodes {
		_, _ = ensureSubgraphNode(n)
	}
	hydratedRels := make([]domain.Relation, 0, len(req.Relations))
	for _, rel := range req.Relations {
		rCopy := rel
		if rel.FromNode != nil {
			if fn, ok := ensureSubgraphNode(*rel.FromNode); ok {
				fnCopy := fn
				rCopy.FromNode = &fnCopy
			}
		}
		if rel.ToNode != nil {
			if tn, ok := ensureSubgraphNode(*rel.ToNode); ok {
				tnCopy := tn
				rCopy.ToNode = &tnCopy
			}
		}
		hydratedRels = append(hydratedRels, rCopy)
	}

	startIDs, err := resolveFieldsFromNodesOrStore(ctx, store, combinedNodes, req.StartNode, req.StartFields)
	if err != nil {
		return nil, err
	}
	endIDs, err := resolveFieldsFromNodesOrStore(ctx, store, combinedNodes, req.EndNode, req.EndFields)
	if err != nil {
		return nil, err
	}
	if store != nil {
		for _, id := range append(append([]int64(nil), startIDs...), endIDs...) {
			if id >= 0 && !seenNodeID[id] {
				if mRes, mErr := store.MatchNode(ctx, &domain.Node{Id: id}); mErr == nil && mRes != nil && len(mRes.Nodes) > 0 {
					nd := mRes.Nodes[0]
					nd.Normalize()
					seenNodeID[nd.Id] = true
					combinedNodes = append(combinedNodes, nd)
				}
			}
		}
	}

	pqr := &domain.PathQueryResult{
		Nodes:     combinedNodes,
		Relations: hydratedRels,
	}
	return GenerateSQLWithDialect(startIDs, endIDs, pqr, req.JoinType, req.Dialect), nil
}
