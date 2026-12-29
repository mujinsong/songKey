package manage

import (
	"os"
	"path/filepath"
	"songKey/config"
	"songKey/global"
	"songKey/resource"
	"strings"
	"testing"
)

func saveManageGlobals(t *testing.T) {
	t.Helper()
	prevKV := global.KVMap
	prevCfg := global.ActiveConfig
	prevEnv, hadEnv := os.LookupEnv("SONGKEY_CYPHER_MAP_PATH")
	t.Cleanup(func() {
		global.KVMap = prevKV
		global.ActiveConfig = prevCfg
		if hadEnv {
			_ = os.Setenv("SONGKEY_CYPHER_MAP_PATH", prevEnv)
		} else {
			_ = os.Unsetenv("SONGKEY_CYPHER_MAP_PATH")
		}
	})
}

func TestInitGlobalMapDefault(t *testing.T) {
	saveManageGlobals(t)
	global.ActiveConfig = nil
	_ = os.Unsetenv("SONGKEY_CYPHER_MAP_PATH")

	if err := InitGlobalMap(); err != nil {
		t.Fatalf("InitGlobalMap default failed: %v", err)
	}
	sec := global.KVMap["cypher"].(map[string]interface{})
	if got := sec["QueryPathContent"].(string); got != resource.QueryPathCypher {
		t.Fatalf("expected embedded QueryPathCypher, got %q", got)
	}
}

func TestInitGlobalMapQueryCypherPathAndValidation(t *testing.T) {
	saveManageGlobals(t)
	_ = os.Unsetenv("SONGKEY_CYPHER_MAP_PATH")
	dir := t.TempDir()

	validPath := filepath.Join(dir, "valid.cypher")
	validTmpl := "MATCH p = (a)-[*%s]->(b) RETURN p"
	if err := os.WriteFile(validPath, []byte(validTmpl), 0o600); err != nil {
		t.Fatalf("write valid cypher: %v", err)
	}
	global.ActiveConfig = &config.Config{QueryCypherPath: validPath}
	if err := InitGlobalMap(); err != nil {
		t.Fatalf("expected valid QueryCypherPath to succeed, got %v", err)
	}
	sec := global.KVMap["cypher"].(map[string]interface{})
	if sec["QueryPathContent"].(string) != validTmpl {
		t.Fatalf("unexpected QueryPathContent: %q", sec["QueryPathContent"])
	}

	missingVerb := filepath.Join(dir, "missing.cypher")
	if err := os.WriteFile(missingVerb, []byte("MATCH p = (a)-[*1..3]->(b) RETURN p"), 0o600); err != nil {
		t.Fatalf("write missing verb cypher: %v", err)
	}
	global.ActiveConfig = &config.Config{QueryCypherPath: missingVerb}
	if err := InitGlobalMap(); err == nil {
		t.Fatalf("expected error for template missing %%s placeholder")
	}

	extraVerb := filepath.Join(dir, "extra.cypher")
	if err := os.WriteFile(extraVerb, []byte("MATCH p = (a)-[*%s]->(b) WHERE b.k = '%s' RETURN p"), 0o600); err != nil {
		t.Fatalf("write extra verb cypher: %v", err)
	}
	global.ActiveConfig = &config.Config{QueryCypherPath: extraVerb}
	if err := InitGlobalMap(); err == nil {
		t.Fatalf("expected error for template with extra %%s verb")
	}
}

func TestInitGlobalMapRelativeQueryPathFromMapDir(t *testing.T) {
	saveManageGlobals(t)
	global.ActiveConfig = nil

	mapDir := t.TempDir()
	subDir := filepath.Join(mapDir, "sub")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatalf("mkdir sub: %v", err)
	}
	customTmpl := "MATCH path = (s)-[*%s]->(t) RETURN path"
	if err := os.WriteFile(filepath.Join(subDir, "custom.cypher"), []byte(customTmpl), 0o600); err != nil {
		t.Fatalf("write custom.cypher: %v", err)
	}
	mapPath := filepath.Join(mapDir, "CypherMap.json")
	mapJSON := `{"cypher":{"QueryPath":"sub/custom.cypher"}}`
	if err := os.WriteFile(mapPath, []byte(mapJSON), 0o600); err != nil {
		t.Fatalf("write CypherMap.json: %v", err)
	}

	otherCWD := t.TempDir()
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	if err := os.Chdir(otherCWD); err != nil {
		t.Fatalf("chdir: %v", err)
	}
	t.Cleanup(func() {
		_ = os.Chdir(origWD)
	})

	_ = os.Setenv("SONGKEY_CYPHER_MAP_PATH", mapPath)
	if err := InitGlobalMap(); err != nil {
		t.Fatalf("InitGlobalMap with relative QueryPath failed: %v", err)
	}
	sec := global.KVMap["cypher"].(map[string]interface{})
	if got := sec["QueryPathContent"].(string); !strings.Contains(got, "MATCH path = (s)-[*%s]->(t)") {
		t.Fatalf("expected relative custom template loaded, got %q", got)
	}

	// Inline QueryPathContent validation failure
	badInline := filepath.Join(mapDir, "BadInline.json")
	if err := os.WriteFile(badInline, []byte(`{"cypher":{"QueryPathContent":"MATCH (n) RETURN n"}}`), 0o600); err != nil {
		t.Fatalf("write BadInline.json: %v", err)
	}
	_ = os.Setenv("SONGKEY_CYPHER_MAP_PATH", badInline)
	if err := InitGlobalMap(); err == nil {
		t.Fatalf("expected error for invalid inline QueryPathContent")
	}
}

func TestInitGlobalMapBundledResourceCypherMapJSON(t *testing.T) {
	saveManageGlobals(t)
	global.ActiveConfig = nil
	_ = os.Setenv("SONGKEY_CYPHER_MAP_PATH", filepath.Join("..", "resource", "CypherMap.json"))

	if err := InitGlobalMap(); err != nil {
		t.Fatalf("InitGlobalMap with bundled resource/CypherMap.json failed: %v", err)
	}
	sec := global.KVMap["cypher"].(map[string]interface{})
	if got := sec["QueryPathContent"].(string); got != resource.QueryPathCypher {
		t.Fatalf("expected bundled QueryPathCypher loaded, got %q", got)
	}
}
