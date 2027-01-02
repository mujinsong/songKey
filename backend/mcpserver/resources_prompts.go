package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"songKey/myUtils"
	"songKey/services"
	"strconv"
	"strings"
	"time"
)

const (
	ResourceGraphSummary  = "songkey://graph/summary"
	ResourceGraphSnapshot = "songkey://graph/snapshot"
	ResourceHealth        = "songkey://health"
	ResourceTablePrefix   = "songkey://graph/table/"
	ResourceTableTemplate = "songkey://graph/table/{label}"
)

func (s *Server) listResourceTemplates() []ResourceTemplate {
	return []ResourceTemplate{
		{
			URITemplate: ResourceTableTemplate,
			Name:        "Table Subgraph Schema",
			Description: "Columns (unique, degree, type, comment) and foreign-key relations for a single table label.",
			MimeType:    "application/json",
		},
	}
}

func (s *Server) listResources() []Resource {
	return []Resource{
		{
			URI:         ResourceGraphSummary,
			Name:        "Graph Schema Summary",
			Description: "Compact summary of all tables, columns (unique/degree/type), and cross-table foreign keys currently loaded in songKey.",
			MimeType:    "application/json",
		},
		{
			URI:         ResourceGraphSnapshot,
			Name:        "Full Graph Snapshot",
			Description: "Portable GraphSnapshot JSON containing every node and relationship in the graph store.",
			MimeType:    "application/json",
		},
		{
			URI:         ResourceHealth,
			Name:        "Server Health Status",
			Description: "Current storage mode, graph connectivity, RDS status, active database, and server uptime.",
			MimeType:    "application/json",
		},
	}
}

func (s *Server) readResource(ctx context.Context, uri string) ([]ResourceContents, *JSONRPCError) {
	switch uri {
	case ResourceGraphSummary:
		res, err := services.GetGraphFilteredWithStore(ctx, s.Graph, "")
		if err != nil {
			return nil, &JSONRPCError{Code: CodeInternalError, Message: err.Error()}
		}
		b, err := json.MarshalIndent(buildGraphSummary(res), "", "  ")
		if err != nil {
			return nil, &JSONRPCError{Code: CodeInternalError, Message: err.Error()}
		}
		return []ResourceContents{{URI: uri, MimeType: "application/json", Text: string(b)}}, nil

	case ResourceGraphSnapshot:
		snap, err := services.ExportGraphWithStore(ctx, s.Graph)
		if err != nil {
			return nil, &JSONRPCError{Code: CodeInternalError, Message: err.Error()}
		}
		b, err := json.MarshalIndent(snap, "", "  ")
		if err != nil {
			return nil, &JSONRPCError{Code: CodeInternalError, Message: err.Error()}
		}
		return []ResourceContents{{URI: uri, MimeType: "application/json", Text: string(b)}}, nil

	case ResourceHealth:
		graphOK := false
		rdsOK := false
		var graphErr, rdsErr, currentDB string
		if s.Graph != nil {
			if err := s.Graph.Ping(ctx); err != nil {
				graphErr = err.Error()
			} else {
				graphOK = true
			}
		} else {
			graphErr = "graph store not configured"
		}
		if s.RDS != nil {
			currentDB = s.RDS.CurrentDB()
			if err := s.RDS.Ping(ctx); err != nil {
				rdsErr = err.Error()
			} else {
				rdsOK = true
			}
		} else if !s.RDSOptional {
			rdsErr = "rds store not configured"
		}
		status := "degraded"
		if graphOK && (rdsOK || (s.RDS == nil && s.RDSOptional)) {
			status = "healthy"
		}
		payload := map[string]any{
			"status":         status,
			"mode":           s.StorageMode,
			"graph_ok":       graphOK,
			"rds_ok":         rdsOK,
			"rds_db":         currentDB,
			"uptime_seconds": int64(time.Since(s.StartedAt).Seconds()),
		}
		if s.RDSOptional {
			payload["rds_optional"] = true
		}
		if graphErr != "" {
			payload["graph_error"] = graphErr
		}
		if rdsErr != "" {
			payload["rds_error"] = rdsErr
		}
		b, err := json.MarshalIndent(payload, "", "  ")
		if err != nil {
			return nil, &JSONRPCError{Code: CodeInternalError, Message: err.Error()}
		}
		return []ResourceContents{{URI: uri, MimeType: "application/json", Text: string(b)}}, nil

	default:
		if strings.HasPrefix(uri, ResourceTablePrefix) {
			label := strings.TrimSpace(strings.TrimPrefix(uri, ResourceTablePrefix))
			if label == "" || myUtils.ValidateIdentifier(label) != nil {
				return nil, &JSONRPCError{Code: CodeInvalidParams, Message: fmt.Sprintf("invalid table label in resource URI %q", uri)}
			}
			res, err := services.GetGraphFilteredWithStore(ctx, s.Graph, label)
			if err != nil {
				return nil, &JSONRPCError{Code: CodeInternalError, Message: err.Error()}
			}
			if res == nil || len(res.Nodes) == 0 {
				return nil, &JSONRPCError{Code: CodeResourceNotFound, Message: "table resource not found: " + label}
			}
			b, err := json.MarshalIndent(buildGraphSummary(res), "", "  ")
			if err != nil {
				return nil, &JSONRPCError{Code: CodeInternalError, Message: err.Error()}
			}
			return []ResourceContents{{URI: uri, MimeType: "application/json", Text: string(b)}}, nil
		}
		return nil, &JSONRPCError{Code: CodeResourceNotFound, Message: "resource not found: " + uri}
	}
}

