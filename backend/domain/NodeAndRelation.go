package domain

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"
)

// ErrEmptySelector is returned when a delete operation is invoked without any filtering criteria.
var ErrEmptySelector = errors.New("delete selector must not be empty")

// ErrDuplicateNode is returned when creating or renaming a field node would duplicate an existing (label, name) pair.
var ErrDuplicateNode = errors.New("duplicate field node")

// Node represents a table field vertex in the foreign-key graph.
// Every node should carry a single label (typically the table name).
type Node struct {
	Id                int64             `json:"id"`
	IsUnique          bool              `json:"unique"`
	Label             string            `json:"label"`
	Name              string            `json:"name,omitempty"`
	Degree            int               `json:"degree,omitempty"`
	Properties        map[string]string `json:"properties"`
	ReplaceProperties    bool              `json:"replace_properties,omitempty"`
	uniqueOmitted        bool
	filterUniqueExplicit bool
}

// UniqueOmitted reports whether "unique" was omitted from JSON unmarshaling.
func (n *Node) UniqueOmitted() bool {
	return n != nil && n.uniqueOmitted
}

// HasExplicitUnique reports whether IsUnique was explicitly set as a match/delete filter.
func (n *Node) HasExplicitUnique() bool {
	return n != nil && n.filterUniqueExplicit
}

// SetExplicitUnique sets IsUnique and marks it as an explicit filter predicate (honoring false).
func (n *Node) SetExplicitUnique(v bool) {
	if n == nil {
		return
	}
	n.IsUnique = v
	n.filterUniqueExplicit = true
}

// NewNode constructs a Node with default Id=-1 and initialized Properties map.
func NewNode() *Node {
	return &Node{
		Id:         -1,
		Properties: make(map[string]string),
	}
}

// Normalize synchronizes Name, Degree, and Properties fields and ensures Properties is non-nil.
func (n *Node) Normalize() {
	if n == nil {
		return
	}
	if n.Properties == nil {
		n.Properties = make(map[string]string)
	}
	if n.Name == "" {
		if v, ok := n.Properties["name"]; ok && v != "" {
			n.Name = v
		}
	} else {
		n.Properties["name"] = n.Name
	}

	if n.Degree <= 0 {
		if v, ok := n.Properties["degree"]; ok && v != "" {
			if parsed, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && parsed > 0 {
				n.Degree = parsed
			}
		}
	}
	if n.Degree > 0 {
		n.Properties["degree"] = strconv.Itoa(n.Degree)
	}
}

// EffectiveDegree returns the minimum number of incoming relations required to reach this node (>= 1).
func (n *Node) EffectiveDegree() int {
	if n == nil || n.Degree <= 0 {
		if n != nil && n.Properties != nil {
			if parsed, err := strconv.Atoi(strings.TrimSpace(n.Properties["degree"])); err == nil && parsed > 0 {
				return parsed
			}
		}
		return 1
	}
	return n.Degree
}

// DisplayName returns the field name if available, falling back to label or node ID.
func (n *Node) DisplayName() string {
	if n == nil {
		return ""
	}
	if n.Name != "" {
		return n.Name
	}
	if n.Properties != nil {
		if v := n.Properties["name"]; v != "" {
			return v
		}
	}
	return ""
}

// HasSelector reports whether n specifies at least one concrete matching criterion.
func (n *Node) HasSelector() bool {
	if n == nil {
		return false
	}
	return n.Id >= 0 ||
		strings.TrimSpace(n.Label) != "" ||
		strings.TrimSpace(n.Name) != "" ||
		n.IsUnique ||
		n.HasExplicitUnique() ||
		n.Degree > 0 ||
		len(n.Properties) > 0
}

