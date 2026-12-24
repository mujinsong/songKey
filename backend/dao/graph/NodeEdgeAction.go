package graph

import (
	"context"
	"fmt"
	"log"
	"songKey/domain"
	"songKey/global"
	"strconv"

	"github.com/neo4j/neo4j-go-driver/v5/neo4j"
)

// CreateNode creates a node via parameterized Cypher using the global Neo4j driver.
func CreateNode(label string, properties map[string]string, isUnique bool) (*domain.Result, error) {
	cy := CypherStruct{}
	node := &domain.Node{
		Label:      label,
		IsUnique:   isUnique,
		Properties: properties,
	}
	cy.CreateNode(node).ReturnNode()
	return cy.Result()
}

// Run executes a Cypher query without parameters using the global Neo4j driver.
func Run(cypher string) (*domain.Result, error) {
	return RunWithParams(cypher, nil)
}

// RunWithParams executes a parameterized Cypher query using the global Neo4j driver.
func RunWithParams(cypher string, params map[string]any) (*domain.Result, error) {
	db := ""
	if global.ActiveConfig != nil {
		db = global.ActiveConfig.Neo4jDatabase
	}
	return RunSessionWithParams(context.Background(), global.Neo4jDriver, db, cypher, params)
}

// RunSessionWithParams executes a parameterized Cypher query against the given Neo4j driver.
func RunSessionWithParams(ctx context.Context, driver neo4j.DriverWithContext, database, cypher string, params map[string]any) (*domain.Result, error) {
	return runSessionWithMode(ctx, driver, database, neo4j.AccessModeWrite, cypher, params)
}

// RunReadWithParams executes a read-only parameterized Cypher query using AccessModeRead.
func RunReadWithParams(ctx context.Context, driver neo4j.DriverWithContext, database, cypher string, params map[string]any) (*domain.Result, error) {
	return runSessionWithMode(ctx, driver, database, neo4j.AccessModeRead, cypher, params)
}

// RunWriteWithParams executes a write parameterized Cypher query using AccessModeWrite.
func RunWriteWithParams(ctx context.Context, driver neo4j.DriverWithContext, database, cypher string, params map[string]any) (*domain.Result, error) {
	return runSessionWithMode(ctx, driver, database, neo4j.AccessModeWrite, cypher, params)
}

func runSessionWithMode(ctx context.Context, driver neo4j.DriverWithContext, database string, mode neo4j.AccessMode, cypher string, params map[string]any) (*domain.Result, error) {
	if driver == nil {
		return nil, fmt.Errorf("neo4j driver is not initialized")
	}
	cfg := neo4j.SessionConfig{AccessMode: mode}
	if database != "" {
		cfg.DatabaseName = database
	}
	session := driver.NewSession(ctx, cfg)
	defer func() {
		if err := session.Close(ctx); err != nil {
			log.Println("session-close-error:", err)
		}
	}()

	result, err := session.Run(ctx, cypher, params)
	if err != nil {
		return nil, err
	}
	return CollectResult(ctx, result, true)
}

// RunPathsWithParams executes a parameterized Cypher path query and returns raw paths.
func RunPathsWithParams(ctx context.Context, driver neo4j.DriverWithContext, database, cypher string, params map[string]any) ([]domain.RawPath, error) {
	return RunReadPathsWithParams(ctx, driver, database, cypher, params)
}

// RunReadPathsWithParams executes a read-only parameterized Cypher path query using AccessModeRead.
func RunReadPathsWithParams(ctx context.Context, driver neo4j.DriverWithContext, database, cypher string, params map[string]any) ([]domain.RawPath, error) {
	if driver == nil {
		return nil, fmt.Errorf("neo4j driver is not initialized")
	}
	cfg := neo4j.SessionConfig{AccessMode: neo4j.AccessModeRead}
	if database != "" {
		cfg.DatabaseName = database
	}
	session := driver.NewSession(ctx, cfg)
	defer func() {
		if err := session.Close(ctx); err != nil {
			log.Println("session-close-error:", err)
		}
	}()

	res, err := session.Run(ctx, cypher, params)
	if err != nil {
		return nil, err
	}
	keys, err := res.Keys()
	if err != nil {
		return nil, err
	}

	var paths []domain.RawPath
	for res.Next(ctx) {
		record := res.Record()
		for _, key := range keys {
			val, ok := record.Get(key)
			if !ok {
				continue
			}
			switch v := val.(type) {
			case neo4j.Path:
				paths = append(paths, NeoPathToRawPath(&v))
			case []interface{}:
				for _, item := range v {
					if p, ok := item.(neo4j.Path); ok {
						paths = append(paths, NeoPathToRawPath(&p))
					}
				}
			}
		}
	}
	if err := res.Err(); err != nil {
		return nil, err
	}
	return paths, nil
}

