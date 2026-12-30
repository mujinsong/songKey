package graph

import (
	"fmt"
	"log"
	"songKey/domain"
	"songKey/myUtils"
	"sort"
	"strconv"
	"strings"
)

// ValidateIdentifier validates Cypher labels, relationship types, and property keys.
func ValidateIdentifier(name string) error {
	return myUtils.ValidateIdentifier(name)
}

// CypherStruct builds parameterized Cypher statements safely.
type CypherStruct struct {
	MatchCypher        strings.Builder
	matchNodeCount     int
	matchRelationCount int

	createCypher        strings.Builder
	createNodeCount     int
	createRelationCount int

	SetCypher  strings.Builder
	setHasCond bool

	WhereCypher  strings.Builder
	whereHasCond bool

	deleteCypher strings.Builder
	ReturnCypher strings.Builder

	Params       map[string]any
	paramCounter int
	err          error
}

// Reset clears all query fragments, counters, parameters, and recorded errors.
func (cypher *CypherStruct) Reset() {
	cypher.MatchCypher.Reset()
	cypher.matchNodeCount = 0
	cypher.matchRelationCount = 0
	cypher.createCypher.Reset()
	cypher.createNodeCount = 0
	cypher.createRelationCount = 0
	cypher.SetCypher.Reset()
	cypher.setHasCond = false
	cypher.WhereCypher.Reset()
	cypher.whereHasCond = false
	cypher.deleteCypher.Reset()
	cypher.ReturnCypher.Reset()
	cypher.Params = make(map[string]any)
	cypher.paramCounter = 0
	cypher.err = nil
}

func (cypher *CypherStruct) setErr(err error) {
	if err != nil && cypher.err == nil {
		cypher.err = err
	}
}

func (cypher *CypherStruct) addParam(val any) string {
	if cypher.Params == nil {
		cypher.Params = make(map[string]any)
	}
	cypher.paramCounter++
	key := fmt.Sprintf("p%d", cypher.paramCounter)
	cypher.Params[key] = val
	return "$" + key
}

// Delete appends a DELETE target (typically a relationship variable).
func (cypher *CypherStruct) Delete(what string) *CypherStruct {
	if strings.TrimSpace(what) == "" {
		return cypher
	}
	if cypher.deleteCypher.Len() == 0 {
		cypher.deleteCypher.WriteString(" DELETE ")
	} else {
		cypher.deleteCypher.WriteByte(',')
	}
	cypher.deleteCypher.WriteString(what)
	return cypher
}

// DetachDelete appends a DETACH DELETE target (used for nodes so connected edges do not block deletion).
func (cypher *CypherStruct) DetachDelete(what string) *CypherStruct {
	if strings.TrimSpace(what) == "" {
		return cypher
	}
	if cypher.deleteCypher.Len() == 0 {
		cypher.deleteCypher.WriteString(" DETACH DELETE ")
	} else {
		cypher.deleteCypher.WriteByte(',')
	}
	cypher.deleteCypher.WriteString(what)
	return cypher
}

func (cypher *CypherStruct) tryAddWhereConjunction(conjunction string) {
	if cypher.whereHasCond {
		cypher.WhereCypher.WriteString(conjunction)
	} else if cypher.WhereCypher.Len() == 0 {
		cypher.WhereCypher.WriteString(" WHERE ")
	}
}

func (cypher *CypherStruct) tryAddSetConjunction(conjunction string) {
	if cypher.setHasCond {
		cypher.SetCypher.WriteString(conjunction)
	} else if cypher.SetCypher.Len() == 0 {
		cypher.SetCypher.WriteString(" SET ")
	}
}

