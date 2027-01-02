package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"songKey/dao"
	"songKey/domain"
	"songKey/myUtils"
	"songKey/services"
	"sort"
	"strings"
)

func boolPtr(b bool) *bool { return &b }

func (s *Server) listTools() []Tool {
	return []Tool{
		{
			Name:        "songkey_get_graph",
			Description: "Inspect the current column-level foreign-key graph. Use summary_only=true for a compact token-efficient list of tables, columns, degrees, and cross-table links, or label='<table>' to filter one table.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"label":        map[string]any{"type": "string", "description": "Optional table name filter."},
					"summary_only": map[string]any{"type": "boolean", "description": "When true, return compact table->columns and cross-table edges summary instead of raw payloads."},
				},
			},
			Annotations: &ToolAnnotations{Title: "Get Graph Schema", ReadOnlyHint: boolPtr(true)},
		},
		{
			Name:        "songkey_query_path",
			Description: "Find shortest degree-validated join paths between start_fields/start_node and end_fields/end_node, enforcing composite in-degree (degree >= 2) constraints, and generate SQL JOIN statements.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"start_fields": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Starting columns as table.column (e.g. [\"users.id\"] or [\"users.id\",\"roles.id\"])."},
					"end_fields":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Target columns as table.column (e.g. [\"categories.name\"])."},
					"start_node":   map[string]any{"type": "array", "items": map[string]any{"type": "integer"}, "description": "Optional numeric start node IDs."},
					"end_node":     map[string]any{"type": "array", "items": map[string]any{"type": "integer"}, "description": "Optional numeric end node IDs."},
					"min":          map[string]any{"type": "integer", "description": "Minimum hop count (default 1)."},
					"max":          map[string]any{"type": "integer", "description": "Maximum hop count (default 6, max 15)."},
					"is_direct":    map[string]any{"type": "boolean", "description": "Restrict to 1-hop direct connections when true."},
					"join_type":    map[string]any{"type": "string", "enum": []string{"LEFT", "INNER"}, "description": "SQL JOIN clause type (default LEFT)."},
					"dialect":      map[string]any{"type": "string", "enum": []string{"mysql", "postgres", "ansi"}, "description": "SQL identifier & placeholder dialect (default mysql)."},
					"limit":        map[string]any{"type": "integer", "description": "Max candidate paths returned before degree filtering (default 200, max 1000)."},
				},
			},
			Annotations: &ToolAnnotations{Title: "Query Paths & SQL", ReadOnlyHint: boolPtr(true)},
		},
		{
			Name:        "songkey_generate_sql",
			Description: "Synthesize a multi-dialect (mysql, postgres, ansi) SELECT/JOIN query from start_fields/end_fields (or explicit nodes and relations).",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"start_fields": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"end_fields":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"start_node":   map[string]any{"type": "array", "items": map[string]any{"type": "integer"}},
					"end_node":     map[string]any{"type": "array", "items": map[string]any{"type": "integer"}},
					"min":          map[string]any{"type": "integer"},
					"max":          map[string]any{"type": "integer"},
					"is_direct":    map[string]any{"type": "boolean"},
					"join_type":    map[string]any{"type": "string", "enum": []string{"LEFT", "INNER"}},
					"dialect":      map[string]any{"type": "string", "enum": []string{"mysql", "postgres", "ansi"}},
					"limit":        map[string]any{"type": "integer", "description": "Max candidate paths before degree filtering (default 200, max 1000)."},
					"nodes":        map[string]any{"type": "array", "items": map[string]any{"type": "object"}},
					"relations":    map[string]any{"type": "array", "items": map[string]any{"type": "object"}},
				},
			},
			Annotations: &ToolAnnotations{Title: "Generate SQL JOIN", ReadOnlyHint: boolPtr(true)},
		},
		{
			Name:        "songkey_impact_analysis",
			Description: "Trace downstream dependents, upstream sources, or both around a column (table.column or node_id) up to max_depth hops to assess schema change impact.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"field":              map[string]any{"type": "string", "description": "Origin column formatted as table.column."},
					"node_id":            map[string]any{"type": "integer", "description": "Optional origin numeric node ID."},
					"direction":          map[string]any{"type": "string", "enum": []string{"downstream", "upstream", "both"}, "description": "Traversal direction (default downstream)."},
					"max_depth":          map[string]any{"type": "integer", "description": "Max hop depth 1..10 (default 3)."},
					"include_same_table": map[string]any{"type": "boolean", "description": "Whether to traverse intra-table SAME_TABLE links (default true)."},
				},
			},
			Annotations: &ToolAnnotations{Title: "Analyze Column Impact", ReadOnlyHint: boolPtr(true)},
		},
		{
			Name:        "songkey_import_ddl",
			Description: "Offline parse SQL DDL (CREATE TABLE, inline REFERENCES, ALTER TABLE ADD FOREIGN KEY, MySQL or PostgreSQL style) and idempotently import nodes, composite-PK degrees, and edges into the graph.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"ddl"},
				"properties": map[string]any{
					"ddl":                 map[string]any{"type": "string", "description": "SQL DDL text containing CREATE TABLE and/or ALTER TABLE statements."},
					"import_foreign_keys": map[string]any{"type": "boolean", "description": "Import declared foreign keys (default true)."},
					"link_table_fields":   map[string]any{"type": "boolean", "description": "Create intra-table SAME_TABLE links (default true)."},
					"infer_relations":     map[string]any{"type": "boolean", "description": "Heuristically infer INFERRED_FK edges from *_id naming conventions (default false)."},
					"clear_existing":      map[string]any{"type": "boolean", "description": "Clear existing graph nodes and relations after DDL parses cleanly, before importing (default false)."},
				},
			},
			Annotations: &ToolAnnotations{Title: "Import SQL DDL", DestructiveHint: boolPtr(false), IdempotentHint: boolPtr(true)},
		},
		{
			Name:        "songkey_sync_rds",
			Description: "Synchronize connected MySQL/RDS tables, columns, primary/composite keys, and foreign keys into the graph store.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"database":            map[string]any{"type": "string", "description": "Optional database name to switch to before syncing."},
					"tables":              map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Subset of tables to sync; empty syncs all tables."},
					"import_foreign_keys": map[string]any{"type": "boolean"},
					"link_table_fields":   map[string]any{"type": "boolean"},
					"infer_relations":     map[string]any{"type": "boolean"},
					"clear_existing":      map[string]any{"type": "boolean", "description": "Clear existing graph nodes and relations after fetching metadata, before syncing (default false)."},
				},
			},
			Annotations: &ToolAnnotations{Title: "Sync RDS Metadata", DestructiveHint: boolPtr(false), IdempotentHint: boolPtr(true)},
		},
		{
			Name:        "songkey_inspect_rds",
			Description: "List tables in the active RDS database (optionally switching database first) and inspect column metadata for specified tables.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"database": map[string]any{"type": "string", "description": "Optional database name to switch to."},
					"tables":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Optional table names whose column details should be returned."},
				},
			},
			Annotations: &ToolAnnotations{Title: "Inspect RDS Tables", ReadOnlyHint: boolPtr(true)},
		},
		{
			Name:        "songkey_manage_node",
			Description: "Create, match, update, or delete field nodes (columns) in the graph. Supports referencing nodes by numeric id or table.column field.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"action"},
				"properties": map[string]any{
					"action":     map[string]any{"type": "string", "enum": []string{"create", "match", "update", "delete"}},
					"id":         map[string]any{"type": "integer"},
					"field":      map[string]any{"type": "string", "description": "Optional table.column selector."},
					"label":      map[string]any{"type": "string", "description": "Table name (label)."},
					"name":       map[string]any{"type": "string", "description": "Column name."},
					"unique":     map[string]any{"type": "boolean"},
					"degree":             map[string]any{"type": "integer", "description": "Minimum incoming edges required to traverse through this field."},
					"properties":         map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}},
					"replace_properties": map[string]any{"type": "boolean", "description": "When action=update, replace all existing custom properties instead of merging."},
				},
			},
			Annotations: &ToolAnnotations{Title: "Manage Graph Nodes"},
		},
		{
			Name:        "songkey_manage_relation",
			Description: "Create, match, update, or delete directed relationships (FK, INFERRED_FK, SAME_TABLE, etc.) between two field nodes, resolving from_field/to_field (table.column) automatically.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"action"},
				"properties": map[string]any{
					"action":            map[string]any{"type": "string", "enum": []string{"create", "match", "update", "delete"}},
					"id":                map[string]any{"type": "integer"},
					"ids":               map[string]any{"type": "array", "items": map[string]any{"type": "integer"}},
					"from_node_id":      map[string]any{"type": "integer"},
					"to_node_id":        map[string]any{"type": "integer"},
					"from_field":        map[string]any{"type": "string", "description": "Start field formatted as table.column."},
					"to_field":          map[string]any{"type": "string", "description": "End field formatted as table.column."},
					"type":              map[string]any{"type": "string", "description": "Relationship type (e.g. FK, INFERRED_FK, SAME_TABLE)."},
					"to_node_is_unique": map[string]any{"type": "boolean"},
					"bidirectional":      map[string]any{"type": "boolean", "description": "When action=create or action=delete, also create or delete the reverse directed edge."},
					"properties":         map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}},
					"replace_properties": map[string]any{"type": "boolean", "description": "When action=update, replace all existing custom properties instead of merging."},
				},
			},
			Annotations: &ToolAnnotations{Title: "Manage Graph Relations"},
		},
		{
			Name:        "songkey_graph_snapshot",
			Description: "Export the full graph as a portable GraphSnapshot JSON document, idempotently import (merge/replace) a GraphSnapshot, or clear the entire graph.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"action"},
				"properties": map[string]any{
					"action":   map[string]any{"type": "string", "enum": []string{"export", "import", "clear"}},
					"mode":     map[string]any{"type": "string", "enum": []string{"merge", "replace"}, "description": "Import mode when action=import (default merge; replace clears existing graph first)."},
					"snapshot": map[string]any{"type": "object", "description": "GraphSnapshot payload required when action=import."},
				},
			},
			Annotations: &ToolAnnotations{Title: "Export / Import / Clear Graph", IdempotentHint: boolPtr(true)},
		},
	}
}

