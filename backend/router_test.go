package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"songKey/config"
	"songKey/dao/memory"
	"songKey/domain"
	"strings"
	"testing"

	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/ut"
)

func performJSON(t *testing.T, srv *server.Hertz, method, path string, body any) (int, map[string]any) {
	t.Helper()
	var reqBody *ut.Body
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		reqBody = &ut.Body{Body: bytes.NewReader(raw), Len: len(raw)}
	}
	w := ut.PerformRequest(srv.Engine, method, path, reqBody, ut.Header{Key: "Content-Type", Value: "application/json"})
	resp := w.Result()
	var parsed map[string]any
	_ = json.Unmarshal(resp.Body(), &parsed)
	return resp.StatusCode(), parsed
}

func TestAllHTTPEndpointsWithMemoryStore(t *testing.T) {
	mem := memory.NewMemoryStore()
	deps := &Dependencies{
		Config: &config.Config{StorageMode: config.StorageModeMemory, ServerAddr: ":0"},
		Graph:  mem,
		RDS:    mem,
	}
	srv := NewServer(deps)

	// 1. Embedded Web UI, Static JS, & favicon
	wHome := ut.PerformRequest(srv.Engine, http.MethodGet, "/", nil)
	if wHome.Result().StatusCode() != http.StatusOK || !strings.Contains(string(wHome.Result().Body()), "songKey") {
		t.Fatalf("expected GET / to return embedded HTML, got status=%d", wHome.Result().StatusCode())
	}
	wAsset := ut.PerformRequest(srv.Engine, http.MethodGet, "/assets/app.js", nil)
	if wAsset.Result().StatusCode() != http.StatusOK {
		t.Fatalf("expected GET /assets/app.js 200, got %d", wAsset.Result().StatusCode())
	}
	wFav := ut.PerformRequest(srv.Engine, http.MethodGet, "/favicon.ico", nil)
	if wFav.Result().StatusCode() != http.StatusNoContent {
		t.Fatalf("expected GET /favicon.ico 204, got %d", wFav.Result().StatusCode())
	}

	// 2. Ping & Health & Graph
	wPing := ut.PerformRequest(srv.Engine, http.MethodGet, "/ping", nil)
	if wPing.Result().StatusCode() != http.StatusOK {
		t.Fatalf("expected /ping 200, got %d", wPing.Result().StatusCode())
	}

	code, health := performJSON(t, srv, http.MethodGet, "/health", nil)
	if code != 200 || health["status_code"] != float64(200) {
		t.Fatalf("unexpected /health response: code=%d body=%+v", code, health)
	}
	hAttach := health["attach"].(map[string]any)
	if hAttach["status"] != "healthy" {
		t.Fatalf("expected /health status=healthy, got %+v", hAttach)
	}
	if _, ok := hAttach["uptime_seconds"]; !ok {
		t.Fatalf("expected uptime_seconds in /health response: %+v", hAttach)
	}

	code, graphResp := performJSON(t, srv, http.MethodGet, "/graph", nil)
	if code != 200 {
		t.Fatalf("unexpected /graph code %d", code)
	}
	graphNodes := graphResp["attach"].(map[string]any)["result"].(map[string]any)["Nodes"].([]any)
	if len(graphNodes) == 0 {
		t.Fatalf("expected seeded nodes from /graph")
	}

	// 3. Create / Match / Set / Delete Node
	code, createRes := performJSON(t, srv, http.MethodPost, "/createNode", []map[string]any{
		{
			"label":  "invoices",
			"name":   "order_id",
			"unique": false,
			"degree": 1,
		},
	})
	if code != 200 || createRes["status_code"] != float64(200) {
		t.Fatalf("createNode failed: code=%d body=%+v", code, createRes)
	}

	code, matchRes := performJSON(t, srv, http.MethodPost, "/matchNode", map[string]any{
		"label":      "invoices",
		"properties": map[string]string{"name": "order_id"},
	})
	if code != 200 {
		t.Fatalf("matchNode failed: %d", code)
	}
	attach := matchRes["attach"].(map[string]any)
	resultObj := attach["result"].(map[string]any)
	nodesList := resultObj["Nodes"].([]any)
	if len(nodesList) != 1 {
		t.Fatalf("expected 1 matched node, got %d", len(nodesList))
	}
	createdID := int64(nodesList[0].(map[string]any)["id"].(float64))

	code, _ = performJSON(t, srv, http.MethodPost, "/setNode", []map[string]any{
		{
			"id":     createdID,
			"label":  "invoices",
			"name":   "order_id",
			"unique": true,
			"degree": 2,
		},
	})
	if code != 200 {
		t.Fatalf("setNode failed: %d", code)
	}

	// 4. CreateRelation error branch must NOT write double response; valid branch succeeds with status_code 200
	codeErr, errRel := performJSON(t, srv, http.MethodPost, "/createRelation", map[string]any{
		"from_node": map[string]any{"id": -1},
		"to_node":   map[string]any{"id": createdID},
		"type":      "FK",
	})
	if codeErr != 400 || errRel["status_code"] == float64(200) {
		t.Fatalf("expected 400 error on invalid createRelation without double-write, got code=%d body=%+v", codeErr, errRel)
	}

	// Find users.id for relation test
	_, usersMatch := performJSON(t, srv, http.MethodPost, "/matchNode", map[string]any{
		"label":      "users",
		"properties": map[string]string{"name": "id"},
	})
	usersID := int64(usersMatch["attach"].(map[string]any)["result"].(map[string]any)["Nodes"].([]any)[0].(map[string]any)["id"].(float64))

	code, relRes := performJSON(t, srv, http.MethodPost, "/createRelation", map[string]any{
		"from_node":         map[string]any{"id": usersID},
		"to_node":           map[string]any{"id": createdID},
		"type":              "FK",
		"to_node_is_unique": false,
	})
	if code != 200 || relRes["status_code"] != float64(200) {
		t.Fatalf("createRelation failed: code=%d body=%+v", code, relRes)
	}
	relID := int64(relRes["attach"].(map[string]any)["result"].(map[string]any)["Relations"].([]any)[0].(map[string]any)["id"].(float64))

	// Set & Delete Relation
	code, _ = performJSON(t, srv, http.MethodPost, "/setRelation", map[string]any{
		"id":                relID,
		"to_node_is_unique": true,
		"properties":        map[string]string{"note": "updated"},
	})
	if code != 200 {
		t.Fatalf("setRelation failed: %d", code)
	}
	code, _ = performJSON(t, srv, http.MethodPost, "/deleteRelations", domain.DeleteRelationsRequest{
		Ids: []int64{relID},
	})
	if code != 200 {
		t.Fatalf("deleteRelations failed: %d", code)
	}

	// Delete created node
	code, _ = performJSON(t, srv, http.MethodPost, "/deleteNodes", []map[string]any{{"id": createdID}})
	if code != 200 {
		t.Fatalf("deleteNodes failed: %d", code)
	}

	// 5. QueryPath + validation + GenerateSQL
	codeBad, _ := performJSON(t, srv, http.MethodPost, "/queryPath", map[string]any{
		"start_node": []int64{},
		"end_node":   []int64{1},
	})
	if codeBad != 400 {
		t.Fatalf("expected 400 for empty start_node, got %d", codeBad)
	}

	_, catMatch := performJSON(t, srv, http.MethodPost, "/matchNode", map[string]any{
		"label":      "categories",
		"properties": map[string]string{"name": "name"},
	})
	catNameID := int64(catMatch["attach"].(map[string]any)["result"].(map[string]any)["Nodes"].([]any)[0].(map[string]any)["id"].(float64))

	code, qRes := performJSON(t, srv, http.MethodPost, "/queryPath", map[string]any{
		"start_node": []int64{usersID},
		"end_node":   []int64{catNameID},
		"max":        10,
	})
	if code != 200 || qRes["status_code"] != float64(200) {
		t.Fatalf("queryPath failed: code=%d body=%+v", code, qRes)
	}
	qAttach := qRes["attach"].(map[string]any)["result"].(map[string]any)
	if len(qAttach["paths"].([]any)) == 0 {
		t.Fatalf("expected non-empty paths in /queryPath")
	}

	code, sqlResp := performJSON(t, srv, http.MethodPost, "/generateSql", map[string]any{
		"start_node": []int64{usersID},
		"end_node":   []int64{catNameID},
		"max":        10,
		"join_type":  "INNER",
	})
	if code != 200 || !strings.Contains(sqlResp["attach"].(map[string]any)["result"].(map[string]any)["sql"].(string), "INNER JOIN") {
		t.Fatalf("generateSql failed: code=%d body=%+v", code, sqlResp)
	}

	// 6. RDS Metadata, Sync, and DB Switching
	code, tblResp := performJSON(t, srv, http.MethodGet, "/getTableMessage", nil)
	if code != 200 || len(tblResp["attach"].(map[string]any)["result"].([]any)) != 7 {
		t.Fatalf("getTableMessage failed: code=%d body=%+v", code, tblResp)
	}

	code, fldResp := performJSON(t, srv, http.MethodPost, "/getFieldMessage", []string{"users"})
	if code != 200 || len(fldResp["attach"].(map[string]any)["result"].(map[string]any)["users"].([]any)) != 4 {
		t.Fatalf("getFieldMessage failed: code=%d body=%+v", code, fldResp)
	}

	code, syncResp := performJSON(t, srv, http.MethodPost, "/syncRdsToGraph", map[string]any{
		"infer_relations": true,
	})
	if code != 200 || syncResp["status_code"] != float64(200) {
		t.Fatalf("syncRdsToGraph failed: code=%d body=%+v", code, syncResp)
	}

	code, chgResp := performJSON(t, srv, http.MethodGet, "/ChangeRdsDb?dbName=analytics_demo", nil)
	if code != 200 || chgResp["attach"].(map[string]any)["result"] != "analytics_demo" {
		t.Fatalf("ChangeRdsDb failed: code=%d body=%+v", code, chgResp)
	}

	// 7. Request ID header, Empty-delete protection, Label filter, StartFields/EndFields, Export/Import
	wHealth := ut.PerformRequest(srv.Engine, http.MethodGet, "/health", nil, ut.Header{Key: "X-Request-ID", Value: "trace-123"})
	if wHealth.Result().Header.Get("X-Request-ID") != "trace-123" {
		t.Fatalf("expected echoed X-Request-ID trace-123, got %q", wHealth.Result().Header.Get("X-Request-ID"))
	}
	wGen := ut.PerformRequest(srv.Engine, http.MethodGet, "/health", nil)
	if wGen.Result().Header.Get("X-Request-ID") == "" {
		t.Fatalf("expected auto-generated X-Request-ID header")
	}

	codeEmptyDel, _ := performJSON(t, srv, http.MethodPost, "/deleteNodes", []map[string]any{{}})
	if codeEmptyDel != 400 {
		t.Fatalf("expected 400 rejecting empty deleteNodes selector, got %d", codeEmptyDel)
	}
	codeEmptyRelDel, _ := performJSON(t, srv, http.MethodPost, "/deleteRelations", map[string]any{"relations": []map[string]any{{}}})
	if codeEmptyRelDel != 400 {
		t.Fatalf("expected 400 rejecting empty deleteRelations selector, got %d", codeEmptyRelDel)
	}

	code, filteredGraph := performJSON(t, srv, http.MethodGet, "/graph?label=users", nil)
	if code != 200 {
		t.Fatalf("filtered /graph failed: %d", code)
	}
	fNodes := filteredGraph["attach"].(map[string]any)["result"].(map[string]any)["Nodes"].([]any)
	if len(fNodes) != 4 {
		t.Fatalf("expected 4 users nodes from /graph?label=users, got %d", len(fNodes))
	}

	code, fieldPathResp := performJSON(t, srv, http.MethodPost, "/queryPath", map[string]any{
		"start_fields": []string{"users.id"},
		"end_fields":   []string{"categories.name"},
		"max":          10,
	})
	if code != 200 || len(fieldPathResp["attach"].(map[string]any)["result"].(map[string]any)["paths"].([]any)) == 0 {
		t.Fatalf("queryPath with start_fields/end_fields failed: code=%d body=%+v", code, fieldPathResp)
	}

	code, expResp := performJSON(t, srv, http.MethodGet, "/exportGraph", nil)
	if code != 200 {
		t.Fatalf("exportGraph failed: %d", code)
	}
	snapPayload := expResp["attach"].(map[string]any)["result"]

	freshMem := memory.NewEmptyMemoryStore()
	freshSrv := NewServer(&Dependencies{
		Config: &config.Config{StorageMode: config.StorageModeMemory, ServerAddr: ":0"},
		Graph:  freshMem,
		RDS:    freshMem,
	})
	code, impResp := performJSON(t, freshSrv, http.MethodPost, "/importGraph", snapPayload)
	if code != 200 {
		t.Fatalf("importGraph failed: %d body=%+v", code, impResp)
	}
	impObj := impResp["attach"].(map[string]any)["result"].(map[string]any)
	if int(impObj["imported_nodes"].(float64)) == 0 || int(impObj["imported_relations"].(float64)) == 0 {
		t.Fatalf("expected non-zero imported nodes and relations, got %+v", impObj)
	}

	// 8. DDL Import, Impact Analysis, & PostgreSQL Dialect SQL
	ddlStore := memory.NewEmptyMemoryStore()
	ddlSrv := NewServer(&Dependencies{
		Config: &config.Config{StorageMode: config.StorageModeMemory, ServerAddr: ":0"},
		Graph:  ddlStore,
		RDS:    ddlStore,
	})
	code, ddlResp := performJSON(t, ddlSrv, http.MethodPost, "/importDdl", map[string]any{
		"ddl": `
			CREATE TABLE customers (id BIGINT PRIMARY KEY, email VARCHAR(128) UNIQUE);
			CREATE TABLE contracts (id BIGINT PRIMARY KEY, customer_id BIGINT NOT NULL, title VARCHAR(64), FOREIGN KEY (customer_id) REFERENCES customers(id));
		`,
	})
	if code != 200 || len(ddlResp["attach"].(map[string]any)["result"].(map[string]any)["synced_tables"].([]any)) != 2 {
		t.Fatalf("importDdl failed: code=%d body=%+v", code, ddlResp)
	}

	code, pgPathResp := performJSON(t, ddlSrv, http.MethodPost, "/queryPath", map[string]any{
		"start_fields": []string{"customers.email"},
		"end_fields":   []string{"contracts.title"},
		"max":          6,
		"dialect":      "postgres",
	})
	pgSQL := pgPathResp["attach"].(map[string]any)["result"].(map[string]any)["sql"].(map[string]any)["sql"].(string)
	if code != 200 || !strings.Contains(pgSQL, `"customers" AS "t0"`) || !strings.Contains(pgSQL, "$1") {
		t.Fatalf("postgres queryPath failed: code=%d sql=%s", code, pgSQL)
	}

	code, impactResp := performJSON(t, srv, http.MethodPost, "/impactAnalysis", map[string]any{
		"field":     "users.id",
		"direction": "downstream",
		"max_depth": 3,
	})
	if code != 200 {
		t.Fatalf("impactAnalysis failed: code=%d body=%+v", code, impactResp)
	}
	impResObj := impactResp["attach"].(map[string]any)["result"].(map[string]any)
	if len(impResObj["impacted_tables"].([]any)) < 2 || len(impResObj["by_depth"].([]any)) == 0 {
		t.Fatalf("unexpected impactAnalysis result: %+v", impResObj)
	}

	// 9. Validation HTTP 400 status, inline/ALTER DDL import, and Request-ID sanitization
	badNodeCode, _ := performJSON(t, srv, http.MethodPost, "/matchNode", map[string]any{
		"label": "users; DROP TABLE x",
	})
	if badNodeCode != http.StatusBadRequest {
		t.Fatalf("expected 400 on invalid identifier in /matchNode, got %d", badNodeCode)
	}

	badRelCode, _ := performJSON(t, srv, http.MethodPost, "/setRelation", map[string]any{
		"id":         relID,
		"properties": map[string]string{"bad-key": "1"},
	})
	if badRelCode != http.StatusBadRequest {
		t.Fatalf("expected 400 on invalid property key in /setRelation, got %d", badRelCode)
	}

	alterStore := memory.NewEmptyMemoryStore()
	alterSrv := NewServer(&Dependencies{
		Config: &config.Config{StorageMode: config.StorageModeMemory, ServerAddr: ":0"},
		Graph:  alterStore,
		RDS:    alterStore,
	})
	code, alterDDLResp := performJSON(t, alterSrv, http.MethodPost, "/importDdl", map[string]any{
		"ddl": `
			CREATE TABLE orgs (id BIGINT PRIMARY KEY, title VARCHAR(64));
			CREATE TABLE repos (id BIGINT PRIMARY KEY, org_id BIGINT REFERENCES orgs(id), backup_org_id BIGINT);
			ALTER TABLE repos ADD CONSTRAINT fk_backup_org FOREIGN KEY (backup_org_id) REFERENCES orgs(id);
		`,
	})
	if code != http.StatusOK || len(alterDDLResp["attach"].(map[string]any)["result"].(map[string]any)["synced_tables"].([]any)) != 2 {
		t.Fatalf("inline/ALTER /importDdl failed: code=%d body=%+v", code, alterDDLResp)
	}

	wCRLF := ut.PerformRequest(srv.Engine, http.MethodGet, "/health", nil, ut.Header{Key: "X-Request-ID", Value: "bad\nheader"})
	if rid := wCRLF.Result().Header.Get("X-Request-ID"); rid == "" || strings.ContainsAny(rid, "\r\n") {
		t.Fatalf("expected sanitized X-Request-ID header, got %q", rid)
	}

	wsRaw := []byte("   \n")
	wWS := ut.PerformRequest(srv.Engine, http.MethodPost, "/matchNode", &ut.Body{Body: bytes.NewReader(wsRaw), Len: len(wsRaw)},
		ut.Header{Key: "Content-Type", Value: "application/json"})
	if wWS.Result().StatusCode() != http.StatusOK {
		t.Fatalf("expected 200 on whitespace-only /matchNode body, got %d (%s)", wWS.Result().StatusCode(), string(wWS.Result().Body()))
	}
}

