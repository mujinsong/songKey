package services

import (
	"fmt"
	"songKey/domain"
	"sort"
	"strings"
)

func normalizeJoinType(raw string) (keyword string, sqlClause string) {
	upper := strings.ToUpper(strings.TrimSpace(raw))
	if upper == "INNER" || upper == "INNER JOIN" {
		return "INNER", "INNER JOIN"
	}
	return "LEFT", "LEFT JOIN"
}

func normalizeDialect(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "postgres", "postgresql", "pg":
		return "postgres"
	case "ansi", "standard":
		return "ansi"
	default:
		return "mysql"
	}
}

func quoteIdentForDialect(ident, dialect string) string {
	if dialect == "postgres" || dialect == "ansi" {
		clean := strings.ReplaceAll(ident, `"`, `""`)
		return `"` + clean + `"`
	}
	clean := strings.ReplaceAll(ident, "`", "``")
	return "`" + clean + "`"
}

type tableInstance struct {
	key   string
	table string
	alias string
}

type joinCondition struct {
	leftAlias  string
	leftCol    string
	rightAlias string
	rightCol   string
	stepDesc   string
}

type boundNodeInstance struct {
	node    domain.Node
	instKey string
}

// SelectMinimalCoveringPaths picks a minimal shortest-path subset of paths that covers every
// reachable (startID, endID) pair while preserving all node degree constraints.
func SelectMinimalCoveringPaths(startIDs []int64, paths []domain.PathDetail) []domain.PathDetail {
	if len(paths) <= 1 {
		return paths
	}

	type pairKey struct {
		start int64
		end   int64
	}
	targetPairs := make(map[pairKey]bool)
	for _, p := range paths {
		if len(p.Nodes) == 0 {
			continue
		}
		targetPairs[pairKey{start: p.Nodes[0].Id, end: p.Nodes[len(p.Nodes)-1].Id}] = true
	}

	selectedIdx := make([]int, 0, len(targetPairs))
	used := make(map[int]bool)
	coveredPairs := make(map[pairKey]bool)

	// Pass 1: select the shortest path for each distinct (start, end) pair.
	for i, p := range paths {
		if len(p.Nodes) == 0 {
			continue
		}
		pk := pairKey{start: p.Nodes[0].Id, end: p.Nodes[len(p.Nodes)-1].Id}
		if !coveredPairs[pk] {
			coveredPairs[pk] = true
			used[i] = true
			selectedIdx = append(selectedIdx, i)
		}
	}

	startSet := make(map[int64]bool, len(startIDs))
	for _, id := range startIDs {
		startSet[id] = true
	}

	// Pass 2: if any selected path relies on additional incoming edges for degree > 1 nodes,
	// greedily pull in the shortest unused paths that satisfy under-satisfied nodes or missing pairs.
	for len(selectedIdx) < len(paths) {
		rawSub := make([]domain.RawPath, 0, len(selectedIdx))
		seenPairs := make(map[string]bool)
		inCount := make(map[int64]int)
		selectedNodes := make(map[int64]domain.Node)
		for _, idx := range selectedIdx {
			p := paths[idx]
			rawSub = append(rawSub, domain.RawPath{
				Nodes:     p.Nodes,
				Relations: p.Relations,
			})
			for _, nd := range p.Nodes {
				nd.Normalize()
				selectedNodes[nd.Id] = nd
			}
			for idx, rel := range p.Relations {
				var fromID, toID int64 = -1, -1
				if rel.FromNode != nil {
					fromID = rel.FromNode.Id
				} else if idx < len(p.Nodes) {
					fromID = p.Nodes[idx].Id
				}
				if rel.ToNode != nil {
					toID = rel.ToNode.Id
				} else if idx+1 < len(p.Nodes) {
					toID = p.Nodes[idx+1].Id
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

		filtered := FilterPathsByDegree(startIDs, rawSub)
		subPairs := make(map[pairKey]bool)
		for _, fp := range filtered.Paths {
			if len(fp.Nodes) > 0 {
				subPairs[pairKey{start: fp.Nodes[0].Id, end: fp.Nodes[len(fp.Nodes)-1].Id}] = true
			}
		}
		if len(subPairs) == len(targetPairs) {
			break
		}

		underSatisfied := make(map[int64]bool)
		for id, nd := range selectedNodes {
			if !startSet[id] && inCount[id] < nd.EffectiveDegree() {
				underSatisfied[id] = true
			}
		}

		chosen := -1
		// Priority 1: unseen incoming edge into an under-satisfied node.
		if len(underSatisfied) > 0 {
			for i := range paths {
				if used[i] {
					continue
				}
				for idx, rel := range paths[i].Relations {
					var fromID, toID int64 = -1, -1
					if rel.FromNode != nil {
						fromID = rel.FromNode.Id
					} else if idx < len(paths[i].Nodes) {
						fromID = paths[i].Nodes[idx].Id
					}
					if rel.ToNode != nil {
						toID = rel.ToNode.Id
					} else if idx+1 < len(paths[i].Nodes) {
						toID = paths[i].Nodes[idx+1].Id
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

		// Priority 2: uncovered target (start, end) pair.
		if chosen < 0 {
			for i := range paths {
				if used[i] || len(paths[i].Nodes) == 0 {
					continue
				}
				pk := pairKey{start: paths[i].Nodes[0].Id, end: paths[i].Nodes[len(paths[i].Nodes)-1].Id}
				if targetPairs[pk] && !subPairs[pk] {
					chosen = i
					break
				}
			}
		}

		// Priority 3: fallback to first unused path.
		if chosen < 0 {
			for i := range paths {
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
		selectedIdx = append(selectedIdx, chosen)
	}

	out := make([]domain.PathDetail, 0, len(selectedIdx))
	for _, idx := range selectedIdx {
		out = append(out, paths[idx])
	}
	return out
}

// GenerateSQLFromPathResult synthesizes an executable MySQL SELECT/JOIN query and explanation steps
// from validated graph paths (or fallback nodes/relations).
func GenerateSQLFromPathResult(startIDs, endIDs []int64, res *domain.PathQueryResult, joinType string) *domain.SQLResult {
	return GenerateSQLWithDialect(startIDs, endIDs, res, joinType, "mysql")
}

// GenerateSQLWithDialect synthesizes a dialect-aware (mysql, postgres, ansi) SELECT/JOIN query
// and explanation steps from validated graph paths.
func GenerateSQLWithDialect(startIDs, endIDs []int64, res *domain.PathQueryResult, joinType, dialect string) *domain.SQLResult {
	joinKind, joinClause := normalizeJoinType(joinType)
	sqlDialect := normalizeDialect(dialect)
	quote := func(ident string) string {
		return quoteIdentForDialect(ident, sqlDialect)
	}
	out := &domain.SQLResult{
		JoinType: joinKind,
		Dialect:  sqlDialect,
		Steps:    make([]string, 0),
		Tables:   make([]string, 0),
	}
	if res == nil || (len(res.Paths) == 0 && len(res.Nodes) == 0 && len(res.Relations) == 0) {
		out.Warnings = append(out.Warnings, "未找到满足入度条件的可达路径，无法生成 SQL")
		return out
	}

	// Build SQL from minimal covering shortest paths so detour paths do not bloat top-level JOINs.
	pathsForSQL := SelectMinimalCoveringPaths(startIDs, res.Paths)

	nodeMap := make(map[int64]domain.Node)
	directNodes := make([]domain.Node, 0, len(res.Nodes)+2*len(res.Relations))
	for _, n := range res.Nodes {
		n.Normalize()
		nodeMap[n.Id] = n
		directNodes = append(directNodes, n)
	}
	for _, p := range res.Paths {
		for _, n := range p.Nodes {
			n.Normalize()
			nodeMap[n.Id] = n
		}
	}
	for _, rel := range res.Relations {
		for _, ep := range []*domain.Node{rel.FromNode, rel.ToNode} {
			if ep == nil || ep.Id < 0 {
				continue
			}
			if _, exists := nodeMap[ep.Id]; !exists {
				nd := *ep
				nd.Normalize()
				nodeMap[nd.Id] = nd
				directNodes = append(directNodes, nd)
			}
		}
	}

	// Track per-node table instance keys so repeated table visits within a single path
	// get distinct aliases while normal multi-path convergence shares table aliases.
	// Keep startInstanceKey and endTargets distinct so self-joins never conflate WHERE (t0) and SELECT (t1).
	nodeInstanceKey := make(map[int64]string)
	startInstanceKey := make(map[int64]string)
	endSet := make(map[int64]bool, len(endIDs))
	for _, eid := range endIDs {
		endSet[eid] = true
	}
	endTargets := make([]boundNodeInstance, 0)
	endTargetSeen := make(map[string]bool)
	endTargetIDSeen := make(map[int64]bool)
	addEndTarget := func(nd domain.Node, instKey string) {
		if instKey == "" {
			return
		}
		bk := fmt.Sprintf("%d@%s", nd.Id, instKey)
		if endTargetSeen[bk] {
			return
		}
		endTargetSeen[bk] = true
		endTargetIDSeen[nd.Id] = true
		endTargets = append(endTargets, boundNodeInstance{node: nd, instKey: instKey})
	}
	instanceOrder := make([]string, 0)
	instanceTable := make(map[string]string)

	registerInstance := func(key, table string) {
		if _, exists := instanceTable[key]; !exists {
			instanceTable[key] = table
			instanceOrder = append(instanceOrder, key)
		}
	}

	crossEdges := make([]joinCondition, 0)
	seenCond := make(map[string]bool)
	stepSeen := make(map[string]bool)

	addStep := func(s string) {
		if s != "" && !stepSeen[s] {
			stepSeen[s] = true
			out.Steps = append(out.Steps, s)
		}
	}

	// boundPeerCol maps instA + "\x00" + colA + "\x00" + instB -> colB across paths so
	// composite FKs (colA1=colB1 AND colA2=colB2) share one alias while role-playing FKs
	// (colA1=colB AND colA2=colB with colA1 != colA2) allocate distinct aliases.
	boundPeerCol := make(map[string]string)
	// boundTargetTablePeer maps dstInst + "\x00" + dstCol + "\x00" + srcTable -> srcInst + "\x00" + srcCol
	// so distinct role-playing instances of srcTable (e.g. users#0 vs users#1) do not collapse back
	// onto the same downstream dstInst on the exact same dstCol (e.g. departments#0.id).
	boundTargetTablePeer := make(map[string]string)

	// Assign instance keys per path to detect self-joins, revisited tables, or role-playing FKs.
	for _, p := range pathsForSQL {
		tableVisitCount := make(map[string]int)
		usedInstKeysInPath := make(map[string]bool)
		pathInstKeys := make([]string, len(p.Nodes))
		for i, n := range p.Nodes {
			tbl := n.Label
			if tbl == "" {
				tbl = fmt.Sprintf("node_%d", n.Id)
			}
			occ := 0
			if i > 0 {
				prevTbl := p.Nodes[i-1].Label
				if prevTbl == "" {
					prevTbl = fmt.Sprintf("node_%d", p.Nodes[i-1].Id)
				}
				relType := ""
				if i-1 < len(p.Relations) {
					relType = p.Relations[i-1].Type
				}
				crossingInstance := tbl != prevTbl || (relType != "SAME_TABLE" && relType != "")
				if crossingInstance {
					fromKey := pathInstKeys[i-1]
					usedInstKeysInPath[fromKey] = true
					fromCol := p.Nodes[i-1].DisplayName()
					if fromCol == "" {
						fromCol = "id"
					}
					toCol := n.DisplayName()
					if toCol == "" {
						toCol = "id"
					}
					candOcc := 0
					for {
						candKey := fmt.Sprintf("%s#%d", tbl, candOcc)
						if usedInstKeysInPath[candKey] {
							candOcc++
							continue
						}
						prevTo, has1 := boundPeerCol[fromKey+"\x00"+fromCol+"\x00"+candKey]
						prevFrom, has2 := boundPeerCol[candKey+"\x00"+toCol+"\x00"+fromKey]
						prevSameTblPeer, has3 := boundTargetTablePeer[candKey+"\x00"+toCol+"\x00"+prevTbl]
						if (has1 && prevTo != toCol) || (has2 && prevFrom != fromCol) || (has3 && prevSameTblPeer != fromKey+"\x00"+fromCol) {
							candOcc++
							continue
						}
						break
					}
					occ = candOcc
					tableVisitCount[tbl] = occ
					chosenKey := fmt.Sprintf("%s#%d", tbl, occ)
					boundPeerCol[fromKey+"\x00"+fromCol+"\x00"+chosenKey] = toCol
					boundPeerCol[chosenKey+"\x00"+toCol+"\x00"+fromKey] = fromCol
					boundTargetTablePeer[chosenKey+"\x00"+toCol+"\x00"+prevTbl] = fromKey + "\x00" + fromCol
				} else {
					occ = tableVisitCount[tbl]
				}
			}
			key := fmt.Sprintf("%s#%d", tbl, occ)
			pathInstKeys[i] = key
			registerInstance(key, tbl)
			if _, ok := nodeInstanceKey[n.Id]; !ok {
				nodeInstanceKey[n.Id] = key
			}
		}

		if len(p.Nodes) > 0 {
			startNode := p.Nodes[0]
			if _, ok := startInstanceKey[startNode.Id]; !ok {
				startInstanceKey[startNode.Id] = pathInstKeys[0]
			}
			lastIdx := len(p.Nodes) - 1
			lastNode := p.Nodes[lastIdx]
			if len(endSet) == 0 || endSet[lastNode.Id] {
				addEndTarget(lastNode, pathInstKeys[lastIdx])
			}
		}

		if len(p.Relations) == 0 && len(p.Nodes) == 1 {
			col := p.Nodes[0].DisplayName()
			if col == "" {
				col = "id"
			}
			addStep(fmt.Sprintf("%s.%s (起点即终点)", instanceTable[pathInstKeys[0]], col))
		}
		for i, rel := range p.Relations {
			if i+1 >= len(p.Nodes) {
				continue
			}
			fromNode := p.Nodes[i]
			toNode := p.Nodes[i+1]
			fromKey := pathInstKeys[i]
			toKey := pathInstKeys[i+1]

			fromCol := fromNode.DisplayName()
			toCol := toNode.DisplayName()
			if fromCol == "" {
				fromCol = "id"
			}
			if toCol == "" {
				toCol = "id"
			}
			relType := rel.Type
			if relType == "" {
				relType = "REL"
			}
			addStep(fmt.Sprintf("%s.%s -[%s]-> %s.%s", instanceTable[fromKey], fromCol, relType, instanceTable[toKey], toCol))

			if fromKey == toKey {
				continue // Intra-table edge does not produce a SQL JOIN
			}
			sig := fmt.Sprintf("%s.%s=%s.%s", fromKey, fromCol, toKey, toCol)
			revSig := fmt.Sprintf("%s.%s=%s.%s", toKey, toCol, fromKey, fromCol)
			if seenCond[sig] || seenCond[revSig] {
				continue
			}
			seenCond[sig] = true
			crossEdges = append(crossEdges, joinCondition{
				leftAlias:  fromKey,
				leftCol:    fromCol,
				rightAlias: toKey,
				rightCol:   toCol,
				stepDesc:   fmt.Sprintf("JOIN %s ON %s.%s = %s.%s", instanceTable[toKey], instanceTable[fromKey], fromCol, instanceTable[toKey], toCol),
			})
		}
	}

	// Fallback if Paths was empty but Nodes/Relations were provided directly
	if len(pathsForSQL) == 0 {
		outRels := make(map[int64][]domain.Relation)
		for _, rel := range res.Relations {
			if rel.FromNode == nil || rel.ToNode == nil {
				continue
			}
			outRels[rel.FromNode.Id] = append(outRels[rel.FromNode.Id], rel)
		}
		tableNextOcc := make(map[string]int)
		tableOf := func(n domain.Node) string {
			if n.Label != "" {
				return n.Label
			}
			return fmt.Sprintf("node_%d", n.Id)
		}
		seedNode := func(id int64, markStart bool) bool {
			nd, ok := nodeMap[id]
			if !ok || nodeInstanceKey[id] != "" {
				return false
			}
			tbl := tableOf(nd)
			key := tbl + "#0"
			if tableNextOcc[tbl] == 0 {
				tableNextOcc[tbl] = 1
			}
			registerInstance(key, tbl)
			nodeInstanceKey[id] = key
			if markStart {
				startInstanceKey[id] = key
			}
			return true
		}

		q := make([]int64, 0, len(res.Nodes))
		drainQueue := func() {
			for len(q) > 0 {
				currID := q[0]
				q = q[1:]
				currKey := nodeInstanceKey[currID]
				currTbl := instanceTable[currKey]
				for _, rel := range outRels[currID] {
					toID := rel.ToNode.Id
					if toID == currID || nodeInstanceKey[toID] != "" {
						continue
					}
					tn, okT := nodeMap[toID]
					if !okT {
						tn = *rel.ToNode
						tn.Normalize()
						nodeMap[toID] = tn
					}
					toTbl := tableOf(tn)
					var toKey string
					if toTbl == currTbl {
						if rel.Type == "SAME_TABLE" || rel.Type == "" {
							toKey = currKey
						} else {
							occ := tableNextOcc[toTbl]
							tableNextOcc[toTbl] = occ + 1
							toKey = fmt.Sprintf("%s#%d", toTbl, occ)
						}
					} else {
						toKey = toTbl + "#0"
						if tableNextOcc[toTbl] == 0 {
							tableNextOcc[toTbl] = 1
						}
					}
					registerInstance(toKey, toTbl)
					nodeInstanceKey[toID] = toKey
					q = append(q, toID)
				}
			}
		}

		for _, sid := range startIDs {
			if seedNode(sid, true) {
				q = append(q, sid)
			}
		}
		drainQueue()
		for _, n := range directNodes {
			if seedNode(n.Id, false) {
				q = append(q, n.Id)
				drainQueue()
			}
		}

		selfJoinPairKey := make(map[string]string)
		selfJoinAdded := make(map[string]bool)
		directBoundPeerCol := make(map[string]string)
		startIDSet := make(map[int64]bool, len(startIDs))
		for _, sid := range startIDs {
			startIDSet[sid] = true
		}
		bindRoleEndTargets := func(tbl, origKey, newKey string) {
			for _, n := range directNodes {
				if tableOf(n) == tbl && !startIDSet[n.Id] && (len(endSet) == 0 || endSet[n.Id]) {
					addEndTarget(n, origKey)
					addEndTarget(n, newKey)
				}
			}
		}

		for _, rel := range res.Relations {
			if rel.FromNode == nil || rel.ToNode == nil {
				continue
			}
			fn, okF := nodeMap[rel.FromNode.Id]
			tn, okT := nodeMap[rel.ToNode.Id]
			if !okF {
				fn = *rel.FromNode
			}
			if !okT {
				tn = *rel.ToNode
			}
			fromKey := nodeInstanceKey[fn.Id]
			toKey := nodeInstanceKey[tn.Id]
			if fromKey == "" || toKey == "" {
				continue
			}
			skipCrossEdge := false
			if fromKey == toKey && rel.Type != "SAME_TABLE" && rel.Type != "" {
				a, b := fn.Id, tn.Id
				if a > b {
					a, b = b, a
				}
				pairKey := fmt.Sprintf("%s:%d-%d", fromKey, a, b)
				sjKey, exists := selfJoinPairKey[pairKey]
				if !exists {
					tbl := instanceTable[fromKey]
					occ := tableNextOcc[tbl]
					tableNextOcc[tbl] = occ + 1
					sjKey = fmt.Sprintf("%s#%d", tbl, occ)
					selfJoinPairKey[pairKey] = sjKey
					registerInstance(sjKey, tbl)
				}
				toKey = sjKey
				if len(endSet) == 0 || endSet[tn.Id] {
					addEndTarget(tn, toKey)
				}
				for _, nextRel := range outRels[tn.Id] {
					if (nextRel.Type == "SAME_TABLE" || nextRel.Type == "") && nextRel.ToNode != nil {
						targetID := nextRel.ToNode.Id
						if !startIDSet[targetID] && (len(endSet) == 0 || endSet[targetID]) {
							if targetNode, okTN := nodeMap[targetID]; okTN {
								addEndTarget(targetNode, toKey)
							}
						}
					}
				}
				if selfJoinAdded[pairKey] {
					skipCrossEdge = true
				} else {
					selfJoinAdded[pairKey] = true
				}
			}
			fromCol := fn.DisplayName()
			toCol := tn.DisplayName()
			if fromCol == "" {
				fromCol = "id"
			}
			if toCol == "" {
				toCol = "id"
			}
			if fromKey != toKey && !skipCrossEdge {
				prevTo, has1 := directBoundPeerCol[fromKey+"\x00"+fromCol+"\x00"+toKey]
				prevFrom, has2 := directBoundPeerCol[toKey+"\x00"+toCol+"\x00"+fromKey]
				fromConflict := has1 && prevTo != toCol
				toConflict := has2 && prevFrom != fromCol
				if toConflict {
					origToKey := toKey
					toTbl := instanceTable[toKey]
					candOcc := 0
					var candKey string
					for {
						candKey = fmt.Sprintf("%s#%d", toTbl, candOcc)
						p1, h1 := directBoundPeerCol[fromKey+"\x00"+fromCol+"\x00"+candKey]
						p2, h2 := directBoundPeerCol[candKey+"\x00"+toCol+"\x00"+fromKey]
						if (!h1 || p1 == toCol) && (!h2 || p2 == fromCol) {
							break
						}
						candOcc++
					}
					if candOcc >= tableNextOcc[toTbl] {
						tableNextOcc[toTbl] = candOcc + 1
					}
					registerInstance(candKey, toTbl)
					toKey = candKey
					bindRoleEndTargets(toTbl, origToKey, candKey)
				} else if fromConflict {
					origFromKey := fromKey
					fromTbl := instanceTable[fromKey]
					candOcc := 0
					var candKey string
					for {
						candKey = fmt.Sprintf("%s#%d", fromTbl, candOcc)
						p1, h1 := directBoundPeerCol[candKey+"\x00"+fromCol+"\x00"+toKey]
						p2, h2 := directBoundPeerCol[toKey+"\x00"+toCol+"\x00"+candKey]
						if (!h1 || p1 == toCol) && (!h2 || p2 == fromCol) {
							break
						}
						candOcc++
					}
					if candOcc >= tableNextOcc[fromTbl] {
						tableNextOcc[fromTbl] = candOcc + 1
					}
					registerInstance(candKey, fromTbl)
					fromKey = candKey
					bindRoleEndTargets(fromTbl, origFromKey, candKey)
				}
				directBoundPeerCol[fromKey+"\x00"+fromCol+"\x00"+toKey] = toCol
				directBoundPeerCol[toKey+"\x00"+toCol+"\x00"+fromKey] = fromCol
			}
			relType := rel.Type
			if relType == "" {
				relType = "REL"
			}
			addStep(fmt.Sprintf("%s.%s -[%s]-> %s.%s", instanceTable[fromKey], fromCol, relType, instanceTable[toKey], toCol))
			if fromKey == toKey || skipCrossEdge {
				continue
			}
			sig := fmt.Sprintf("%s.%s=%s.%s", fromKey, fromCol, toKey, toCol)
			revSig := fmt.Sprintf("%s.%s=%s.%s", toKey, toCol, fromKey, fromCol)
			if !seenCond[sig] && !seenCond[revSig] {
				seenCond[sig] = true
				crossEdges = append(crossEdges, joinCondition{
					leftAlias:  fromKey,
					leftCol:    fromCol,
					rightAlias: toKey,
					rightCol:   toCol,
				})
			}
		}
	}

	// Ensure any requested endID not yet bound via path endpoints resolves to its registered instance
	// in direct-subgraph mode (in path-query mode, omitted unreachable ends must not leak into SELECT).
	if len(pathsForSQL) == 0 {
		for _, eid := range endIDs {
			if endTargetIDSeen[eid] {
				continue
			}
			if nd, ok := nodeMap[eid]; ok {
				addEndTarget(nd, nodeInstanceKey[eid])
			}
		}
	}

	if len(instanceOrder) == 0 {
		out.Warnings = append(out.Warnings, "未识别到有效的表节点")
		return out
	}

	// Pick FROM root instance (prefer first start node's start instance)
	rootKey := instanceOrder[0]
	for _, sid := range startIDs {
		if k, ok := startInstanceKey[sid]; ok && k != "" {
			rootKey = k
			break
		}
		if k, ok := nodeInstanceKey[sid]; ok && k != "" {
			rootKey = k
			break
		}
	}

	// Plan join order first so SQL aliases t0, t1, t2... follow FROM -> JOIN top-to-bottom order.
	type plannedJoin struct {
		isCross bool
		newKey  string
		conds   []joinCondition
	}
	orderedKeys := []string{rootKey}
	joined := map[string]bool{rootKey: true}
	edgeUsed := make([]bool, len(crossEdges))
	planned := make([]plannedJoin, 0, len(instanceOrder)-1)

	for len(joined) < len(instanceOrder) {
		progressed := false
		for i, edge := range crossEdges {
			if edgeUsed[i] {
				continue
			}
			leftJoined := joined[edge.leftAlias]
			rightJoined := joined[edge.rightAlias]
			if leftJoined == rightJoined {
				continue
			}

			var newKey string
			if leftJoined {
				newKey = edge.rightAlias
			} else {
				newKey = edge.leftAlias
			}

			var conds []joinCondition
			for j, cand := range crossEdges {
				if edgeUsed[j] {
					continue
				}
				if (cand.leftAlias == newKey && joined[cand.rightAlias]) ||
					(cand.rightAlias == newKey && joined[cand.leftAlias]) {
					edgeUsed[j] = true
					conds = append(conds, cand)
				}
			}

			planned = append(planned, plannedJoin{
				isCross: false,
				newKey:  newKey,
				conds:   conds,
			})
			orderedKeys = append(orderedKeys, newKey)
			joined[newKey] = true
			progressed = true
			break
		}

		if !progressed {
			for _, key := range instanceOrder {
				if !joined[key] {
					planned = append(planned, plannedJoin{isCross: true, newKey: key})
					orderedKeys = append(orderedKeys, key)
					joined[key] = true
					break
				}
			}
		}
	}

	// Assign sequential aliases t0, t1, t2... strictly in FROM / JOIN appearance order
	keyToAlias := make(map[string]string, len(orderedKeys))
	instances := make([]tableInstance, 0, len(orderedKeys))
	tableSeen := make(map[string]bool)
	for i, key := range orderedKeys {
		alias := fmt.Sprintf("t%d", i)
		keyToAlias[key] = alias
		tbl := instanceTable[key]
		instances = append(instances, tableInstance{key: key, table: tbl, alias: alias})
		if !tableSeen[tbl] {
			tableSeen[tbl] = true
			out.Tables = append(out.Tables, tbl)
		}
	}

	var sqlBuilder strings.Builder
	selectExprs := buildSelectColumns(endTargets, keyToAlias, instances, quote)
	sqlBuilder.WriteString("SELECT ")
	sqlBuilder.WriteString(strings.Join(selectExprs, ", "))
	sqlBuilder.WriteString("\nFROM ")
	sqlBuilder.WriteString(fmt.Sprintf("%s AS %s", quote(instanceTable[rootKey]), quote(keyToAlias[rootKey])))

	for _, pj := range planned {
		if pj.isCross {
			tbl := instanceTable[pj.newKey]
			sqlBuilder.WriteString(fmt.Sprintf("\nCROSS JOIN %s AS %s", quote(tbl), quote(keyToAlias[pj.newKey])))
			out.Warnings = append(out.Warnings, fmt.Sprintf("表 %s 与主路径缺少直接连接边，已生成 CROSS JOIN", tbl))
			continue
		}
		onConds := make([]string, 0, len(pj.conds))
		for _, cand := range pj.conds {
			onConds = append(onConds, fmt.Sprintf(
				"%s.%s = %s.%s",
				quote(keyToAlias[cand.leftAlias]), quote(cand.leftCol),
				quote(keyToAlias[cand.rightAlias]), quote(cand.rightCol),
			))
		}
		sqlBuilder.WriteString(fmt.Sprintf(
			"\n%s %s AS %s ON %s",
			joinClause,
			quote(instanceTable[pj.newKey]),
			quote(keyToAlias[pj.newKey]),
			strings.Join(onConds, " AND "),
		))
	}

	// Collect any extra edges between two already-joined instances (e.g. closing a triangle)
	extraWhere := make([]string, 0)
	for i, edge := range crossEdges {
		if edgeUsed[i] {
			continue
		}
		if joined[edge.leftAlias] && joined[edge.rightAlias] {
			extraWhere = append(extraWhere, fmt.Sprintf(
				"%s.%s = %s.%s",
				quote(keyToAlias[edge.leftAlias]), quote(edge.leftCol),
				quote(keyToAlias[edge.rightAlias]), quote(edge.rightCol),
			))
		}
	}

	// Build WHERE conditions from startIDs
	whereConds := make([]string, 0, len(startIDs)+len(extraWhere))
	whereSeen := make(map[string]bool)
	paramIdx := 0
	for _, sid := range startIDs {
		nd, ok := nodeMap[sid]
		if !ok {
			continue
		}
		key := startInstanceKey[sid]
		if key == "" && len(pathsForSQL) == 0 {
			key = nodeInstanceKey[sid]
		}
		alias := keyToAlias[key]
		if alias == "" {
			continue
		}
		col := nd.DisplayName()
		if col == "" {
			col = "id"
		}
		exprLHS := fmt.Sprintf("%s.%s", quote(alias), quote(col))
		if whereSeen[exprLHS] {
			continue
		}
		whereSeen[exprLHS] = true
		if joinKind == "LEFT" && key != rootKey {
			out.Warnings = append(out.Warnings, fmt.Sprintf("起点字段 %s.%s 位于 LEFT JOIN 表 (%s) 的 WHERE 条件中，执行时将过滤空值（等价于 INNER JOIN 语义）", instanceTable[key], col, alias))
		}
		placeholder := "?"
		if sqlDialect == "postgres" {
			paramIdx++
			placeholder = fmt.Sprintf("$%d", paramIdx)
		}
		whereConds = append(whereConds, fmt.Sprintf("%s = %s", exprLHS, placeholder))
	}
	for _, ew := range extraWhere {
		if !whereSeen[ew] {
			whereSeen[ew] = true
			whereConds = append(whereConds, ew)
		}
	}

	if len(whereConds) > 0 {
		sqlBuilder.WriteString("\nWHERE ")
		sqlBuilder.WriteString(strings.Join(whereConds, " AND "))
	}
	sqlBuilder.WriteString(";")

	out.SQL = sqlBuilder.String()
	return out
}

func buildSelectColumns(
	endTargets []boundNodeInstance,
	keyToAlias map[string]string,
	instances []tableInstance,
	quote func(string) string,
) []string {
	if len(endTargets) == 0 {
		return []string{fmt.Sprintf("%s.*", quote(instances[len(instances)-1].alias))}
	}

	targets := make([]boundNodeInstance, len(endTargets))
	copy(targets, endTargets)

	// Count duplicate column names to decide whether to emit AS alias
	colCount := make(map[string]int)
	for _, bt := range targets {
		col := bt.node.DisplayName()
		if col == "" {
			col = "id"
		}
		colCount[col]++
	}

	exprs := make([]string, 0, len(targets))
	exprSeen := make(map[string]bool)
	usedColAliases := make(map[string]bool)
	for col, cnt := range colCount {
		if cnt == 1 {
			usedColAliases[col] = true
		}
	}
	instRank := make(map[string]int, len(instances))
	for idx, inst := range instances {
		instRank[inst.key] = idx
	}
	sort.SliceStable(targets, func(i, j int) bool {
		if targets[i].node.Id != targets[j].node.Id {
			return targets[i].node.Id < targets[j].node.Id
		}
		return instRank[targets[i].instKey] < instRank[targets[j].instKey]
	})
	for _, bt := range targets {
		nd := bt.node
		alias := keyToAlias[bt.instKey]
		if alias == "" {
			continue
		}
		col := nd.DisplayName()
		if col == "" {
			col = "id"
		}
		expr := fmt.Sprintf("%s.%s", quote(alias), quote(col))
		if colCount[col] > 1 && nd.Label != "" {
			colAlias := nd.Label + "_" + col
			if usedColAliases[colAlias] {
				colAlias = nd.Label + "_" + alias + "_" + col
				for suffix := 2; usedColAliases[colAlias]; suffix++ {
					colAlias = fmt.Sprintf("%s_%s_%s_%d", nd.Label, alias, col, suffix)
				}
			}
			usedColAliases[colAlias] = true
			expr = fmt.Sprintf("%s AS %s", expr, quote(colAlias))
		}
		if !exprSeen[expr] {
			exprSeen[expr] = true
			exprs = append(exprs, expr)
		}
	}
	if len(exprs) == 0 {
		return []string{fmt.Sprintf("%s.*", quote(instances[len(instances)-1].alias))}
	}
	return exprs
}