func (s *Server) callTool(ctx context.Context, name string, rawArgs json.RawMessage) (*CallToolResult, *JSONRPCError) {
	trimmedArgs := bytes.TrimSpace(rawArgs)
	if len(trimmedArgs) == 0 || bytes.Equal(trimmedArgs, []byte("null")) {
		rawArgs = json.RawMessage("{}")
		trimmedArgs = rawArgs
	}
	if trimmedArgs[0] != '{' {
		return nil, &JSONRPCError{Code: CodeInvalidParams, Message: "tool arguments must be a JSON object"}
	}

	switch name {
	case "songkey_get_graph":
		var args struct {
			Label       string `json:"label"`
			SummaryOnly bool   `json:"summary_only"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return nil, &JSONRPCError{Code: CodeInvalidParams, Message: "invalid arguments: " + err.Error()}
		}
		res, err := services.GetGraphFilteredWithStore(ctx, s.Graph, args.Label)
		if err != nil {
			return toolError(err.Error()), nil
		}
		if args.SummaryOnly {
			return toolJSON(buildGraphSummary(res))
		}
		return toolJSON(res)

	case "songkey_query_path":
		query := domain.NewRelationQuery()
		if err := json.Unmarshal(rawArgs, query); err != nil {
			return nil, &JSONRPCError{Code: CodeInvalidParams, Message: "invalid arguments: " + err.Error()}
		}
		res, err := services.QueryPathWithStore(ctx, s.Graph, query)
		if err != nil {
			return toolError(err.Error()), nil
		}
		return toolJSON(res)

	case "songkey_generate_sql":
		var req domain.GenerateSQLRequest
		if err := json.Unmarshal(rawArgs, &req); err != nil {
			return nil, &JSONRPCError{Code: CodeInvalidParams, Message: "invalid arguments: " + err.Error()}
		}
		res, err := services.GenerateSQLWithStore(ctx, s.Graph, &req)
		if err != nil {
			return toolError(err.Error()), nil
		}
		return toolJSON(res)

	case "songkey_impact_analysis":
		var req domain.ImpactAnalysisRequest
		if err := json.Unmarshal(rawArgs, &req); err != nil {
			return nil, &JSONRPCError{Code: CodeInvalidParams, Message: "invalid arguments: " + err.Error()}
		}
		res, err := services.AnalyzeImpactWithStore(ctx, s.Graph, &req)
		if err != nil {
			return toolError(err.Error()), nil
		}
		return toolJSON(res)

	case "songkey_import_ddl":
		var req domain.ImportDDLRequest
		if err := json.Unmarshal(rawArgs, &req); err != nil {
			return nil, &JSONRPCError{Code: CodeInvalidParams, Message: "invalid arguments: " + err.Error()}
		}
		res, err := services.ImportDDLWithStore(ctx, s.Graph, &req)
		if err != nil {
			return toolError(err.Error()), nil
		}
		return toolJSON(res)

	case "songkey_sync_rds":
		var args struct {
			Database          string   `json:"database"`
			Tables            []string `json:"tables"`
			ImportForeignKeys *bool    `json:"import_foreign_keys"`
			LinkTableFields   *bool    `json:"link_table_fields"`
			InferRelations    bool     `json:"infer_relations"`
			ClearExisting     bool     `json:"clear_existing"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return nil, &JSONRPCError{Code: CodeInvalidParams, Message: "invalid arguments: " + err.Error()}
		}
		if s.RDS == nil {
			return toolError("rds store is not initialized"), nil
		}
		if db := strings.TrimSpace(args.Database); db != "" {
			if err := s.RDS.ChangeDB(ctx, db); err != nil {
				return toolError(err.Error()), nil
			}
		}
		res, err := services.SyncRDSToGraphWithStore(ctx, s.RDS, s.Graph, &domain.SyncRDSRequest{
			Tables:            args.Tables,
			ImportForeignKeys: args.ImportForeignKeys,
			LinkTableFields:   args.LinkTableFields,
			InferRelations:    args.InferRelations,
			ClearExisting:     args.ClearExisting,
		})
		if err != nil {
			return toolError(err.Error()), nil
		}
		return toolJSON(res)

	case "songkey_inspect_rds":
		var args struct {
			Database string   `json:"database"`
			Tables   []string `json:"tables"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return nil, &JSONRPCError{Code: CodeInvalidParams, Message: "invalid arguments: " + err.Error()}
		}
		if s.RDS == nil {
			return toolError("rds store is not initialized"), nil
		}
		if db := strings.TrimSpace(args.Database); db != "" {
			if err := s.RDS.ChangeDB(ctx, db); err != nil {
				return toolError(err.Error()), nil
			}
		}
		tables, err := s.RDS.GetTables(ctx)
		if err != nil {
			return toolError(err.Error()), nil
		}
		out := map[string]any{
			"database": s.RDS.CurrentDB(),
			"tables":   tables,
		}
		if len(args.Tables) > 0 {
			fields, err := services.GetFieldMesWithStore(ctx, s.RDS, args.Tables)
			if err != nil {
				return toolError(err.Error()), nil
			}
			out["fields"] = fields
		}
		return toolJSON(out)

	case "songkey_manage_node":
		return s.handleManageNode(ctx, rawArgs)

	case "songkey_manage_relation":
		return s.handleManageRelation(ctx, rawArgs)

	case "songkey_graph_snapshot":
		var args struct {
			Action   string                `json:"action"`
			Mode     string                `json:"mode"`
			Snapshot *domain.GraphSnapshot `json:"snapshot"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return nil, &JSONRPCError{Code: CodeInvalidParams, Message: "invalid arguments: " + err.Error()}
		}
		switch strings.ToLower(strings.TrimSpace(args.Action)) {
		case "export":
			snap, err := services.ExportGraphWithStore(ctx, s.Graph)
			if err != nil {
				return toolError(err.Error()), nil
			}
			return toolJSON(snap)
		case "import":
			if args.Snapshot == nil {
				return toolError("snapshot is required when action=import"), nil
			}
			if strings.TrimSpace(args.Mode) != "" && strings.TrimSpace(args.Snapshot.Mode) == "" {
				args.Snapshot.Mode = strings.TrimSpace(args.Mode)
			}
			res, err := services.ImportGraphWithStore(ctx, s.Graph, args.Snapshot)
			if err != nil {
				return toolError(err.Error()), nil
			}
			return toolJSON(res)
		case "clear":
			res, err := services.ClearGraphWithStore(ctx, s.Graph)
			if err != nil {
				return toolError(err.Error()), nil
			}
			return toolJSON(res)
		default:
			return toolError("action must be export, import, or clear"), nil
		}

	default:
		return nil, &JSONRPCError{Code: CodeInvalidParams, Message: "unknown tool: " + name}
	}
}