func sortedKeys(m map[string]string) []string {
	if len(m) == 0 {
		return nil
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// SetNode generates parameterized SET assignments for a node.
func (cypher *CypherStruct) SetNode(name string, node *domain.Node, mp map[string]bool) *CypherStruct {
	if node == nil {
		return cypher
	}
	if node.Degree < 0 {
		cypher.setErr(fmt.Errorf("node degree must be >= 1 (got %d)", node.Degree))
		return cypher
	}
	node.Normalize()
	conjunction := ","

	if !node.UniqueOmitted() && (mp["unique"] || mp["all"]) {
		cypher.tryAddSetConjunction(conjunction)
		p := cypher.addParam(node.IsUnique)
		cypher.SetCypher.WriteString(fmt.Sprintf(" %s.unique=%s ", name, p))
		cypher.setHasCond = true
	}

	if node.Degree > 0 && (mp["degree"] || mp["all"]) {
		cypher.tryAddSetConjunction(conjunction)
		p := cypher.addParam(node.Degree)
		cypher.SetCypher.WriteString(fmt.Sprintf(" %s.degree=%s ", name, p))
		cypher.setHasCond = true
	}

	for _, pro := range sortedKeys(node.Properties) {
		if pro == "unique" || pro == "degree" {
			continue
		}
		if mp[pro] || mp["all"] {
			if err := ValidateIdentifier(pro); err != nil {
				cypher.setErr(err)
				return cypher
			}
			cypher.tryAddSetConjunction(conjunction)
			p := cypher.addParam(node.Properties[pro])
			cypher.SetCypher.WriteString(fmt.Sprintf(" %s.%s=%s ", name, pro, p))
			cypher.setHasCond = true
		}
	}
	return cypher
}

// SetRelation generates parameterized SET assignments for a relationship.
func (cypher *CypherStruct) SetRelation(name string, relation *domain.Relation, mp map[string]bool) *CypherStruct {
	if relation == nil {
		return cypher
	}
	conjunction := ","
	toUnique := relation.ToNodeIsUnique
	if !relation.HasExplicitToUnique() {
		toUnique = toUnique || (relation.ToNode != nil && relation.ToNode.IsUnique)
	}
	if !relation.ToUniqueOmitted() && (len(mp) == 0 || mp["unique"] || mp["all"]) {
		cypher.tryAddSetConjunction(conjunction)
		p := cypher.addParam(toUnique)
		cypher.SetCypher.WriteString(fmt.Sprintf(" %s.unique=%s ", name, p))
		cypher.setHasCond = true
	}
	for _, pro := range sortedKeys(relation.Properties) {
		if pro == "unique" {
			continue
		}
		if len(mp) == 0 || mp[pro] || mp["all"] {
			if err := ValidateIdentifier(pro); err != nil {
				cypher.setErr(err)
				return cypher
			}
			cypher.tryAddSetConjunction(conjunction)
			p := cypher.addParam(relation.Properties[pro])
			cypher.SetCypher.WriteString(fmt.Sprintf(" %s.%s=%s ", name, pro, p))
			cypher.setHasCond = true
		}
	}
	return cypher
}

// Set applies SET clauses to either a Node or a Relation.
func (cypher *CypherStruct) Set(name string, set interface{}, element []string) *CypherStruct {
	mp := make(map[string]bool)
	for _, v := range element {
		mp[v] = true
	}
	switch v := set.(type) {
	case *domain.Relation:
		cypher.SetRelation(name, v, mp)
	case domain.Relation:
		cypher.SetRelation(name, &v, mp)
	case *domain.Node:
		cypher.SetNode(name, v, mp)
	case domain.Node:
		cypher.SetNode(name, &v, mp)
	default:
		cypher.setErr(fmt.Errorf("Set: unknown type %T", set))
	}
	return cypher
}

// Where appends a raw WHERE fragment (caller is responsible for safety).
func (cypher *CypherStruct) Where(cy string) {
	cypher.WhereCypher.WriteString(cy)
}

// WhereRelation adds parameterized WHERE predicates for a relationship.
func (cypher *CypherStruct) WhereRelation(name string, relation *domain.Relation, conjunction string, mp map[string]bool) *CypherStruct {
	if relation == nil {
		return cypher
	}
	if len(relation.Type) > 0 && (mp["type"] || mp["all"] || len(mp) == 0) {
		if err := ValidateIdentifier(relation.Type); err != nil {
			cypher.setErr(err)
			return cypher
		}
		cypher.tryAddWhereConjunction(conjunction)
		p := cypher.addParam(relation.Type)
		cypher.WhereCypher.WriteString(fmt.Sprintf(" type(%s)=%s", name, p))
		cypher.whereHasCond = true
	}
	if (relation.ToNodeIsUnique || relation.HasFilterToUnique()) && (mp["unique"] || mp["all"]) {
		cypher.tryAddWhereConjunction(conjunction)
		p := cypher.addParam(relation.ToNodeIsUnique)
		if relation.ToNodeIsUnique {
			cypher.WhereCypher.WriteString(fmt.Sprintf(" %s.unique=%s", name, p))
		} else {
			cypher.WhereCypher.WriteString(fmt.Sprintf(" COALESCE(%s.unique, false)=%s", name, p))
		}
		cypher.whereHasCond = true
	} else if !relation.ToNodeIsUnique && mp["unique"] && !mp["all"] {
		cypher.tryAddWhereConjunction(conjunction)
		p := cypher.addParam(false)
		cypher.WhereCypher.WriteString(fmt.Sprintf(" COALESCE(%s.unique, false)=%s", name, p))
		cypher.whereHasCond = true
	}
	if relation.Id >= 0 && (mp["id"] || mp["all"]) {
		cypher.tryAddWhereConjunction(conjunction)
		p := cypher.addParam(relation.Id)
		cypher.WhereCypher.WriteString(fmt.Sprintf(" id(%s)=%s", name, p))
		cypher.whereHasCond = true
	}
	for _, k := range sortedKeys(relation.Properties) {
		if k == "unique" {
			continue
		}
		if mp[k] || mp["all"] {
			if err := ValidateIdentifier(k); err != nil {
				cypher.setErr(err)
				return cypher
			}
			cypher.tryAddWhereConjunction(conjunction)
			p := cypher.addParam(relation.Properties[k])
			cypher.WhereCypher.WriteString(fmt.Sprintf(" %s.%s=%s", name, k, p))
			cypher.whereHasCond = true
		}
	}
	return cypher
}

// WhereNode adds parameterized WHERE predicates for a node.
func (cypher *CypherStruct) WhereNode(name string, node *domain.Node, conjunction string, element map[string]bool) *CypherStruct {
	if node == nil {
		return cypher
	}
	if node.Degree < 0 {
		cypher.setErr(fmt.Errorf("node degree must be >= 1 (got %d)", node.Degree))
		return cypher
	}
	node.Normalize()

	if len(node.Label) > 0 && (element["label"] || element["all"]) {
		if err := ValidateIdentifier(node.Label); err != nil {
			cypher.setErr(err)
			return cypher
		}
		cypher.tryAddWhereConjunction(conjunction)
		p := cypher.addParam(node.Label)
		cypher.WhereCypher.WriteString(fmt.Sprintf(" %s IN labels(%s)", p, name))
		cypher.whereHasCond = true
	}
	if (node.IsUnique || node.HasExplicitUnique()) && (element["unique"] || element["all"]) {
		cypher.tryAddWhereConjunction(conjunction)
		p := cypher.addParam(node.IsUnique)
		if node.IsUnique {
			cypher.WhereCypher.WriteString(fmt.Sprintf(" %s.unique=%s", name, p))
		} else {
			cypher.WhereCypher.WriteString(fmt.Sprintf(" COALESCE(%s.unique, false)=%s", name, p))
		}
		cypher.whereHasCond = true
	} else if !node.IsUnique && element["unique"] && !element["all"] {
		cypher.tryAddWhereConjunction(conjunction)
		p := cypher.addParam(false)
		cypher.WhereCypher.WriteString(fmt.Sprintf(" COALESCE(%s.unique, false)=%s", name, p))
		cypher.whereHasCond = true
	}
	if node.Id >= 0 && (element["id"] || element["all"]) {
		cypher.tryAddWhereConjunction(conjunction)
		p := cypher.addParam(node.Id)
		cypher.WhereCypher.WriteString(fmt.Sprintf(" id(%s)=%s", name, p))
		cypher.whereHasCond = true
	}
	if node.Degree > 0 && (element["degree"] || element["all"]) {
		cypher.tryAddWhereConjunction(conjunction)
		p := cypher.addParam(node.Degree)
		cypher.WhereCypher.WriteString(fmt.Sprintf(" %s.degree=%s", name, p))
		cypher.whereHasCond = true
	}
	for _, k := range sortedKeys(node.Properties) {
		if k == "unique" || k == "degree" {
			continue
		}
		if element[k] || element["all"] {
			if err := ValidateIdentifier(k); err != nil {
				cypher.setErr(err)
				return cypher
			}
			cypher.tryAddWhereConjunction(conjunction)
			p := cypher.addParam(node.Properties[k])
			cypher.WhereCypher.WriteString(fmt.Sprintf(" %s.%s=%s", name, k, p))
			cypher.whereHasCond = true
		}
	}
	return cypher
}

// WhereAnd appends AND-joined WHERE predicates for a Node or Relation.
func (cypher *CypherStruct) WhereAnd(name string, where interface{}, element []string) *CypherStruct {
	return cypher.addWhere(name, where, element, " AND ")
}

// WhereOr appends OR-joined WHERE predicates for a Node or Relation.
func (cypher *CypherStruct) WhereOr(name string, where interface{}, element []string) *CypherStruct {
	return cypher.addWhere(name, where, element, " OR ")
}

func (cypher *CypherStruct) addWhere(name string, where interface{}, element []string, conjunction string) *CypherStruct {
	mp := make(map[string]bool)
	for _, v := range element {
		mp[v] = true
	}
	switch v := where.(type) {
	case *domain.Relation:
		cypher.WhereRelation(name, v, conjunction, mp)
	case domain.Relation:
		cypher.WhereRelation(name, &v, conjunction, mp)
	case *domain.Node:
		cypher.WhereNode(name, v, conjunction, mp)
	case domain.Node:
		cypher.WhereNode(name, &v, conjunction, mp)
	default:
		cypher.setErr(fmt.Errorf("Where: unknown type %T", where))
	}
	return cypher
}

// MatchNode adds a MATCH pattern binding n0, n1, ...
func (cypher *CypherStruct) MatchNode(node *domain.Node) *CypherStruct {
	if cypher.matchNodeCount != 0 {
		cypher.MatchCypher.WriteByte(',')
	} else {
		cypher.MatchCypher.WriteString("MATCH ")
	}
	if node != nil && !myUtils.IsEmpty(node.Label) {
		if err := ValidateIdentifier(node.Label); err != nil {
			cypher.setErr(err)
			return cypher
		}
		cypher.MatchCypher.WriteString(fmt.Sprintf("(n%d:%s)", cypher.matchNodeCount, node.Label))
	} else {
		cypher.MatchCypher.WriteString(fmt.Sprintf("(n%d)", cypher.matchNodeCount))
	}
	cypher.matchNodeCount++
	return cypher
}

// CreateNode adds a parameterized CREATE pattern for a node.
func (cypher *CypherStruct) CreateNode(node *domain.Node) *CypherStruct {
	if node == nil || myUtils.IsEmpty(node.Label) {
		cypher.setErr(fmt.Errorf("node label is required"))
		return cypher
	}
	if node.Degree < 0 {
		cypher.setErr(fmt.Errorf("node degree must be >= 1 (got %d)", node.Degree))
		return cypher
	}
	node.Normalize()
	if colName := node.DisplayName(); colName != "" {
		if err := ValidateIdentifier(colName); err != nil {
			cypher.setErr(err)
			return cypher
		}
	}
	if err := cypher.createNodeWithDegree(node.Label, node.Properties, node.IsUnique, node.EffectiveDegree()); err != nil {
		cypher.setErr(err)
	}
	return cypher
}

func (cypher *CypherStruct) createNodeWithDegree(label string, properties map[string]string, isUnique bool, degree int) error {
	if err := ValidateIdentifier(label); err != nil {
		return err
	}
	if degree <= 0 {
		degree = 1
	}
	if cypher.createNodeCount != 0 {
		cypher.createCypher.WriteByte(',')
	} else {
		cypher.createCypher.WriteString("CREATE ")
	}
	cypher.createCypher.WriteString(fmt.Sprintf("(n%d:%s{", cypher.createNodeCount, label))
	cypher.createNodeCount++

	parts := make([]string, 0, len(properties)+2)
	for _, k := range sortedKeys(properties) {
		if k == "unique" || k == "degree" {
			continue
		}
		if err := ValidateIdentifier(k); err != nil {
			return err
		}
		p := cypher.addParam(properties[k])
		parts = append(parts, fmt.Sprintf("%s:%s", k, p))
	}
	if degStr, ok := properties["degree"]; ok {
		if parsed, err := strconv.Atoi(strings.TrimSpace(degStr)); err == nil && parsed > 0 {
			degree = parsed
		}
	}
	pUnique := cypher.addParam(isUnique)
	pDegree := cypher.addParam(degree)
	parts = append(parts, fmt.Sprintf("unique:%s", pUnique))
	parts = append(parts, fmt.Sprintf("degree:%s", pDegree))

	cypher.createCypher.WriteString(strings.Join(parts, ","))
	cypher.createCypher.WriteString("})")
	return nil
}

// MatchNodeByLabelStr adds a MATCH (nX:label) pattern.
func (cypher *CypherStruct) MatchNodeByLabelStr(label string) bool {
	if myUtils.IsEmpty(label) {
		return false
	}
	if err := ValidateIdentifier(label); err != nil {
		cypher.setErr(err)
		return false
	}
	if cypher.matchNodeCount != 0 {
		cypher.MatchCypher.WriteByte(',')
	} else {
		cypher.MatchCypher.WriteString("MATCH ")
	}
	cypher.MatchCypher.WriteString(fmt.Sprintf("(n%d:%s)", cypher.matchNodeCount, label))
	cypher.matchNodeCount++
	return true
}

// CreateNodeByLabelStr adds a CREATE (nX:label { ... }) pattern with parameterized properties.
func (cypher *CypherStruct) CreateNodeByLabelStr(label string, properties map[string]string, isUnique bool) bool {
	if myUtils.IsEmpty(label) {
		return false
	}
	if err := cypher.createNodeWithDegree(label, properties, isUnique, 1); err != nil {
		cypher.setErr(err)
		return false
	}
	return true
}

func (cypher *CypherStruct) concatRelationMatcher(relation *domain.Relation) *CypherStruct {
	if relation == nil {
		return cypher
	}
	cypher.MatchNode(relation.FromNode)
	cypher.MatchCypher.WriteByte('-')
	if relation.Type != "" {
		if err := ValidateIdentifier(relation.Type); err != nil {
			cypher.setErr(err)
			return cypher
		}
		cypher.MatchCypher.WriteString(fmt.Sprintf("[r%d:%s]", cypher.matchRelationCount, relation.Type))
	} else {
		cypher.MatchCypher.WriteString(fmt.Sprintf("[r%d]", cypher.matchRelationCount))
	}
	cypher.matchRelationCount++
	cypher.MatchCypher.WriteString("->")
	if relation.ToNode != nil && !myUtils.IsEmpty(relation.ToNode.Label) {
		if err := ValidateIdentifier(relation.ToNode.Label); err != nil {
			cypher.setErr(err)
			return cypher
		}
		cypher.MatchCypher.WriteString(fmt.Sprintf("(n%d:%s)", cypher.matchNodeCount, relation.ToNode.Label))
	} else {
		cypher.MatchCypher.WriteString(fmt.Sprintf("(n%d)", cypher.matchNodeCount))
	}
	cypher.matchNodeCount++
	return cypher
}

// CreateOnlyRelation generates a parameterized CREATE (from)-[r:TYPE {...}]->(to) clause.
func (cypher *CypherStruct) CreateOnlyRelation(relation *domain.Relation, fromNode, toNode string) *CypherStruct {
	if relation == nil || myUtils.IsEmpty(relation.Type) {
		cypher.setErr(fmt.Errorf("relation type is required"))
		return cypher
	}
	if err := ValidateIdentifier(relation.Type); err != nil {
		cypher.setErr(err)
		return cypher
	}
	if cypher.createCypher.Len() == 0 {
		cypher.createCypher.WriteString(" CREATE ")
	} else {
		cypher.createCypher.WriteByte(',')
	}
	cypher.createCypher.WriteString(fmt.Sprintf("(%s)-[r%d:%s{", fromNode, cypher.createRelationCount, relation.Type))
	cypher.createRelationCount++

	parts := make([]string, 0, len(relation.Properties)+1)
	for _, k := range sortedKeys(relation.Properties) {
		if k == "unique" {
			continue
		}
		if err := ValidateIdentifier(k); err != nil {
			cypher.setErr(err)
			return cypher
		}
		p := cypher.addParam(relation.Properties[k])
		parts = append(parts, fmt.Sprintf("%s:%s", k, p))
	}
	toUnique := relation.ToNodeIsUnique || (relation.ToNode != nil && relation.ToNode.IsUnique)
	parts = append(parts, fmt.Sprintf("unique:%s", cypher.addParam(toUnique)))

	cypher.createCypher.WriteString(strings.Join(parts, ","))
	cypher.createCypher.WriteString(fmt.Sprintf("}]->(%s) ", toNode))
	return cypher
}

func (cypher *CypherStruct) concatRelationCreate(relation *domain.Relation) *CypherStruct {
	if relation == nil {
		return cypher
	}
	cypher.CreateNode(relation.FromNode)
	cypher.createCypher.WriteByte('-')
	if relation.Type != "" {
		if err := ValidateIdentifier(relation.Type); err != nil {
			cypher.setErr(err)
			return cypher
		}
		cypher.createCypher.WriteString(fmt.Sprintf("[r%d:%s]", cypher.createRelationCount, relation.Type))
	} else {
		cypher.createCypher.WriteString(fmt.Sprintf("[r%d]", cypher.createRelationCount))
	}
	cypher.createRelationCount++
	cypher.createCypher.WriteString("->")
	if relation.ToNode != nil && !myUtils.IsEmpty(relation.ToNode.Label) {
		if err := ValidateIdentifier(relation.ToNode.Label); err != nil {
			cypher.setErr(err)
			return cypher
		}
		cypher.createCypher.WriteString(fmt.Sprintf("(n%d:%s)", cypher.createNodeCount, relation.ToNode.Label))
	} else {
		cypher.createCypher.WriteString(fmt.Sprintf("(n%d)", cypher.createNodeCount))
	}
	cypher.createNodeCount++
	return cypher
}

func (cypher *CypherStruct) concatRelationQuery(relation *domain.RelationQuery) *CypherStruct {
	if relation == nil {
		return cypher
	}
	cypher.MatchNode(relation.FromNode)
	cypher.MatchCypher.WriteByte('-')
	if relation.IsDirect {
		cypher.MatchCypher.WriteString("[r0]->")
	} else {
		cypher.MatchCypher.WriteString("[r0*")
		if relation.Min > 0 && relation.Max <= 0 {
			cypher.MatchCypher.WriteString(fmt.Sprintf("%d..", relation.Min))
		} else if relation.Min <= 0 && relation.Max > 0 {
			cypher.MatchCypher.WriteString(fmt.Sprintf("..%d", relation.Max))
		} else if relation.Min > 0 && relation.Max > 0 {
			cypher.MatchCypher.WriteString(fmt.Sprintf("%d..%d", relation.Min, relation.Max))
		}
		cypher.MatchCypher.WriteString("]->")
	}
	cypher.matchRelationCount++
	if relation.ToNode != nil && !myUtils.IsEmpty(relation.ToNode.Label) {
		if err := ValidateIdentifier(relation.ToNode.Label); err != nil {
			cypher.setErr(err)
			return cypher
		}
		cypher.MatchCypher.WriteString(fmt.Sprintf("(n%d:%s)", cypher.matchNodeCount, relation.ToNode.Label))
	} else {
		cypher.MatchCypher.WriteString(fmt.Sprintf("(n%d)", cypher.matchNodeCount))
	}
	cypher.matchNodeCount++
	return cypher
}

// MatchRelation builds a MATCH clause for either Relation or RelationQuery.
func (cypher *CypherStruct) MatchRelation(relation interface{}) *CypherStruct {
	switch v := relation.(type) {
	case *domain.Relation:
		cypher.concatRelationMatcher(v)
	case domain.Relation:
		cypher.concatRelationMatcher(&v)
	case *domain.RelationQuery:
		cypher.concatRelationQuery(v)
	case domain.RelationQuery:
		cypher.concatRelationQuery(&v)
	default:
		cypher.setErr(fmt.Errorf("MatchRelation: unknown type %T", relation))
	}
	return cypher
}

// CreateRelation adds a CREATE relationship pattern.
func (cypher *CypherStruct) CreateRelation(relation *domain.Relation) *CypherStruct {
	cypher.concatRelationCreate(relation)
	return cypher
}

// ReturnNode appends bound node variables to the RETURN clause.
func (cypher *CypherStruct) ReturnNode() *CypherStruct {
	if cypher.matchNodeCount <= 0 && cypher.createNodeCount <= 0 {
		return cypher
	}
	if cypher.ReturnCypher.Len() == 0 {
		cypher.ReturnCypher.WriteString(" RETURN ")
	} else {
		cypher.ReturnCypher.WriteByte(',')
	}

	vars := make([]string, 0, cypher.matchNodeCount+cypher.createNodeCount)
	for i := 0; i < cypher.matchNodeCount; i++ {
		vars = append(vars, fmt.Sprintf("n%d", i))
	}
	if cypher.matchNodeCount == 0 {
		for i := 0; i < cypher.createNodeCount; i++ {
			vars = append(vars, fmt.Sprintf("n%d", i))
		}
	}
	cypher.ReturnCypher.WriteString(strings.Join(vars, ","))
	return cypher
}

// ReturnRelation appends bound relationship variables to the RETURN clause.
func (cypher *CypherStruct) ReturnRelation() *CypherStruct {
	if cypher.matchRelationCount <= 0 && cypher.createRelationCount <= 0 {
		return cypher
	}
	if cypher.ReturnCypher.Len() == 0 {
		cypher.ReturnCypher.WriteString(" RETURN ")
	} else {
		cypher.ReturnCypher.WriteByte(',')
	}
	vars := make([]string, 0, cypher.matchRelationCount+cypher.createRelationCount)
	for i := 0; i < cypher.matchRelationCount; i++ {
		vars = append(vars, fmt.Sprintf("r%d", i))
	}
	if cypher.matchRelationCount == 0 {
		for i := 0; i < cypher.createRelationCount; i++ {
			vars = append(vars, fmt.Sprintf("r%d", i))
		}
	}
	cypher.ReturnCypher.WriteString(strings.Join(vars, ","))
	return cypher
}

// ReturnAll appends RETURN *.
func (cypher *CypherStruct) ReturnAll() *CypherStruct {
	cypher.ReturnCypher.WriteString(" RETURN *")
	return cypher
}

// Build returns the assembled Cypher string, its parameter map, and any builder validation error.
func (cypher *CypherStruct) Build() (string, map[string]any, error) {
	if cypher.err != nil {
		return "", nil, cypher.err
	}
	parts := make([]string, 0, 6)
	for _, s := range []string{
		strings.TrimSpace(cypher.MatchCypher.String()),
		strings.TrimSpace(cypher.WhereCypher.String()),
		strings.TrimSpace(cypher.SetCypher.String()),
		strings.TrimSpace(cypher.createCypher.String()),
		strings.TrimSpace(cypher.deleteCypher.String()),
		strings.TrimSpace(cypher.ReturnCypher.String()),
	} {
		if s != "" {
			parts = append(parts, s)
		}
	}
	params := make(map[string]any, len(cypher.Params))
	for k, v := range cypher.Params {
		params[k] = v
	}
	return strings.Join(parts, " "), params, nil
}

// GetFinalCypher returns the assembled Cypher string (useful for logging).
func (cypher *CypherStruct) GetFinalCypher() string {
	q, _, err := cypher.Build()
	if err != nil {
		return ""
	}
	return q
}

// Result executes the built Cypher query against the global Neo4j driver.
func (cypher *CypherStruct) Result() (*domain.Result, error) {
	finalCypher, params, err := cypher.Build()
	if err != nil {
		log.Println("build cypher error:", err)
		return nil, err
	}
	res, err := RunWithParams(finalCypher, params)
	if err != nil {
		log.Println("error getResult:", err)
		return nil, err
	}
	return res, nil
}
