package dao

import (
	"context"
	"songKey/domain"
)

// GraphStore abstracts graph operations over Neo4j or an in-memory store.
type GraphStore interface {
	CreateNode(ctx context.Context, node *domain.Node) (*domain.Result, error)
	SetNode(ctx context.Context, node *domain.Node) (*domain.Result, error)
	MatchNode(ctx context.Context, node *domain.Node) (*domain.Result, error)
	DeleteNodes(ctx context.Context, nodes []*domain.Node) (*domain.Result, error)

	CreateRelation(ctx context.Context, relation *domain.Relation) (*domain.Result, error)
	MatchRelation(ctx context.Context, relation *domain.Relation) (*domain.Result, error)
	SetRelation(ctx context.Context, relation *domain.Relation) (*domain.Result, error)
	DeleteRelations(ctx context.Context, req *domain.DeleteRelationsRequest) (*domain.Result, error)

	GetAllGraph(ctx context.Context) (*domain.Result, error)
	ClearGraph(ctx context.Context) error
	QueryRawPaths(ctx context.Context, startIDs, endIDs []int64, minHops, maxHops, limit int) ([]domain.RawPath, error)

	MergeFieldNode(ctx context.Context, node *domain.Node) (*domain.Node, error)
	MergeRelation(ctx context.Context, fromID, toID int64, relType string, props map[string]string, toUnique bool) (*domain.Relation, error)

	Ping(ctx context.Context) error
}

// RDSStore abstracts relational database metadata inspection and database switching.
type RDSStore interface {
	CurrentDB() string
	GetTables(ctx context.Context) ([]string, error)
	GetFields(ctx context.Context, tableName string) ([]domain.FieldInfo, error)
	GetForeignKeys(ctx context.Context, tables []string) ([]domain.ForeignKeyInfo, error)
	ChangeDB(ctx context.Context, dbName string) error
	Ping(ctx context.Context) error
}
