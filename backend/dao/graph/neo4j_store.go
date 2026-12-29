package graph

import (
	"context"
	"fmt"
	"log"
	"songKey/domain"
	"songKey/resource"
	"strings"

	"github.com/neo4j/neo4j-go-driver/v5/neo4j"
)

// Neo4jStore implements dao.GraphStore backed by Neo4j.
type Neo4jStore struct {
	driver        neo4j.DriverWithContext
	database      string
	queryTemplate string
}

// NewNeo4jStore constructs a Neo4jStore using the provided driver and database name.
func NewNeo4jStore(driver neo4j.DriverWithContext, database, queryTemplate string) *Neo4jStore {
	if strings.TrimSpace(queryTemplate) == "" {
		queryTemplate = resource.QueryPathCypher
	}
	return &Neo4jStore{
		driver:        driver,
		database:      database,
		queryTemplate: queryTemplate,
	}
}

func (s *Neo4jStore) newSession(ctx context.Context, mode neo4j.AccessMode) (neo4j.SessionWithContext, error) {
	if s.driver == nil {
		return nil, fmt.Errorf("neo4j driver is not initialized")
	}
	cfg := neo4j.SessionConfig{AccessMode: mode}
	if s.database != "" {
		cfg.DatabaseName = s.database
	}
	return s.driver.NewSession(ctx, cfg), nil
}

func (s *Neo4jStore) Ping(ctx context.Context) error {
	if s.driver == nil {
		return fmt.Errorf("neo4j driver is nil")
	}
	return s.driver.VerifyConnectivity(ctx)
}

func (s *Neo4jStore) CreateNode(ctx context.Context, node *domain.Node) (*domain.Result, error) {
	if node != nil && node.Degree < 0 {
		return nil, fmt.Errorf("node degree must be >= 1 (got %d)", node.Degree)
	}
	cy := CypherStruct{}
	cy.CreateNode(node).ReturnNode()
	q, params, err := cy.Build()
	if err != nil {
		return nil, err
	}
	colName := ""
	if node != nil {
		colName = node.DisplayName()
	}

	session, err := s.newSession(ctx, neo4j.AccessModeWrite)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := session.Close(ctx); closeErr != nil {
			log.Println("session-close-error:", closeErr)
		}
	}()

	out, err := session.ExecuteWrite(ctx, func(tx neo4j.ManagedTransaction) (any, error) {
		if node != nil && colName != "" && node.Label != "" {
			dupRes, err := tx.Run(ctx,
				"MATCH (n:"+node.Label+" {name: $name}) RETURN id(n) AS dupId LIMIT 1",
				map[string]any{"name": colName},
			)
			if err != nil {
				return nil, err
			}
			if dupRes.Next(ctx) {
				dupID, _ := dupRes.Record().Get("dupId")
				return nil, fmt.Errorf("%w: %s.%s already exists (id=%v)", domain.ErrDuplicateNode, node.Label, colName, dupID)
			}
			if err := dupRes.Err(); err != nil {
				return nil, err
			}
		}
		res, err := tx.Run(ctx, q, params)
		if err != nil {
			return nil, err
		}
		return CollectResult(ctx, res, true)
	})
	if err != nil {
		return nil, err
	}
	return out.(*domain.Result), nil
}

