package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"songKey/dao/memory"
	"songKey/domain"
	"strings"
	"testing"
	"time"
)

func callRPCPayload(t *testing.T, srv *Server, payload string) (JSONRPCResponse, bool, int) {
	t.Helper()
	raw, hasResp, code := srv.HandleHTTPPayload(context.Background(), []byte(payload))
	if !hasResp {
		return JSONRPCResponse{}, false, code
	}
	var resp JSONRPCResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("unmarshal response %s: %v", string(raw), err)
	}
	return resp, true, code
}

func TestMCPProtocolInitializePingBatchAndErrors(t *testing.T) {
	mem := memory.NewMemoryStore()
	srv := NewServer(mem, mem, "memory")

	// 1. Initialize
	initResp, hasResp, _ := callRPCPayload(t, srv, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","clientInfo":{"name":"test","version":"1.0"}}}`)
	if !hasResp || initResp.Error != nil {
		t.Fatalf("initialize failed: %+v", initResp.Error)
	}
	var initResult map[string]any
	_ = json.Unmarshal(initResp.Result, &initResult)
	if initResult["protocolVersion"] != "2025-03-26" {
		t.Fatalf("expected protocolVersion 2025-03-26, got %v", initResult["protocolVersion"])
	}

	// 2. Notification produces no response
	_, hasNotifResp, _ := srv.HandleHTTPPayload(context.Background(), []byte(`{"jsonrpc":"2.0","method":"notifications/initialized"}`))
	if hasNotifResp {
		t.Fatalf("expected no response for notification")
	}

	// 3. Ping must include non-omitted empty object result:{}
	rawPing, hasPing, _ := srv.HandleHTTPPayload(context.Background(), []byte(`{"jsonrpc":"2.0","id":2,"method":"ping"}`))
	if !hasPing || !strings.Contains(string(rawPing), `"result":{}`) {
		t.Fatalf("expected ping result:{}, got %s", string(rawPing))
	}

	// 4. Unknown method
	errMethodResp, _, code := callRPCPayload(t, srv, `{"jsonrpc":"2.0","id":3,"method":"does/not/exist"}`)
	if code != CodeMethodNotFound || errMethodResp.Error == nil || errMethodResp.Error.Code != CodeMethodNotFound {
		t.Fatalf("expected -32601, got code=%d resp=%+v", code, errMethodResp)
	}

	// 5. Malformed JSON & empty batch
	badResp, _, parseCode := callRPCPayload(t, srv, `{broken`)
	if parseCode != CodeParseError || badResp.Error == nil || badResp.Error.Code != CodeParseError {
		t.Fatalf("expected -32700 parse error, got code=%d resp=%+v", parseCode, badResp)
	}
	emptyBatchResp, _, batchCode := callRPCPayload(t, srv, `[]`)
	if batchCode != CodeInvalidRequest || emptyBatchResp.Error == nil || emptyBatchResp.Error.Code != CodeInvalidRequest {
		t.Fatalf("expected -32600 invalid request on empty batch, got code=%d resp=%+v", batchCode, emptyBatchResp)
	}

	// 6. Notification-only batch -> no response; mixed batch -> 1 response
	_, notifBatchResp, _ := srv.HandleHTTPPayload(context.Background(), []byte(`[{"jsonrpc":"2.0","method":"notifications/initialized"}]`))
	if notifBatchResp {
		t.Fatalf("expected no response on notification-only batch")
	}
	mixedRaw, hasMixed, _ := srv.HandleHTTPPayload(context.Background(), []byte(`[
		{"jsonrpc":"2.0","method":"notifications/initialized"},
		{"jsonrpc":"2.0","id":"b1","method":"ping"}
	]`))
	if !hasMixed {
		t.Fatalf("expected response for mixed batch")
	}
	var batchOut []JSONRPCResponse
	if err := json.Unmarshal(mixedRaw, &batchOut); err != nil || len(batchOut) != 1 {
		t.Fatalf("expected 1 batch response, got %s (err=%v)", string(mixedRaw), err)
	}
}

func TestMCPAllTenToolsResourcesAndPrompts(t *testing.T) {
	mem := memory.NewMemoryStore()
	srv := NewServer(mem, mem, "memory")

	// List tools
	listResp, _, _ := callRPCPayload(t, srv, `{"jsonrpc":"2.0","id":10,"method":"tools/list"}`)
	var listRes struct {
		Tools []Tool `json:"tools"`
	}
	_ = json.Unmarshal(listResp.Result, &listRes)
	if len(listRes.Tools) != 10 {
		t.Fatalf("expected 10 MCP tools, got %d", len(listRes.Tools))
	}

	invokeTool := func(id int, name string, args any) CallToolResult {
		payload := map[string]any{
			"jsonrpc": "2.0",
			"id":      id,
			"method":  "tools/call",
			"params": map[string]any{
				"name":      name,
				"arguments": args,
			},
		}
		b, _ := json.Marshal(payload)
		resp, _, _ := callRPCPayload(t, srv, string(b))
		if resp.Error != nil {
			t.Fatalf("tool %s JSON-RPC error: %+v", name, resp.Error)
		}
		var tr CallToolResult
		if err := json.Unmarshal(resp.Result, &tr); err != nil {
			t.Fatalf("unmarshal tool %s result: %v", name, err)
		}
		return tr
	}

	// 1. songkey_get_graph summary_only & label
	summaryRes := invokeTool(11, "songkey_get_graph", map[string]any{"summary_only": true})
	if summaryRes.IsError || !strings.Contains(summaryRes.Content[0].Text, `"table_count": 7`) {
		t.Fatalf("unexpected songkey_get_graph summary: %+v", summaryRes)
	}

	// 2. songkey_query_path (postgres dialect + composite degree)
	qpRes := invokeTool(12, "songkey_query_path", map[string]any{
		"start_fields": []string{"users.id", "roles.id"},
		"end_fields":   []string{"user_roles.granted_at"},
		"max":          6,
		"dialect":      "postgres",
	})
	if qpRes.IsError || !strings.Contains(qpRes.Content[0].Text, `"user_roles"`) || !strings.Contains(qpRes.Content[0].Text, `$1`) {
		t.Fatalf("unexpected songkey_query_path output: %+v", qpRes)
	}

	// 3. songkey_generate_sql
	sqlRes := invokeTool(13, "songkey_generate_sql", map[string]any{
		"start_fields": []string{"users.id"},
		"end_fields":   []string{"orders.order_no"},
		"join_type":    "INNER",
		"dialect":      "ansi",
	})
	if sqlRes.IsError || !strings.Contains(sqlRes.Content[0].Text, "INNER JOIN") {
		t.Fatalf("unexpected songkey_generate_sql output: %+v", sqlRes)
	}

	// 4. songkey_impact_analysis
	impRes := invokeTool(14, "songkey_impact_analysis", map[string]any{
		"field":     "users.id",
		"direction": "both",
		"max_depth": 3,
	})
	if impRes.IsError || !strings.Contains(impRes.Content[0].Text, `"orders"`) {
		t.Fatalf("unexpected songkey_impact_analysis output: %+v", impRes)
	}

	// 5. songkey_manage_node (create, match, update without unique wiping existing, delete)
	crNode := invokeTool(15, "songkey_manage_node", map[string]any{
		"action": "create",
		"label":  "invoices",
		"name":   "code",
		"unique": true,
		"degree": 1,
	})
	if crNode.IsError {
		t.Fatalf("create node failed: %s", crNode.Content[0].Text)
	}
	upNode := invokeTool(16, "songkey_manage_node", map[string]any{
		"action":     "update",
		"field":      "invoices.code",
		"degree":     2,
		"properties": map[string]string{"note": "updated"},
	})
	if upNode.IsError || !strings.Contains(upNode.Content[0].Text, `"unique": true`) || !strings.Contains(upNode.Content[0].Text, `"degree": 2`) {
		t.Fatalf("expected update via field to preserve unique=true and update degree=2: %+v", upNode)
	}

	// 6. songkey_manage_relation (create with from_field/to_field + bidirectional, match, update, delete)
	crRel := invokeTool(17, "songkey_manage_relation", map[string]any{
		"action":        "create",
		"from_field":    "orders.id",
		"to_field":      "invoices.code",
		"type":          "FK",
		"bidirectional": true,
	})
	if crRel.IsError {
		t.Fatalf("create relation failed: %+v", crRel)
	}
	var crRelPayload domain.Result
	_ = json.Unmarshal([]byte(crRel.Content[0].Text), &crRelPayload)
	if len(crRelPayload.Relations) != 2 {
		t.Fatalf("expected 2 bidirectional relations, got %d", len(crRelPayload.Relations))
	}
	relID := crRelPayload.Relations[0].Id
	upRel := invokeTool(18, "songkey_manage_relation", map[string]any{
		"action":     "update",
		"id":         relID,
		"properties": map[string]string{"comment": "invoice-order link"},
	})
	if upRel.IsError || !strings.Contains(upRel.Content[0].Text, "invoice-order link") {
		t.Fatalf("update relation failed: %+v", upRel)
	}
	delRel := invokeTool(19, "songkey_manage_relation", map[string]any{
		"action": "delete",
		"ids":    []int64{relID, crRelPayload.Relations[1].Id},
	})
	if delRel.IsError {
		t.Fatalf("delete relation failed: %+v", delRel)
	}
	delNode := invokeTool(20, "songkey_manage_node", map[string]any{
		"action": "delete",
		"field":  "invoices.code",
	})
	if delNode.IsError {
		t.Fatalf("delete node failed: %+v", delNode)
	}

	// 7. songkey_inspect_rds & songkey_sync_rds
	rdsInfo := invokeTool(21, "songkey_inspect_rds", map[string]any{
		"database": "analytics_demo",
		"tables":   []string{"sessions"},
	})
	if rdsInfo.IsError || !strings.Contains(rdsInfo.Content[0].Text, `"ip_addr"`) {
		t.Fatalf("unexpected songkey_inspect_rds: %+v", rdsInfo)
	}
	syncRes := invokeTool(22, "songkey_sync_rds", map[string]any{
		"database":        "songkey_demo",
		"infer_relations": true,
	})
	if syncRes.IsError || !strings.Contains(syncRes.Content[0].Text, `"songkey_demo"`) {
		t.Fatalf("unexpected songkey_sync_rds: %+v", syncRes)
	}

	// 8. songkey_import_ddl & songkey_graph_snapshot on isolated store
	emptyMem := memory.NewEmptyMemoryStore()
	emptySrv := NewServer(emptyMem, emptyMem, "memory")
	ddlRaw, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      23,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "songkey_import_ddl",
			"arguments": map[string]any{
				"ddl": "CREATE TABLE orgs (id BIGINT PRIMARY KEY, title VARCHAR(64)); CREATE TABLE teams (id BIGINT PRIMARY KEY, org_id BIGINT REFERENCES orgs(id));",
			},
		},
	})
	ddlResp, _, _ := callRPCPayload(t, emptySrv, string(ddlRaw))
	var ddlTR CallToolResult
	_ = json.Unmarshal(ddlResp.Result, &ddlTR)
	if ddlTR.IsError || !strings.Contains(ddlTR.Content[0].Text, `"teams"`) {
		t.Fatalf("songkey_import_ddl failed: %+v", ddlTR)
	}

	// Tool validation error sets isError=true, while unknown tool returns JSON-RPC -32602
	errTool := invokeTool(24, "songkey_import_ddl", map[string]any{"ddl": "   "})
	if !errTool.IsError {
		t.Fatalf("expected isError=true for empty ddl")
	}
	unkToolResp, _, unkCode := callRPCPayload(t, srv, `{"jsonrpc":"2.0","id":25,"method":"tools/call","params":{"name":"unknown_tool"}}`)
	if unkCode != CodeInvalidParams || unkToolResp.Error == nil {
		t.Fatalf("expected -32602 for unknown tool, got %+v", unkToolResp)
	}

	// Export -> Import snapshot round-trip
	expTR := invokeTool(26, "songkey_graph_snapshot", map[string]any{"action": "export"})
	var snap domain.GraphSnapshot
	_ = json.Unmarshal([]byte(expTR.Content[0].Text), &snap)
	if len(snap.Nodes) == 0 {
		t.Fatalf("expected non-empty snapshot")
	}
	impMem := memory.NewEmptyMemoryStore()
	impSrv := NewServer(impMem, impMem, "memory")
	impReq, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      27,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "songkey_graph_snapshot",
			"arguments": map[string]any{"action": "import", "snapshot": snap},
		},
	})
	impResp, _, _ := callRPCPayload(t, impSrv, string(impReq))
	var impTR CallToolResult
	_ = json.Unmarshal(impResp.Result, &impTR)
	if impTR.IsError || !strings.Contains(impTR.Content[0].Text, `"imported_nodes"`) {
		t.Fatalf("snapshot import failed: %+v", impTR)
	}

	// 9. Resources
	resListResp, _, _ := callRPCPayload(t, srv, `{"jsonrpc":"2.0","id":30,"method":"resources/list"}`)
	if resListResp.Error != nil || !strings.Contains(string(resListResp.Result), ResourceGraphSummary) {
		t.Fatalf("unexpected resources/list: %+v", resListResp)
	}
	for _, uri := range []string{ResourceGraphSummary, ResourceGraphSnapshot, ResourceHealth} {
		req, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"id":      31,
			"method":  "resources/read",
			"params":  map[string]string{"uri": uri},
		})
		rResp, _, _ := callRPCPayload(t, srv, string(req))
		if rResp.Error != nil || len(rResp.Result) == 0 {
			t.Fatalf("resources/read(%s) failed: %+v", uri, rResp.Error)
		}
	}
	nfResp, _, nfCode := callRPCPayload(t, srv, `{"jsonrpc":"2.0","id":32,"method":"resources/read","params":{"uri":"songkey://missing"}}`)
	if nfCode != CodeResourceNotFound || nfResp.Error == nil {
		t.Fatalf("expected -32002 for missing resource, got %+v", nfResp)
	}

	// 10. Prompts
	prListResp, _, _ := callRPCPayload(t, srv, `{"jsonrpc":"2.0","id":40,"method":"prompts/list"}`)
	if prListResp.Error != nil || !strings.Contains(string(prListResp.Result), "join_tables_sql") {
		t.Fatalf("unexpected prompts/list: %+v", prListResp)
	}
	for _, tc := range []struct {
		name string
		args map[string]string
	}{
		{"join_tables_sql", map[string]string{"start_fields": "users.id", "end_fields": "orders.id", "dialect": "postgres"}},
		{"analyze_column_change", map[string]string{"field": "users.id"}},
		{"model_schema_from_ddl", map[string]string{"ddl": "CREATE TABLE x (id INT PRIMARY KEY);", "infer_relations": "true"}},
	} {
		req, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"id":      41,
			"method":  "prompts/get",
			"params":  map[string]any{"name": tc.name, "arguments": tc.args},
		})
		pResp, _, _ := callRPCPayload(t, srv, string(req))
		if pResp.Error != nil || !strings.Contains(string(pResp.Result), `"messages"`) {
			t.Fatalf("prompts/get(%s) failed: %+v", tc.name, pResp.Error)
		}
	}
	badPrResp, _, badPrCode := callRPCPayload(t, srv, `{"jsonrpc":"2.0","id":42,"method":"prompts/get","params":{"name":"join_tables_sql","arguments":{"start_fields":"users.id"}}}`)
	if badPrCode != CodeInvalidParams || badPrResp.Error == nil {
		t.Fatalf("expected -32602 for missing prompt arg, got %+v", badPrResp)
	}
}