// UnmarshalJSON ensures omitted "id" defaults to -1 while explicit "id": 0 is preserved,
// and tracks whether "unique" was explicitly supplied.
func (n *Node) UnmarshalJSON(data []byte) error {
	type nodeJSON struct {
		Id                *int64            `json:"id"`
		IsUnique          *bool             `json:"unique"`
		Label             string            `json:"label"`
		Name              string            `json:"name"`
		Degree            int               `json:"degree"`
		Properties        map[string]string `json:"properties"`
		ReplaceProperties bool              `json:"replace_properties"`
	}
	var aux nodeJSON
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	if aux.Id != nil {
		n.Id = *aux.Id
	} else {
		n.Id = -1
	}
	if aux.IsUnique != nil {
		n.IsUnique = *aux.IsUnique
		n.uniqueOmitted = false
	} else {
		n.IsUnique = false
		n.uniqueOmitted = true
	}
	n.Label = aux.Label
	n.Name = aux.Name
	n.Degree = aux.Degree
	n.ReplaceProperties = aux.ReplaceProperties
	if aux.Properties != nil {
		n.Properties = aux.Properties
	} else {
		n.Properties = make(map[string]string)
	}
	n.Normalize()
	return nil
}

// Relation represents a directed edge between two field nodes.
type Relation struct {
	FromNode          *Node             `json:"from_node"`
	ToNode            *Node             `json:"to_node"`
	Id                int64             `json:"id"`
	ToNodeIsUnique    bool              `json:"to_node_is_unique"`
	Type              string            `json:"type"`
	Properties        map[string]string `json:"properties"`
	ReplaceProperties      bool              `json:"replace_properties,omitempty"`
	toUniqueOmitted        bool
	toUniqueExplicit       bool
	filterToUniqueExplicit bool
}

// ToUniqueOmitted reports whether "to_node_is_unique" was omitted from JSON unmarshaling.
func (r *Relation) ToUniqueOmitted() bool {
	return r != nil && r.toUniqueOmitted
}

// HasExplicitToUnique reports whether "to_node_is_unique" was explicitly set via JSON or SetExplicitToUnique.
func (r *Relation) HasExplicitToUnique() bool {
	return r != nil && r.toUniqueExplicit
}

// SetExplicitToUnique marks ToNodeIsUnique as explicitly specified (honoring false even if ToNode is unique).
func (r *Relation) SetExplicitToUnique(v bool) {
	if r == nil {
		return
	}
	r.ToNodeIsUnique = v
	r.toUniqueExplicit = true
	r.toUniqueOmitted = false
}

// HasFilterToUnique reports whether ToNodeIsUnique was explicitly set as a match/delete filter.
func (r *Relation) HasFilterToUnique() bool {
	return r != nil && r.filterToUniqueExplicit
}

// SetFilterToUnique sets ToNodeIsUnique and marks it as an explicit filter predicate (honoring false).
func (r *Relation) SetFilterToUnique(v bool) {
	if r == nil {
		return
	}
	r.ToNodeIsUnique = v
	r.filterToUniqueExplicit = true
}

// NewRelation constructs a Relation with default Id=-1 and initialized Properties map.
func NewRelation() *Relation {
	return &Relation{
		Id:         -1,
		Properties: make(map[string]string),
	}
}

// HasSelector reports whether r specifies at least one concrete matching criterion.
func (r *Relation) HasSelector() bool {
	if r == nil {
		return false
	}
	return r.Id >= 0 ||
		strings.TrimSpace(r.Type) != "" ||
		r.ToNodeIsUnique ||
		r.HasFilterToUnique() ||
		len(r.Properties) > 0 ||
		(r.FromNode != nil && r.FromNode.HasSelector()) ||
		(r.ToNode != nil && r.ToNode.HasSelector())
}