func (s *Server) handleManageNode(ctx context.Context, rawArgs json.RawMessage) (*CallToolResult, *JSONRPCError) {
	var args struct {
		Action            string            `json:"action"`
		ID                *int64            `json:"id"`
		Field             string            `json:"field"`
		Label             string            `json:"label"`
		Name              string            `json:"name"`
		Unique            *bool             `json:"unique"`
		Degree            *int              `json:"degree"`
		Properties        map[string]string `json:"properties"`
		ReplaceProperties bool              `json:"replace_properties"`
	}
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return nil, &JSONRPCError{Code: CodeInvalidParams, Message: "invalid arguments: " + err.Error()}
	}

	explicitLabel := strings.TrimSpace(args.Label)
	explicitName := strings.TrimSpace(args.Name)
	var fieldTable, fieldCol string
	if strings.TrimSpace(args.Field) != "" {
		tbl, col, err := splitFieldIdent(args.Field)
		if err != nil {
			return toolError(err.Error()), nil
		}
		fieldTable = tbl
		fieldCol = col
	}
	label := explicitLabel
	if label == "" {
		label = fieldTable
	}
	colName := explicitName
	if colName == "" {
		colName = fieldCol
	}

	if args.ID != nil && *args.ID < 0 {
		return toolError(fmt.Sprintf("id must be >= 0 (got %d)", *args.ID)), nil
	}
	if args.Degree != nil && *args.Degree < 1 {
		return toolError(fmt.Sprintf("degree must be >= 1 (got %d)", *args.Degree)), nil
	}

	switch strings.ToLower(strings.TrimSpace(args.Action)) {
	case "create":
		props := copyStringMap(args.Properties)
		if colName != "" {
			props["name"] = colName
		}
		nd := &domain.Node{
			Id:         -1,
			Label:      label,
			Name:       colName,
			IsUnique:   args.Unique != nil && *args.Unique,
			Properties: props,
		}
		if args.Degree != nil {
			nd.Degree = *args.Degree
		}
		res, err := services.CreateNodeWithStore(ctx, s.Graph, nd)
		if err != nil {
			return toolError(err.Error()), nil
		}
		return toolJSON(res)

	case "match":
		nd := buildNodeFilter(args.ID, label, colName, args.Unique, args.Degree, args.Properties)
		res, err := services.MatchNodeWithStore(ctx, s.Graph, nd)
		if err != nil {
			return toolError(err.Error()), nil
		}
		return toolJSON(res)

	case "update":
		var existing domain.Node
		if args.ID != nil && *args.ID >= 0 {
			mRes, err := services.MatchNodeWithStore(ctx, s.Graph, &domain.Node{Id: *args.ID})
			if err != nil {
				return toolError(err.Error()), nil
			}
			if mRes == nil || len(mRes.Nodes) == 0 {
				return toolError(fmt.Sprintf("node id %d not found", *args.ID)), nil
			}
			existing = mRes.Nodes[0]
		} else if fieldTable != "" && fieldCol != "" {
			resolved, err := resolveSingleFieldNode(ctx, s.Graph, fieldTable, fieldCol)
			if err != nil {
				return toolError(err.Error()), nil
			}
			existing = resolved
		} else if label != "" && colName != "" {
			resolved, err := resolveSingleFieldNode(ctx, s.Graph, label, colName)
			if err != nil {
				return toolError(err.Error()), nil
			}
			existing = resolved
		} else {
			return toolError("update requires id >= 0 or field (table.column)"), nil
		}

		isUnique := existing.IsUnique
		if args.Unique != nil {
			isUnique = *args.Unique
		}
		targetLabel := explicitLabel
		if targetLabel == "" {
			targetLabel = existing.Label
		}
		targetName := explicitName
		if targetName == "" {
			targetName = strings.TrimSpace(args.Properties["name"])
		}
		if targetName == "" {
			targetName = existing.DisplayName()
		}
		props := copyStringMap(args.Properties)
		if targetName != "" {
			props["name"] = targetName
		}
		up := &domain.Node{
			Id:                existing.Id,
			Label:             targetLabel,
			Name:              targetName,
			IsUnique:          isUnique,
			Degree:            existing.EffectiveDegree(),
			Properties:        props,
			ReplaceProperties: args.ReplaceProperties,
		}
		if args.Degree != nil {
			up.Degree = *args.Degree
		}
		res, err := services.SetNodeWithStore(ctx, s.Graph, up)
		if err != nil {
			return toolError(err.Error()), nil
		}
		return toolJSON(res)

	case "delete":
		nd := buildNodeFilter(args.ID, label, colName, args.Unique, args.Degree, args.Properties)
		res, err := services.DeleteNodesWithStore(ctx, s.Graph, []*domain.Node{nd})
		if err != nil {
			return toolError(err.Error()), nil
		}
		return toolJSON(res)

	default:
		return toolError("action must be create, match, update, or delete"), nil
	}
}