func TestServeStdioEndToEnd(t *testing.T) {
	mem := memory.NewMemoryStore()
	srv := NewServer(mem, mem, "memory")

	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		``,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"songkey_query_path","arguments":{"start_fields":["users.id"],"end_fields":["orders.order_no"]}}}`,
	}, "\n") + "\n"

	var out bytes.Buffer
	if err := srv.ServeStdio(context.Background(), strings.NewReader(input), &out); err != nil {
		t.Fatalf("ServeStdio failed: %v", err)
	}

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("expected exactly 3 JSON-RPC response lines (notification omitted), got %d:\n%s", len(lines), out.String())
	}
	for i, line := range lines {
		var resp JSONRPCResponse
		if err := json.Unmarshal([]byte(line), &resp); err != nil {
			t.Fatalf("line %d is invalid JSON: %v (%s)", i, err, line)
		}
		if resp.Error != nil {
			t.Fatalf("line %d returned error: %+v", i, resp.Error)
		}
	}
}

type panicGraphStore struct {
	*memory.MemoryStore
}

func (p panicGraphStore) GetAllGraph(ctx context.Context) (*domain.Result, error) {
	panic("boom")
}

func callToolJSONHelper(t *testing.T, srv *Server, id int, tool string, args any) CallToolResult {
	t.Helper()
	payload, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      tool,
			"arguments": args,
		},
	})
	if err != nil {
		t.Fatalf("marshal tool call: %v", err)
	}
	resp, hasResp, _ := callRPCPayload(t, srv, string(payload))
	if !hasResp || resp.Error != nil {
		t.Fatalf("%s RPC failed: %+v", tool, resp.Error)
	}
	var res CallToolResult
	if err := json.Unmarshal(resp.Result, &res); err != nil {
		t.Fatalf("unmarshal CallToolResult: %v", err)
	}
	return res
}

func TestMCPClientResponseAndNullArgs(t *testing.T) {
	mem := memory.NewMemoryStore()
	srv := NewServer(mem, mem, "memory")

	if _, hasResp, _ := srv.HandleHTTPPayload(context.Background(), []byte(`{"jsonrpc":"2.0","id":99,"result":{}}`)); hasResp {
		t.Fatalf("expected peer result response to produce no reply")
	}
	if _, hasResp, _ := srv.HandleHTTPPayload(context.Background(), []byte(`{"jsonrpc":"2.0","id":100,"error":{"code":-32000,"message":"client err"}}`)); hasResp {
		t.Fatalf("expected peer error response to produce no reply")
	}

	resp, hasResp, _ := callRPCPayload(t, srv, `{"jsonrpc":"2.0","id":101,"method":"tools/call","params":{"name":"songkey_get_graph","arguments":null}}`)
	if !hasResp || resp.Error != nil {
		t.Fatalf("expected null arguments to default to {}, got %+v", resp.Error)
	}
}

func TestMCPManageNodeUpdateWithFieldRename(t *testing.T) {
	mem := memory.NewMemoryStore()
	srv := NewServer(mem, mem, "memory")

	res := callToolJSONHelper(t, srv, 1, "songkey_manage_node", map[string]any{
		"action": "update",
		"field":  "users.email",
		"name":   "work_email",
		"unique": true,
	})
	if res.IsError || len(res.Content) == 0 {
		t.Fatalf("expected update to succeed, got %+v", res)
	}
	var updated domain.Result
	if err := json.Unmarshal([]byte(res.Content[0].Text), &updated); err != nil {
		t.Fatalf("unmarshal update result: %v", err)
	}
	if len(updated.Nodes) != 1 || updated.Nodes[0].Name != "work_email" || !updated.Nodes[0].IsUnique {
		t.Fatalf("unexpected updated node: %+v", updated.Nodes)
	}

	// Updating only unique by numeric ID should preserve label & name.
	nodeID := updated.Nodes[0].Id
	res2 := callToolJSONHelper(t, srv, 2, "songkey_manage_node", map[string]any{
		"action": "update",
		"id":     nodeID,
		"unique": false,
	})
	if res2.IsError {
		t.Fatalf("expected id-only update to succeed, got %+v", res2)
	}
	var updated2 domain.Result
	_ = json.Unmarshal([]byte(res2.Content[0].Text), &updated2)
	if len(updated2.Nodes) != 1 || updated2.Nodes[0].Label != "users" || updated2.Nodes[0].Name != "work_email" || updated2.Nodes[0].IsUnique {
		t.Fatalf("expected preserved label/name on id update, got %+v", updated2.Nodes)
	}
}

func TestMCPNilGraphStoreReturnsToolErrorNotPanic(t *testing.T) {
	srv := NewServer(nil, nil, "memory")

	res1 := callToolJSONHelper(t, srv, 1, "songkey_manage_node", map[string]any{
		"action": "update",
		"field":  "users.id",
		"unique": true,
	})
	if !res1.IsError || len(res1.Content) == 0 || !strings.Contains(res1.Content[0].Text, "not initialized") {
		t.Fatalf("expected tool error for nil store node update, got %+v", res1)
	}

	res2 := callToolJSONHelper(t, srv, 2, "songkey_manage_relation", map[string]any{
		"action":     "create",
		"from_field": "orders.user_id",
		"to_field":   "users.id",
	})
	if !res2.IsError || len(res2.Content) == 0 || !strings.Contains(res2.Content[0].Text, "not initialized") {
		t.Fatalf("expected tool error for nil store relation create, got %+v", res2)
	}
}

func TestMCPBidirectionalRelationDoesNotDuplicateNodes(t *testing.T) {
	mem := memory.NewMemoryStore()
	srv := NewServer(mem, mem, "memory")

	res := callToolJSONHelper(t, srv, 1, "songkey_manage_relation", map[string]any{
		"action":        "create",
		"from_field":    "users.email",
		"to_field":      "orders.order_no",
		"type":          "LINK",
		"bidirectional": true,
	})
	if res.IsError || len(res.Content) == 0 {
		t.Fatalf("bidirectional create failed: %+v", res)
	}
	var relRes domain.Result
	if err := json.Unmarshal([]byte(res.Content[0].Text), &relRes); err != nil {
		t.Fatalf("unmarshal relation result: %v", err)
	}
	if len(relRes.Relations) != 2 {
		t.Fatalf("expected 2 relations, got %d", len(relRes.Relations))
	}
	if len(relRes.Nodes) != 2 {
		t.Fatalf("expected 2 deduplicated endpoint nodes, got %d", len(relRes.Nodes))
	}
}

func TestMCPGetGraphFilteredSummaryShowsRemoteEndpoints(t *testing.T) {
	mem := memory.NewMemoryStore()
	srv := NewServer(mem, mem, "memory")

	res := callToolJSONHelper(t, srv, 1, "songkey_get_graph", map[string]any{
		"label":        "orders",
		"summary_only": true,
	})
	if res.IsError || len(res.Content) == 0 {
		t.Fatalf("songkey_get_graph failed: %+v", res)
	}
	var summary struct {
		CrossTableRelations []struct {
			From string `json:"from"`
			To   string `json:"to"`
		} `json:"cross_table_relations"`
	}
	if err := json.Unmarshal([]byte(res.Content[0].Text), &summary); err != nil {
		t.Fatalf("unmarshal summary: %v", err)
	}
	foundRemote := false
	for _, e := range summary.CrossTableRelations {
		if e.To == "users.id" || e.From == "users.id" {
			foundRemote = true
		}
		if strings.HasPrefix(e.From, "#") || strings.HasPrefix(e.To, "#") {
			t.Fatalf("unexpected numeric fallback endpoint in filtered summary: %+v", e)
		}
	}
	if !foundRemote {
		t.Fatalf("expected readable remote endpoint users.id in filtered summary, got %+v", summary.CrossTableRelations)
	}
}

func TestMCPPanicRecoveryReturnsInternalError(t *testing.T) {
	srv := NewServer(panicGraphStore{MemoryStore: memory.NewEmptyMemoryStore()}, nil, "memory")
	resp, hasResp, code := callRPCPayload(t, srv, `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"songkey_get_graph","arguments":{}}}`)
	if !hasResp || code != CodeInternalError || resp.Error == nil || resp.Error.Code != CodeInternalError {
		t.Fatalf("expected -32603 internal error from panic recovery, got code=%d resp=%+v", code, resp)
	}
}

func TestMCPManageNodeAndRelationRejectInvalidNegativeIDAndZeroDegree(t *testing.T) {
	mem := memory.NewMemoryStore()
	srv := NewServer(mem, mem, "memory")

	for _, tc := range []struct {
		name string
		tool string
		args map[string]any
	}{
		{"node negative id", "songkey_manage_node", map[string]any{"action": "match", "id": -1}},
		{"node create zero degree", "songkey_manage_node", map[string]any{"action": "create", "field": "users.extra", "degree": 0}},
		{"node update zero degree", "songkey_manage_node", map[string]any{"action": "update", "field": "users.email", "degree": 0}},
		{"rel negative id", "songkey_manage_relation", map[string]any{"action": "match", "id": -1}},
		{"rel negative from_node_id", "songkey_manage_relation", map[string]any{"action": "create", "from_node_id": -1, "to_field": "users.id"}},
		{"rel negative to_node_id", "songkey_manage_relation", map[string]any{"action": "create", "from_field": "orders.user_id", "to_node_id": -1}},
		{"rel negative ids entry", "songkey_manage_relation", map[string]any{"action": "delete", "ids": []int64{1, -2}}},
	} {
		res := callToolJSONHelper(t, srv, 50, tc.tool, tc.args)
		if !res.IsError {
			t.Fatalf("case %q: expected tool error, got success: %+v", tc.name, res)
		}
	}
}

func TestMCPManageNodeAndRelationReplacePropertiesAndDuplicateError(t *testing.T) {
	mem := memory.NewMemoryStore()
	srv := NewServer(mem, mem, "memory")

	// 1. Duplicate node create returns IsError=true
	dupRes := callToolJSONHelper(t, srv, 60, "songkey_manage_node", map[string]any{
		"action": "create",
		"field":  "users.email",
	})
	if !dupRes.IsError || len(dupRes.Content) == 0 || !strings.Contains(dupRes.Content[0].Text, "duplicate") {
		t.Fatalf("expected duplicate node tool error, got %+v", dupRes)
	}

	// 2. Node update with replace_properties removes omitted custom keys
	addProp := callToolJSONHelper(t, srv, 61, "songkey_manage_node", map[string]any{
		"action":     "update",
		"field":      "users.email",
		"properties": map[string]string{"legacy_tag": "drop_me", "comment": "keep"},
	})
	if addProp.IsError {
		t.Fatalf("failed to seed node property: %+v", addProp)
	}
	repNode := callToolJSONHelper(t, srv, 62, "songkey_manage_node", map[string]any{
		"action":             "update",
		"field":              "users.email",
		"replace_properties": true,
		"properties":         map[string]string{"fresh_tag": "kept"},
	})
	if repNode.IsError {
		t.Fatalf("replace_properties node update failed: %+v", repNode)
	}
	var nr domain.Result
	if err := json.Unmarshal([]byte(repNode.Content[0].Text), &nr); err != nil || len(nr.Nodes) != 1 {
		t.Fatalf("unmarshal node replace result failed: %v %+v", err, nr)
	}
	if _, leaked := nr.Nodes[0].Properties["legacy_tag"]; leaked {
		t.Fatalf("expected legacy_tag removed by replace_properties, got %+v", nr.Nodes[0].Properties)
	}
	if nr.Nodes[0].Properties["fresh_tag"] != "kept" {
		t.Fatalf("expected fresh_tag=kept, got %+v", nr.Nodes[0].Properties)
	}

	// 3. Relation update with replace_properties removes omitted custom keys
	crRel := callToolJSONHelper(t, srv, 63, "songkey_manage_relation", map[string]any{
		"action":     "create",
		"from_field": "users.email",
		"to_field":   "orders.order_no",
		"type":       "CUSTOM_LINK",
		"properties": map[string]string{"old_note": "drop_me"},
	})
	if crRel.IsError {
		t.Fatalf("create relation failed: %+v", crRel)
	}
	var rr domain.Result
	_ = json.Unmarshal([]byte(crRel.Content[0].Text), &rr)
	relID := rr.Relations[0].Id

	repRel := callToolJSONHelper(t, srv, 64, "songkey_manage_relation", map[string]any{
		"action":             "update",
		"id":                 relID,
		"replace_properties": true,
		"properties":         map[string]string{"new_note": "kept"},
	})
	if repRel.IsError {
		t.Fatalf("replace_properties relation update failed: %+v", repRel)
	}
	var rr2 domain.Result
	_ = json.Unmarshal([]byte(repRel.Content[0].Text), &rr2)
	if _, leaked := rr2.Relations[0].Properties["old_note"]; leaked {
		t.Fatalf("expected old_note removed by replace_properties, got %+v", rr2.Relations[0].Properties)
	}
	if rr2.Relations[0].Properties["new_note"] != "kept" {
		t.Fatalf("expected new_note=kept, got %+v", rr2.Relations[0].Properties)
	}

	// 4. prompts/get join_tables_sql formats JSON list & analyze_column_change rejects invalid max_depth
	jpResp, _, _ := callRPCPayload(t, srv, `{"jsonrpc":"2.0","id":65,"method":"prompts/get","params":{"name":"join_tables_sql","arguments":{"start_fields":"users.id, roles.id","end_fields":"orders.id"}}}`)
	if jpResp.Error != nil || !strings.Contains(string(jpResp.Result), `[\"users.id\",\"roles.id\"]`) {
		t.Fatalf("expected JSON-formatted start_fields list in prompt, got %s (err=%+v)", string(jpResp.Result), jpResp.Error)
	}
	badDepthResp, _, badDepthCode := callRPCPayload(t, srv, `{"jsonrpc":"2.0","id":66,"method":"prompts/get","params":{"name":"analyze_column_change","arguments":{"field":"users.id","max_depth":"abc"}}}`)
	if badDepthCode != CodeInvalidParams || badDepthResp.Error == nil {
		t.Fatalf("expected -32602 for invalid max_depth in prompt, got code=%d resp=%+v", badDepthCode, badDepthResp)
	}
}

