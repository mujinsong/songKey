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

// FilterPathsByDegree applies iterative fixed-point in-degree pruning on raw paths.
// A node along a surviving path is reachable iff it is in startIDs or receives at least
// node.EffectiveDegree() distinct incoming edges from the surviving subgraph.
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

	for len(active) > 0 {
		seenEdges := make(map[string]bool)
		inCount := make(map[int64]int)

		for _, p := range active {
			for _, rel := range p.Relations {
				if rel.FromNode == nil || rel.ToNode == nil {
					continue
				}
				k := edgeKey(rel)
				if seenEdges[k] {
					continue
				}
				seenEdges[k] = true
				inCount[rel.ToNode.Id]++
			}
		}

		next := make([]domain.RawPath, 0, len(active))
		for _, p := range active {
			if len(p.Nodes) == 0 {
				continue
			}
			valid := true
			for _, nd := range p.Nodes {
				if startSet[nd.Id] {
					continue
				}
				if inCount[nd.Id] < nd.EffectiveDegree() {
					valid = false
					break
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

		out.Paths = append(out.Paths, domain.PathDetail{
			Nodes:     p.Nodes,
			Relations: p.Relations,
			Steps:     steps,
		})
	}

	return out
}
