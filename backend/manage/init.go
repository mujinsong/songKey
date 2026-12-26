package manage

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"songKey/global"
	"songKey/resource"
	"strings"
)

// ValidateQueryPathTemplate verifies that a Cypher path query template is non-empty,
// contains the hop-range placeholder %s, and does not produce format errors when formatted.
func ValidateQueryPathTemplate(tmpl string) error {
	if strings.TrimSpace(tmpl) == "" {
		return fmt.Errorf("query cypher template must not be empty")
	}
	if !strings.Contains(tmpl, "%s") {
		return fmt.Errorf("query cypher template must contain %%s hop range placeholder")
	}
	if strings.Contains(fmt.Sprintf(tmpl, "1..6"), "%!") {
		return fmt.Errorf("query cypher template contains invalid or extra format verbs")
	}
	return nil
}

// InitGlobalMap initializes Cypher query templates from embedded defaults and optional external overrides.
func InitGlobalMap() error {
	cypherSection := map[string]interface{}{
		"QueryPathContent": resource.QueryPathCypher,
	}
	global.KVMap = map[string]interface{}{
		"cypher": cypherSection,
	}

	if global.ActiveConfig != nil && global.ActiveConfig.QueryCypherPath != "" {
		content, err := os.ReadFile(global.ActiveConfig.QueryCypherPath)
		if err != nil {
			return fmt.Errorf("read custom query cypher %q: %w", global.ActiveConfig.QueryCypherPath, err)
		}
		tmpl := string(content)
		if err := ValidateQueryPathTemplate(tmpl); err != nil {
			return fmt.Errorf("invalid custom query cypher %q: %w", global.ActiveConfig.QueryCypherPath, err)
		}
		cypherSection["QueryPathContent"] = tmpl
		return nil
	}

	// Optional external CypherMap.json if provided via env; preserve QueryPathContent unless QueryPath file overrides it.
	if mapPath := os.Getenv("SONGKEY_CYPHER_MAP_PATH"); mapPath != "" {
		byteValue, err := os.ReadFile(mapPath)
		if err != nil {
			return fmt.Errorf("read cypher map %q: %w", mapPath, err)
		}
		var external map[string]interface{}
		if err := json.Unmarshal(byteValue, &external); err != nil {
			return fmt.Errorf("unmarshal cypher map %q: %w", mapPath, err)
		}
		for k, v := range external {
			if k == "cypher" {
				if extCypher, ok := v.(map[string]interface{}); ok {
					for ck, cv := range extCypher {
						cypherSection[ck] = cv
					}
					if qp, ok := extCypher["QueryPath"].(string); ok && qp != "" {
						readTarget := qp
						if !filepath.IsAbs(qp) {
							relCandidate := filepath.Join(filepath.Dir(mapPath), qp)
							if _, statErr := os.Stat(relCandidate); statErr == nil {
								readTarget = relCandidate
							}
						}
						content, err := os.ReadFile(readTarget)
						if err != nil {
							return fmt.Errorf("read cypher QueryPath %q from %q: %w", qp, mapPath, err)
						}
						tmpl := string(content)
						if err := ValidateQueryPathTemplate(tmpl); err != nil {
							return fmt.Errorf("invalid cypher QueryPath %q from %q: %w", qp, mapPath, err)
						}
						cypherSection["QueryPathContent"] = tmpl
					} else if inlineContent, ok := extCypher["QueryPathContent"].(string); ok {
						if err := ValidateQueryPathTemplate(inlineContent); err != nil {
							return fmt.Errorf("invalid inline QueryPathContent in %q: %w", mapPath, err)
						}
					}
				}
				continue
			}
			global.KVMap[k] = v
		}
	}
	return nil
}