// SetNode updates a node matched purely by id(n0) = $id, safely replacing its label if node.Label is provided,
// enforcing (label, name) uniqueness, and optionally replacing properties wholesale.
func (s *Neo4jStore) SetNode(ctx context.Context, node *domain.Node) (*domain.Result, error) {
	if node == nil || node.Id < 0 {
		return nil, fmt.Errorf("valid node id >= 0 is required")
	}
	if node.Degree < 0 {
		return nil, fmt.Errorf("node degree must be >= 1 (got %d)", node.Degree)
	}
	node.Normalize()
	if node.Label != "" {
		if err := ValidateIdentifier(node.Label); err != nil {
			return nil, err
		}
	}
	if colName := node.DisplayName(); colName != "" {
		if err := ValidateIdentifier(colName); err != nil {
			return nil, err
		}
	}
	if node.ReplaceProperties {
		for k := range node.Properties {
			if k == "unique" || k == "degree" {
				continue
			}
			if err := ValidateIdentifier(k); err != nil {
				return nil, err
			}
		}
	}

	var setQuery string
	var setParams map[string]any
	if !node.ReplaceProperties {
		cy := CypherStruct{}
		cy.MatchNode(&domain.Node{Id: node.Id}).
			WhereAnd("n0", node, []string{"id"}).
			Set("n0", node, []string{"all"}).
			ReturnNode()
		var err error
		setQuery, setParams, err = cy.Build()
		if err != nil {
			return nil, err
		}
	}

	session, err := s.newSession(ctx, neo4j.AccessModeWrite)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := session.Close(ctx); closeErr != nil {
			log.Println("session-close-error:", closeErr)
		}
	}()

	out, err := session.ExecuteWrite(ctx, func(tx neo4j.ManagedTransaction) (any, error) {
		lblRes, err := tx.Run(ctx, "MATCH (n0) WHERE id(n0) = $id RETURN labels(n0) AS lbls, n0.name AS curName, n0.degree AS curDeg, n0.unique AS curUni", map[string]any{"id": node.Id})
		if err != nil {
			return nil, err
		}
		if !lblRes.Next(ctx) {
			if err := lblRes.Err(); err != nil {
				return nil, err
			}
			return &domain.Result{Nodes: make([]domain.Node, 0), Relations: make([]domain.Relation, 0)}, nil
		}

		var oldLabels []string
		if rawLbls, ok := lblRes.Record().Get("lbls"); ok {
			if list, ok := rawLbls.([]any); ok {
				for _, item := range list {
					if sLbl, ok := item.(string); ok {
						oldLabels = append(oldLabels, sLbl)
					}
				}
			}
		}
		curName := ""
		if rawName, ok := lblRes.Record().Get("curName"); ok {
			if sName, ok := rawName.(string); ok {
				curName = sName
			}
		}
		curDeg := 1
		if rawDeg, ok := lblRes.Record().Get("curDeg"); ok {
			switch d := rawDeg.(type) {
			case int64:
				if d > 0 {
					curDeg = int(d)
				}
			case int:
				if d > 0 {
					curDeg = d
				}
			}
		}
		curUni := false
		if rawUni, ok := lblRes.Record().Get("curUni"); ok {
			if bUni, ok := rawUni.(bool); ok {
				curUni = bUni
			}
		}
		if err := lblRes.Err(); err != nil {
			return nil, err
		}

		targetLabel := node.Label
		if targetLabel == "" && len(oldLabels) > 0 {
			targetLabel = oldLabels[0]
		}
		targetName := node.DisplayName()
		if targetName == "" && curName != "" {
			targetName = curName
		}
		if targetLabel != "" && targetName != "" && ValidateIdentifier(targetLabel) == nil {
			dupRes, err := tx.Run(ctx,
				"MATCH (dup:"+targetLabel+" {name: $name}) WHERE id(dup) <> $id RETURN id(dup) AS dupId LIMIT 1",
				map[string]any{"name": targetName, "id": node.Id},
			)
			if err != nil {
				return nil, err
			}
			if dupRes.Next(ctx) {
				return nil, fmt.Errorf("%w: %s.%s already exists", domain.ErrDuplicateNode, targetLabel, targetName)
			}
			if err := dupRes.Err(); err != nil {
				return nil, err
			}
		}

		if node.Label != "" {
			needsAdd := true
			var removeClauses []string
			for _, oldLbl := range oldLabels {
				if oldLbl == node.Label {
					needsAdd = false
					continue
				}
				escaped := "`" + strings.ReplaceAll(oldLbl, "`", "``") + "`"
				removeClauses = append(removeClauses, "n0:"+escaped)
			}
			if len(removeClauses) > 0 || needsAdd {
				var labelStmt strings.Builder
				labelStmt.WriteString("MATCH (n0) WHERE id(n0) = $id")
				if len(removeClauses) > 0 {
					labelStmt.WriteString(" REMOVE ")
					labelStmt.WriteString(strings.Join(removeClauses, ", "))
				}
				if needsAdd {
					labelStmt.WriteString(" SET n0:")
					labelStmt.WriteString(node.Label)
				}
				upLbl, err := tx.Run(ctx, labelStmt.String(), map[string]any{"id": node.Id})
				if err != nil {
					return nil, err
				}
				if _, err := upLbl.Consume(ctx); err != nil {
					return nil, err
				}
			}
		}

		if node.ReplaceProperties {
			deg := node.Degree
			if deg <= 0 {
				if node.Properties["degree"] != "" {
					deg = node.EffectiveDegree()
				} else {
					deg = curDeg
				}
			}
			uni := node.IsUnique
			if node.UniqueOmitted() {
				uni = curUni
			}
			fullProps := map[string]any{
				"unique": uni,
				"degree": deg,
			}
			if targetName != "" {
				fullProps["name"] = targetName
			}
			for k, v := range node.Properties {
				if k == "unique" || k == "degree" || k == "name" {
					continue
				}
				fullProps[k] = v
			}
			res, err := tx.Run(ctx, "MATCH (n0) WHERE id(n0) = $id SET n0 = $props RETURN n0", map[string]any{
				"id":    node.Id,
				"props": fullProps,
			})
			if err != nil {
				return nil, err
			}
			return CollectResult(ctx, res, true)
		}

		res, err := tx.Run(ctx, setQuery, setParams)
		if err != nil {
			return nil, err
		}
		return CollectResult(ctx, res, true)
	})
	if err != nil {
		return nil, err
	}
	return out.(*domain.Result), nil
}