func (s *Server) handleManageRelation(ctx context.Context, rawArgs json.RawMessage) (*CallToolResult, *JSONRPCError) {
	var args struct {
		Action            string            `json:"action"`
		ID                *int64            `json:"id"`
		IDs               []int64           `json:"ids"`
		FromNodeID        *int64            `json:"from_node_id"`
		ToNodeID          *int64            `json:"to_node_id"`
		FromField         string            `json:"from_field"`
		ToField           string            `json:"to_field"`
		Type              string            `json:"type"`
		ToNodeIsUnique    *bool             `json:"to_node_is_unique"`
		Bidirectional     bool              `json:"bidirectional"`
		Properties        map[string]string `json:"properties"`
		ReplaceProperties bool              `json:"replace_properties"`
	}
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return nil, &JSONRPCError{Code: CodeInvalidParams, Message: "invalid arguments: " + err.Error()}
	}

	if args.ID != nil && *args.ID < 0 {
		return toolError(fmt.Sprintf("id must be >= 0 (got %d)", *args.ID)), nil
	}
	if args.FromNodeID != nil && *args.FromNodeID < 0 {
		return toolError(fmt.Sprintf("from_node_id must be >= 0 (got %d)", *args.FromNodeID)), nil
	}
	if args.ToNodeID != nil && *args.ToNodeID < 0 {
		return toolError(fmt.Sprintf("to_node_id must be >= 0 (got %d)", *args.ToNodeID)), nil
	}
	for _, id := range args.IDs {
		if id < 0 {
			return toolError(fmt.Sprintf("ids entries must be >= 0 (got %d)", id)), nil
		}
	}

	switch strings.ToLower(strings.TrimSpace(args.Action)) {
	case "create":
		fromNode, err := s.resolveEndpointNode(ctx, args.FromNodeID, args.FromField, "from")
		if err != nil {
			return toolError(err.Error()), nil
		}
		toNode, err := s.resolveEndpointNode(ctx, args.ToNodeID, args.ToField, "to")
		if err != nil {
			return toolError(err.Error()), nil
		}
		relType := strings.TrimSpace(args.Type)
		if relType == "" {
			relType = "FK"
		}
		toUnique := toNode.IsUnique
		if args.ToNodeIsUnique != nil {
			toUnique = *args.ToNodeIsUnique
		}
		fwdRel := &domain.Relation{
			FromNode:   &domain.Node{Id: fromNode.Id},
			ToNode:     &domain.Node{Id: toNode.Id},
			Type:       relType,
			Properties: copyStringMap(args.Properties),
		}
		fwdRel.SetExplicitToUnique(toUnique)
		fwdRes, err := services.CreateRelationWithStore(ctx, s.Graph, fwdRel)
		if err != nil {
			return toolError(err.Error()), nil
		}
		if args.Bidirectional && fromNode.Id != toNode.Id {
			revRel := &domain.Relation{
				FromNode:   &domain.Node{Id: toNode.Id},
				ToNode:     &domain.Node{Id: fromNode.Id},
				Type:       relType,
				Properties: copyStringMap(args.Properties),
			}
			revRel.SetExplicitToUnique(fromNode.IsUnique)
			revRes, err := services.CreateRelationWithStore(ctx, s.Graph, revRel)
			if err != nil {
				return toolError(err.Error()), nil
			}
			combinedNodes := make([]domain.Node, 0, len(fwdRes.Nodes))
			seenNodes := make(map[int64]bool, len(fwdRes.Nodes))
			for _, n := range fwdRes.Nodes {
				if !seenNodes[n.Id] {
					seenNodes[n.Id] = true
					combinedNodes = append(combinedNodes, n)
				}
			}
			for _, n := range revRes.Nodes {
				if !seenNodes[n.Id] {
					seenNodes[n.Id] = true
					combinedNodes = append(combinedNodes, n)
				}
			}
			combinedRels := make([]domain.Relation, 0, len(fwdRes.Relations)+len(revRes.Relations))
			combinedRels = append(combinedRels, fwdRes.Relations...)
			combinedRels = append(combinedRels, revRes.Relations...)
			combined := &domain.Result{
				Nodes:     combinedNodes,
				Relations: combinedRels,
			}
			return toolJSON(combined)
		}
		return toolJSON(fwdRes)

	case "match":
		rel, err := buildRelationFilter(args.ID, args.FromNodeID, args.ToNodeID, args.FromField, args.ToField, args.Type, args.ToNodeIsUnique, args.Properties)
		if err != nil {
			return toolError(err.Error()), nil
		}
		res, err := services.MatchRelationWithStore(ctx, s.Graph, rel)
		if err != nil {
			return toolError(err.Error()), nil
		}
		return toolJSON(res)

	case "update":
		var existingRel domain.Relation
		if args.ID != nil {
			curRes, err := services.MatchRelationWithStore(ctx, s.Graph, &domain.Relation{Id: *args.ID})
			if err != nil {
				return toolError(err.Error()), nil
			}
			if curRes == nil || len(curRes.Relations) == 0 {
				return toolError(fmt.Sprintf("relation id %d not found", *args.ID)), nil
			}
			existingRel = curRes.Relations[0]
		} else {
			filter, err := buildRelationFilter(nil, args.FromNodeID, args.ToNodeID, args.FromField, args.ToField, args.Type, nil, nil)
			if err != nil {
				return toolError(err.Error()), nil
			}
			if !filter.HasSelector() {
				return toolError("update requires relation id >= 0 or from_field/to_field/type selector"), nil
			}
			curRes, err := services.MatchRelationWithStore(ctx, s.Graph, filter)
			if err != nil {
				return toolError(err.Error()), nil
			}
			if curRes == nil || len(curRes.Relations) == 0 {
				return toolError("matching relation not found"), nil
			}
			if len(curRes.Relations) > 1 {
				return toolError(fmt.Sprintf("selector matched multiple (%d) relations; pass numeric id", len(curRes.Relations))), nil
			}
			existingRel = curRes.Relations[0]
		}
		toUnique := existingRel.ToNodeIsUnique
		if args.ToNodeIsUnique != nil {
			toUnique = *args.ToNodeIsUnique
		}
		upRel := &domain.Relation{
			Id:                existingRel.Id,
			Properties:        copyStringMap(args.Properties),
			ReplaceProperties: args.ReplaceProperties,
		}
		upRel.SetExplicitToUnique(toUnique)
		res, err := services.SetRelationWithStore(ctx, s.Graph, upRel)
		if err != nil {
			return toolError(err.Error()), nil
		}
		return toolJSON(res)

	case "delete":
		req := &domain.DeleteRelationsRequest{
			Ids: append([]int64(nil), args.IDs...),
		}
		if args.ID != nil && *args.ID >= 0 {
			req.Ids = append(req.Ids, *args.ID)
		}
		filter, err := buildRelationFilter(nil, args.FromNodeID, args.ToNodeID, args.FromField, args.ToField, args.Type, args.ToNodeIsUnique, args.Properties)
		if err != nil {
			return toolError(err.Error()), nil
		}
		if filter.HasSelector() {
			req.Relations = []*domain.Relation{filter}
			hasFrom := (args.FromNodeID != nil && *args.FromNodeID >= 0) || strings.TrimSpace(args.FromField) != ""
			hasTo := (args.ToNodeID != nil && *args.ToNodeID >= 0) || strings.TrimSpace(args.ToField) != ""
			if args.Bidirectional && hasFrom && hasTo {
				revFilter, err := buildRelationFilter(nil, args.ToNodeID, args.FromNodeID, args.ToField, args.FromField, args.Type, args.ToNodeIsUnique, args.Properties)
				if err != nil {
					return toolError(err.Error()), nil
				}
				if revFilter.HasSelector() {
					req.Relations = append(req.Relations, revFilter)
				}
			}
		}
		res, err := services.DeleteRelationsWithStore(ctx, s.Graph, req)
		if err != nil {
			return toolError(err.Error()), nil
		}
		return toolJSON(res)

	default:
		return toolError("action must be create, match, update, or delete"), nil
	}
}

