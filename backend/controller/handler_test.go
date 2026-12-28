package controller

import (
	"context"
	"encoding/json"
	"songKey/dao/memory"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"
)

func TestHandlerHealthModes(t *testing.T) {
	ctx := context.Background()
	mem := memory.NewMemoryStore()

	// 1. Full healthy mode (graph + RDS)
	hFull := NewHandler(mem, mem, "memory")
	var rc1 app.RequestContext
	hFull.Health(ctx, &rc1)
	var r1 struct {
		Attach map[string]any `json:"attach"`
	}
	if err := json.Unmarshal(rc1.Response.Body(), &r1); err != nil {
		t.Fatalf("unmarshal full health: %v", err)
	}
	if r1.Attach["status"] != "healthy" || r1.Attach["graph_ok"] != true || r1.Attach["rds_ok"] != true {
		t.Fatalf("expected healthy full status, got %+v", r1.Attach)
	}

	// 2. RDSOptional graph-only healthy mode
	hOpt := NewHandler(mem, nil, "neo4j")
	hOpt.SetRDSOptional(true)
	var rc2 app.RequestContext
	hOpt.Health(ctx, &rc2)
	var r2 struct {
		Attach map[string]any `json:"attach"`
	}
	if err := json.Unmarshal(rc2.Response.Body(), &r2); err != nil {
		t.Fatalf("unmarshal optional health: %v", err)
	}
	if r2.Attach["status"] != "healthy" || r2.Attach["rds_optional"] != true {
		t.Fatalf("expected healthy optional-RDS status, got %+v", r2.Attach)
	}
	if _, hasErr := r2.Attach["rds_error"]; hasErr {
		t.Fatalf("expected no rds_error when RDSOptional=true, got %+v", r2.Attach)
	}
	if !hOpt.MCP.RDSOptional {
		t.Fatalf("expected SetRDSOptional to propagate to embedded MCP server")
	}

	// 3. Degraded mode (RDS nil, RDSOptional false)
	hDeg := NewHandler(mem, nil, "neo4j")
	var rc3 app.RequestContext
	hDeg.Health(ctx, &rc3)
	var r3 struct {
		Attach map[string]any `json:"attach"`
	}
	if err := json.Unmarshal(rc3.Response.Body(), &r3); err != nil {
		t.Fatalf("unmarshal degraded health: %v", err)
	}
	if r3.Attach["status"] != "degraded" || r3.Attach["rds_error"] == nil {
		t.Fatalf("expected degraded status with rds_error, got %+v", r3.Attach)
	}
}

func TestHasJSONBody(t *testing.T) {
	cases := []struct {
		body string
		want bool
	}{
		{"", false},
		{"   \n\t ", false},
		{"null", false},
		{" null ", false},
		{"{}", true},
		{"[]", true},
		{`{"a":1}`, true},
	}
	for _, tc := range cases {
		if got := hasJSONBody([]byte(tc.body)); got != tc.want {
			t.Fatalf("hasJSONBody(%q) = %v, want %v", tc.body, got, tc.want)
		}
	}
}
