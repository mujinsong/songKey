package services

import (
	"context"
	"fmt"
	"songKey/dao"
	"songKey/domain"
	"songKey/global"
)

// CreateNode creates a graph node using global.Graph.
func CreateNode(node *domain.Node) (*domain.Result, error) {
	return CreateNodeWithStore(context.Background(), global.Graph, node)
}

// CreateNodeWithStore creates a graph node via the supplied GraphStore.
func CreateNodeWithStore(ctx context.Context, store dao.GraphStore, node *domain.Node) (*domain.Result, error) {
	if store == nil {
		return nil, fmt.Errorf("graph store is not initialized")
	}
	return store.CreateNode(ctx, node)
}

// SetNode updates a graph node using global.Graph.
func SetNode(node *domain.Node) (*domain.Result, error) {
	return SetNodeWithStore(context.Background(), global.Graph, node)
}

// SetNodeWithStore updates a graph node via the supplied GraphStore.
func SetNodeWithStore(ctx context.Context, store dao.GraphStore, node *domain.Node) (*domain.Result, error) {
	if store == nil {
		return nil, fmt.Errorf("graph store is not initialized")
	}
	return store.SetNode(ctx, node)
}

// MatchNode finds matching nodes using global.Graph.
func MatchNode(node *domain.Node) (*domain.Result, error) {
	return MatchNodeWithStore(context.Background(), global.Graph, node)
}

// MatchNodeWithStore finds matching nodes via the supplied GraphStore.
func MatchNodeWithStore(ctx context.Context, store dao.GraphStore, node *domain.Node) (*domain.Result, error) {
	if store == nil {
		return nil, fmt.Errorf("graph store is not initialized")
	}
	return store.MatchNode(ctx, node)
}

// DeleteNode deletes matching nodes (and their incident relations) using global.Graph.
func DeleteNode(nodes []*domain.Node) (*domain.Result, error) {
	return DeleteNodesWithStore(context.Background(), global.Graph, nodes)
}

// DeleteNodesWithStore deletes matching nodes via the supplied GraphStore.
func DeleteNodesWithStore(ctx context.Context, store dao.GraphStore, nodes []*domain.Node) (*domain.Result, error) {
	if store == nil {
		return nil, fmt.Errorf("graph store is not initialized")
	}
	if len(nodes) == 0 {
		return nil, domain.ErrEmptySelector
	}
	for _, n := range nodes {
		if !n.HasSelector() {
			return nil, domain.ErrEmptySelector
		}
	}
	return store.DeleteNodes(ctx, nodes)
}

// GetAllGraphWithStore returns the entire node/relation graph from store.
func GetAllGraphWithStore(ctx context.Context, store dao.GraphStore) (*domain.Result, error) {
	if store == nil {
		return nil, fmt.Errorf("graph store is not initialized")
	}
	return store.GetAllGraph(ctx)
}
