package services

import (
	"context"
	"fmt"
	"songKey/dao"
	"songKey/domain"
	"songKey/global"
	"songKey/myUtils"
	"strings"
)

// CreateRelation creates a directed relationship using global.Graph.
func CreateRelation(relationCreate *domain.Relation) (*domain.Result, error) {
	return CreateRelationWithStore(context.Background(), global.Graph, relationCreate)
}

func resolveRelationEndpoint(ctx context.Context, store dao.GraphStore, ep *domain.Node, side string) (*domain.Node, error) {
	if ep == nil || ep.Id >= 0 {
		return ep, nil
	}
	cp := *ep
	cp.Normalize()
	lbl := strings.TrimSpace(cp.Label)
	col := strings.TrimSpace(cp.DisplayName())
	if lbl == "" || col == "" {
		return ep, nil
	}
	if err := myUtils.ValidateIdentifier(lbl); err != nil {
		return nil, err
	}
	if err := myUtils.ValidateIdentifier(col); err != nil {
		return nil, err
	}
	res, err := store.MatchNode(ctx, &domain.Node{
		Id:         -1,
		Label:      lbl,
		Name:       col,
		Properties: map[string]string{"name": col},
	})
	if err != nil {
		return nil, err
	}
	if res == nil || len(res.Nodes) == 0 {
		return nil, fmt.Errorf("%s_node %s.%s not found", side, lbl, col)
	}
	if len(res.Nodes) > 1 {
		return nil, fmt.Errorf("%s_node %s.%s matched multiple (%d) nodes; pass numeric id", side, lbl, col, len(res.Nodes))
	}
	nd := res.Nodes[0]
	return &nd, nil
}

// CreateRelationWithStore creates a directed relationship via the supplied GraphStore.
func CreateRelationWithStore(ctx context.Context, store dao.GraphStore, relation *domain.Relation) (*domain.Result, error) {
	if store == nil {
		return nil, fmt.Errorf("graph store is not initialized")
	}
	if relation == nil {
		return store.CreateRelation(ctx, nil)
	}
	fromNode, err := resolveRelationEndpoint(ctx, store, relation.FromNode, "from")
	if err != nil {
		return nil, err
	}
	toNode, err := resolveRelationEndpoint(ctx, store, relation.ToNode, "to")
	if err != nil {
		return nil, err
	}
	relCopy := *relation
	relCopy.FromNode = fromNode
	relCopy.ToNode = toNode
	return store.CreateRelation(ctx, &relCopy)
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