func TestMCPNullAndObjectRequestIDRejectedAndManageRelationSelectorUpdate(t *testing.T) {
	mem := memory.NewMemoryStore()
	srv := NewServer(mem, mem, "memory")

	// 1. "id": null and "id": {} on requests must return -32600 CodeInvalidRequest
	for _, raw := range []string{
		`{"jsonrpc":"2.0","id":null,"method":"ping"}`,
		`{"jsonrpc":"2.0","id":{},"method":"ping"}`,
		`{"jsonrpc":"2.0","id":true,"method":"ping"}`,
	} {
		resp, hasResp, code := callRPCPayload(t, srv, raw)
		if !hasResp || code != CodeInvalidRequest || resp.Error == nil || resp.Error.Code != CodeInvalidRequest {
			t.Fatalf("expected -32600 for invalid id in %s, got hasResp=%v code=%d resp=%+v", raw, hasResp, code, resp)
		}
	}

	// Omitted id remains a notification (no reply); "id": null peer error response is silently ignored
	if _, hasResp, _ := srv.HandleHTTPPayload(context.Background(), []byte(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)); hasResp {
		t.Fatalf("expected omitted id notification to produce no reply")
	}
	if _, hasResp, _ := srv.HandleHTTPPayload(context.Background(), []byte(`{"jsonrpc":"2.0","id":null,"error":{"code":-32700,"message":"peer parse err"}}`)); hasResp {
		t.Fatalf("expected peer error response with id:null to be ignored")
	}

	// 2. songkey_manage_relation action=update via from_field + to_field + type selector
	upRes := callToolJSONHelper(t, srv, 70, "songkey_manage_relation", map[string]any{
		"action":     "update",
		"from_field": "orders.user_id",
		"to_field":   "users.id",
		"type":       "FK",
		"properties": map[string]string{"note": "selector-updated"},
	})
	if upRes.IsError || len(upRes.Content) == 0 || !strings.Contains(upRes.Content[0].Text, "selector-updated") {
		t.Fatalf("expected selector-based relation update to succeed, got %+v", upRes)
	}

	// 3. songkey_graph_snapshot action=clear and mode=replace
	exp := callToolJSONHelper(t, srv, 71, "songkey_graph_snapshot", map[string]any{"action": "export"})
	var snap domain.GraphSnapshot
	_ = json.Unmarshal([]byte(exp.Content[0].Text), &snap)
	clr := callToolJSONHelper(t, srv, 72, "songkey_graph_snapshot", map[string]any{"action": "clear"})
	if clr.IsError || !strings.Contains(clr.Content[0].Text, `"deleted_nodes"`) {
		t.Fatalf("expected clear action to succeed, got %+v", clr)
	}
	rep := callToolJSONHelper(t, srv, 73, "songkey_graph_snapshot", map[string]any{
		"action": "import",
		"mode":   "replace",
		"snapshot": map[string]any{
			"nodes": []map[string]any{
				{"id": 1, "label": "solo", "name": "id", "unique": true},
			},
			"relations": []any{},
		},
	})
	if rep.IsError || !strings.Contains(rep.Content[0].Text, `"imported_nodes": 1`) {
		t.Fatalf("expected replace import via MCP to succeed, got %+v", rep)
	}

	// 4. Prompt validation: empty comma-separated start_fields and invalid dialect/direction
	emptyCSVResp, _, emptyCSVCode := callRPCPayload(t, srv, `{"jsonrpc":"2.0","id":74,"method":"prompts/get","params":{"name":"join_tables_sql","arguments":{"start_fields":" , ","end_fields":"orders.id"}}}`)
	if emptyCSVCode != CodeInvalidParams || emptyCSVResp.Error == nil {
		t.Fatalf("expected -32602 for empty comma-separated start_fields, got code=%d resp=%+v", emptyCSVCode, emptyCSVResp)
	}
	badDialectResp, _, badDialectCode := callRPCPayload(t, srv, `{"jsonrpc":"2.0","id":75,"method":"prompts/get","params":{"name":"join_tables_sql","arguments":{"start_fields":"users.id","end_fields":"orders.id","dialect":"oracle"}}}`)
	if badDialectCode != CodeInvalidParams || badDialectResp.Error == nil {
		t.Fatalf("expected -32602 for invalid dialect in prompt, got code=%d resp=%+v", badDialectCode, badDialectResp)
	}
	badDirResp, _, badDirCode := callRPCPayload(t, srv, `{"jsonrpc":"2.0","id":76,"method":"prompts/get","params":{"name":"analyze_column_change","arguments":{"field":"users.id","direction":"sideways"}}}`)
	if badDirCode != CodeInvalidParams || badDirResp.Error == nil {
		t.Fatalf("expected -32602 for invalid direction in prompt, got code=%d resp=%+v", badDirCode, badDirResp)
	}
}

