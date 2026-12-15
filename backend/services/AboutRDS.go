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

type schemaTableInput struct {
	Table  string
	Fields []domain.FieldInfo
}

// GetFieldMes fetches column metadata for the specified tables using global.RDS.
func GetFieldMes(tables []string) map[string][]domain.FieldInfo {
	res, err := GetFieldMesWithStore(context.Background(), global.RDS, tables)
	if err != nil {
		return map[string][]domain.FieldInfo{}
	}
	return res
}

// GetFieldMesWithStore fetches column metadata for the specified tables via rdsStore.
func GetFieldMesWithStore(ctx context.Context, rdsStore dao.RDSStore, tables []string) (map[string][]domain.FieldInfo, error) {
	if rdsStore == nil {
		return nil, fmt.Errorf("rds store is not initialized")
	}
	result := make(map[string][]domain.FieldInfo, len(tables))
	for _, table := range tables {
		t := strings.TrimSpace(table)
		if t == "" {
			continue
		}
		fields, err := rdsStore.GetFields(ctx, t)
		if err != nil {
			return nil, err
		}
		result[t] = fields
	}
	return result, nil
}

// SyncRDSToGraphWithStore idempotently imports RDS table fields, intra-table edges,
// foreign keys, and optional inferred foreign keys into graphStore.
func SyncRDSToGraphWithStore(ctx context.Context, rdsStore dao.RDSStore, graphStore dao.GraphStore, req *domain.SyncRDSRequest) (*domain.SyncRDSResult, error) {
	if rdsStore == nil {
		return nil, fmt.Errorf("rds store is not initialized")
	}
	if graphStore == nil {
		return nil, fmt.Errorf("graph store is not initialized")
	}
	if req == nil {
		req = &domain.SyncRDSRequest{}
	}

	importFK := true
	if req.ImportForeignKeys != nil {
		importFK = *req.ImportForeignKeys
	}
	linkTable := true
	if req.LinkTableFields != nil {
		linkTable = *req.LinkTableFields
	}

	tables := make([]string, 0, len(req.Tables))
	for _, t := range req.Tables {
		trimmed := strings.TrimSpace(t)
		if trimmed != "" {
			if err := myUtils.ValidateIdentifier(trimmed); err != nil {
				return nil, err
			}
			tables = append(tables, trimmed)
		}
	}
	if len(tables) == 0 {
		allTables, err := rdsStore.GetTables(ctx)
		if err != nil {
			return nil, err
		}
		tables = allTables
	}

	tableInputs := make([]schemaTableInput, 0, len(tables))
	for _, table := range tables {
		fields, err := rdsStore.GetFields(ctx, table)
		if err != nil {
			return nil, fmt.Errorf("fetch fields for table %q: %w", table, err)
		}
		tableInputs = append(tableInputs, schemaTableInput{
			Table:  table,
			Fields: fields,
		})
	}

	var fks []domain.ForeignKeyInfo
	if importFK {
		var err error
		fks, err = rdsStore.GetForeignKeys(ctx, tables)
		if err != nil {
			return nil, fmt.Errorf("fetch foreign keys: %w", err)
		}
	}

	return syncSchemaToGraph(ctx, graphStore, rdsStore.CurrentDB(), tableInputs, fks, importFK, linkTable, req.InferRelations)
}

