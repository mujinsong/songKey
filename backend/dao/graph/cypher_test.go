package graph

import (
	"encoding/json"
	"songKey/domain"
	"strings"
	"testing"

	"github.com/neo4j/neo4j-go-driver/v5/neo4j"
)

func TestCypherBuilderParameterizedAndSetCommas(t *testing.T) {
	cy := &CypherStruct{}
	node := &domain.Node{
		Id:       7,
		Label:    "orders",
		Name:     "user_id",
		IsUnique: true,
		Degree:   2,
		Properties: map[string]string{
			"name":    "user_id",
			"comment": "owner's \"id\"",
		},
	}

	cy.MatchNode(node).
		Set("n0", node, []string{"all"}).
		WhereAnd("n0", node, []string{"id"}).
		ReturnNode()

	query, params, err := cy.Build()
	if err != nil {
		t.Fatalf("unexpected build error: %v", err)
	}
	if !strings.Contains(query, "SET") || !strings.Contains(query, ",") {
		t.Fatalf("expected comma-separated SET assignments, got: %s", query)
	}
	if strings.Contains(query, "owner's") {
		t.Fatalf("expected property value to be parameterized, not interpolated: %s", query)
	}
	if len(params) < 4 {
		t.Fatalf("expected parameterized values, got: %+v", params)
	}

	// Check bool and int parameter types
	foundBool := false
	foundInt := false
	foundID := false
	for _, v := range params {
		switch val := v.(type) {
		case bool:
			if val {
				foundBool = true
			}
		case int:
			if val == 2 {
				foundInt = true
			}
		case int64:
			if val == 7 {
				foundID = true
			}
		}
	}
	if !foundBool || !foundInt || !foundID {
		t.Fatalf("expected bool(true), int(2), int64(7) in params, got: %+v", params)
	}
}

func TestCypherWhereUniqueIsBooleanAndResetClearsDelete(t *testing.T) {
	cy := &CypherStruct{}
	cy.MatchNode(&domain.Node{Id: -1, Label: "users"}).
		WhereAnd("n0", &domain.Node{Id: -1, Label: "users", IsUnique: true}, []string{"all"}).
		DetachDelete("n0")

	q, params, err := cy.Build()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if strings.Contains(q, "id(n0)") {
		t.Fatalf("did not expect id(n0) predicate when Id=-1, got: %s", q)
	}
	if !strings.Contains(q, "DETACH DELETE n0") {
		t.Fatalf("expected DETACH DELETE n0, got: %s", q)
	}
	hasTrueBool := false
	for _, v := range params {
		if b, ok := v.(bool); ok && b {
			hasTrueBool = true
		}
		if s, ok := v.(string); ok && s == "true" {
			t.Fatalf("unique parameter must be bool, not string \"true\"")
		}
	}
	if !hasTrueBool {
		t.Fatalf("expected boolean true in params: %+v", params)
	}

	cy.Reset()
	q2, params2, err := cy.Build()
	if err != nil {
		t.Fatalf("unexpected error after reset: %v", err)
	}
	if q2 != "" || len(params2) != 0 {
		t.Fatalf("expected empty query and params after Reset(), got q=%q params=%+v", q2, params2)
	}
}

func TestCypherRejectsInjectionIdentifiers(t *testing.T) {
	cy := &CypherStruct{}
	cy.CreateNode(&domain.Node{
		Label: "users) DETACH DELETE (n",
		Name:  "id",
	})
	if _, _, err := cy.Build(); err == nil {
		t.Fatalf("expected error for malicious label identifier")
	}

	cy2 := &CypherStruct{}
	cy2.CreateNode(&domain.Node{
		Label:      "users",
		Properties: map[string]string{"id}) SET n.x=1 //": "bad"},
	})
	if _, _, err := cy2.Build(); err == nil {
		t.Fatalf("expected error for malicious property key")
	}
}