// UnmarshalJSON ensures omitted "id" defaults to -1 while explicit "id": 0 is preserved,
// and tracks whether "to_node_is_unique" was explicitly supplied.
func (r *Relation) UnmarshalJSON(data []byte) error {
	type relationJSON struct {
		FromNode          *Node             `json:"from_node"`
		ToNode            *Node             `json:"to_node"`
		Id                *int64            `json:"id"`
		ToNodeIsUnique    *bool             `json:"to_node_is_unique"`
		Type              string            `json:"type"`
		Properties        map[string]string `json:"properties"`
		ReplaceProperties bool              `json:"replace_properties"`
	}
	var aux relationJSON
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	r.FromNode = aux.FromNode
	r.ToNode = aux.ToNode
	if aux.Id != nil {
		r.Id = *aux.Id
	} else {
		r.Id = -1
	}
	if aux.ToNodeIsUnique != nil {
		r.ToNodeIsUnique = *aux.ToNodeIsUnique
		r.toUniqueExplicit = true
		r.toUniqueOmitted = false
	} else {
		r.ToNodeIsUnique = false
		r.toUniqueExplicit = false
		r.toUniqueOmitted = true
	}
	r.Type = aux.Type
	r.ReplaceProperties = aux.ReplaceProperties
	if aux.Properties != nil {
		r.Properties = aux.Properties
	} else {
		r.Properties = make(map[string]string)
	}
	return nil
}

// RelationQuery describes a path query between start node IDs (or table.field names) and end targets.
type RelationQuery struct {
	FromNode    *Node    `json:"from_node,omitempty"` // Deprecated: use StartNode instead
	ToNode      *Node    `json:"to_node,omitempty"`   // Deprecated: use EndNode instead
	IsDirect    bool     `json:"is_direct"`
	Min         int      `json:"min"`
	Max         int      `json:"max"`
	StartNode   []int64  `json:"start_node"`
	EndNode     []int64  `json:"end_node"`
	StartFields []string `json:"start_fields,omitempty"`
	EndFields   []string `json:"end_fields,omitempty"`
	JoinType    string   `json:"join_type,omitempty"`
	Dialect     string   `json:"dialect,omitempty"`
	Limit       int      `json:"limit,omitempty"`
}

// NewRelationQuery constructs a RelationQuery defaulting to multi-hop traversal (IsDirect=false).
func NewRelationQuery() *RelationQuery {
	return &RelationQuery{
		FromNode: NewNode(),
		ToNode:   NewNode(),
		IsDirect: false,
	}
}

// Result is the standard graph query payload containing deduplicated nodes and relations.
type Result struct {
	Nodes     []Node     `json:"Nodes"`
	Relations []Relation `json:"Relations"`
}

// RawPath represents a single candidate graph path returned by a GraphStore.
type RawPath struct {
	Nodes     []Node     `json:"nodes"`
	Relations []Relation `json:"relations"`
}

// PathDetail represents a validated path along with human-readable derivation steps and its dedicated SQL.
type PathDetail struct {
	Nodes     []Node     `json:"nodes"`
	Relations []Relation `json:"relations"`
	Steps     []string   `json:"steps"`
	SQL       string     `json:"sql,omitempty"`
}

// SQLResult holds an automatically generated SQL JOIN query and explanation steps.
type SQLResult struct {
	SQL      string   `json:"sql"`
	Steps    []string `json:"steps"`
	Tables   []string `json:"tables"`
	JoinType string   `json:"join_type"`
	Dialect  string   `json:"dialect,omitempty"`
	Warnings []string `json:"warnings,omitempty"`
}

// PathQueryResult enriches Result with validated paths and an auto-generated SQL query.
type PathQueryResult struct {
	Nodes     []Node       `json:"Nodes"`
	Relations []Relation   `json:"Relations"`
	Paths     []PathDetail `json:"paths"`
	SQL       *SQLResult   `json:"sql,omitempty"`
}

// SyncRDSRequest configures synchronization from RDS metadata into the graph store.
type SyncRDSRequest struct {
	Tables            []string `json:"tables"`
	ImportForeignKeys *bool    `json:"import_foreign_keys,omitempty"`
	LinkTableFields   *bool    `json:"link_table_fields,omitempty"`
	InferRelations    bool     `json:"infer_relations"`
	ClearExisting     bool     `json:"clear_existing,omitempty"`
}

