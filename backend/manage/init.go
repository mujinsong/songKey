package manage

import (
	"encoding/json"
	"fmt"
	"os"
	"songKey/global"
	"songKey/resource"
)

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
		cypherSection["QueryPathContent"] = string(content)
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
						content, err := os.ReadFile(qp)
						if err != nil {
							return fmt.Errorf("read cypher QueryPath %q from %q: %w", qp, mapPath, err)
						}
						cypherSection["QueryPathContent"] = string(content)
					}
				}
				continue
			}
			global.KVMap[k] = v
		}
	}
	return nil
}