func (s *Neo4jStore) MatchNode(ctx context.Context, node *domain.Node) (*domain.Result, error) {
	cy := CypherStruct{}
	cy.MatchNode(node).WhereAnd("n0", node, []string{"all"}).ReturnNode()
	q, params, err := cy.Build()
	if err != nil {
		return nil, err
	}
	return RunReadWithParams(ctx, s.driver, s.database, q, params)
}

func (s *Neo4jStore) DeleteNodes(ctx context.Context, nodes []*domain.Node) (*domain.Result, error) {
	if len(nodes) == 0 {
		return nil, domain.ErrEmptySelector
	}
	for _, node := range nodes {
		if !node.HasSelector() {
			return nil, domain.ErrEmptySelector
		}
	}

	type deleteNodeQuery struct {
		mq string
		mp map[string]any
		dq string
		dp map[string]any
	}
	plans := make([]deleteNodeQuery, 0, len(nodes))
	for _, node := range nodes {
		matchCy := CypherStruct{}
		matchCy.MatchNode(node).WhereAnd("n0", node, []string{"all"}).ReturnNode()
		mq, mparams, err := matchCy.Build()
		if err != nil {
			return nil, err
		}
		delCy := CypherStruct{}
		delCy.MatchNode(node).WhereAnd("n0", node, []string{"all"}).DetachDelete("n0")
		dq, dparams, err := delCy.Build()
		if err != nil {
			return nil, err
		}
		plans = append(plans, deleteNodeQuery{mq: mq, mp: mparams, dq: dq, dp: dparams})
	}

	session, err := s.newSession(ctx, neo4j.AccessModeWrite)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := session.Close(ctx); closeErr != nil {
			log.Println("session-close-error:", closeErr)
		}
	}()

	out, err := session.ExecuteWrite(ctx, func(tx neo4j.ManagedTransaction) (any, error) {
		allRes := &domain.Result{
			Nodes:     make([]domain.Node, 0),
			Relations: make([]domain.Relation, 0),
		}
		seen := make(map[int64]bool)

		for _, plan := range plans {
			mRes, err := tx.Run(ctx, plan.mq, plan.mp)
			if err != nil {
				return nil, err
			}
			collected, err := CollectResult(ctx, mRes, true)
			if err != nil {
				return nil, err
			}
			for _, nd := range collected.Nodes {
				if !seen[nd.Id] {
					seen[nd.Id] = true
					allRes.Nodes = append(allRes.Nodes, nd)
				}
			}

			dRes, err := tx.Run(ctx, plan.dq, plan.dp)
			if err != nil {
				return nil, err
			}
			if _, err := dRes.Consume(ctx); err != nil {
				return nil, err
			}
		}
		return allRes, nil
	})
	if err != nil {
		return nil, err
	}
	return out.(*domain.Result), nil
}

