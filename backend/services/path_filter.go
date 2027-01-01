package services

import (
	"fmt"
	"songKey/domain"
	"sort"
	"strings"
)

func edgeKey(rel domain.Relation) string {
	if rel.Id >= 0 {
		return fmt.Sprintf("id:%d", rel.Id)
	}
	var fromID, toID int64 = -1, -1
	if rel.FromNode != nil {
		fromID = rel.FromNode.Id
	}
	if rel.ToNode != nil {
		toID = rel.ToNode.Id
	}
	return fmt.Sprintf("%d->%d:%s", fromID, toID, rel.Type)
}

func formatNodeLabel(n domain.Node) string {
	name := n.DisplayName()
	if n.Label != "" && name != "" {
		return n.Label + "." + name
	}
	if n.Label != "" {
		return fmt.Sprintf("%s#%d", n.Label, n.Id)
	}
	return fmt.Sprintf("node#%d", n.Id)
}

// FilterPathsByDegree applies iterative fixed-point forward reachability pruning on raw paths.
// Starting from startIDs, a node becomes reachable iff it is in startIDs or receives at least
// node.EffectiveDegree() distinct incoming edges from already-reachable nodes in the surviving subgraph.
// This prevents disconnected or mutually dependent degree > 1 cycles from bootstrapping themselves.
func FilterPathsByDegree(startIDs []int64, rawPaths []domain.RawPath) *domain.PathQueryResult {
	out := &domain.PathQueryResult{
		Nodes:     make([]domain.Node, 0),
		Relations: make([]domain.Relation, 0),
		Paths:     make([]domain.PathDetail, 0),
	}
	if len(rawPaths) == 0 {
		return out
	}

	startSet := make(map[int64]bool, len(startIDs))
	for _, id := range startIDs {
		startSet[id] = true
	}

	active := make([]domain.RawPath, len(rawPaths))
	copy(active, rawPaths)

	type dirEdge struct {
		fromID int64
		toID   int64
	}

	for len(active) > 0 {
		nodeDegree := make(map[int64]int)
		seenPairs := make(map[string]bool)
		edges := make([]dirEdge, 0)

		for _, p := range active {
			for _, nd := range p.Nodes {
				deg := nd.EffectiveDegree()
				if prev, ok := nodeDegree[nd.Id]; !ok || deg > prev {
					nodeDegree[nd.Id] = deg
				}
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
				edges = append(edges, dirEdge{fromID: fromID, toID: toID})
			}
		}

		// Monotone forward reachability closure starting strictly from startSet.
		reachable := make(map[int64]bool, len(startSet))
		for id := range startSet {
			reachable[id] = true
		}
		for {
			inFromReachable := make(map[int64]int)
			for _, e := range edges {
				if reachable[e.fromID] {
					inFromReachable[e.toID]++
				}
			}
			progressed := false
			for id, deg := range nodeDegree {
				if !reachable[id] && inFromReachable[id] >= deg {
					reachable[id] = true
					progressed = true
				}
			}
			if !progressed {
				break
			}
		}

		next := make([]domain.RawPath, 0, len(active))
		for _, p := range active {
			if len(p.Nodes) == 0 {
				continue
			}
			valid := true
			for _, nd := range p.Nodes {
				if !reachable[nd.Id] {
					valid = false
					break
				}
			}
			if valid {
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
					if fromID < 0 || toID < 0 || !reachable[fromID] || !reachable[toID] {
						valid = false
						break
					}
				}
			}
			if valid {
				next = append(next, p)
			}
		}

		if len(next) == len(active) {
			active = next
			break
		}
		active = next
	}

	if len(active) == 0 {
		return out
	}

	sort.SliceStable(active, func(i, j int) bool {
		if len(active[i].Relations) != len(active[j].Relations) {
			return len(active[i].Relations) < len(active[j].Relations)
		}
		var sbI, sbJ strings.Builder
		for _, n := range active[i].Nodes {
			sbI.WriteString(fmt.Sprintf("%d,", n.Id))
		}
		for _, n := range active[j].Nodes {
			sbJ.WriteString(fmt.Sprintf("%d,", n.Id))
		}
		return sbI.String() < sbJ.String()
	})

	nodeSeen := make(map[int64]bool)
	relSeen := make(map[string]bool)
	nodeLookup := make(map[int64]domain.Node)

	for _, p := range active {
		for _, n := range p.Nodes {
			n.Normalize()
			nodeLookup[n.Id] = n
			if !nodeSeen[n.Id] {
				nodeSeen[n.Id] = true
				out.Nodes = append(out.Nodes, n)
			}
		}
		for _, r := range p.Relations {
			k := edgeKey(r)
			if !relSeen[k] {
				relSeen[k] = true
				out.Relations = append(out.Relations, r)
			}
		}

		steps := make([]string, 0, len(p.Relations))
		if len(p.Relations) == 0 && len(p.Nodes) == 1 {
			steps = []string{fmt.Sprintf("%s (起点即终点)", formatNodeLabel(p.Nodes[0]))}
		} else {
			for idx, r := range p.Relations {
				var fromNode, toNode domain.Node
				if idx < len(p.Nodes) {
					fromNode = p.Nodes[idx]
				} else if r.FromNode != nil {
					fromNode = nodeLookup[r.FromNode.Id]
				}
				if idx+1 < len(p.Nodes) {
					toNode = p.Nodes[idx+1]
				} else if r.ToNode != nil {
					toNode = nodeLookup[r.ToNode.Id]
				}
				relType := r.Type
				if relType == "" {
					relType = "REL"
				}
				steps = append(steps, fmt.Sprintf("%s -[%s]-> %s", formatNodeLabel(fromNode), relType, formatNodeLabel(toNode)))
			}
		}

		out.Paths = append(out.Paths, domain.PathDetail{
			Nodes:     p.Nodes,
			Relations: p.Relations,
			Steps:     steps,
		})
	}

	return out
}
