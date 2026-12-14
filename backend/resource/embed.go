package resource

import _ "embed"

// QueryPathCypher embeds the default Cypher path query template.
//
//go:embed QueryPath.cypher
var QueryPathCypher string