func (s *Server) resolveEndpointNode(ctx context.Context, idPtr *int64, field, side string) (domain.Node, error) {
	if idPtr != nil && *idPtr >= 0 {
		res, err := services.MatchNodeWithStore(ctx, s.Graph, &domain.Node{Id: *idPtr})
		if err != nil {
			return domain.Node{}, err
		}
		if res == nil || len(res.Nodes) == 0 {
			return domain.Node{}, fmt.Errorf("%s node id %d not found", side, *idPtr)
		}
		return res.Nodes[0], nil
	}
	if strings.TrimSpace(field) != "" {
		tbl, col, err := splitFieldIdent(field)
		if err != nil {
			return domain.Node{}, err
		}
		return resolveSingleFieldNode(ctx, s.Graph, tbl, col)
	}
	return domain.Node{}, fmt.Errorf("%s_node_id or %s_field (table.column) is required", side, side)
}

func resolveSingleFieldNode(ctx context.Context, store dao.GraphStore, table, col string) (domain.Node, error) {
	res, err := services.MatchNodeWithStore(ctx, store, &domain.Node{
		Id:         -1,
		Label:      table,
		Name:       col,
		Properties: map[string]string{"name": col},
	})
	if err != nil {
		return domain.Node{}, err
	}
	if res == nil || len(res.Nodes) == 0 {
		return domain.Node{}, fmt.Errorf("field node %s.%s not found", table, col)
	}
	if len(res.Nodes) > 1 {
		return domain.Node{}, fmt.Errorf("field node %s.%s matched multiple (%d) nodes; pass numeric id", table, col, len(res.Nodes))
	}
	return res.Nodes[0], nil
}