func TestMCPStreamableHTTPEndpoints(t *testing.T) {
	mem := memory.NewMemoryStore()
	srv := NewServer(&Dependencies{
		Config: &config.Config{StorageMode: config.StorageModeMemory, ServerAddr: ":0"},
		Graph:  mem,
		RDS:    mem,
	})

	// 1. initialize
	code, initBody := performJSON(t, srv, http.MethodPost, "/mcp", map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
		"params":  map[string]any{"protocolVersion": "2025-03-26"},
	})
	if code != http.StatusOK || initBody["error"] != nil {
		t.Fatalf("POST /mcp initialize failed: code=%d body=%+v", code, initBody)
	}
	initRes := initBody["result"].(map[string]any)
	if initRes["protocolVersion"] != "2025-03-26" {
		t.Fatalf("unexpected protocolVersion: %+v", initRes)
	}

	// 2. Notification returns 202 Accepted with empty body
	notifRaw := []byte(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	wNotif := ut.PerformRequest(srv.Engine, http.MethodPost, "/mcp", &ut.Body{Body: bytes.NewReader(notifRaw), Len: len(notifRaw)},
		ut.Header{Key: "Content-Type", Value: "application/json"})
	if wNotif.Result().StatusCode() != http.StatusAccepted {
		t.Fatalf("expected 202 Accepted for notification, got %d", wNotif.Result().StatusCode())
	}

	// 3. tools/list & tools/call
	code, toolsBody := performJSON(t, srv, http.MethodPost, "/mcp", map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "tools/list",
	})
	toolsList := toolsBody["result"].(map[string]any)["tools"].([]any)
	if code != http.StatusOK || len(toolsList) != 10 {
		t.Fatalf("expected 10 tools on /mcp tools/list, got code=%d count=%d", code, len(toolsList))
	}

	code, callBody := performJSON(t, srv, http.MethodPost, "/mcp", map[string]any{
		"jsonrpc": "2.0",
		"id":      3,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "songkey_query_path",
			"arguments": map[string]any{
				"start_fields": []string{"users.id", "roles.id"},
				"end_fields":   []string{"user_roles.granted_at"},
				"max":          6,
				"dialect":      "postgres",
			},
		},
	})
	if code != http.StatusOK || callBody["error"] != nil {
		t.Fatalf("tools/call failed: code=%d body=%+v", code, callBody)
	}
	contentTxt := callBody["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(contentTxt, "$1") || !strings.Contains(contentTxt, "user_roles") {
		t.Fatalf("unexpected query_path tool text: %s", contentTxt)
	}

	// 4. resources/read & prompts/get
	code, resBody := performJSON(t, srv, http.MethodPost, "/mcp", map[string]any{
		"jsonrpc": "2.0",
		"id":      4,
		"method":  "resources/read",
		"params":  map[string]string{"uri": "songkey://graph/summary"},
	})
	if code != http.StatusOK || len(resBody["result"].(map[string]any)["contents"].([]any)) != 1 {
		t.Fatalf("resources/read failed: code=%d body=%+v", code, resBody)
	}

	code, promptBody := performJSON(t, srv, http.MethodPost, "/mcp", map[string]any{
		"jsonrpc": "2.0",
		"id":      5,
		"method":  "prompts/get",
		"params": map[string]any{
			"name":      "join_tables_sql",
			"arguments": map[string]string{"start_fields": "users.id", "end_fields": "orders.id"},
		},
	})
	if code != http.StatusOK || len(promptBody["result"].(map[string]any)["messages"].([]any)) == 0 {
		t.Fatalf("prompts/get failed: code=%d body=%+v", code, promptBody)
	}

	// 5. Malformed JSON -> 400 Parse Error (-32700)
	badRaw := []byte(`{not json`)
	wBad := ut.PerformRequest(srv.Engine, http.MethodPost, "/mcp", &ut.Body{Body: bytes.NewReader(badRaw), Len: len(badRaw)},
		ut.Header{Key: "Content-Type", Value: "application/json"})
	if wBad.Result().StatusCode() != http.StatusBadRequest {
		t.Fatalf("expected 400 for malformed JSON on /mcp, got %d", wBad.Result().StatusCode())
	}
	var badParsed map[string]any
	_ = json.Unmarshal(wBad.Result().Body(), &badParsed)
	if badParsed["error"].(map[string]any)["code"] != float64(-32700) {
		t.Fatalf("expected -32700 parse error code, got %+v", badParsed)
	}

	// 6. GET /mcp -> 405, DELETE /mcp -> 204, OPTIONS /mcp CORS headers
	wGet := ut.PerformRequest(srv.Engine, http.MethodGet, "/mcp", nil)
	if wGet.Result().StatusCode() != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 for GET /mcp, got %d", wGet.Result().StatusCode())
	}
	wDel := ut.PerformRequest(srv.Engine, http.MethodDelete, "/mcp", nil)
	if wDel.Result().StatusCode() != http.StatusNoContent {
		t.Fatalf("expected 204 for DELETE /mcp, got %d", wDel.Result().StatusCode())
	}
	wOpt := ut.PerformRequest(srv.Engine, http.MethodOptions, "/mcp", nil)
	allowHdrs := wOpt.Result().Header.Get("Access-Control-Allow-Headers")
	if !strings.Contains(allowHdrs, "Mcp-Session-Id") || !strings.Contains(allowHdrs, "MCP-Protocol-Version") {
		t.Fatalf("expected MCP CORS headers, got %q", allowHdrs)
	}
}

