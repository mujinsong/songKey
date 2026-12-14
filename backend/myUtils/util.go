package myUtils

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"regexp"
	"songKey/domain"
	"strings"
)

// ErrInvalidIdentifier indicates an invalid Cypher or SQL identifier.
var ErrInvalidIdentifier = errors.New("invalid identifier")

var validIdentRegexp = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)

// IsEmpty returns true if s is empty or consists solely of whitespace.
func IsEmpty(str string) bool {
	return len(strings.TrimSpace(str)) == 0
}

// ValidateIdentifier ensures a Cypher/SQL identifier (table, column, label, relation type, or property key)
// matches ^[a-zA-Z_][a-zA-Z0-9_]*$ and has length <= 128.
func ValidateIdentifier(ident string) error {
	if ident == "" || len(ident) > 128 || !validIdentRegexp.MatchString(ident) {
		return fmt.Errorf("%w %q: must match ^[a-zA-Z_][a-zA-Z0-9_]*$", ErrInvalidIdentifier, ident)
	}
	return nil
}

// NodesGet unmarshals a JSON array (or single JSON object) of nodes cleanly,
// preserving explicit id:0 and defaulting omitted id to -1.
func NodesGet(body []byte) ([]*domain.Node, error) {
	trimmed := strings.TrimSpace(string(body))
	if trimmed == "" {
		return nil, fmt.Errorf("empty request body")
	}
	if strings.HasPrefix(trimmed, "{") {
		node := domain.NewNode()
		if err := json.Unmarshal([]byte(trimmed), node); err != nil {
			log.Println("NodesGet-unmarshal-single-err:", err)
			return nil, err
		}
		return []*domain.Node{node}, nil
	}

	var nodes []*domain.Node
	if err := json.Unmarshal([]byte(trimmed), &nodes); err != nil {
		log.Println("NodesGet-unmarshal-err:", err)
		return nil, err
	}
	for i := range nodes {
		if nodes[i] == nil {
			nodes[i] = domain.NewNode()
		} else {
			nodes[i].Normalize()
		}
	}
	return nodes, nil
}