func buildNodeFilter(idPtr *int64, label, name string, uniquePtr *bool, degreePtr *int, props map[string]string) *domain.Node {
	nd := domain.NewNode()
	if idPtr != nil && *idPtr >= 0 {
		nd.Id = *idPtr
	}
	nd.Label = label
	nd.Name = name
	if uniquePtr != nil {
		nd.SetExplicitUnique(*uniquePtr)
	}
	if degreePtr != nil {
		nd.Degree = *degreePtr
	}
	nd.Properties = copyStringMap(props)
	if name != "" {
		nd.Properties["name"] = name
	}
	nd.Normalize()
	return nd
}

func buildRelationFilter(idPtr, fromIDPtr, toIDPtr *int64, fromField, toField, relType string, toUniquePtr *bool, props map[string]string) (*domain.Relation, error) {
	rel := domain.NewRelation()
	if idPtr != nil && *idPtr >= 0 {
		rel.Id = *idPtr
	}
	rel.Type = strings.TrimSpace(relType)
	if toUniquePtr != nil {
		rel.SetFilterToUnique(*toUniquePtr)
	}
	rel.Properties = copyStringMap(props)

	if fromIDPtr != nil && *fromIDPtr >= 0 {
		rel.FromNode = &domain.Node{Id: *fromIDPtr}
	} else if strings.TrimSpace(fromField) != "" {
		tbl, col, err := splitFieldIdent(fromField)
		if err != nil {
			return nil, err
		}
		rel.FromNode = &domain.Node{Id: -1, Label: tbl, Name: col, Properties: map[string]string{"name": col}}
	}

	if toIDPtr != nil && *toIDPtr >= 0 {
		rel.ToNode = &domain.Node{Id: *toIDPtr}
	} else if strings.TrimSpace(toField) != "" {
		tbl, col, err := splitFieldIdent(toField)
		if err != nil {
			return nil, err
		}
		rel.ToNode = &domain.Node{Id: -1, Label: tbl, Name: col, Properties: map[string]string{"name": col}}
	}
	return rel, nil
}