func TestMCPResourceTemplatesTableReadAndNonObjectToolArgs(t *testing.T) {
	mem := memory.NewMemoryStore()
	srv := NewServer(mem, mem, "memory")

	// 1. resources/templates/list exposes songkey://graph/table/{label}
	tplResp, _, _ := callRPCPayload(t, srv, `{"jsonrpc":"2.0","id":80,"method":"resources/templates/list"}`)
	if tplResp.Error != nil || !strings.Contains(string(tplResp.Result), ResourceTableTemplate) {
		t.Fatalf("expected resource template %s, got %s (err=%+v)", ResourceTableTemplate, string(tplResp.Result), tplResp.Error)
	}

	// 2. resources/read for valid table, missing table, and invalid label
	tblResp, _, _ := callRPCPayload(t, srv, `{"jsonrpc":"2.0","id":81,"method":"resources/read","params":{"uri":"songkey://graph/table/orders"}}`)
	var readRes struct {
		Contents []ResourceContents `json:"contents"`
	}
	if tblResp.Error != nil || json.Unmarshal(tblResp.Result, &readRes) != nil ||
		len(readRes.Contents) != 1 || !strings.Contains(readRes.Contents[0].Text, `"order_no"`) ||
		!strings.Contains(readRes.Contents[0].Text, "订单号") {
		t.Fatalf("expected orders table summary JSON with comment, got %s (err=%+v)", string(tblResp.Result), tblResp.Error)
	}
	missResp, _, missCode := callRPCPayload(t, srv, `{"jsonrpc":"2.0","id":82,"method":"resources/read","params":{"uri":"songkey://graph/table/missing_tbl"}}`)
	if missCode != CodeResourceNotFound || missResp.Error == nil {
		t.Fatalf("expected -32002 for missing table resource, got code=%d resp=%+v", missCode, missResp)
	}
	badResp, _, badCode := callRPCPayload(t, srv, `{"jsonrpc":"2.0","id":83,"method":"resources/read","params":{"uri":"songkey://graph/table/bad;ident"}}`)
	if badCode != CodeInvalidParams || badResp.Error == nil {
		t.Fatalf("expected -32602 for invalid table label URI, got code=%d resp=%+v", badCode, badResp)
	}

	// 3. tools/call rejects non-object arguments array
	arrResp, _, arrCode := callRPCPayload(t, srv, `{"jsonrpc":"2.0","id":84,"method":"tools/call","params":{"name":"songkey_get_graph","arguments":[1,2]}}`)
	if arrCode != CodeInvalidParams || arrResp.Error == nil {
		t.Fatalf("expected -32602 for non-object tool arguments, got code=%d resp=%+v", arrCode, arrResp)
	}

	// 4. songkey_manage_node rejects degree < 1 for match action
	degResp, _, _ := callRPCPayload(t, srv, `{"jsonrpc":"2.0","id":85,"method":"tools/call","params":{"name":"songkey_manage_node","arguments":{"action":"match","degree":0}}}`)
	var degTool CallToolResult
	if degResp.Error != nil || json.Unmarshal(degResp.Result, &degTool) != nil || !degTool.IsError {
		t.Fatalf("expected IsError=true for match with degree=0, got resp=%+v result=%s", degResp, string(degResp.Result))
	}

	// 5. bidirectional=true on songkey_manage_relation delete removes both directions
	crPayload := `{"jsonrpc":"2.0","id":86,"method":"tools/call","params":{"name":"songkey_manage_relation","arguments":{"action":"create","from_field":"orders.order_no","to_field":"users.email","type":"BI_TEST","bidirectional":true}}}`
	crResp, _, _ := callRPCPayload(t, srv, crPayload)
	var crTool CallToolResult
	if crResp.Error != nil || json.Unmarshal(crResp.Result, &crTool) != nil || crTool.IsError {
		t.Fatalf("create bidirectional relation failed: %+v", crResp)
	}
	delPayload := `{"jsonrpc":"2.0","id":87,"method":"tools/call","params":{"name":"songkey_manage_relation","arguments":{"action":"delete","from_field":"orders.order_no","to_field":"users.email","type":"BI_TEST","bidirectional":true}}}`
	delResp, _, _ := callRPCPayload(t, srv, delPayload)
	var delTool CallToolResult
	if delResp.Error != nil || json.Unmarshal(delResp.Result, &delTool) != nil || delTool.IsError {
		t.Fatalf("bidirectional delete failed: %+v", delResp)
	}
	var delRes domain.Result
	_ = json.Unmarshal([]byte(delTool.Content[0].Text), &delRes)
	if len(delRes.Relations) != 2 {
		t.Fatalf("expected 2 relations removed by bidirectional delete, got %d (%s)", len(delRes.Relations), delTool.Content[0].Text)
	}

	// 6. initialize rejects non-object params and null id returns -32600
	badInitResp, _, badInitCode := callRPCPayload(t, srv, `{"jsonrpc":"2.0","id":88,"method":"initialize","params":[1]}`)
	if badInitCode != CodeInvalidParams || badInitResp.Error == nil {
		t.Fatalf("expected -32602 for initialize params array, got code=%d resp=%+v", badInitCode, badInitResp)
	}
	nullIDResp, _, nullIDCode := callRPCPayload(t, srv, `{"jsonrpc":"2.0","id":null,"method":"ping"}`)
	if nullIDCode != CodeInvalidRequest || nullIDResp.Error == nil {
		t.Fatalf("expected -32600 for null request id, got code=%d resp=%+v", nullIDCode, nullIDResp)
	}

	// 7. RDSOptional=true reports healthy status on songkey://health when RDS is nil
	optSrv := NewServer(mem, nil, "neo4j")
	optSrv.RDSOptional = true
	hResp, _, _ := callRPCPayload(t, optSrv, `{"jsonrpc":"2.0","id":89,"method":"resources/read","params":{"uri":"songkey://health"}}`)
	var hContents struct {
		Contents []ResourceContents `json:"contents"`
	}
	if hResp.Error != nil || json.Unmarshal(hResp.Result, &hContents) != nil || len(hContents.Contents) != 1 ||
		!strings.Contains(hContents.Contents[0].Text, `"status": "healthy"`) ||
		!strings.Contains(hContents.Contents[0].Text, `"rds_optional": true`) {
		t.Fatalf("expected healthy optional-RDS health resource, got %s (err=%+v)", string(hResp.Result), hResp.Error)
	}
}