func TestClearGraphAndReplaceImportHTTPEndpoints(t *testing.T) {
	mem := memory.NewMemoryStore()
	srv := NewServer(&Dependencies{
		Config: &config.Config{StorageMode: config.StorageModeMemory, ServerAddr: ":0"},
		Graph:  mem,
		RDS:    mem,
	})

	// 1. Replace graph via ?mode=replace query param
	code, repBody := performJSON(t, srv, http.MethodPost, "/importGraph?mode=replace", map[string]any{
		"nodes": []map[string]any{
			{"id": 1, "label": "docs", "name": "id", "unique": true},
			{"id": 2, "label": "docs", "name": "title"},
		},
		"relations": []map[string]any{
			{"from_node": map[string]any{"id": 1}, "to_node": map[string]any{"id": 2}, "type": "SAME_TABLE"},
		},
	})
	if code != http.StatusOK || repBody["status_code"] != float64(200) {
		t.Fatalf("POST /importGraph?mode=replace failed: code=%d body=%+v", code, repBody)
	}
	_, gAfterRep := performJSON(t, srv, http.MethodGet, "/graph", nil)
	repNodes := gAfterRep["attach"].(map[string]any)["result"].(map[string]any)["Nodes"].([]any)
	if len(repNodes) != 2 {
		t.Fatalf("expected 2 nodes after replace import, got %d", len(repNodes))
	}

	// 2. Clear graph via POST /clearGraph
	code, clrBody := performJSON(t, srv, http.MethodPost, "/clearGraph", map[string]any{})
	if code != http.StatusOK || clrBody["status_code"] != float64(200) {
		t.Fatalf("POST /clearGraph failed: code=%d body=%+v", code, clrBody)
	}
	clrRes := clrBody["attach"].(map[string]any)["result"].(map[string]any)
	if clrRes["deleted_nodes"] != float64(2) || clrRes["deleted_relations"] != float64(1) {
		t.Fatalf("unexpected /clearGraph counts: %+v", clrRes)
	}
	_, gAfterClear := performJSON(t, srv, http.MethodGet, "/graph", nil)
	clrNodes := gAfterClear["attach"].(map[string]any)["result"].(map[string]any)["Nodes"].([]any)
	if len(clrNodes) != 0 {
		t.Fatalf("expected 0 nodes after /clearGraph, got %d", len(clrNodes))
	}

	// 3. Create relation by (label, name) without numeric IDs
	mem2 := memory.NewMemoryStore()
	srv2 := NewServer(&Dependencies{
		Config: &config.Config{StorageMode: config.StorageModeMemory, ServerAddr: ":0"},
		Graph:  mem2,
		RDS:    mem2,
	})
	code, lnkBody := performJSON(t, srv2, http.MethodPost, "/createRelation", map[string]any{
		"from_node": map[string]any{"label": "orders", "name": "order_no"},
		"to_node":   map[string]any{"label": "users", "name": "email"},
		"type":      "CUSTOM_LINK",
	})
	if code != http.StatusOK || lnkBody["status_code"] != float64(200) {
		t.Fatalf("POST /createRelation by (label, name) failed: code=%d body=%+v", code, lnkBody)
	}
	codeSetRel, setRelBody := performJSON(t, srv2, http.MethodPost, "/setRelation", map[string]any{
		"from_node":  map[string]any{"label": "orders", "name": "order_no"},
		"to_node":    map[string]any{"label": "users", "name": "email"},
		"type":       "CUSTOM_LINK",
		"properties": map[string]string{"note": "v2"},
	})
	if codeSetRel != http.StatusOK || setRelBody["status_code"] != float64(200) {
		t.Fatalf("POST /setRelation by selector failed: code=%d body=%+v", codeSetRel, setRelBody)
	}
	codeBadSetRel, _ := performJSON(t, srv2, http.MethodPost, "/setRelation", map[string]any{
		"properties": map[string]string{"note": "x"},
	})
	if codeBadSetRel != http.StatusBadRequest {
		t.Fatalf("expected 400 on POST /setRelation without id or selector, got %d", codeBadSetRel)
	}

	// 4. Update node by (label, name) without numeric ID, reject negative degree, and verify nosniff header
	code, updBody := performJSON(t, srv2, http.MethodPost, "/setNode", []map[string]any{
		{"label": "orders", "name": "total_amount", "degree": 2},
	})
	if code != http.StatusOK || updBody["status_code"] != float64(200) {
		t.Fatalf("POST /setNode by (label, name) failed: code=%d body=%+v", code, updBody)
	}
	codeBadDeg, _ := performJSON(t, srv2, http.MethodPost, "/createNode", []map[string]any{
		{"label": "orders", "name": "bad_deg", "degree": -1},
	})
	if codeBadDeg != http.StatusBadRequest {
		t.Fatalf("expected 400 on negative degree in POST /createNode, got %d", codeBadDeg)
	}
	wNosniff := ut.PerformRequest(srv2.Engine, http.MethodGet, "/health", nil)
	if wNosniff.Result().Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("expected X-Content-Type-Options: nosniff, got %q", wNosniff.Result().Header.Get("X-Content-Type-Options"))
	}

	// 5. Partial POST /setNode & POST /setRelation omit unique / to_node_is_unique without clobbering true,
	//    while explicit false overrides unique=true and to_node_is_unique=true.
	_, uNameMatch := performJSON(t, srv2, http.MethodPost, "/matchNode", map[string]any{
		"label": "users",
		"name":  "username",
	})
	uNameNode := uNameMatch["attach"].(map[string]any)["result"].(map[string]any)["Nodes"].([]any)[0].(map[string]any)
	uNameID := int64(uNameNode["id"].(float64))
	if uNameNode["unique"] != true {
		t.Fatalf("expected demo users.username to start unique=true, got %+v", uNameNode)
	}
	code, updPartialNode := performJSON(t, srv2, http.MethodPost, "/setNode", []map[string]any{
		{"id": uNameID, "degree": 2},
	})
	if code != http.StatusOK || updPartialNode["attach"].(map[string]any)["result"].([]any)[0].(map[string]any)["Nodes"].([]any)[0].(map[string]any)["unique"] != true {
		t.Fatalf("expected omitted unique in POST /setNode to preserve true, got %+v", updPartialNode)
	}
	code, updFalseNode := performJSON(t, srv2, http.MethodPost, "/setNode", []map[string]any{
		{"id": uNameID, "unique": false},
	})
	if code != http.StatusOK || updFalseNode["attach"].(map[string]any)["result"].([]any)[0].(map[string]any)["Nodes"].([]any)[0].(map[string]any)["unique"] != false {
		t.Fatalf("expected explicit unique=false in POST /setNode to set false, got %+v", updFalseNode)
	}

	// Restore users.username unique=true to verify CreateRelation explicit false vs omitted true inheritance
	_, _ = performJSON(t, srv2, http.MethodPost, "/setNode", []map[string]any{
		{"id": uNameID, "unique": true},
	})
	code, crFalse := performJSON(t, srv2, http.MethodPost, "/createRelation", map[string]any{
		"from_node":         map[string]any{"label": "orders", "name": "order_no"},
		"to_node":           map[string]any{"label": "users", "name": "username"},
		"type":              "EXPLICIT_FALSE_REL",
		"to_node_is_unique": false,
	})
	if code != http.StatusOK {
		t.Fatalf("createRelation EXPLICIT_FALSE_REL failed: %d %+v", code, crFalse)
	}
	expFalseRel := crFalse["attach"].(map[string]any)["result"].(map[string]any)["Relations"].([]any)[0].(map[string]any)
	if expFalseRel["to_node_is_unique"] != false {
		t.Fatalf("expected explicit to_node_is_unique=false honored on unique target, got %+v", expFalseRel)
	}

	_, orderNoMatch := performJSON(t, srv2, http.MethodPost, "/matchNode", map[string]any{
		"label": "orders",
		"name":  "order_no",
	})
	orderNoID := int64(orderNoMatch["attach"].(map[string]any)["result"].(map[string]any)["Nodes"].([]any)[0].(map[string]any)["id"].(float64))
	code, crOmit := performJSON(t, srv2, http.MethodPost, "/createRelation", map[string]any{
		"from_node": map[string]any{"id": orderNoID},
		"to_node":   map[string]any{"id": uNameID},
		"type":      "OMIT_UNIQUE_REL",
	})
	if code != http.StatusOK {
		t.Fatalf("createRelation OMIT_UNIQUE_REL failed: %d %+v", code, crOmit)
	}
	omitRel := crOmit["attach"].(map[string]any)["result"].(map[string]any)["Relations"].([]any)[0].(map[string]any)
	omitRelID := int64(omitRel["id"].(float64))
	if omitRel["to_node_is_unique"] != true {
		t.Fatalf("expected omitted to_node_is_unique with numeric id to inherit live unique=true, got %+v", omitRel)
	}

	// Partial POST /setRelation omitting to_node_is_unique preserves true; explicit false sets false
	code, srOmit := performJSON(t, srv2, http.MethodPost, "/setRelation", map[string]any{
		"id":         omitRelID,
		"properties": map[string]string{"note": "keep_uni"},
	})
	if code != http.StatusOK || srOmit["attach"].(map[string]any)["result"].(map[string]any)["Relations"].([]any)[0].(map[string]any)["to_node_is_unique"] != true {
		t.Fatalf("expected omitted to_node_is_unique in POST /setRelation to preserve true, got %+v", srOmit)
	}
	code, srFalse := performJSON(t, srv2, http.MethodPost, "/setRelation", map[string]any{
		"id":                omitRelID,
		"to_node_is_unique": false,
	})
	if code != http.StatusOK || srFalse["attach"].(map[string]any)["result"].(map[string]any)["Relations"].([]any)[0].(map[string]any)["to_node_is_unique"] != false {
		t.Fatalf("expected explicit to_node_is_unique=false in POST /setRelation to set false, got %+v", srFalse)
	}

	// 6. Negative degree on /matchNode and /deleteNodes returns 400; /syncRdsToGraph with nil RDS returns 503
	codeNegMatch, _ := performJSON(t, srv2, http.MethodPost, "/matchNode", map[string]any{
		"label":  "orders",
		"degree": -1,
	})
	if codeNegMatch != http.StatusBadRequest {
		t.Fatalf("expected 400 on negative degree in POST /matchNode, got %d", codeNegMatch)
	}
	codeNegDel, _ := performJSON(t, srv2, http.MethodPost, "/deleteNodes", []map[string]any{
		{"label": "orders", "degree": -1},
	})
	if codeNegDel != http.StatusBadRequest {
		t.Fatalf("expected 400 on negative degree in POST /deleteNodes, got %d", codeNegDel)
	}
	codeNegMatchRel, _ := performJSON(t, srv2, http.MethodPost, "/matchRelation", map[string]any{
		"from_node": map[string]any{"label": "orders", "degree": -1},
	})
	if codeNegMatchRel != http.StatusBadRequest {
		t.Fatalf("expected 400 on negative from_node degree in POST /matchRelation, got %d", codeNegMatchRel)
	}
	codeNegSetRel, _ := performJSON(t, srv2, http.MethodPost, "/setRelation", map[string]any{
		"from_node":  map[string]any{"label": "orders", "degree": -1},
		"properties": map[string]string{"note": "x"},
	})
	if codeNegSetRel != http.StatusBadRequest {
		t.Fatalf("expected 400 on negative from_node degree in POST /setRelation, got %d", codeNegSetRel)
	}
	codeNegDelRel, _ := performJSON(t, srv2, http.MethodPost, "/deleteRelations", map[string]any{
		"relations": []map[string]any{
			{"from_node": map[string]any{"label": "orders", "degree": -1}},
		},
	})
	if codeNegDelRel != http.StatusBadRequest {
		t.Fatalf("expected 400 on negative from_node degree in POST /deleteRelations, got %d", codeNegDelRel)
	}
	srvNoRDS := NewServer(&Dependencies{
		Config: &config.Config{StorageMode: config.StorageModeMemory, ServerAddr: ":0"},
		Graph:  mem2,
		RDS:    nil,
	})
	codeNoRDS, _ := performJSON(t, srvNoRDS, http.MethodPost, "/syncRdsToGraph", map[string]any{})
	if codeNoRDS != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 on POST /syncRdsToGraph when RDS is nil, got %d", codeNoRDS)
	}
}
