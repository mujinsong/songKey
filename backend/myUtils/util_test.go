package myUtils

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/ut"
)

func TestValidateIdentifierAndIsEmpty(t *testing.T) {
	if !IsEmpty("") || !IsEmpty("   \t\n ") {
		t.Fatalf("expected empty/whitespace strings to be IsEmpty")
	}
	if IsEmpty("users") {
		t.Fatalf("expected non-empty string not IsEmpty")
	}

	for _, valid := range []string{"users", "user_roles", "_tmp1", "A123"} {
		if err := ValidateIdentifier(valid); err != nil {
			t.Fatalf("expected %q valid, got error: %v", valid, err)
		}
	}
	for _, invalid := range []string{"", "1users", "users-1", "users; DROP TABLE", "a.b", strings.Repeat("a", 129)} {
		err := ValidateIdentifier(invalid)
		if err == nil {
			t.Fatalf("expected %q to be rejected", invalid)
		}
		if !errors.Is(err, ErrInvalidIdentifier) {
			t.Fatalf("expected ErrInvalidIdentifier for %q, got %v", invalid, err)
		}
	}
}

func TestNodesGetSingleArrayAndDefaultIDs(t *testing.T) {
	single, err := NodesGet([]byte(`{"label":"users","name":"email"}`))
	if err != nil || len(single) != 1 {
		t.Fatalf("expected 1 node from single object, got len=%d err=%v", len(single), err)
	}
	if single[0].Id != -1 || single[0].Properties["name"] != "email" {
		t.Fatalf("unexpected single node: %+v", single[0])
	}

	arr, err := NodesGet([]byte(`[{"id":0,"label":"users","name":"id"},{"label":"orders","name":"id","degree":2}]`))
	if err != nil || len(arr) != 2 {
		t.Fatalf("expected 2 nodes, got len=%d err=%v", len(arr), err)
	}
	if arr[0].Id != 0 || arr[1].Id != -1 || arr[1].Degree != 2 {
		t.Fatalf("unexpected array nodes: %+v %+v", arr[0], arr[1])
	}

	if _, err := NodesGet([]byte("   ")); err == nil {
		t.Fatalf("expected error on empty body")
	}
}

func TestGlobalErrorHandlerAndRequestLoggerMiddleware(t *testing.T) {
	h := server.Default(server.WithHostPorts(":0"))
	h.Use(RequestLoggerMiddleware)
	h.Use(GlobalErrorHandler)
	h.GET("/unwrapped-err", func(ctx context.Context, c *app.RequestContext) {
		_ = c.Error(errors.New("plain unwrapped error"))
	})
	h.GET("/ok", func(ctx context.Context, c *app.RequestContext) {
		c.String(http.StatusOK, "ok")
	})

	wErr := ut.PerformRequest(h.Engine, http.MethodGet, "/unwrapped-err", nil)
	if wErr.Result().StatusCode() != http.StatusBadRequest {
		t.Fatalf("expected 400 from GlobalErrorHandler without panic, got %d", wErr.Result().StatusCode())
	}
	if !strings.Contains(string(wErr.Result().Body()), "plain unwrapped error") {
		t.Fatalf("expected error message in body, got %s", string(wErr.Result().Body()))
	}

	wEcho := ut.PerformRequest(h.Engine, http.MethodGet, "/ok", nil, ut.Header{Key: "X-Request-ID", Value: "custom-req-id"})
	if wEcho.Result().Header.Get("X-Request-ID") != "custom-req-id" {
		t.Fatalf("expected echoed X-Request-ID, got %q", wEcho.Result().Header.Get("X-Request-ID"))
	}

	wGen := ut.PerformRequest(h.Engine, http.MethodGet, "/ok", nil)
	if wGen.Result().Header.Get("X-Request-ID") == "" {
		t.Fatalf("expected generated X-Request-ID")
	}

	wCRLF := ut.PerformRequest(h.Engine, http.MethodGet, "/ok", nil, ut.Header{Key: "X-Request-ID", Value: "bad\r\nid"})
	gotCRLF := wCRLF.Result().Header.Get("X-Request-ID")
	if gotCRLF == "" || strings.ContainsAny(gotCRLF, "\r\n") || gotCRLF == "bad\r\nid" {
		t.Fatalf("expected unsafe X-Request-ID to be replaced, got %q", gotCRLF)
	}

	wLong := ut.PerformRequest(h.Engine, http.MethodGet, "/ok", nil, ut.Header{Key: "X-Request-ID", Value: strings.Repeat("x", 129)})
	if got := wLong.Result().Header.Get("X-Request-ID"); len(got) == 129 || got == "" {
		t.Fatalf("expected oversized X-Request-ID to be replaced, got len=%d", len(got))
	}
}