// SyncRDSResult summarizes nodes and edges synced from RDS metadata.
type SyncRDSResult struct {
	Database      string     `json:"database"`
	SyncedTables  []string   `json:"synced_tables"`
	NodeCount     int        `json:"node_count"`
	RelationCount int        `json:"relation_count"`
	Nodes         []Node     `json:"nodes"`
	Relations     []Relation `json:"relations"`
}

// GenerateSQLRequest allows generating SQL either from query IDs/field names or directly from nodes/relations.
type GenerateSQLRequest struct {
	StartNode   []int64    `json:"start_node"`
	EndNode     []int64    `json:"end_node"`
	StartFields []string   `json:"start_fields,omitempty"`
	EndFields   []string   `json:"end_fields,omitempty"`
	Min         int        `json:"min"`
	Max         int        `json:"max"`
	IsDirect    bool       `json:"is_direct"`
	JoinType    string     `json:"join_type"`
	Dialect     string     `json:"dialect,omitempty"`
	Limit       int        `json:"limit,omitempty"`
	Nodes       []Node     `json:"nodes"`
	Relations   []Relation `json:"relations"`
}

// ImportDDLRequest configures parsing SQL DDL (CREATE TABLE ...) and importing it into the graph.
type ImportDDLRequest struct {
	DDL               string `json:"ddl"`
	ImportForeignKeys *bool  `json:"import_foreign_keys,omitempty"`
	LinkTableFields   *bool  `json:"link_table_fields,omitempty"`
	InferRelations    bool   `json:"infer_relations"`
	ClearExisting     bool   `json:"clear_existing,omitempty"`
}

// ImpactAnalysisRequest configures upstream/downstream field impact tracing.
type ImpactAnalysisRequest struct {
	NodeID           *int64 `json:"node_id,omitempty"`
	Field            string `json:"field,omitempty"`
	Direction        string `json:"direction,omitempty"`
	MaxDepth         int    `json:"max_depth,omitempty"`
	IncludeSameTable *bool  `json:"include_same_table,omitempty"`
}

// ImpactDepthGroup groups impacted nodes by hop distance from the origin node.
type ImpactDepthGroup struct {
	Depth int    `json:"depth"`
	Nodes []Node `json:"nodes"`
}

// ImpactAnalysisResult contains all nodes, edges, and tables affected by a field change.
type ImpactAnalysisResult struct {
	Origin         Node               `json:"origin"`
	Direction      string             `json:"direction"`
	MaxDepth       int                `json:"max_depth"`
	ImpactedTables []string           `json:"impacted_tables"`
	Nodes          []Node             `json:"nodes"`
	Relations      []Relation         `json:"relations"`
	ByDepth        []ImpactDepthGroup `json:"by_depth"`
}

// DeleteRelationsRequest supports deleting relationships by ID list or relation descriptors.
type DeleteRelationsRequest struct {
	Ids       []int64     `json:"ids"`
	Relations []*Relation `json:"relations"`
}

// GraphSnapshot represents an exportable and re-importable normalized graph snapshot.
type GraphSnapshot struct {
	Version    string     `json:"version"`
	ExportedAt string     `json:"exported_at"`
	Mode       string     `json:"mode,omitempty"`
	Nodes      []Node     `json:"nodes"`
	Relations  []Relation `json:"relations"`
}

// ClearGraphResult reports how many nodes and relationships were deleted when clearing the graph.
type ClearGraphResult struct {
	DeletedNodes     int `json:"deleted_nodes"`
	DeletedRelations int `json:"deleted_relations"`
}

// ImportGraphResult summarizes node and relation merges produced by an import operation.
type ImportGraphResult struct {
	ImportedNodes     int        `json:"imported_nodes"`
	ImportedRelations int        `json:"imported_relations"`
	SkippedRelations  int        `json:"skipped_relations"`
	Nodes             []Node     `json:"nodes"`
	Relations         []Relation `json:"relations"`
}
