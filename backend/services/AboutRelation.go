package services

import (
	"context"
	"fmt"
	"songKey/dao"
	"songKey/domain"
	"songKey/global"
)

// CreateRelation creates a directed relationship using global.Graph.
func CreateRelation(relationCreate *domain.Relation) (*domain.Result, error) {
	return CreateRelationWithStore(context.Background(), global.Graph, relationCreate)
}

// CreateRelationWithStore creates a directed relationship via the supplied GraphStore.
func CreateRelationWithStore(ctx context.Context, store dao.GraphStore, relation *domain.Relation) (*domain.Result, error) {
	if store == nil {
		return nil, fmt.Errorf("graph store is not initialized")
	}
	return store.CreateRelation(ctx, relation)
}

// MatchRelationWithStore matches relationships via the supplied GraphStore.
func MatchRelationWithStore(ctx context.Context, store dao.GraphStore, relation *domain.Relation) (*domain.Result, error) {
	if store == nil {
		return nil, fmt.Errorf("graph store is not initialized")
	}
	return store.MatchRelation(ctx, relation)
}

// SetRelationWithStore updates a relationship's properties via the supplied GraphStore.
func SetRelationWithStore(ctx context.Context, store dao.GraphStore, relation *domain.Relation) (*domain.Result, error) {
	if store == nil {
		return nil, fmt.Errorf("graph store is not initialized")
	}
	return store.SetRelation(ctx, relation)
}

// DeleteRelationsWithStore deletes relationships via the supplied GraphStore.
func DeleteRelationsWithStore(ctx context.Context, store dao.GraphStore, req *domain.DeleteRelationsRequest) (*domain.Result, error) {
	if store == nil {
		return nil, fmt.Errorf("graph store is not initialized")
	}
	if req == nil || (len(req.Ids) == 0 && len(req.Relations) == 0) {
		return nil, domain.ErrEmptySelector
	}
	for _, id := range req.Ids {
		if id < 0 {
			return nil, domain.ErrEmptySelector
		}
	}
	for _, r := range req.Relations {
		if !r.HasSelector() {
			return nil, domain.ErrEmptySelector
		}
	}
	return store.DeleteRelations(ctx, req)
}