func TestNeoPathDeduplicationUsesSeparateNodeAndRelMaps(t *testing.T) {
	// Node and Relationship intentionally share the exact same ID (42).
	path := neo4j.Path{
		Nodes: []neo4j.Node{
			{Id: 42, Labels: []string{"users"}, Props: map[string]any{"name": "id", "unique": true, "degree": int64(1)}},
			{Id: 43, Labels: []string{"orders"}, Props: map[string]any{"name": "user_id", "unique": false, "degree": int64(2)}},
		},
		Relationships: []neo4j.Relationship{
			{Id: 42, StartId: 42, EndId: 43, Type: "FK", Props: map[string]any{"unique": false}},
		},
	}

	res := &domain.Result{
		Nodes:     make([]domain.Node, 0),
		Relations: make([]domain.Relation, 0),
	}
	ConsumeNeoValue(path, make(map[int64]bool), make(map[int64]bool), res)

	if len(res.Nodes) != 2 {
		t.Fatalf("expected 2 nodes, got %d", len(res.Nodes))
	}
	if len(res.Relations) != 1 {
		t.Fatalf("expected relationship id=42 NOT to be dropped when node id=42 exists; got %d relations", len(res.Relations))
	}
	if !res.Nodes[0].IsUnique || res.Nodes[1].Degree != 2 {
		t.Fatalf("expected restored unique/degree properties, got: %+v", res.Nodes)
	}
}

func TestSelectorGuardsRejectEmptyDeletes(t *testing.T) {
	if (*domain.Node)(nil).HasSelector() {
		t.Fatalf("nil node must not have selector")
	}
	if domain.NewNode().HasSelector() {
		t.Fatalf("empty NewNode must not have selector")
	}
	if !(&domain.Node{Id: 0}).HasSelector() {
		t.Fatalf("node with Id=0 must have selector")
	}
	if (*domain.Relation)(nil).HasSelector() || domain.NewRelation().HasSelector() {
		t.Fatalf("empty relation must not have selector")
	}
	if !(&domain.Relation{Id: -1, FromNode: &domain.Node{Id: 1}}).HasSelector() {
		t.Fatalf("relation with FromNode selector must have selector")
	}
}

func TestHydrateRelationsAndNeoPathToRawPath(t *testing.T) {
	path := &neo4j.Path{
		Nodes: []neo4j.Node{
			{Id: 10, Labels: []string{"users"}, Props: map[string]any{"name": "id", "unique": true, "degree": int64(1)}},
			{Id: 11, Labels: []string{"orders"}, Props: map[string]any{"name": "user_id", "unique": false, "degree": int64(2)}},
		},
		Relationships: []neo4j.Relationship{
			{Id: 99, StartId: 10, EndId: 11, Type: "FK", Props: map[string]any{"unique": false}},
		},
	}

	raw := NeoPathToRawPath(path)
	if len(raw.Relations) != 1 {
		t.Fatalf("expected 1 relation, got %d", len(raw.Relations))
	}
	rel := raw.Relations[0]
	if rel.FromNode == nil || rel.FromNode.Label != "users" || rel.FromNode.Name != "id" || !rel.FromNode.IsUnique {
		t.Fatalf("expected hydrated FromNode, got %+v", rel.FromNode)
	}
	if rel.ToNode == nil || rel.ToNode.Label != "orders" || rel.ToNode.Name != "user_id" || rel.ToNode.Degree != 2 {
		t.Fatalf("expected hydrated ToNode, got %+v", rel.ToNode)
	}
}

func TestConvertNeoNodeAndRelDoNotLeakInternalUniqueProperty(t *testing.T) {
	nd := ConvertNeoNode(&neo4j.Node{
		Id:     1,
		Labels: []string{"users"},
		Props:  map[string]any{"name": "id", "unique": true, "degree": int64(2), "type": "bigint"},
	})
	if !nd.IsUnique || nd.Degree != 2 || nd.Properties["type"] != "bigint" {
		t.Fatalf("unexpected converted node: %+v", nd)
	}
	if _, leaked := nd.Properties["unique"]; leaked {
		t.Fatalf("internal unique property must not leak into node.Properties: %+v", nd.Properties)
	}

	rel := ConvertNeoRelationship(&neo4j.Relationship{
		Id:      9,
		StartId: 1,
		EndId:   2,
		Type:    "FK",
		Props:   map[string]any{"unique": true, "constraint": "fk_test"},
	})
	if !rel.ToNodeIsUnique || rel.Properties["constraint"] != "fk_test" {
		t.Fatalf("unexpected converted relation: %+v", rel)
	}
	if _, leaked := rel.Properties["unique"]; leaked {
		t.Fatalf("internal unique property must not leak into rel.Properties: %+v", rel.Properties)
	}
}