func TestMCPServeStdioCancellationDoesNotBlock(t *testing.T) {
	mem := memory.NewMemoryStore()
	srv := NewServer(mem, mem, "memory")

	var inBuf bytes.Buffer
	for i := 0; i < 64; i++ {
		inBuf.WriteString(`{"jsonrpc":"2.0","id":1,"method":"ping"}` + "\n")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	done := make(chan error, 1)
	var outBuf bytes.Buffer
	go func() {
		done <- srv.ServeStdio(ctx, &inBuf, &outBuf)
	}()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("ServeStdio returned error on cancelled ctx: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("ServeStdio blocked after context cancellation")
	}
}

func TestMCPCreateRelationHonorsExplicitToNodeIsUniqueFalse(t *testing.T) {
	mem := memory.NewMemoryStore()
	srv := NewServer(mem, mem, "memory")

	resp, _, _ := callRPCPayload(t, srv, `{"jsonrpc":"2.0","id":95,"method":"tools/call","params":{"name":"songkey_manage_relation","arguments":{"action":"create","from_field":"orders.user_id","to_field":"users.id","type":"NON_UNIQUE_LINK","to_node_is_unique":false}}}`)
	var toolRes CallToolResult
	if resp.Error != nil || json.Unmarshal(resp.Result, &toolRes) != nil || toolRes.IsError {
		t.Fatalf("create relation with to_node_is_unique=false failed: %+v %+v", resp, toolRes)
	}
	var out domain.Result
	if err := json.Unmarshal([]byte(toolRes.Content[0].Text), &out); err != nil {
		t.Fatalf("unmarshal tool result failed: %v", err)
	}
	if len(out.Relations) != 1 || out.Relations[0].ToNodeIsUnique {
		t.Fatalf("expected to_node_is_unique=false honored against unique target users.id, got %+v", out.Relations)
	}
}

func TestMCPMatchExplicitFalseUniqueFilters(t *testing.T) {
	mem := memory.NewMemoryStore()
	srv := NewServer(mem, mem, "memory")

	// 1. Match non-unique columns on users (email, status); exclude id and username
	nResp, _, _ := callRPCPayload(t, srv, `{"jsonrpc":"2.0","id":96,"method":"tools/call","params":{"name":"songkey_manage_node","arguments":{"action":"match","label":"users","unique":false}}}`)
	var nTool CallToolResult
	if nResp.Error != nil || json.Unmarshal(nResp.Result, &nTool) != nil || nTool.IsError {
		t.Fatalf("match non-unique users nodes failed: %+v %+v", nResp, nTool)
	}
	var nRes domain.Result
	if err := json.Unmarshal([]byte(nTool.Content[0].Text), &nRes); err != nil {
		t.Fatalf("unmarshal node match result: %v", err)
	}
	if len(nRes.Nodes) != 2 {
		t.Fatalf("expected 2 non-unique users nodes (email, status), got %d: %+v", len(nRes.Nodes), nRes.Nodes)
	}
	for _, nd := range nRes.Nodes {
		if nd.IsUnique {
			t.Fatalf("expected only unique=false nodes, got %+v", nd)
		}
	}

	// 2. Match FK relations with to_node_is_unique=false
	rResp, _, _ := callRPCPayload(t, srv, `{"jsonrpc":"2.0","id":97,"method":"tools/call","params":{"name":"songkey_manage_relation","arguments":{"action":"match","type":"FK","to_node_is_unique":false}}}`)
	var rTool CallToolResult
	if rResp.Error != nil || json.Unmarshal(rResp.Result, &rTool) != nil || rTool.IsError {
		t.Fatalf("match to_node_is_unique=false FK relations failed: %+v %+v", rResp, rTool)
	}
	var rRes domain.Result
	if err := json.Unmarshal([]byte(rTool.Content[0].Text), &rRes); err != nil {
		t.Fatalf("unmarshal relation match result: %v", err)
	}
	if len(rRes.Relations) == 0 {
		t.Fatalf("expected non-empty to_node_is_unique=false FK relations")
	}
	for _, rel := range rRes.Relations {
		if rel.ToNodeIsUnique {
			t.Fatalf("expected only to_node_is_unique=false relations, got %+v", rel)
		}
	}
}

func TestMCPPromptFieldValidationAndDedup(t *testing.T) {
	mem := memory.NewMemoryStore()
	srv := NewServer(mem, mem, "memory")

	dupResp, _, _ := callRPCPayload(t, srv, `{"jsonrpc":"2.0","id":98,"method":"prompts/get","params":{"name":"join_tables_sql","arguments":{"start_fields":"users.id, users.id","end_fields":"orders.id"}}}`)
	if dupResp.Error != nil || !strings.Contains(string(dupResp.Result), `[\"users.id\"]`) || strings.Contains(string(dupResp.Result), `[\"users.id\",\"users.id\"]`) {
		t.Fatalf("expected deduplicated start_fields [\"users.id\"], got %s (err=%+v)", string(dupResp.Result), dupResp.Error)
	}

	badStartResp, _, badStartCode := callRPCPayload(t, srv, `{"jsonrpc":"2.0","id":99,"method":"prompts/get","params":{"name":"join_tables_sql","arguments":{"start_fields":"users","end_fields":"orders.id"}}}`)
	if badStartCode != CodeInvalidParams || badStartResp.Error == nil {
		t.Fatalf("expected -32602 for malformed start_fields 'users', got code=%d resp=%+v", badStartCode, badStartResp)
	}

	badFieldResp, _, badFieldCode := callRPCPayload(t, srv, `{"jsonrpc":"2.0","id":100,"method":"prompts/get","params":{"name":"analyze_column_change","arguments":{"field":"bad;col"}}}`)
	if badFieldCode != CodeInvalidParams || badFieldResp.Error == nil {
		t.Fatalf("expected -32602 for malformed field 'bad;col', got code=%d resp=%+v", badFieldCode, badFieldResp)
	}
}