func (s *Server) listPrompts() []Prompt {
	return []Prompt{
		{
			Name:        "join_tables_sql",
			Description: "Guide an agent to inspect the graph, enforce composite key degree constraints, and produce an executable multi-table SQL JOIN.",
			Arguments: []PromptArgument{
				{Name: "start_fields", Description: "Comma-separated start columns (table.column).", Required: true},
				{Name: "end_fields", Description: "Comma-separated target columns (table.column).", Required: true},
				{Name: "dialect", Description: "Target SQL dialect: mysql, postgres, or ansi."},
				{Name: "join_type", Description: "JOIN keyword: LEFT or INNER."},
			},
		},
		{
			Name:        "analyze_column_change",
			Description: "Assess upstream sources and downstream dependents before altering or dropping a column.",
			Arguments: []PromptArgument{
				{Name: "field", Description: "Target column formatted as table.column.", Required: true},
				{Name: "direction", Description: "Impact direction: downstream, upstream, or both."},
				{Name: "max_depth", Description: "Hop limit 1..10 (default 4)."},
			},
		},
		{
			Name:        "model_schema_from_ddl",
			Description: "Ingest SQL CREATE TABLE / ALTER TABLE DDL into the songKey graph and summarize discovered foreign keys.",
			Arguments: []PromptArgument{
				{Name: "ddl", Description: "Raw SQL DDL string to parse and import.", Required: true},
				{Name: "infer_relations", Description: "Set 'true' to infer logical *_id foreign keys."},
				{Name: "clear_existing", Description: "Set 'true' to clear existing graph nodes and relations before importing."},
			},
		},
	}
}

func parseCSVNonEmpty(csv string) ([]string, string) {
	parts := strings.Split(csv, ",")
	items := make([]string, 0, len(parts))
	seen := make(map[string]bool, len(parts))
	for _, p := range parts {
		if s := strings.TrimSpace(p); s != "" && !seen[s] {
			seen[s] = true
			items = append(items, s)
		}
	}
	b, err := json.Marshal(items)
	if err != nil {
		return items, "[]"
	}
	return items, string(b)
}