func (s *Neo4jStore) CreateRelation(ctx context.Context, relation *domain.Relation) (*domain.Result, error) {
	if relation == nil || relation.FromNode == nil || relation.ToNode == nil {
		return nil, fmt.Errorf("from_node and to_node are required")
	}
	if relation.FromNode.Id < 0 || relation.ToNode.Id < 0 {
		return nil, fmt.Errorf("valid from_node.id and to_node.id >= 0 are required")
	}
	if strings.TrimSpace(relation.Type) == "" {
		return nil, fmt.Errorf("relation type is required")
	}
	if err := ValidateIdentifier(relation.Type); err != nil {
		return nil, err
	}
	props := make(map[string]any, len(relation.Properties)+1)
	for k, v := range relation.Properties {
		if k == "unique" {
			continue
		}
		if err := ValidateIdentifier(k); err != nil {
			return nil, err
		}
		props[k] = v
	}
	setClause := "SET r0 += $props "
	switch {
	case relation.ToUniqueOmitted():
		setClause = "SET r0 += $props, r0.unique = COALESCE(n1.unique, false) "
	case relation.HasExplicitToUnique():
		props["unique"] = relation.ToNodeIsUnique
	default:
		props["unique"] = relation.ToNodeIsUnique || relation.ToNode.IsUnique
	}
	cypher := fmt.Sprintf(
		"MATCH (n0) WHERE id(n0) = $fromId "+
			"MATCH (n1) WHERE id(n1) = $toId "+
			"MERGE (n0)-[r0:%s]->(n1) "+
			"%s"+
			"RETURN n0, r0, n1",
		relation.Type,
		setClause,
	)
	return RunWriteWithParams(ctx, s.driver, s.database, cypher, map[string]any{
		"fromId": relation.FromNode.Id,
		"toId":   relation.ToNode.Id,
		"props":  props,
	})
}

func (s *Neo4jStore) MatchRelation(ctx context.Context, relation *domain.Relation) (*domain.Result, error) {
	if relation == nil {
		relation = domain.NewRelation()
	}
	cy := CypherStruct{}
	cy.MatchRelation(relation).
		WhereAnd("n0", relation.FromNode, []string{"all"}).
		WhereAnd("n1", relation.ToNode, []string{"all"}).
		WhereAnd("r0", relation, []string{"all"}).
		ReturnAll()
	q, params, err := cy.Build()
	if err != nil {
		return nil, err
	}
	return RunReadWithParams(ctx, s.driver, s.database, q, params)
}