func syncSchemaToGraph(
	ctx context.Context,
	graphStore dao.GraphStore,
	databaseName string,
	tableInputs []schemaTableInput,
	fks []domain.ForeignKeyInfo,
	importFK bool,
	linkTable bool,
	inferRelations bool,
) (*domain.SyncRDSResult, error) {
	if graphStore == nil {
		return nil, fmt.Errorf("graph store is not initialized")
	}

	tables := make([]string, 0, len(tableInputs))
	fieldsByTable := make(map[string][]domain.FieldInfo, len(tableInputs))
	tablePKs := make(map[string][]domain.FieldInfo, len(tableInputs))
	nodeByKey := make(map[string]domain.Node)
	syncedNodes := make([]domain.Node, 0)
	syncedRels := make([]domain.Relation, 0)
	relSeen := make(map[string]bool)

	addRel := func(rel *domain.Relation) {
		if rel == nil {
			return
		}
		k := fmt.Sprintf("%d->%d:%s", rel.FromNode.Id, rel.ToNode.Id, rel.Type)
		if !relSeen[k] {
			relSeen[k] = true
			syncedRels = append(syncedRels, *rel)
		}
	}

	// 1. Sync field nodes for each table (respecting composite primary keys)
	for _, ti := range tableInputs {
		table := ti.Table
		fields := ti.Fields
		tables = append(tables, table)
		fieldsByTable[table] = fields

		var pks []domain.FieldInfo
		for _, f := range fields {
			if f.Key == "PRI" {
				pks = append(pks, f)
			}
		}
		tablePKs[table] = pks
		isCompositePK := len(pks) > 1

		for _, f := range fields {
			isUnique := f.Key == "UNI" || (f.Key == "PRI" && !isCompositePK)
			degree := 1
			if isCompositePK && f.Key != "PRI" {
				degree = len(pks)
			}
			merged, err := graphStore.MergeFieldNode(ctx, &domain.Node{
				Label:    table,
				Name:     f.Field,
				IsUnique: isUnique,
				Degree:   degree,
				Properties: map[string]string{
					"name":    f.Field,
					"type":    f.Type,
					"key":     f.Key,
					"comment": f.Comment,
				},
			})
			if err != nil {
				return nil, fmt.Errorf("merge node %s.%s: %w", table, f.Field, err)
			}
			nodeByKey[table+"."+f.Field] = *merged
			syncedNodes = append(syncedNodes, *merged)
		}
	}

	// 2. Link intra-table fields (PK/UNI -> non-PK fields; avoid linking composite PK columns to each other)
	if linkTable {
		for _, table := range tables {
			fields := fieldsByTable[table]
			pks := tablePKs[table]
			isCompositePK := len(pks) > 1
			if len(pks) == 0 {
				for _, f := range fields {
					if f.Key == "UNI" {
						pks = append(pks, f)
						break
					}
				}
			}
			for _, pk := range pks {
				pkNode, okPK := nodeByKey[table+"."+pk.Field]
				if !okPK {
					continue
				}
				for _, f := range fields {
					if f.Field == pk.Field {
						continue
					}
					if isCompositePK && f.Key == "PRI" {
						continue
					}
					otherNode, okOther := nodeByKey[table+"."+f.Field]
					if !okOther {
						continue
					}
					rel, err := graphStore.MergeRelation(ctx, pkNode.Id, otherNode.Id, "SAME_TABLE", map[string]string{"table": table}, otherNode.IsUnique)
					if err != nil {
						return nil, err
					}
					addRel(rel)
					if !isCompositePK && (f.Key == "MUL" || f.Key == "UNI" || strings.HasSuffix(f.Field, "_id")) {
						backRel, err := graphStore.MergeRelation(ctx, otherNode.Id, pkNode.Id, "SAME_TABLE", map[string]string{"table": table}, pkNode.IsUnique)
						if err != nil {
							return nil, err
						}
						addRel(backRel)
					}
				}
			}
		}
	}

	lookupNode := func(table, field string) (domain.Node, bool) {
		if nd, ok := nodeByKey[table+"."+field]; ok {
			return nd, true
		}
		res, err := graphStore.MatchNode(ctx, &domain.Node{
			Id:         -1,
			Label:      table,
			Name:       field,
			Properties: map[string]string{"name": field},
		})
		if err == nil && res != nil && len(res.Nodes) > 0 {
			nodeByKey[table+"."+field] = res.Nodes[0]
			return res.Nodes[0], true
		}
		return domain.Node{}, false
	}

	fkPairs := make(map[string]bool)

	// 3. Import declared foreign keys
	if importFK {
		for _, fk := range fks {
			src, okSrc := lookupNode(fk.TableName, fk.ColumnName)
			dst, okDst := lookupNode(fk.ReferencedTableName, fk.ReferencedColumnName)
			if !okSrc || !okDst {
				continue
			}
			props := map[string]string{"constraint": fk.ConstraintName}
			r1, err := graphStore.MergeRelation(ctx, src.Id, dst.Id, "FK", props, dst.IsUnique)
			if err != nil {
				return nil, err
			}
			addRel(r1)
			r2, err := graphStore.MergeRelation(ctx, dst.Id, src.Id, "FK", props, src.IsUnique)
			if err != nil {
				return nil, err
			}
			addRel(r2)
			fkPairs[fmt.Sprintf("%d->%d", src.Id, dst.Id)] = true
			fkPairs[fmt.Sprintf("%d->%d", dst.Id, src.Id)] = true
		}
	}

	// 4. Optional heuristic FK inference based on *_id naming conventions
	if inferRelations {
		tableSet := make(map[string]bool, len(tables))
		batchTableSet := make(map[string]bool, len(tables))
		tableSinglePK := make(map[string]domain.Node, len(tables))
		for _, t := range tables {
			tableSet[t] = true
			batchTableSet[t] = true
			if len(tablePKs[t]) == 1 {
				if nd, ok := nodeByKey[t+"."+tablePKs[t][0].Field]; ok {
					tableSinglePK[t] = nd
				}
			}
		}

		// Seed existing graph tables, single PKs, and existing FK pairs so incremental imports
		// can infer relations toward tables created in earlier imports without duplicating real FKs.
		if existingGraph, gErr := graphStore.GetAllGraph(ctx); gErr == nil && existingGraph != nil {
			existingPKs := make(map[string][]domain.Node)
			for _, nd := range existingGraph.Nodes {
				nd.Normalize()
				col := nd.DisplayName()
				if nd.Label == "" || col == "" {
					continue
				}
				tableSet[nd.Label] = true
				if _, exists := nodeByKey[nd.Label+"."+col]; !exists {
					nodeByKey[nd.Label+"."+col] = nd
				}
				if nd.Properties["key"] == "PRI" {
					existingPKs[nd.Label] = append(existingPKs[nd.Label], nd)
				}
			}
			for tbl, pks := range existingPKs {
				if !batchTableSet[tbl] && len(pks) == 1 {
					tableSinglePK[tbl] = pks[0]
				}
			}
			for _, r := range existingGraph.Relations {
				if r.Type == "FK" && r.FromNode != nil && r.ToNode != nil {
					fkPairs[fmt.Sprintf("%d->%d", r.FromNode.Id, r.ToNode.Id)] = true
				}
			}
		}

		for _, table := range tables {
			for _, f := range fieldsByTable[table] {
				if !strings.HasSuffix(f.Field, "_id") || f.Field == "id" {
					continue
				}
				prefix := strings.TrimSuffix(f.Field, "_id")
				targetTable := resolveTargetTable(prefix, tableSet)
				if targetTable == "" || targetTable == table {
					continue
				}
				src, okSrc := lookupNode(table, f.Field)
				if !okSrc {
					continue
				}
				dst, okDst := lookupNode(targetTable, "id")
				if !okDst {
					if pkNode, okPK := tableSinglePK[targetTable]; okPK {
						dst, okDst = pkNode, true
					}
				}
				if !okDst {
					dst, okDst = lookupNode(targetTable, prefix+"_id")
				}
				if !okDst {
					continue
				}
				if fkPairs[fmt.Sprintf("%d->%d", src.Id, dst.Id)] {
					continue
				}
				props := map[string]string{"inferred": "true"}
				r1, err := graphStore.MergeRelation(ctx, src.Id, dst.Id, "INFERRED_FK", props, dst.IsUnique)
				if err != nil {
					return nil, err
				}
				addRel(r1)
				r2, err := graphStore.MergeRelation(ctx, dst.Id, src.Id, "INFERRED_FK", props, src.IsUnique)
				if err != nil {
					return nil, err
				}
				addRel(r2)
			}
		}
	}

	return &domain.SyncRDSResult{
		Database:      databaseName,
		SyncedTables:  tables,
		NodeCount:     len(syncedNodes),
		RelationCount: len(syncedRels),
		Nodes:         syncedNodes,
		Relations:     syncedRels,
	}, nil
}

func resolveTargetTable(prefix string, tableSet map[string]bool) string {
	candidates := []string{
		prefix,
		prefix + "s",
		prefix + "es",
	}
	if strings.HasSuffix(prefix, "y") && len(prefix) > 1 {
		candidates = append(candidates, strings.TrimSuffix(prefix, "y")+"ies")
	}
	for _, cand := range candidates {
		if tableSet[cand] {
			return cand
		}
	}
	return ""
}
