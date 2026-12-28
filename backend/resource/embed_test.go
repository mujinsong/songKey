package resource

import (
	"fmt"
	"strings"
	"testing"
)

func TestEmbeddedQueryPathCypherTemplate(t *testing.T) {
	if strings.TrimSpace(QueryPathCypher) == "" {
		t.Fatalf("QueryPathCypher must not be empty")
	}
	for _, token := range []string{"$startIds", "$endIds", "$limit", "%s"} {
		if !strings.Contains(QueryPathCypher, token) {
			t.Fatalf("QueryPathCypher missing expected placeholder %q:\n%s", token, QueryPathCypher)
		}
	}
	rendered := fmt.Sprintf(QueryPathCypher, "1..6")
	if !strings.Contains(rendered, "1..6") || strings.Contains(rendered, "%!") {
		t.Fatalf("rendered QueryPathCypher invalid:\n%s", rendered)
	}
}