func (s *Neo4jStore) SetRelation(ctx context.Context, relation *domain.Relation) (*domain.Result, error) {
	if relation == nil || relation.Id < 0 {
		return nil, fmt.Errorf("valid relation id >= 0 is required")
	}
	if relation.ReplaceProperties {
		fullProps := make(map[string]any, len(relation.Properties)+1)
		for k, v := range relation.Properties {
			if k == "unique" {
				continue
			}
			if err := ValidateIdentifier(k); err != nil {
				return nil, err
			}
			fullProps[k] = v
		}
		cypherQuery := "MATCH (n0)-[r0]->(n1) WHERE id(r0) = $id SET r0 = $props RETURN n0, r0, n1"
		if relation.ToUniqueOmitted() {
			cypherQuery = "MATCH (n0)-[r0]->(n1) WHERE id(r0) = $id WITH n0, r0, n1, COALESCE(r0.unique, false) AS curUni SET r0 = $props, r0.unique = curUni RETURN n0, r0, n1"
		} else {
			toUnique := relation.ToNodeIsUnique
			if !relation.HasExplicitToUnique() {
				toUnique = toUnique || (relation.ToNode != nil && relation.ToNode.IsUnique)
			}
			fullProps["unique"] = toUnique
		}
		res, err := RunWriteWithParams(ctx, s.driver, s.database,
			cypherQuery,
			map[string]any{"id": relation.Id, "props": fullProps},
		)
		if err == nil && res != nil {
			res.Nodes = make([]domain.Node, 0)
		}
		return res, err
	}
	cy := CypherStruct{}
	cy.MatchRelation(&domain.Relation{Id: relation.Id}).
		WhereAnd("r0", relation, []string{"id"}).
		Set("r0", relation, []string{"all"}).
		ReturnAll()
	q, params, err := cy.Build()
	if err != nil {
		return nil, err
	}
	res, err := RunWriteWithParams(ctx, s.driver, s.database, q, params)
	if err == nil && res != nil {
		res.Nodes = make([]domain.Node, 0)
	}
	return res, err
}

func (s *Neo4jStore) DeleteRelations(ctx context.Context, req *domain.DeleteRelationsRequest) (*domain.Result, error) {
	if req == nil || (len(req.Ids) == 0 && len(req.Relations) == 0) {
		return nil, domain.ErrEmptySelector
	}
	for _, id := range req.Ids {
		if id < 0 {
			return nil, domain.ErrEmptySelector
		}
	}
	for _, rel := range req.Relations {
		if !rel.HasSelector() {
			return nil, domain.ErrEmptySelector
		}
	}

	type deleteRelQuery struct {
		mq string
		mp map[string]any
		dq string
		dp map[string]any
	}
	relPlans := make([]deleteRelQuery, 0, len(req.Relations))
	for _, rel := range req.Relations {
		matchCy := CypherStruct{}
		matchCy.MatchRelation(rel).
			WhereAnd("n0", rel.FromNode, []string{"all"}).
			WhereAnd("n1", rel.ToNode, []string{"all"}).
			WhereAnd("r0", rel, []string{"all"}).
			ReturnAll()
		mq, mparams, err := matchCy.Build()
		if err != nil {
			return nil, err
		}
		delCy := CypherStruct{}
		delCy.MatchRelation(rel).
			WhereAnd("n0", rel.FromNode, []string{"all"}).
			WhereAnd("n1", rel.ToNode, []string{"all"}).
			WhereAnd("r0", rel, []string{"all"}).
			Delete("r0")
		dq, dparams, err := delCy.Build()
		if err != nil {
			return nil, err
		}
		relPlans = append(relPlans, deleteRelQuery{mq: mq, mp: mparams, dq: dq, dp: dparams})
	}

	session, err := s.newSession(ctx, neo4j.AccessModeWrite)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := session.Close(ctx); closeErr != nil {
			log.Println("session-close-error:", closeErr)
		}
	}()

	out, err := session.ExecuteWrite(ctx, func(tx neo4j.ManagedTransaction) (any, error) {
		deleted := &domain.Result{Nodes: make([]domain.Node, 0), Relations: make([]domain.Relation, 0)}
		seen := make(map[int64]bool)

		if len(req.Ids) > 0 {
			selRes, err := tx.Run(ctx, "MATCH (a)-[r]->(b) WHERE id(r) IN $ids RETURN a, b, r", map[string]any{"ids": req.Ids})
			if err != nil {
				return nil, err
			}
			collected, err := CollectResult(ctx, selRes, true)
			if err != nil {
				return nil, err
			}
			for _, r := range collected.Relations {
				if !seen[r.Id] {
					seen[r.Id] = true
					deleted.Relations = append(deleted.Relations, r)
				}
			}

			delRes, err := tx.Run(ctx, "MATCH ()-[r]->() WHERE id(r) IN $ids DELETE r", map[string]any{"ids": req.Ids})
			if err != nil {
				return nil, err
			}
			if _, err := delRes.Consume(ctx); err != nil {
				return nil, err
			}
		}

		for _, plan := range relPlans {
			mRes, err := tx.Run(ctx, plan.mq, plan.mp)
			if err != nil {
				return nil, err
			}
			collected, err := CollectResult(ctx, mRes, true)
			if err != nil {
				return nil, err
			}
			for _, r := range collected.Relations {
				if !seen[r.Id] {
					seen[r.Id] = true
					deleted.Relations = append(deleted.Relations, r)
				}
			}

			dRes, err := tx.Run(ctx, plan.dq, plan.dp)
			if err != nil {
				return nil, err
			}
			if _, err := dRes.Consume(ctx); err != nil {
				return nil, err
			}
		}
		return deleted, nil
	})
	if err != nil {
		return nil, err
	}
	return out.(*domain.Result), nil
}