// NeoPathToRawPath converts a neo4j.Path into a domain.RawPath.
func NeoPathToRawPath(path *neo4j.Path) domain.RawPath {
	raw := domain.RawPath{
		Nodes:     make([]domain.Node, 0, len(path.Nodes)),
		Relations: make([]domain.Relation, 0, len(path.Relationships)),
	}
	for i := range path.Nodes {
		raw.Nodes = append(raw.Nodes, ConvertNeoNode(&path.Nodes[i]))
	}
	for i := range path.Relationships {
		raw.Relations = append(raw.Relations, ConvertNeoRelationship(&path.Relationships[i]))
	}
	HydrateRelations(raw.Nodes, raw.Relations)
	return raw
}

// CollectResult consumes all records from a neo4j.ResultWithContext into domain.Result.
func CollectResult(ctx context.Context, res neo4j.ResultWithContext, unique bool) (*domain.Result, error) {
	result, err := NeoResToResultWithCtx(ctx, &res, unique)
	if err != nil {
		return nil, err
	}
	if err := res.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

// NeoResToResult parses a neo4j.ResultWithContext into a deduplicated domain.Result.
func NeoResToResult(res *neo4j.ResultWithContext, unique bool) *domain.Result {
	out, err := NeoResToResultWithCtx(context.Background(), res, unique)
	if err != nil {
		log.Println("NeoResToResult error:", err)
		return &domain.Result{Nodes: make([]domain.Node, 0), Relations: make([]domain.Relation, 0)}
	}
	return out
}

// NeoResToResultWithCtx parses a neo4j.ResultWithContext using ctx into a deduplicated domain.Result.
func NeoResToResultWithCtx(ctx context.Context, res *neo4j.ResultWithContext, unique bool) (*domain.Result, error) {
	var uniqueNodeMp map[int64]bool
	var uniquePathMp map[int64]bool
	if unique {
		uniqueNodeMp = make(map[int64]bool)
		uniquePathMp = make(map[int64]bool)
	}
	result := domain.Result{
		Nodes:     make([]domain.Node, 0),
		Relations: make([]domain.Relation, 0),
	}
	keys, err := (*res).Keys()
	if err != nil {
		return nil, err
	}
	var record *neo4j.Record
	for (*res).NextRecord(ctx, &record) {
		for _, key := range keys {
			values, ok := record.Get(key)
			if !ok {
				continue
			}
			ConsumeNeoValue(values, uniqueNodeMp, uniquePathMp, &result)
		}
	}
	HydrateRelations(result.Nodes, result.Relations)
	return &result, nil
}

// HydrateRelations enriches relation FromNode and ToNode endpoints using full node records matched by ID.
func HydrateRelations(nodes []domain.Node, relations []domain.Relation) {
	if len(nodes) == 0 || len(relations) == 0 {
		return
	}
	nodeByID := make(map[int64]domain.Node, len(nodes))
	for _, nd := range nodes {
		nd.Normalize()
		nodeByID[nd.Id] = nd
	}
	copyNode := func(n domain.Node) *domain.Node {
		props := make(map[string]string, len(n.Properties))
		for k, v := range n.Properties {
			props[k] = v
		}
		n.Properties = props
		n.Normalize()
		return &n
	}
	for i := range relations {
		if relations[i].FromNode != nil {
			if full, ok := nodeByID[relations[i].FromNode.Id]; ok {
				relations[i].FromNode = copyNode(full)
			}
		}
		if relations[i].ToNode != nil {
			if full, ok := nodeByID[relations[i].ToNode.Id]; ok {
				relations[i].ToNode = copyNode(full)
			}
		}
	}
}

// ConsumeNeoValue extracts Neo4j nodes, relationships, and paths from a single record field value.
// Exposed for unit testing deduplication behavior across independent node and relationship ID spaces.
func ConsumeNeoValue(values any, uniqueNodeMp, uniquePathMp map[int64]bool, result *domain.Result) {
	switch v := values.(type) {
	case neo4j.Node:
		addNode(uniqueNodeMp, &v, result)
	case *neo4j.Node:
		if v != nil {
			addNode(uniqueNodeMp, v, result)
		}
	case neo4j.Relationship:
		addRelationship(uniquePathMp, &v, result)
	case *neo4j.Relationship:
		if v != nil {
			addRelationship(uniquePathMp, v, result)
		}
	case neo4j.Path:
		for i := range v.Nodes {
			addNode(uniqueNodeMp, &v.Nodes[i], result)
		}
		for i := range v.Relationships {
			addRelationship(uniquePathMp, &v.Relationships[i], result)
		}
	case *neo4j.Path:
		if v != nil {
			for i := range v.Nodes {
				addNode(uniqueNodeMp, &v.Nodes[i], result)
			}
			for i := range v.Relationships {
				addRelationship(uniquePathMp, &v.Relationships[i], result)
			}
		}
	case []interface{}:
		for _, item := range v {
			ConsumeNeoValue(item, uniqueNodeMp, uniquePathMp, result)
		}
	}
}

// ConvertNeoNode maps a neo4j.Node into domain.Node, restoring IsUnique, Degree, and Name.
func ConvertNeoNode(node *neo4j.Node) domain.Node {
	nd := domain.Node{
		Id:         node.Id,
		Label:      "",
		Properties: make(map[string]string),
	}
	if len(node.Labels) > 0 {
		nd.Label = node.Labels[0]
	}
	for k, v := range node.Props {
		strVal := fmt.Sprintf("%v", v)
		if k == "unique" {
			if b, ok := v.(bool); ok {
				nd.IsUnique = b
			} else if strVal == "true" {
				nd.IsUnique = true
			}
			continue
		}
		nd.Properties[k] = strVal
		switch k {
		case "degree":
			switch d := v.(type) {
			case int64:
				nd.Degree = int(d)
			case int:
				nd.Degree = d
			default:
				if parsed, err := strconv.Atoi(strVal); err == nil {
					nd.Degree = parsed
				}
			}
		case "name":
			nd.Name = strVal
		}
	}
	nd.Normalize()
	return nd
}

// ConvertNeoRelationship maps a neo4j.Relationship into domain.Relation.
func ConvertNeoRelationship(relation *neo4j.Relationship) domain.Relation {
	rls := domain.Relation{
		Id:         relation.Id,
		Type:       relation.Type,
		Properties: make(map[string]string),
		FromNode:   &domain.Node{Id: relation.StartId, Properties: make(map[string]string)},
		ToNode:     &domain.Node{Id: relation.EndId, Properties: make(map[string]string)},
	}
	for k, v := range relation.Props {
		strVal := fmt.Sprintf("%v", v)
		if k == "unique" {
			if b, ok := v.(bool); ok {
				rls.ToNodeIsUnique = b
			} else if strVal == "true" {
				rls.ToNodeIsUnique = true
			}
			continue
		}
		rls.Properties[k] = strVal
	}
	return rls
}

func addNode(uniqueNodeMp map[int64]bool, node *neo4j.Node, result *domain.Result) {
	if uniqueNodeMp != nil {
		if uniqueNodeMp[node.Id] {
			return
		}
		uniqueNodeMp[node.Id] = true
	}
	result.Nodes = append(result.Nodes, ConvertNeoNode(node))
}

func addRelationship(uniqueRelMp map[int64]bool, relation *neo4j.Relationship, result *domain.Result) {
	if uniqueRelMp != nil {
		if uniqueRelMp[relation.Id] {
			return
		}
		uniqueRelMp[relation.Id] = true
	}
	result.Relations = append(result.Relations, ConvertNeoRelationship(relation))
}
