package services

import (
	"context"
	"fmt"
	"songKey/dao"
	"songKey/domain"
	"songKey/global"
	"songKey/myUtils"
	"sort"
	"strings"
)

type schemaTableInput struct {
	Table        string
	Fields       []domain.FieldInfo
	PKConstraint string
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
		if _, exists := result[t]; exists {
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
	seenTables := make(map[string]bool, len(req.Tables))
	for _, t := range req.Tables {
		trimmed := strings.TrimSpace(t)
		if trimmed != "" {
			if err := myUtils.ValidateIdentifier(trimmed); err != nil {
				return nil, err
			}
			if !seenTables[trimmed] {
				seenTables[trimmed] = true
				tables = append(tables, trimmed)
			}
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
	var preDeletePKCount map[string]int
	if req.ClearExisting {
		if err := graphStore.ClearGraph(ctx); err != nil {
			return nil, fmt.Errorf("clear graph before RDS sync: %w", err)
		}
	} else if len(tableInputs) > 0 {
		if preSyncGraph, gErr := graphStore.GetAllGraph(ctx); gErr == nil && preSyncGraph != nil {
			preDeletePKCount = make(map[string]int)
			liveColsByTable := make(map[string]map[string]bool, len(tableInputs))
			for _, ti := range tableInputs {
				cols := make(map[string]bool, len(ti.Fields))
				for _, f := range ti.Fields {
					cols[f.Field] = true
				}
				liveColsByTable[ti.Table] = cols
			}
			var staleColNodes []*domain.Node
			for _, nd := range preSyncGraph.Nodes {
				nd.Normalize()
				if nd.Properties["key"] == "PRI" && nd.Label != "" {
					preDeletePKCount[nd.Label]++
				}
				liveCols, synced := liveColsByTable[nd.Label]
				if !synced {
					continue
				}
				if col := nd.DisplayName(); col != "" && !liveCols[col] {
					staleColNodes = append(staleColNodes, &domain.Node{Id: nd.Id})
				}
			}
			if len(staleColNodes) > 0 {
				if _, err := graphStore.DeleteNodes(ctx, staleColNodes); err != nil {
					return nil, fmt.Errorf("prune dropped RDS columns: %w", err)
				}
			}
		}
	}

	return syncSchemaToGraph(ctx, graphStore, rdsStore.CurrentDB(), tableInputs, fks, importFK, linkTable, req.InferRelations, !req.ClearExisting, preDeletePKCount)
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
	pruneStaleRDSFKs bool,
	priorPKCountOverride map[string]int,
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

	priorPKCount := make(map[string]int)
	priorNodeByKey := make(map[string]domain.Node)
	var preGraph *domain.Result
	if pg, preErr := graphStore.GetAllGraph(ctx); preErr == nil && pg != nil {
		preGraph = pg
		for _, nd := range pg.Nodes {
			nd.Normalize()
			col := nd.DisplayName()
			if nd.Label == "" || col == "" {
				continue
			}
			priorNodeByKey[nd.Label+"."+col] = nd
			if nd.Properties["key"] == "PRI" {
				priorPKCount[nd.Label]++
			}
		}
	}
	for tbl, cnt := range priorPKCountOverride {
		if cnt > priorPKCount[tbl] {
			priorPKCount[tbl] = cnt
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
			props := map[string]string{
				"name":    f.Field,
				"type":    f.Type,
				"key":     f.Key,
				"comment": f.Comment,
			}
			if f.Key == "PRI" && ti.PKConstraint != "" {
				props["pk_constraint"] = ti.PKConstraint
			}
			merged, err := graphStore.MergeFieldNode(ctx, &domain.Node{
				Label:      table,
				Name:       f.Field,
				IsUnique:   isUnique,
				Degree:     degree,
				Properties: props,
			})
			if err != nil {
				return nil, fmt.Errorf("merge node %s.%s: %w", table, f.Field, err)
			}
			if oldPKs := priorPKCount[table]; oldPKs > 1 && oldPKs != len(pks) && f.Key != "PRI" {
				if prev, hadPrev := priorNodeByKey[table+"."+f.Field]; hadPrev && prev.EffectiveDegree() == oldPKs && merged.EffectiveDegree() != degree {
					if setRes, sErr := graphStore.SetNode(ctx, &domain.Node{
						Id:         merged.Id,
						Label:      table,
						Name:       f.Field,
						IsUnique:   isUnique,
						Degree:     degree,
						Properties: merged.Properties,
					}); sErr == nil && setRes != nil && len(setRes.Nodes) > 0 {
						merged = &setRes.Nodes[0]
					}
				}
			}
			nodeByKey[table+"."+f.Field] = *merged
			syncedNodes = append(syncedNodes, *merged)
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
	tableSet := make(map[string]bool, len(tables))
	batchTableSet := make(map[string]bool, len(tables))
	tableSinglePK := make(map[string]domain.Node, len(tables))
	resolvedTablePKCols := make(map[string][]string, len(tables))
	for _, t := range tables {
		tableSet[t] = true
		batchTableSet[t] = true
		if len(tablePKs[t]) == 1 {
			if nd, ok := nodeByKey[t+"."+tablePKs[t][0].Field]; ok {
				tableSinglePK[t] = nd
			}
		}
		if len(tablePKs[t]) > 0 {
			cols := make([]string, 0, len(tablePKs[t]))
			for _, pk := range tablePKs[t] {
				cols = append(cols, pk.Field)
			}
			resolvedTablePKCols[t] = cols
		} else {
			var unis []string
			for _, f := range fieldsByTable[t] {
				if f.Key == "UNI" {
					unis = append(unis, f.Field)
				}
			}
			if len(unis) == 1 {
				resolvedTablePKCols[t] = unis
			}
		}
	}

	needExisting := inferRelations
	if !needExisting {
		for _, fk := range fks {
			if fk.ReferencedColumnName == "" {
				needExisting = true
				break
			}
		}
	}
	if !needExisting && importFK && pruneStaleRDSFKs && preGraph != nil {
		needExisting = true
	}
	if !needExisting && linkTable {
		if preGraph != nil {
			needExisting = true
		} else {
			for _, t := range tables {
				if len(tablePKs[t]) == 0 || len(tablePKs[t]) > 1 {
					needExisting = true
					break
				}
			}
		}
	}

	// Seed existing graph tables, single/composite PKs, and existing FK pairs upfront so implicit
	// FK references, incremental ALTER TABLE column linking, stale composite-PK bypass cleanup,
	// and bidirectional inference work regardless of import order.
	var existingGraph *domain.Result
	if needExisting {
		if preGraph != nil {
			existingGraph = preGraph
		} else if eg, gErr := graphStore.GetAllGraph(ctx); gErr == nil && eg != nil {
			existingGraph = eg
		}
		if existingGraph != nil {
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
				sort.Slice(pks, func(i, j int) bool { return pks[i].Id < pks[j].Id })
				if len(resolvedTablePKCols[tbl]) == 0 && len(pks) > 0 {
					cols := make([]string, 0, len(pks))
					for _, pk := range pks {
						cols = append(cols, pk.DisplayName())
					}
					resolvedTablePKCols[tbl] = cols
				}
				if len(tablePKs[tbl]) == 0 && len(pks) == 1 {
					tableSinglePK[tbl] = pks[0]
				}
			}
			for _, r := range existingGraph.Relations {
				if r.Type == "FK" && r.FromNode != nil && r.ToNode != nil {
					fkPairs[fmt.Sprintf("%d->%d", r.FromNode.Id, r.ToNode.Id)] = true
				}
			}
		}
	}

	// 2. Link intra-table fields (PK/UNI -> non-PK fields; avoid linking composite PK columns to each other)
	// and prune any stale intra-table SAME_TABLE edges no longer valid for each synced table.
	if linkTable {
		for _, table := range tables {
			fields := fieldsByTable[table]
			pks := tablePKs[table]
			isCompositePK := len(pks) > 1
			if len(pks) == 0 {
				if pkNode, ok := tableSinglePK[table]; ok {
					pks = append(pks, domain.FieldInfo{Field: pkNode.DisplayName(), Key: "PRI"})
				}
			}
			if len(pks) == 0 {
				for _, f := range fields {
					if f.Key == "UNI" {
						pks = append(pks, f)
						break
					}
				}
			}
			syncedFieldIDSet := make(map[int64]bool, len(fields))
			for _, f := range fields {
				if nd, ok := nodeByKey[table+"."+f.Field]; ok {
					syncedFieldIDSet[nd.Id] = true
				}
			}
			validSameTablePairs := make(map[string]bool)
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
					validSameTablePairs[fmt.Sprintf("%d->%d", pkNode.Id, otherNode.Id)] = true
					if !isCompositePK && (f.Key == "MUL" || f.Key == "UNI" || strings.HasSuffix(f.Field, "_id")) {
						backRel, err := graphStore.MergeRelation(ctx, otherNode.Id, pkNode.Id, "SAME_TABLE", map[string]string{"table": table}, pkNode.IsUnique)
						if err != nil {
							return nil, err
						}
						addRel(backRel)
						validSameTablePairs[fmt.Sprintf("%d->%d", otherNode.Id, pkNode.Id)] = true
					}
				}
			}
			if existingGraph != nil && len(syncedFieldIDSet) > 0 {
				var staleIDs []int64
				for _, r := range existingGraph.Relations {
					if r.Type != "SAME_TABLE" || r.FromNode == nil || r.ToNode == nil {
						continue
					}
					if !syncedFieldIDSet[r.FromNode.Id] || !syncedFieldIDSet[r.ToNode.Id] {
						continue
					}
					if !validSameTablePairs[fmt.Sprintf("%d->%d", r.FromNode.Id, r.ToNode.Id)] {
						staleIDs = append(staleIDs, r.Id)
					}
				}
				if len(staleIDs) > 0 {
					if _, err := graphStore.DeleteRelations(ctx, &domain.DeleteRelationsRequest{Ids: staleIDs}); err != nil {
						return nil, err
					}
				}
			}
		}
	}

	// 3. Import declared foreign keys
	if importFK {
		activeDeclaredFKPairs := make(map[string]bool)
		ordByConstraint := make(map[string]int)
		for _, fk := range fks {
			refCol := fk.ReferencedColumnName
			if refCol == "" {
				ck := fk.TableName + "\x00" + fk.ConstraintName + "\x00" + fk.ReferencedTableName
				ord := ordByConstraint[ck]
				ordByConstraint[ck] = ord + 1

				pks := resolvedTablePKCols[fk.ReferencedTableName]
				if ord < len(pks) {
					refCol = pks[ord]
				} else if len(pks) == 1 {
					refCol = pks[0]
				} else if pkNode, ok := tableSinglePK[fk.ReferencedTableName]; ok {
					refCol = pkNode.DisplayName()
				}
				if refCol == "" {
					refCol = "id"
				}
			}
			src, okSrc := lookupNode(fk.TableName, fk.ColumnName)
			dst, okDst := lookupNode(fk.ReferencedTableName, refCol)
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
			fwdPair := fmt.Sprintf("%d->%d", src.Id, dst.Id)
			revPair := fmt.Sprintf("%d->%d", dst.Id, src.Id)
			fkPairs[fwdPair] = true
			fkPairs[revPair] = true
			activeDeclaredFKPairs[fwdPair] = true
			activeDeclaredFKPairs[revPair] = true
		}
		if len(activeDeclaredFKPairs) > 0 && preGraph != nil {
			var supersededIDs []int64
			for _, r := range preGraph.Relations {
				if r.Type != "INFERRED_FK" || r.FromNode == nil || r.ToNode == nil {
					continue
				}
				if activeDeclaredFKPairs[fmt.Sprintf("%d->%d", r.FromNode.Id, r.ToNode.Id)] {
					supersededIDs = append(supersededIDs, r.Id)
				}
			}
			if len(supersededIDs) > 0 {
				if _, err := graphStore.DeleteRelations(ctx, &domain.DeleteRelationsRequest{Ids: supersededIDs}); err != nil {
					return nil, err
				}
			}
		}
		if pruneStaleRDSFKs && existingGraph != nil {
			knownNodeByID := make(map[int64]domain.Node, len(existingGraph.Nodes)+len(syncedNodes))
			for _, nd := range existingGraph.Nodes {
				nd.Normalize()
				knownNodeByID[nd.Id] = nd
			}
			for _, nd := range syncedNodes {
				nd.Normalize()
				knownNodeByID[nd.Id] = nd
			}
			var staleFKIDs []int64
			for _, r := range existingGraph.Relations {
				if r.Type != "FK" || r.Properties["constraint"] == "" || r.FromNode == nil || r.ToNode == nil {
					continue
				}
				fn, okF := knownNodeByID[r.FromNode.Id]
				tn, okT := knownNodeByID[r.ToNode.Id]
				if !okF || !okT {
					continue
				}
				if !batchTableSet[fn.Label] && !batchTableSet[tn.Label] {
					continue
				}
				pairKey := fmt.Sprintf("%d->%d", r.FromNode.Id, r.ToNode.Id)
				if !activeDeclaredFKPairs[pairKey] {
					staleFKIDs = append(staleFKIDs, r.Id)
					delete(fkPairs, pairKey)
				}
			}
			if len(staleFKIDs) > 0 {
				if _, err := graphStore.DeleteRelations(ctx, &domain.DeleteRelationsRequest{Ids: staleFKIDs}); err != nil {
					return nil, err
				}
			}
		}
	}

	// 4. Optional heuristic FK inference based on *_id naming conventions (both directions across incremental imports)
	if inferRelations {
		resolveInferTarget := func(targetTable, prefix string) (domain.Node, bool) {
			if dst, ok := lookupNode(targetTable, "id"); ok {
				return dst, true
			}
			if pkNode, ok := tableSinglePK[targetTable]; ok {
				return pkNode, true
			}
			return lookupNode(targetTable, prefix+"_id")
		}
		addInferredPair := func(src, dst domain.Node) error {
			fwdKey := fmt.Sprintf("%d->%d", src.Id, dst.Id)
			revKey := fmt.Sprintf("%d->%d", dst.Id, src.Id)
			if fkPairs[fwdKey] {
				return nil
			}
			props := map[string]string{"inferred": "true"}
			r1, err := graphStore.MergeRelation(ctx, src.Id, dst.Id, "INFERRED_FK", props, dst.IsUnique)
			if err != nil {
				return err
			}
			addRel(r1)
			r2, err := graphStore.MergeRelation(ctx, dst.Id, src.Id, "INFERRED_FK", props, src.IsUnique)
			if err != nil {
				return err
			}
			addRel(r2)
			fkPairs[fwdKey] = true
			fkPairs[revKey] = true
			return nil
		}

		// Pass A: columns in the current batch referencing any table in tableSet
		for _, table := range tables {
			for _, f := range fieldsByTable[table] {
				if !strings.HasSuffix(f.Field, "_id") || f.Field == "id" {
					continue
				}
				prefix := strings.TrimSuffix(f.Field, "_id")
				targetTable, matchedPrefix := resolveTargetTable(prefix, tableSet)
				if targetTable == "" || targetTable == table {
					continue
				}
				src, okSrc := lookupNode(table, f.Field)
				if !okSrc {
					continue
				}
				dst, okDst := resolveInferTarget(targetTable, matchedPrefix)
				if !okDst {
					continue
				}
				if err := addInferredPair(src, dst); err != nil {
					return nil, err
				}
			}
		}

		// Pass B: existing graph columns referencing newly imported tables in this batch
		if existingGraph != nil {
			for _, nd := range existingGraph.Nodes {
				nd.Normalize()
				if batchTableSet[nd.Label] || nd.Label == "" {
					continue
				}
				col := nd.DisplayName()
				if !strings.HasSuffix(col, "_id") || col == "id" {
					continue
				}
				prefix := strings.TrimSuffix(col, "_id")
				targetTable, matchedPrefix := resolveTargetTable(prefix, batchTableSet)
				if targetTable == "" || targetTable == nd.Label {
					continue
				}
				src, okSrc := lookupNode(nd.Label, col)
				if !okSrc {
					continue
				}
				dst, okDst := resolveInferTarget(targetTable, matchedPrefix)
				if !okDst {
					continue
				}
				if err := addInferredPair(src, dst); err != nil {
					return nil, err
				}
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

func resolveTargetTable(prefix string, tableSet map[string]bool) (string, string) {
	matchPrefix := func(p string) string {
		candidates := []string{
			p,
			p + "s",
			p + "es",
		}
		if strings.HasSuffix(p, "y") && len(p) > 1 {
			candidates = append(candidates, strings.TrimSuffix(p, "y")+"ies")
		}
		switch {
		case p == "person":
			candidates = append(candidates, "people")
		case strings.HasSuffix(p, "_person"):
			candidates = append(candidates, strings.TrimSuffix(p, "_person")+"_people")
		case p == "child":
			candidates = append(candidates, "children")
		case strings.HasSuffix(p, "_child"):
			candidates = append(candidates, strings.TrimSuffix(p, "_child")+"_children")
		case p == "man":
			candidates = append(candidates, "men")
		case strings.HasSuffix(p, "_man"):
			candidates = append(candidates, strings.TrimSuffix(p, "_man")+"_men")
		case p == "woman":
			candidates = append(candidates, "women")
		case strings.HasSuffix(p, "_woman"):
			candidates = append(candidates, strings.TrimSuffix(p, "_woman")+"_women")
		}
		if strings.HasSuffix(p, "fe") && len(p) > 2 {
			candidates = append(candidates, strings.TrimSuffix(p, "fe")+"ves")
		} else if strings.HasSuffix(p, "f") && len(p) > 1 {
			candidates = append(candidates, strings.TrimSuffix(p, "f")+"ves")
		}
		if strings.HasSuffix(p, "is") && len(p) > 2 {
			candidates = append(candidates, strings.TrimSuffix(p, "is")+"es")
		}
		if (strings.HasSuffix(p, "ex") || strings.HasSuffix(p, "ix")) && len(p) > 2 {
			candidates = append(candidates, p[:len(p)-2]+"ices")
		}
		if len(p) > 1 && strings.HasSuffix(p, "s") {
			candidates = append(candidates, strings.TrimSuffix(p, "s"))
		}
		for _, cand := range candidates {
			if tableSet[cand] {
				return cand
			}
		}
		return ""
	}
	if tbl := matchPrefix(prefix); tbl != "" {
		return tbl, prefix
	}
	sub := prefix
	for {
		idx := strings.IndexByte(sub, '_')
		if idx <= 0 || idx+1 >= len(sub) {
			break
		}
		sub = sub[idx+1:]
		if tbl := matchPrefix(sub); tbl != "" {
			return tbl, sub
		}
	}
	return "", ""
}