func (s *Neo4jStore) GetAllGraph(ctx context.Context) (*domain.Result, error) {
	session, err := s.newSession(ctx, neo4j.AccessModeRead)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := session.Close(ctx); closeErr != nil {
			log.Println("session-close-error:", closeErr)
		}
	}()

	out, err := session.ExecuteRead(ctx, func(tx neo4j.ManagedTransaction) (any, error) {
		nRes, err := tx.Run(ctx, "MATCH (n) RETURN n", nil)
		if err != nil {
			return nil, err
		}
		nodesRes, err := CollectResult(ctx, nRes, true)
		if err != nil {
			return nil, err
		}

		rRes, err := tx.Run(ctx, "MATCH ()-[r]->() RETURN r", nil)
		if err != nil {
			return nil, err
		}
		relsRes, err := CollectResult(ctx, rRes, true)
		if err != nil {
			return nil, err
		}

		HydrateRelations(nodesRes.Nodes, relsRes.Relations)
		return &domain.Result{
			Nodes:     nodesRes.Nodes,
			Relations: relsRes.Relations,
		}, nil
	})
	if err != nil {
		return nil, err
	}
	return out.(*domain.Result), nil
}

func (s *Neo4jStore) ClearGraph(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	session, err := s.newSession(ctx, neo4j.AccessModeWrite)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := session.Close(ctx); closeErr != nil {
			log.Println("session-close-error:", closeErr)
		}
	}()
	_, err = session.ExecuteWrite(ctx, func(tx neo4j.ManagedTransaction) (any, error) {
		res, err := tx.Run(ctx, "MATCH (n) DETACH DELETE n", nil)
		if err != nil {
			return nil, err
		}
		return res.Consume(ctx)
	})
	return err
}