func (s *Server) getPrompt(name string, args map[string]string) (*GetPromptResult, *JSONRPCError) {
	switch name {
	case "join_tables_sql":
		starts := strings.TrimSpace(args["start_fields"])
		ends := strings.TrimSpace(args["end_fields"])
		startItems, startsJSON := parseCSVNonEmpty(starts)
		endItems, endsJSON := parseCSVNonEmpty(ends)
		if len(startItems) == 0 || len(endItems) == 0 {
			return nil, &JSONRPCError{Code: CodeInvalidParams, Message: "start_fields and end_fields are required"}
		}
		for _, item := range startItems {
			if _, _, err := splitFieldIdent(item); err != nil {
				return nil, &JSONRPCError{Code: CodeInvalidParams, Message: err.Error()}
			}
		}
		for _, item := range endItems {
			if _, _, err := splitFieldIdent(item); err != nil {
				return nil, &JSONRPCError{Code: CodeInvalidParams, Message: err.Error()}
			}
		}
		dialect := strings.TrimSpace(args["dialect"])
		if dialect == "" {
			dialect = "mysql"
		} else {
			switch strings.ToLower(dialect) {
			case "mysql", "postgres", "postgresql", "pg", "ansi", "standard":
			default:
				return nil, &JSONRPCError{Code: CodeInvalidParams, Message: fmt.Sprintf("invalid dialect %q: must be mysql, postgres, or ansi", dialect)}
			}
		}
		joinType := strings.TrimSpace(args["join_type"])
		if joinType == "" {
			joinType = "LEFT"
		} else {
			switch strings.ToUpper(joinType) {
			case "LEFT", "LEFT JOIN", "INNER", "INNER JOIN":
			default:
				return nil, &JSONRPCError{Code: CodeInvalidParams, Message: fmt.Sprintf("invalid join_type %q: must be LEFT or INNER", joinType)}
			}
		}
		msg := fmt.Sprintf(
			"Find a validated JOIN path in songKey from %s to %s (dialect=%s, join_type=%s):\n"+
				"1. Call songkey_get_graph with summary_only=true if unsure about exact table.column names.\n"+
				"2. Call songkey_query_path with start_fields=%s, end_fields=%s, dialect=%q, join_type=%q.\n"+
				"3. If paths is empty due to a composite-key degree > 1 node, inspect the missing required columns via songkey_get_graph and re-run with all composite key columns in start_fields.\n"+
				"4. Present the synthesized SQL and join derivation steps clearly.",
			startsJSON, endsJSON, dialect, joinType, startsJSON, endsJSON, dialect, joinType,
		)
		return &GetPromptResult{
			Description: "Generate degree-validated SQL JOIN across schema tables",
			Messages: []PromptMessage{
				{Role: "user", Content: TextContent{Type: "text", Text: msg}},
			},
		}, nil

	case "analyze_column_change":
		field := strings.TrimSpace(args["field"])
		if field == "" {
			return nil, &JSONRPCError{Code: CodeInvalidParams, Message: "field is required"}
		}
		if _, _, err := splitFieldIdent(field); err != nil {
			return nil, &JSONRPCError{Code: CodeInvalidParams, Message: err.Error()}
		}
		direction := strings.TrimSpace(args["direction"])
		if direction == "" {
			direction = "both"
		} else {
			switch strings.ToLower(direction) {
			case "downstream", "upstream", "both":
				direction = strings.ToLower(direction)
			default:
				return nil, &JSONRPCError{Code: CodeInvalidParams, Message: fmt.Sprintf("invalid direction %q: must be downstream, upstream, or both", direction)}
			}
		}
		maxDepth := strings.TrimSpace(args["max_depth"])
		if maxDepth == "" {
			maxDepth = "4"
		} else {
			d, err := strconv.Atoi(maxDepth)
			if err != nil || d < 1 || d > 10 {
				return nil, &JSONRPCError{Code: CodeInvalidParams, Message: "max_depth must be an integer between 1 and 10"}
			}
			maxDepth = strconv.Itoa(d)
		}
		msg := fmt.Sprintf(
			"Analyze the impact of changing column %q in songKey:\n"+
				"1. Call songkey_impact_analysis with field=%q, direction=%q, max_depth=%s.\n"+
				"2. Summarize impacted_tables, hop-by-hop affected columns (by_depth), and foreign-key constraints that may need updating or migration.",
			field, field, direction, maxDepth,
		)
		return &GetPromptResult{
			Description: "Analyze column change impact using songKey",
			Messages: []PromptMessage{
				{Role: "user", Content: TextContent{Type: "text", Text: msg}},
			},
		}, nil

	case "model_schema_from_ddl":
		ddl := strings.TrimSpace(args["ddl"])
		if ddl == "" {
			return nil, &JSONRPCError{Code: CodeInvalidParams, Message: "ddl is required"}
		}
		infer := strings.EqualFold(strings.TrimSpace(args["infer_relations"]), "true")
		clearExisting := strings.EqualFold(strings.TrimSpace(args["clear_existing"]), "true")
		msg := fmt.Sprintf(
			"Import this SQL DDL into songKey (infer_relations=%v, clear_existing=%v) and summarize the resulting graph:\n"+
				"1. Call songkey_import_ddl with the DDL below, infer_relations=%v, and clear_existing=%v.\n"+
				"2. Call songkey_get_graph with summary_only=true to verify tables, composite-PK degree >= 2 fields, and cross-table relations.\n\n```sql\n%s\n```",
			infer, clearExisting, infer, clearExisting, ddl,
		)
		return &GetPromptResult{
			Description: "Model SQL DDL into songKey graph",
			Messages: []PromptMessage{
				{Role: "user", Content: TextContent{Type: "text", Text: msg}},
			},
		}, nil

	default:
		return nil, &JSONRPCError{Code: CodeInvalidParams, Message: "unknown prompt: " + name}
	}
}