func splitFieldIdent(raw string) (string, string, error) {
	trimmed := strings.TrimSpace(raw)
	parts := strings.Split(trimmed, ".")
	if len(parts) != 2 {
		return "", "", fmt.Errorf("invalid field selector %q: expected format \"table.field\"", raw)
	}
	table := strings.TrimSpace(parts[0])
	field := strings.TrimSpace(parts[1])
	if err := myUtils.ValidateIdentifier(table); err != nil {
		return "", "", err
	}
	if err := myUtils.ValidateIdentifier(field); err != nil {
		return "", "", err
	}
	return table, field, nil
}

func copyStringMap(src map[string]string) map[string]string {
	out := make(map[string]string, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

func buildGraphSummary(res *domain.Result) map[string]any {
	type colSummary struct {
		ID      int64  `json:"id"`
		Name    string `json:"name"`
		Type    string `json:"type,omitempty"`
		Unique  bool   `json:"unique"`
		Degree  int    `json:"degree"`
		Comment string `json:"comment,omitempty"`
	}
	type edgeSummary struct {
		ID              int64  `json:"id"`
		From            string `json:"from"`
		To              string `json:"to"`
		Type            string `json:"type"`
		ToNodeIsUnique  bool   `json:"to_node_is_unique"`
		Constraint      string `json:"constraint,omitempty"`
	}

	tables := make(map[string][]colSummary)
	nodeNameByID := make(map[int64]string)
	if res != nil {
		for _, n := range res.Nodes {
			n.Normalize()
			lbl := n.Label
			if lbl == "" {
				lbl = "default"
			}
			col := n.DisplayName()
			if col == "" {
				col = fmt.Sprintf("node_%d", n.Id)
			}
			nodeNameByID[n.Id] = lbl + "." + col
			tables[lbl] = append(tables[lbl], colSummary{
				ID:      n.Id,
				Name:    col,
				Type:    n.Properties["type"],
				Unique:  n.IsUnique,
				Degree:  n.EffectiveDegree(),
				Comment: n.Properties["comment"],
			})
		}
	}
	for tbl := range tables {
		list := tables[tbl]
		sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
		tables[tbl] = list
	}

	crossEdges := make([]edgeSummary, 0)
	nodeCount, relCount := 0, 0
	if res != nil {
		nodeCount = len(res.Nodes)
		relCount = len(res.Relations)
		for _, r := range res.Relations {
			if r.Type == "SAME_TABLE" {
				continue
			}
			fromName := formatEndpointSummary(r.FromNode, nodeNameByID)
			toName := formatEndpointSummary(r.ToNode, nodeNameByID)
			crossEdges = append(crossEdges, edgeSummary{
				ID:             r.Id,
				From:           fromName,
				To:             toName,
				Type:           r.Type,
				ToNodeIsUnique: r.ToNodeIsUnique,
				Constraint:     r.Properties["constraint"],
			})
		}
		sort.Slice(crossEdges, func(i, j int) bool { return crossEdges[i].ID < crossEdges[j].ID })
	}

	return map[string]any{
		"table_count":           len(tables),
		"node_count":            nodeCount,
		"relation_count":        relCount,
		"tables":                tables,
		"cross_table_relations": crossEdges,
	}
}

func formatEndpointSummary(nd *domain.Node, nodeNameByID map[int64]string) string {
	if nd == nil {
		return ""
	}
	if name := nodeNameByID[nd.Id]; name != "" {
		return name
	}
	col := strings.TrimSpace(nd.DisplayName())
	if col == "" && nd.Properties != nil {
		col = strings.TrimSpace(nd.Properties["name"])
	}
	lbl := strings.TrimSpace(nd.Label)
	if lbl != "" && col != "" {
		return lbl + "." + col
	}
	if lbl != "" {
		return fmt.Sprintf("%s.#%d", lbl, nd.Id)
	}
	if col != "" {
		return col
	}
	return fmt.Sprintf("#%d", nd.Id)
}

func toolJSON(v any) (*CallToolResult, *JSONRPCError) {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return nil, &JSONRPCError{Code: CodeInternalError, Message: "failed to serialize tool result: " + err.Error()}
	}
	return &CallToolResult{
		Content: []TextContent{{Type: "text", Text: string(b)}},
	}, nil
}

func toolError(msg string) *CallToolResult {
	return &CallToolResult{
		Content: []TextContent{{Type: "text", Text: msg}},
		IsError: true,
	}
}