func (s *Neo4jStore) QueryRawPaths(ctx context.Context, startIDs, endIDs []int64, minHops, maxHops, limit int) ([]domain.RawPath, error) {
	if len(startIDs) == 0 || len(endIDs) == 0 {
		return nil, fmt.Errorf("start_node and end_node must not be empty")
	}
	if minHops <= 0 {
		minHops = 1
	}
	if maxHops <= 0 {
		maxHops = 6
	}
	if maxHops > 15 {
		maxHops = 15
	}
	if minHops > maxHops {
		return nil, fmt.Errorf("min hops (%d) cannot exceed max hops (%d)", minHops, maxHops)
	}
	if limit <= 0 {
		limit = 200
	} else if limit > 1000 {
		limit = 1000
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	hopRange := fmt.Sprintf("%d..%d", minHops, maxHops)
	cypher := s.queryTemplate
	if strings.Contains(s.queryTemplate, "%s") {
		cypher = fmt.Sprintf(s.queryTemplate, hopRange)
	}
	params := map[string]any{
		"startIds": startIDs,
		"endIds":   endIDs,
		"limit":    limit,
	}
	log.Println("QueryRawPaths cypher:", cypher)
	return RunReadPathsWithParams(ctx, s.driver, s.database, cypher, params)
}

// MergeFieldNode idempotently creates or updates a field node matched by (Label, name),
// upgrading degree when incoming degree > 1 and existing degree <= 1 while preserving higher user-customized degrees.
func (s *Neo4jStore) MergeFieldNode(ctx context.Context, node *domain.Node) (*domain.Node, error) {
	if node == nil || node.Label == "" {
		return nil, fmt.Errorf("node label is required")
	}
	node.Normalize()
	fieldName := node.DisplayName()
	if fieldName == "" {
		return nil, fmt.Errorf("field node name is required")
	}
	if err := ValidateIdentifier(node.Label); err != nil {
		return nil, err
	}
	if err := ValidateIdentifier(fieldName); err != nil {
		return nil, err
	}

	extraProps := make(map[string]any)
	for k, v := range node.Properties {
		if k == "name" || k == "unique" || k == "degree" {
			continue
		}
		if err := ValidateIdentifier(k); err != nil {
			return nil, err
		}
		extraProps[k] = v
	}

	deg := node.EffectiveDegree()
	cypher := fmt.Sprintf(
		"MERGE (n:%s {name: $name}) "+
			"ON CREATE SET n.unique = $unique, n.degree = $degree "+
			"ON MATCH SET n.unique = $unique, n.degree = CASE WHEN n.degree IS NULL OR $degree > n.degree THEN $degree ELSE n.degree END "+
			"SET n += $extra "+
			"RETURN n",
		node.Label,
	)
	params := map[string]any{
		"name":   fieldName,
		"unique": node.IsUnique,
		"degree": deg,
		"extra":  extraProps,
	}
	res, err := RunWriteWithParams(ctx, s.driver, s.database, cypher, params)
	if err != nil {
		return nil, err
	}
	if len(res.Nodes) == 0 {
		return nil, fmt.Errorf("merge field node %s.%s returned no node", node.Label, fieldName)
	}
	return &res.Nodes[0], nil
}

// MergeRelation idempotently creates or updates a directed relationship between two node IDs.
func (s *Neo4jStore) MergeRelation(ctx context.Context, fromID, toID int64, relType string, props map[string]string, toUnique bool) (*domain.Relation, error) {
	if err := ValidateIdentifier(relType); err != nil {
		return nil, err
	}
	extra := make(map[string]any, len(props)+1)
	for k, v := range props {
		if k == "unique" {
			continue
		}
		if err := ValidateIdentifier(k); err != nil {
			return nil, err
		}
		extra[k] = v
	}
	extra["unique"] = toUnique

	cypher := fmt.Sprintf(
		"MATCH (a) WHERE id(a) = $fromId "+
			"MATCH (b) WHERE id(b) = $toId "+
			"MERGE (a)-[r:%s]->(b) "+
			"SET r += $props "+
			"RETURN a, b, r",
		relType,
	)
	res, err := RunWriteWithParams(ctx, s.driver, s.database, cypher, map[string]any{
		"fromId": fromID,
		"toId":   toID,
		"props":  extra,
	})
	if err != nil {
		return nil, err
	}
	if len(res.Relations) == 0 {
		return nil, fmt.Errorf("merge relation (%d)-[%s]->(%d) returned no relationship", fromID, relType, toID)
	}
	return &res.Relations[0], nil
}