func TestCypherSetOmitsUniqueWhenUnmarshaledWithoutField(t *testing.T) {
	var nOmit domain.Node
	if err := json.Unmarshal([]byte(`{"id":5,"degree":2,"properties":{"comment":"x"}}`), &nOmit); err != nil {
		t.Fatalf("unmarshal node failed: %v", err)
	}
	cyN := &CypherStruct{}
	cyN.MatchNode(&domain.Node{Id: nOmit.Id}).Set("n0", &nOmit, []string{"all"}).ReturnNode()
	qN, _, err := cyN.Build()
	if err != nil || strings.Contains(qN, "n0.unique") {
		t.Fatalf("expected omitted unique not to emit n0.unique in SET, got q=%q err=%v", qN, err)
	}

	var rOmit domain.Relation
	if err := json.Unmarshal([]byte(`{"id":9,"properties":{"note":"keep"}}`), &rOmit); err != nil {
		t.Fatalf("unmarshal relation failed: %v", err)
	}
	cyR := &CypherStruct{}
	cyR.MatchRelation(&domain.Relation{Id: rOmit.Id}).Set("r0", &rOmit, []string{"all"}).ReturnAll()
	qR, _, err := cyR.Build()
	if err != nil || strings.Contains(qR, "r0.unique") {
		t.Fatalf("expected omitted to_node_is_unique not to emit r0.unique in SET, got q=%q err=%v", qR, err)
	}

	var rFalse domain.Relation
	if err := json.Unmarshal([]byte(`{"id":9,"to_node_is_unique":false,"to_node":{"id":1,"unique":true}}`), &rFalse); err != nil {
		t.Fatalf("unmarshal relation false failed: %v", err)
	}
	cyRF := &CypherStruct{}
	cyRF.MatchRelation(&domain.Relation{Id: rFalse.Id}).Set("r0", &rFalse, []string{"all"}).ReturnAll()
	qRF, paramsRF, err := cyRF.Build()
	if err != nil || !strings.Contains(qRF, "r0.unique=") {
		t.Fatalf("expected explicit to_node_is_unique=false to emit r0.unique, got q=%q err=%v", qRF, err)
	}
	if b, ok := paramsRF["p1"].(bool); !ok || b {
		t.Fatalf("expected r0.unique param to be bool false, got %+v", paramsRF)
	}
}

func TestCypherWhereExplicitFalseUniqueAndNegativeDegreeGuard(t *testing.T) {
	nd := &domain.Node{Id: -1, Label: "users"}
	nd.SetExplicitUnique(false)
	cyN := &CypherStruct{}
	cyN.MatchNode(nd).WhereAnd("n0", nd, []string{"all"}).ReturnNode()
	qN, paramsN, err := cyN.Build()
	if err != nil || !strings.Contains(qN, "COALESCE(n0.unique, false)=") {
		t.Fatalf("expected COALESCE(n0.unique, false)= in WhereNode, got q=%q err=%v", qN, err)
	}
	hasFalse := false
	for _, v := range paramsN {
		if b, ok := v.(bool); ok && !b {
			hasFalse = true
		}
	}
	if !hasFalse {
		t.Fatalf("expected bool false param in WhereNode, got %+v", paramsN)
	}

	rel := &domain.Relation{Id: -1, Type: "FK"}
	rel.SetFilterToUnique(false)
	cyR := &CypherStruct{}
	cyR.MatchRelation(rel).WhereAnd("r0", rel, []string{"all"}).ReturnAll()
	qR, paramsR, err := cyR.Build()
	if err != nil || !strings.Contains(qR, "COALESCE(r0.unique, false)=") {
		t.Fatalf("expected COALESCE(r0.unique, false)= in WhereRelation, got q=%q err=%v", qR, err)
	}
	hasFalseRel := false
	for _, v := range paramsR {
		if b, ok := v.(bool); ok && !b {
			hasFalseRel = true
		}
	}
	if !hasFalseRel {
		t.Fatalf("expected bool false param in WhereRelation, got %+v", paramsR)
	}

	cyNeg := &CypherStruct{}
	cyNeg.MatchNode(&domain.Node{Id: -1, Label: "users"}).WhereAnd("n0", &domain.Node{Id: -1, Degree: -1}, []string{"all"})
	if _, _, err := cyNeg.Build(); err == nil || !strings.Contains(err.Error(), "node degree must be >= 1") {
		t.Fatalf("expected negative degree error in WhereNode, got %v", err)
	}
}
