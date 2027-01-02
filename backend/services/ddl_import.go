package services

import (
	"context"
	"fmt"
	"songKey/dao"
	"songKey/domain"
	"songKey/myUtils"
	"sort"
	"strings"
)

// ImportDDLWithStore parses SQL CREATE TABLE DDL statements and idempotently imports them into graphStore.
func ImportDDLWithStore(ctx context.Context, graphStore dao.GraphStore, req *domain.ImportDDLRequest) (*domain.SyncRDSResult, error) {
	if graphStore == nil {
		return nil, fmt.Errorf("graph store is not initialized")
	}
	if req == nil || strings.TrimSpace(req.DDL) == "" {
		return nil, fmt.Errorf("ddl must not be empty")
	}

	importFK := true
	if req.ImportForeignKeys != nil {
		importFK = *req.ImportForeignKeys
	}
	linkTable := true
	if req.LinkTableFields != nil {
		linkTable = *req.LinkTableFields
	}

	tables, fks, orphanAlters, orphanIndexes, orphanComments, orphanDropTables, orphanDropFKs, orphanLikes, sawRecognizedDDL, err := parseMySQLDDLDetailed(req.DDL)
	if err != nil {
		return nil, err
	}
	mutatedGraph := sawRecognizedDDL
	var preAlterPKCount map[string]int
	if !req.ClearExisting && (len(orphanDropTables) > 0 || len(orphanDropFKs) > 0 || len(orphanAlters) > 0 || len(orphanIndexes) > 0 || len(orphanComments) > 0 || len(orphanLikes) > 0) {
		if eg, gErr := graphStore.GetAllGraph(ctx); gErr == nil && eg != nil {
			preAlterPKCount = make(map[string]int)
			nodesByTable := make(map[string][]domain.Node)
			for _, nd := range eg.Nodes {
				nd.Normalize()
				col := nd.DisplayName()
				if nd.Label == "" || col == "" {
					continue
				}
				if nd.Properties["key"] == "PRI" {
					preAlterPKCount[nd.Label]++
				}
				nodesByTable[nd.Label] = append(nodesByTable[nd.Label], nd)
			}
			hydratedIdx := make(map[string]int, len(tables))
			for i, ti := range tables {
				hydratedIdx[ti.Table] = i
			}
			stage2TableRename := make(map[string]string)
			stage2ColRename := make(map[string]string)
			resolveStage2Table := func(t string) string {
				cur := t
				for hop := 0; hop < 16; hop++ {
					next, ok := stage2TableRename[cur]
					if !ok || next == "" || next == cur {
						break
					}
					cur = next
				}
				return cur
			}
			resolveStage2Col := func(t, c string) string {
				cur := c
				for hop := 0; hop < 16; hop++ {
					next, ok := stage2ColRename[t+"\x00"+cur]
					if !ok || next == "" || next == cur {
						break
					}
					cur = next
				}
				return cur
			}
			for _, dt := range orphanDropTables {
				if _, err := graphStore.DeleteNodes(ctx, []*domain.Node{{Id: -1, Label: dt}}); err != nil {
					return nil, fmt.Errorf("drop table nodes %s: %w", dt, err)
				}
				delete(nodesByTable, dt)
				delete(hydratedIdx, dt)
				delete(preAlterPKCount, dt)
				mutatedGraph = true
			}
			pendingLikes := orphanLikes
			resolvePendingLikes := func() {
				for progressed := true; progressed && len(pendingLikes) > 0; {
					progressed = false
					var remaining [][2]string
					for _, pair := range pendingLikes {
						newTbl, srcTbl := pair[0], pair[1]
						if _, exists := hydratedIdx[newTbl]; exists {
							progressed = true
							continue
						}
						srcTarget := resolveStage2Table(srcTbl)
						var fields []domain.FieldInfo
						if sIdx, ok := hydratedIdx[srcTarget]; ok && len(tables[sIdx].Fields) > 0 {
							fields = cloneFieldInfoSlice(tables[sIdx].Fields)
						} else if srcNodes := nodesByTable[srcTarget]; len(srcNodes) > 0 {
							sort.Slice(srcNodes, func(i, j int) bool { return srcNodes[i].Id < srcNodes[j].Id })
							fields = make([]domain.FieldInfo, 0, len(srcNodes))
							for _, nd := range srcNodes {
								fields = append(fields, domain.FieldInfo{
									Field:   nd.DisplayName(),
									Type:    nd.Properties["type"],
									Key:     nd.Properties["key"],
									Comment: nd.Properties["comment"],
								})
							}
						}
						if len(fields) == 0 {
							remaining = append(remaining, [2]string{newTbl, srcTarget})
							continue
						}
						tables = append(tables, schemaTableInput{Table: newTbl, Fields: fields})
						hydratedIdx[newTbl] = len(tables) - 1
						progressed = true
					}
					pendingLikes = remaining
				}
			}
			resolvePendingLikes()
			ensureHydrated := func(tbl string) (int, bool) {
				if idx, ok := hydratedIdx[tbl]; ok {
					return idx, true
				}
				if mapped := resolveStage2Table(tbl); mapped != tbl {
					tbl = mapped
					if idx, ok := hydratedIdx[tbl]; ok {
						return idx, true
					}
				}
				existingNodes := nodesByTable[tbl]
				if len(existingNodes) == 0 {
					return -1, false
				}
				sort.Slice(existingNodes, func(i, j int) bool { return existingNodes[i].Id < existingNodes[j].Id })
				fields := make([]domain.FieldInfo, 0, len(existingNodes))
				pkC := ""
				for _, nd := range existingNodes {
					if nd.Properties["key"] == "PRI" && nd.Properties["pk_constraint"] != "" && pkC == "" {
						pkC = nd.Properties["pk_constraint"]
					}
					fields = append(fields, domain.FieldInfo{
						Field:   nd.DisplayName(),
						Type:    nd.Properties["type"],
						Key:     nd.Properties["key"],
						Comment: nd.Properties["comment"],
					})
				}
				idx := len(tables)
				tables = append(tables, schemaTableInput{Table: tbl, Fields: fields, PKConstraint: pkC})
				hydratedIdx[tbl] = idx
				return idx, true
			}
			for _, alterRes := range orphanAlters {
				idx, ok := ensureHydrated(alterRes.table)
				if !ok && len(alterRes.addedFields) > 0 {
					idx = len(tables)
					tables = append(tables, schemaTableInput{
						Table:  alterRes.table,
						Fields: append([]domain.FieldInfo(nil), alterRes.addedFields...),
					})
					hydratedIdx[alterRes.table] = idx
					ok = true
					resolvePendingLikes()
				} else if ok && len(alterRes.addedFields) > 0 {
					for _, af := range alterRes.addedFields {
						tables[idx].Fields = mergeModifiedField(tables[idx].Fields, af)
					}
				}
				curTblForPK := alterRes.table
				var curNodeIDsForPK map[int64]bool
				dropPKByC := false
				if ok {
					curTblForPK = tables[idx].Table
					curNodeIDsForPK = make(map[int64]bool, len(nodesByTable[curTblForPK]))
					for _, nd := range nodesByTable[curTblForPK] {
						curNodeIDsForPK[nd.Id] = true
					}
					if len(alterRes.renamedConstraints) > 0 {
						oldPKC := tables[idx].PKConstraint
						pkRenamedTo := applyConstraintRenames(curTblForPK, &tables[idx].PKConstraint, tables[idx].Fields, fks, alterRes.renamedConstraints)
						for _, pair := range alterRes.renamedConstraints {
							oldC, newC := pair[0], pair[1]
							matchedExistingFK := false
							for ri := range eg.Relations {
								r := eg.Relations[ri]
								if r.Type != "FK" || r.Properties["constraint"] != oldC {
									continue
								}
								fromMatch := r.FromNode != nil && (r.FromNode.Label == curTblForPK || curNodeIDsForPK[r.FromNode.Id])
								toMatch := r.ToNode != nil && (r.ToNode.Label == curTblForPK || curNodeIDsForPK[r.ToNode.Id])
								if !fromMatch && !toMatch {
									continue
								}
								props := make(map[string]string, len(r.Properties)+1)
								for k, v := range r.Properties {
									props[k] = v
								}
								props["constraint"] = newC
								if _, err := graphStore.SetRelation(ctx, &domain.Relation{
									Id:             r.Id,
									ToNodeIsUnique: r.ToNodeIsUnique,
									Properties:     props,
								}); err != nil {
									return nil, fmt.Errorf("rename FK constraint %s -> %s: %w", oldC, newC, err)
								}
								eg.Relations[ri].Properties = props
								mutatedGraph = true
								matchedExistingFK = true
							}
							if matchedExistingFK && oldPKC == "" && pkRenamedTo == newC {
								tables[idx].PKConstraint = oldPKC
								pkRenamedTo = ""
							}
							if !matchedExistingFK && pkRenamedTo != "" && newC == pkRenamedTo {
								for ni, nd := range nodesByTable[curTblForPK] {
									if nd.Properties["key"] != "PRI" {
										continue
									}
									props := make(map[string]string, len(nd.Properties)+1)
									for k, v := range nd.Properties {
										props[k] = v
									}
									props["pk_constraint"] = pkRenamedTo
									if _, err := graphStore.SetNode(ctx, &domain.Node{
										Id:         nd.Id,
										Label:      curTblForPK,
										Name:       nd.DisplayName(),
										IsUnique:   nd.IsUnique,
										Degree:     nd.EffectiveDegree(),
										Properties: props,
									}); err != nil {
										return nil, fmt.Errorf("rename PK constraint on %s.%s: %w", curTblForPK, nd.DisplayName(), err)
									}
									nodesByTable[curTblForPK][ni].Properties = props
									mutatedGraph = true
								}
							}
						}
					}
					dropPKByC = shouldDropPKByConstraint(curTblForPK, tables[idx].PKConstraint, tables[idx].Fields, fks, eg.Relations, curNodeIDsForPK, alterRes.droppedConstraints)
				}
				if len(alterRes.droppedFKConstraints) > 0 {
					for _, cName := range alterRes.droppedFKConstraints {
						fks = filterFKsOnDropConstraint(fks, curTblForPK, cName)
						orphanDropFKs = append(orphanDropFKs, droppedFKSpec{table: curTblForPK, constraint: cName})
					}
				}
				if !ok {
					continue
				}
				for _, mf := range alterRes.modifiedFields {
					tables[idx].Fields = mergeModifiedField(tables[idx].Fields, mf)
				}
				clearFieldDefaults(tables[idx].Fields, alterRes.defaultClearedCols)
				for _, rf := range alterRes.renamedFields {
					curTbl := tables[idx].Table
					if rf.oldName != "" && rf.oldName != rf.field.Field {
						oldNodeIdx := -1
						newExists := false
						for ni, nd := range nodesByTable[curTbl] {
							col := nd.DisplayName()
							if col == rf.oldName {
								oldNodeIdx = ni
							}
							if col == rf.field.Field {
								newExists = true
							}
						}
						if oldNodeIdx >= 0 && !newExists {
							oldNode := nodesByTable[curTbl][oldNodeIdx]
							props := make(map[string]string, len(oldNode.Properties)+1)
							for k, v := range oldNode.Properties {
								props[k] = v
							}
							props["name"] = rf.field.Field
							if _, err := graphStore.SetNode(ctx, &domain.Node{
								Id:         oldNode.Id,
								Label:      curTbl,
								Name:       rf.field.Field,
								IsUnique:   oldNode.IsUnique,
								Degree:     oldNode.EffectiveDegree(),
								Properties: props,
							}); err != nil {
								return nil, fmt.Errorf("rename node %s.%s -> %s: %w", curTbl, rf.oldName, rf.field.Field, err)
							}
							oldNode.Name = rf.field.Field
							oldNode.Properties = props
							nodesByTable[curTbl][oldNodeIdx] = oldNode
							mutatedGraph = true
						} else if oldNodeIdx >= 0 && newExists {
							if _, err := graphStore.DeleteNodes(ctx, []*domain.Node{{Id: nodesByTable[curTbl][oldNodeIdx].Id}}); err != nil {
								return nil, fmt.Errorf("remove obsolete renamed node %s.%s: %w", curTbl, rf.oldName, err)
							}
							nodesByTable[curTbl] = append(nodesByTable[curTbl][:oldNodeIdx], nodesByTable[curTbl][oldNodeIdx+1:]...)
							mutatedGraph = true
						}
						rewriteFKColumnsOnRename(fks, curTbl, rf.oldName, rf.field.Field)
						stage2ColRename[curTbl+"\x00"+rf.oldName] = rf.field.Field
					}
					tables[idx].Fields = applyRenamedField(tables[idx].Fields, rf)
				}
				for _, dc := range alterRes.droppedCols {
					curTbl := tables[idx].Table
					tables[idx].Fields = applyDroppedFields(tables[idx].Fields, []string{dc})
					fks = filterFKsOnDropColumn(fks, curTbl, dc)
					if _, err := graphStore.DeleteNodes(ctx, []*domain.Node{{
						Id:         -1,
						Label:      curTbl,
						Name:       dc,
						Properties: map[string]string{"name": dc},
					}}); err != nil {
						return nil, fmt.Errorf("drop column node %s.%s: %w", curTbl, dc, err)
					}
					kept := make([]domain.Node, 0, len(nodesByTable[curTbl]))
					for _, nd := range nodesByTable[curTbl] {
						if nd.DisplayName() != dc {
							kept = append(kept, nd)
						}
					}
					nodesByTable[curTbl] = kept
					mutatedGraph = true
				}
				curTbl := tables[idx].Table
				effectiveDropPK := alterRes.dropPK || dropPKByC
				oldPKCount := 0
				if effectiveDropPK {
					oldPKCount = clearPrimaryKeys(tables[idx].Fields)
					tables[idx].PKConstraint = ""
				}
				applyTableFieldKeys(tables[idx].Fields, alterRes.pkCols, alterRes.uniqueCols, alterRes.mulCols)
				if alterRes.pkConstraint != "" && len(alterRes.pkCols) > 0 {
					tables[idx].PKConstraint = alterRes.pkConstraint
				}
				if effectiveDropPK {
					newPKCount := 0
					fieldKeyMap := make(map[string]string, len(tables[idx].Fields))
					for _, f := range tables[idx].Fields {
						fieldKeyMap[f.Field] = f.Key
						if f.Key == "PRI" {
							newPKCount++
						}
					}
					targetDeg := 1
					if newPKCount > 1 {
						targetDeg = newPKCount
					}
					for ni, nd := range nodesByTable[curTbl] {
						col := nd.DisplayName()
						newKey, hasField := fieldKeyMap[col]
						if !hasField {
							continue
						}
						deg := nd.EffectiveDegree()
						if oldPKCount > 1 && newKey != "PRI" && deg == oldPKCount {
							deg = targetDeg
						}
						isUni := newKey == "UNI" || (newKey == "PRI" && newPKCount == 1)
						props := make(map[string]string, len(nd.Properties)+2)
						for k, v := range nd.Properties {
							props[k] = v
						}
						props["key"] = newKey
						_, hadPKC := props["pk_constraint"]
						if hadPKC {
							delete(props, "pk_constraint")
						}
						if _, err := graphStore.SetNode(ctx, &domain.Node{
							Id:                nd.Id,
							Label:             curTbl,
							Name:              col,
							IsUnique:          isUni,
							Degree:            deg,
							Properties:        props,
							ReplaceProperties: hadPKC,
						}); err != nil {
							return nil, fmt.Errorf("update PK state on %s.%s: %w", curTbl, col, err)
						}
						nd.IsUnique = isUni
						nd.Degree = deg
						nd.Properties = props
						nodesByTable[curTbl][ni] = nd
						mutatedGraph = true
					}
					if preAlterPKCount != nil {
						preAlterPKCount[curTbl] = newPKCount
					}
				}
				if alterRes.newTableName != "" && alterRes.newTableName != tables[idx].Table {
					oldT := tables[idx].Table
					newT := alterRes.newTableName
					oldNodeIDs := make(map[int64]bool, len(nodesByTable[oldT]))
					for ni, nd := range nodesByTable[oldT] {
						oldNodeIDs[nd.Id] = true
						props := make(map[string]string, len(nd.Properties)+1)
						for k, v := range nd.Properties {
							props[k] = v
						}
						if col := nd.DisplayName(); col != "" {
							props["name"] = col
						}
						if _, err := graphStore.SetNode(ctx, &domain.Node{
							Id:         nd.Id,
							Label:      newT,
							Name:       nd.DisplayName(),
							IsUnique:   nd.IsUnique,
							Degree:     nd.EffectiveDegree(),
							Properties: props,
						}); err != nil {
							return nil, fmt.Errorf("rename table node %s.%s -> %s: %w", oldT, nd.DisplayName(), newT, err)
						}
						nd.Label = newT
						nd.Properties = props
						nodesByTable[oldT][ni] = nd
						mutatedGraph = true
					}
					tables[idx].Table = newT
					nodesByTable[newT] = append(nodesByTable[newT], nodesByTable[oldT]...)
					delete(nodesByTable, oldT)
					delete(hydratedIdx, oldT)
					hydratedIdx[newT] = idx
					if cnt, has := preAlterPKCount[oldT]; has {
						preAlterPKCount[newT] = cnt
						delete(preAlterPKCount, oldT)
					}
					stage2TableRename[oldT] = newT
					prefix := oldT + "\x00"
					var toCopy [][2]string
					for k, v := range stage2ColRename {
						if strings.HasPrefix(k, prefix) {
							toCopy = append(toCopy, [2]string{newT + "\x00" + strings.TrimPrefix(k, prefix), v})
						}
					}
					for _, kv := range toCopy {
						stage2ColRename[kv[0]] = kv[1]
					}
					for ri := range eg.Relations {
						r := eg.Relations[ri]
						if r.Type != "SAME_TABLE" || r.Properties["table"] != oldT {
							continue
						}
						fromMatch := r.FromNode != nil && (r.FromNode.Label == oldT || oldNodeIDs[r.FromNode.Id])
						toMatch := r.ToNode != nil && (r.ToNode.Label == oldT || oldNodeIDs[r.ToNode.Id])
						if !fromMatch && !toMatch {
							continue
						}
						props := make(map[string]string, len(r.Properties))
						for k, v := range r.Properties {
							props[k] = v
						}
						props["table"] = newT
						if _, err := graphStore.SetRelation(ctx, &domain.Relation{
							Id:             r.Id,
							ToNodeIsUnique: r.ToNodeIsUnique,
							Properties:     props,
						}); err != nil {
							return nil, fmt.Errorf("update SAME_TABLE table property %s -> %s: %w", oldT, newT, err)
						}
						eg.Relations[ri].Properties = props
						mutatedGraph = true
					}
					rewriteFKTableOnRename(fks, oldT, newT)
					for i := range orphanDropFKs {
						if orphanDropFKs[i].table == oldT {
							orphanDropFKs[i].table = newT
						}
					}
					resolvePendingLikes()
				}
			}
			resolvePendingLikes()
			if len(orphanDropFKs) > 0 {
				var dropRelIDs []int64
				seenRelID := make(map[int64]bool)
				tableNodeIDs := make(map[string]map[int64]bool)
				for tbl, nds := range nodesByTable {
					m := make(map[int64]bool, len(nds))
					for _, nd := range nds {
						m[nd.Id] = true
					}
					tableNodeIDs[tbl] = m
				}
				for _, r := range eg.Relations {
					if r.Type != "FK" {
						continue
					}
					cname := r.Properties["constraint"]
					if cname == "" {
						continue
					}
					for _, spec := range orphanDropFKs {
						if cname != spec.constraint {
							continue
						}
						idSet := tableNodeIDs[spec.table]
						fromMatch := r.FromNode != nil && (r.FromNode.Label == spec.table || idSet[r.FromNode.Id])
						toMatch := r.ToNode != nil && (r.ToNode.Label == spec.table || idSet[r.ToNode.Id])
						if (fromMatch || toMatch) && !seenRelID[r.Id] {
							seenRelID[r.Id] = true
							dropRelIDs = append(dropRelIDs, r.Id)
						}
					}
				}
				if len(dropRelIDs) > 0 {
					if _, err := graphStore.DeleteRelations(ctx, &domain.DeleteRelationsRequest{Ids: dropRelIDs}); err != nil {
						return nil, fmt.Errorf("drop FK constraint relations: %w", err)
					}
					mutatedGraph = true
				}
			}
			for _, idxRes := range orphanIndexes {
				if idxRes.noOp {
					continue
				}
				resolvedTbl := resolveStage2Table(idxRes.table)
				if idx, ok := ensureHydrated(resolvedTbl); ok {
					resolvedUni := make([]string, len(idxRes.uniqueCols))
					for i, col := range idxRes.uniqueCols {
						resolvedUni[i] = resolveStage2Col(resolvedTbl, col)
					}
					resolvedMul := make([]string, len(idxRes.mulCols))
					for i, col := range idxRes.mulCols {
						resolvedMul[i] = resolveStage2Col(resolvedTbl, col)
					}
					applyTableFieldKeys(tables[idx].Fields, nil, resolvedUni, resolvedMul)
				}
			}
			for _, cmt := range orphanComments {
				resolvedTbl := resolveStage2Table(cmt.table)
				resolvedCol := resolveStage2Col(resolvedTbl, cmt.col)
				if idx, ok := ensureHydrated(resolvedTbl); ok {
					for fi := range tables[idx].Fields {
						if tables[idx].Fields[fi].Field == resolvedCol {
							tables[idx].Fields[fi].Comment = cmt.comment
							break
						}
					}
				}
			}
		}
	} else if req.ClearExisting && (len(orphanAlters) > 0 || len(orphanIndexes) > 0 || len(orphanComments) > 0 || len(orphanLikes) > 0) {
		tables, fks = materializeOrphanAddedTables(tables, fks, orphanAlters, orphanIndexes, orphanComments, orphanLikes)
	}
	nonEmptyTables := make([]schemaTableInput, 0, len(tables))
	for _, ti := range tables {
		if len(ti.Fields) > 0 {
			nonEmptyTables = append(nonEmptyTables, ti)
		}
	}
	tables = nonEmptyTables
	if len(tables) == 0 && len(fks) == 0 {
		if mutatedGraph {
			return &domain.SyncRDSResult{
				Database:     "ddl",
				SyncedTables: []string{},
				Nodes:        []domain.Node{},
				Relations:    []domain.Relation{},
			}, nil
		}
		return nil, fmt.Errorf("no valid CREATE TABLE or ALTER TABLE statements matched any table in DDL")
	}
	if req.ClearExisting {
		if err := graphStore.ClearGraph(ctx); err != nil {
			return nil, fmt.Errorf("clear graph before DDL import: %w", err)
		}
	}

	return syncSchemaToGraph(ctx, graphStore, "ddl", tables, fks, importFK, linkTable, req.InferRelations, false, preAlterPKCount)
}

func materializeOrphanAddedTables(
	tables []schemaTableInput,
	fks []domain.ForeignKeyInfo,
	orphanAlters []alterTableResult,
	orphanIndexes []createIndexResult,
	orphanComments []columnCommentResult,
	orphanLikes [][2]string,
) ([]schemaTableInput, []domain.ForeignKeyInfo) {
	idxByTable := make(map[string]int, len(tables))
	for i, ti := range tables {
		idxByTable[ti.Table] = i
	}
	tableRenameMap := make(map[string]string)
	colRenameMap := make(map[string]string)
	resolveTable := func(t string) string {
		cur := t
		for hop := 0; hop < 16; hop++ {
			next, ok := tableRenameMap[cur]
			if !ok || next == "" || next == cur {
				break
			}
			cur = next
		}
		return cur
	}
	resolveCol := func(t, c string) string {
		cur := c
		for hop := 0; hop < 16; hop++ {
			next, ok := colRenameMap[t+"\x00"+cur]
			if !ok || next == "" || next == cur {
				break
			}
			cur = next
		}
		return cur
	}
	pendingLikes := orphanLikes
	resolvePendingLikes := func() {
		for progressed := true; progressed && len(pendingLikes) > 0; {
			progressed = false
			var remaining [][2]string
			for _, pair := range pendingLikes {
				newTbl, srcTbl := pair[0], pair[1]
				if _, exists := idxByTable[newTbl]; exists {
					progressed = true
					continue
				}
				srcTarget := resolveTable(srcTbl)
				if sIdx, ok := idxByTable[srcTarget]; ok && len(tables[sIdx].Fields) > 0 {
					idxByTable[newTbl] = len(tables)
					tables = append(tables, schemaTableInput{
						Table:  newTbl,
						Fields: cloneFieldInfoSlice(tables[sIdx].Fields),
					})
					progressed = true
				} else {
					remaining = append(remaining, [2]string{newTbl, srcTarget})
				}
			}
			pendingLikes = remaining
		}
	}
	resolvePendingLikes()
	for _, alterRes := range orphanAlters {
		idx, exists := idxByTable[alterRes.table]
		if !exists {
			if mapped := resolveTable(alterRes.table); mapped != alterRes.table {
				if mIdx, ok := idxByTable[mapped]; ok {
					idx = mIdx
					exists = true
				}
			}
		}
		if !exists && len(alterRes.addedFields) > 0 {
			idx = len(tables)
			idxByTable[alterRes.table] = idx
			tables = append(tables, schemaTableInput{
				Table:  alterRes.table,
				Fields: append([]domain.FieldInfo(nil), alterRes.addedFields...),
			})
			exists = true
			resolvePendingLikes()
		} else if exists && len(alterRes.addedFields) > 0 {
			for _, af := range alterRes.addedFields {
				tables[idx].Fields = mergeModifiedField(tables[idx].Fields, af)
			}
		}
		if exists && len(alterRes.renamedConstraints) > 0 {
			applyConstraintRenames(tables[idx].Table, &tables[idx].PKConstraint, tables[idx].Fields, fks, alterRes.renamedConstraints)
		}
		dropPKByC := exists && shouldDropPKByConstraint(tables[idx].Table, tables[idx].PKConstraint, tables[idx].Fields, fks, nil, nil, alterRes.droppedConstraints)
		if len(alterRes.droppedFKConstraints) > 0 {
			curTbl := alterRes.table
			if exists {
				curTbl = tables[idx].Table
			}
			for _, cName := range alterRes.droppedFKConstraints {
				fks = filterFKsOnDropConstraint(fks, curTbl, cName)
			}
		}
		if !exists {
			continue
		}
		for _, mf := range alterRes.modifiedFields {
			tables[idx].Fields = mergeModifiedField(tables[idx].Fields, mf)
		}
		clearFieldDefaults(tables[idx].Fields, alterRes.defaultClearedCols)
		for _, rf := range alterRes.renamedFields {
			tables[idx].Fields = applyRenamedField(tables[idx].Fields, rf)
			if rf.oldName != "" && rf.oldName != rf.field.Field {
				rewriteFKColumnsOnRename(fks, tables[idx].Table, rf.oldName, rf.field.Field)
				colRenameMap[tables[idx].Table+"\x00"+rf.oldName] = rf.field.Field
			}
		}
		if len(alterRes.droppedCols) > 0 {
			tables[idx].Fields = applyDroppedFields(tables[idx].Fields, alterRes.droppedCols)
			for _, dc := range alterRes.droppedCols {
				fks = filterFKsOnDropColumn(fks, tables[idx].Table, dc)
			}
		}
		if alterRes.dropPK || dropPKByC {
			clearPrimaryKeys(tables[idx].Fields)
			tables[idx].PKConstraint = ""
		}
		applyTableFieldKeys(tables[idx].Fields, alterRes.pkCols, alterRes.uniqueCols, alterRes.mulCols)
		if alterRes.pkConstraint != "" && len(alterRes.pkCols) > 0 {
			tables[idx].PKConstraint = alterRes.pkConstraint
		}
		if alterRes.newTableName != "" && alterRes.newTableName != tables[idx].Table {
			oldT := tables[idx].Table
			newT := alterRes.newTableName
			tables[idx].Table = newT
			delete(idxByTable, oldT)
			idxByTable[newT] = idx
			tableRenameMap[oldT] = newT
			prefix := oldT + "\x00"
			var toCopy [][2]string
			for k, v := range colRenameMap {
				if strings.HasPrefix(k, prefix) {
					toCopy = append(toCopy, [2]string{newT + "\x00" + strings.TrimPrefix(k, prefix), v})
				}
			}
			for _, kv := range toCopy {
				colRenameMap[kv[0]] = kv[1]
			}
			rewriteFKTableOnRename(fks, oldT, newT)
			resolvePendingLikes()
		}
	}
	resolvePendingLikes()
	for _, idxRes := range orphanIndexes {
		if idxRes.noOp {
			continue
		}
		resolvedTbl := resolveTable(idxRes.table)
		idx, exists := idxByTable[resolvedTbl]
		if !exists {
			continue
		}
		resolvedUni := make([]string, len(idxRes.uniqueCols))
		for i, col := range idxRes.uniqueCols {
			resolvedUni[i] = resolveCol(resolvedTbl, col)
		}
		resolvedMul := make([]string, len(idxRes.mulCols))
		for i, col := range idxRes.mulCols {
			resolvedMul[i] = resolveCol(resolvedTbl, col)
		}
		applyTableFieldKeys(tables[idx].Fields, nil, resolvedUni, resolvedMul)
	}
	for _, cmt := range orphanComments {
		resolvedTbl := resolveTable(cmt.table)
		idx, exists := idxByTable[resolvedTbl]
		if !exists {
			continue
		}
		resolvedCol := resolveCol(resolvedTbl, cmt.col)
		for fi := range tables[idx].Fields {
			if tables[idx].Fields[fi].Field == resolvedCol {
				tables[idx].Fields[fi].Comment = cmt.comment
				break
			}
		}
	}
	nonEmpty := make([]schemaTableInput, 0, len(tables))
	for _, ti := range tables {
		if len(ti.Fields) > 0 {
			nonEmpty = append(nonEmpty, ti)
		}
	}
	return nonEmpty, fks
}

// ParseMySQLDDL parses CREATE TABLE statements (MySQL dialect) into table metadata and foreign keys.
func ParseMySQLDDL(ddl string) ([]schemaTableInput, []domain.ForeignKeyInfo, error) {
	tables, fks, orphanAlters, orphanIndexes, orphanComments, _, _, orphanLikes, sawRecognizedDDL, err := parseMySQLDDLDetailed(ddl)
	if err != nil {
		return nil, nil, err
	}
	if len(orphanAlters) > 0 || len(orphanIndexes) > 0 || len(orphanComments) > 0 || len(orphanLikes) > 0 {
		tables, fks = materializeOrphanAddedTables(tables, fks, orphanAlters, orphanIndexes, orphanComments, orphanLikes)
	} else {
		nonEmpty := make([]schemaTableInput, 0, len(tables))
		for _, ti := range tables {
			if len(ti.Fields) > 0 {
				nonEmpty = append(nonEmpty, ti)
			}
		}
		tables = nonEmpty
	}
	if len(tables) == 0 && len(fks) == 0 && !sawRecognizedDDL {
		return nil, nil, fmt.Errorf("no valid CREATE TABLE or ALTER TABLE FOREIGN KEY statements found in DDL")
	}
	return tables, fks, nil
}

func cloneFieldInfoSlice(src []domain.FieldInfo) []domain.FieldInfo {
	out := make([]domain.FieldInfo, len(src))
	copy(out, src)
	return out
}

func parseCreateTableLikeStatement(stmt string) (newTable, srcTable string, ok bool) {
	trimmed := strings.TrimSpace(stmt)
	if trimmed == "" {
		return "", "", false
	}
	pos := 0
	tok, nextPos := readWordOrQuoted(trimmed, pos)
	if isQuotedIdentToken(tok) || !strings.EqualFold(tok, "CREATE") {
		return "", "", false
	}
	pos = nextPos
	tok, nextPos = readWordOrQuoted(trimmed, pos)
	for !isQuotedIdentToken(tok) &&
		(strings.EqualFold(tok, "GLOBAL") ||
			strings.EqualFold(tok, "LOCAL") ||
			strings.EqualFold(tok, "TEMPORARY") ||
			strings.EqualFold(tok, "TEMP") ||
			strings.EqualFold(tok, "UNLOGGED")) {
		pos = nextPos
		tok, nextPos = readWordOrQuoted(trimmed, pos)
	}
	if isQuotedIdentToken(tok) || !strings.EqualFold(tok, "TABLE") {
		return "", "", false
	}
	pos = nextPos
	savePos := pos
	t1, p1 := readWordOrQuoted(trimmed, pos)
	t2, p2 := readWordOrQuoted(trimmed, p1)
	t3, p3 := readWordOrQuoted(trimmed, p2)
	if !isQuotedIdentToken(t1) && strings.EqualFold(t1, "IF") && strings.EqualFold(t2, "NOT") && strings.EqualFold(t3, "EXISTS") {
		pos = p3
	} else {
		pos = savePos
	}
	rawNew, pos := readTableIdent(trimmed, pos)
	newTable = cleanTableIdent(rawNew)
	if newTable == "" || myUtils.ValidateIdentifier(newTable) != nil {
		return "", "", false
	}
	for pos < len(trimmed) && isSpace(trimmed[pos]) {
		pos++
	}
	if pos >= len(trimmed) {
		return "", "", false
	}
	if trimmed[pos] != '(' {
		kw, afterKW := readWordOrQuoted(trimmed, pos)
		if !isQuotedIdentToken(kw) && strings.EqualFold(kw, "LIKE") {
			rawSrc, _ := readTableIdent(trimmed, afterKW)
			srcTable = cleanTableIdent(rawSrc)
		}
	} else {
		closeIdx := findMatchingParen(trimmed, pos)
		if closeIdx > pos {
			items := splitTopLevelComma(trimmed[pos+1 : closeIdx])
			if len(items) == 1 {
				clause := strings.TrimSpace(items[0])
				kw, afterKW := readWordOrQuoted(clause, 0)
				if !isQuotedIdentToken(kw) && strings.EqualFold(kw, "LIKE") {
					rawSrc, _ := readTableIdent(clause, afterKW)
					srcTable = cleanTableIdent(rawSrc)
				}
			}
		}
	}
	if srcTable == "" || myUtils.ValidateIdentifier(srcTable) != nil {
		return "", "", false
	}
	return newTable, srcTable, true
}

func parsePartitionOfStatement(stmt string) bool {
	trimmed := strings.TrimSpace(stmt)
	if trimmed == "" {
		return false
	}
	pos := 0
	tok, nextPos := readWordOrQuoted(trimmed, pos)
	if isQuotedIdentToken(tok) || !strings.EqualFold(tok, "CREATE") {
		return false
	}
	pos = nextPos
	tok, nextPos = readWordOrQuoted(trimmed, pos)
	for !isQuotedIdentToken(tok) &&
		(strings.EqualFold(tok, "GLOBAL") ||
			strings.EqualFold(tok, "LOCAL") ||
			strings.EqualFold(tok, "TEMPORARY") ||
			strings.EqualFold(tok, "TEMP") ||
			strings.EqualFold(tok, "UNLOGGED")) {
		pos = nextPos
		tok, nextPos = readWordOrQuoted(trimmed, pos)
	}
	if isQuotedIdentToken(tok) || !strings.EqualFold(tok, "TABLE") {
		return false
	}
	pos = nextPos
	savePos := pos
	t1, p1 := readWordOrQuoted(trimmed, pos)
	t2, p2 := readWordOrQuoted(trimmed, p1)
	t3, p3 := readWordOrQuoted(trimmed, p2)
	if !isQuotedIdentToken(t1) && strings.EqualFold(t1, "IF") && strings.EqualFold(t2, "NOT") && strings.EqualFold(t3, "EXISTS") {
		pos = p3
	} else {
		pos = savePos
	}
	rawChild, pos := readTableIdent(trimmed, pos)
	childTbl := cleanTableIdent(rawChild)
	if childTbl == "" || myUtils.ValidateIdentifier(childTbl) != nil {
		return false
	}
	kw1, afterKW1 := readWordOrQuoted(trimmed, pos)
	if isQuotedIdentToken(kw1) || !strings.EqualFold(kw1, "PARTITION") {
		return false
	}
	kw2, afterOf := readWordOrQuoted(trimmed, afterKW1)
	if isQuotedIdentToken(kw2) || !strings.EqualFold(kw2, "OF") {
		return false
	}
	rawParent, _ := readTableIdent(trimmed, afterOf)
	parentTbl := cleanTableIdent(rawParent)
	return parentTbl != "" && myUtils.ValidateIdentifier(parentTbl) == nil
}

func parseAlterIndexStatement(stmt string) bool {
	trimmed := strings.TrimSpace(stmt)
	if trimmed == "" {
		return false
	}
	t1, p1 := readWordOrQuoted(trimmed, 0)
	if isQuotedIdentToken(t1) || !strings.EqualFold(t1, "ALTER") {
		return false
	}
	t2, p2 := readWordOrQuoted(trimmed, p1)
	if isQuotedIdentToken(t2) || !strings.EqualFold(t2, "INDEX") {
		return false
	}
	pos := p2
	tA, pA := readWordOrQuoted(trimmed, pos)
	tB, pB := readWordOrQuoted(trimmed, pA)
	if !isQuotedIdentToken(tA) && strings.EqualFold(tA, "IF") && strings.EqualFold(tB, "EXISTS") {
		pos = pB
	}
	rawOld, afterOld := readTableIdent(trimmed, pos)
	oldIdx := cleanTableIdent(rawOld)
	if oldIdx == "" || myUtils.ValidateIdentifier(oldIdx) != nil {
		return false
	}
	tRen, afterRen := readWordOrQuoted(trimmed, afterOld)
	tTo, afterTo := readWordOrQuoted(trimmed, afterRen)
	if isQuotedIdentToken(tRen) || !strings.EqualFold(tRen, "RENAME") ||
		isQuotedIdentToken(tTo) || !strings.EqualFold(tTo, "TO") {
		return false
	}
	rawNew, _ := readTableIdent(trimmed, afterTo)
	newIdx := cleanTableIdent(rawNew)
	return newIdx != "" && myUtils.ValidateIdentifier(newIdx) == nil
}

func parseDropIndexStatement(stmt string) bool {
	trimmed := strings.TrimSpace(stmt)
	if trimmed == "" {
		return false
	}
	t1, p1 := readWordOrQuoted(trimmed, 0)
	if isQuotedIdentToken(t1) || !strings.EqualFold(t1, "DROP") {
		return false
	}
	t2, p2 := readWordOrQuoted(trimmed, p1)
	if isQuotedIdentToken(t2) || !strings.EqualFold(t2, "INDEX") {
		return false
	}
	pos := p2
	tok, np := readWordOrQuoted(trimmed, pos)
	if !isQuotedIdentToken(tok) && strings.EqualFold(tok, "CONCURRENTLY") {
		pos = np
	}
	tA, pA := readWordOrQuoted(trimmed, pos)
	tB, pB := readWordOrQuoted(trimmed, pA)
	if !isQuotedIdentToken(tA) && strings.EqualFold(tA, "IF") && strings.EqualFold(tB, "EXISTS") {
		pos = pB
	}
	rawIdx, _ := readTableIdent(trimmed, pos)
	idxName := cleanTableIdent(rawIdx)
	return idxName != "" && myUtils.ValidateIdentifier(idxName) == nil
}

func parseTruncateTableStatement(stmt string) bool {
	trimmed := strings.TrimSpace(stmt)
	if trimmed == "" {
		return false
	}
	t1, p1 := readWordOrQuoted(trimmed, 0)
	if isQuotedIdentToken(t1) || !strings.EqualFold(t1, "TRUNCATE") {
		return false
	}
	pos := p1
	tok, np := readWordOrQuoted(trimmed, pos)
	if !isQuotedIdentToken(tok) && strings.EqualFold(tok, "TABLE") {
		pos = np
		tok, np = readWordOrQuoted(trimmed, pos)
	}
	if !isQuotedIdentToken(tok) && strings.EqualFold(tok, "ONLY") {
		pos = np
	}
	rawTbl, _ := readTableIdent(trimmed, pos)
	tbl := cleanTableIdent(rawTbl)
	return tbl != "" && myUtils.ValidateIdentifier(tbl) == nil
}

func parseMySQLDDLDetailed(ddl string) ([]schemaTableInput, []domain.ForeignKeyInfo, []alterTableResult, []createIndexResult, []columnCommentResult, []string, []droppedFKSpec, [][2]string, bool, error) {
	cleaned := stripSQLComments(ddl)
	stmts := splitSQLStatements(cleaned)

	var tables []schemaTableInput
	var fks []domain.ForeignKeyInfo
	var deferredAlters []alterTableResult
	var deferredIndexes []createIndexResult
	var deferredComments []columnCommentResult
	var deferredLikes [][2]string
	var orphanAlters []alterTableResult
	var orphanIndexes []createIndexResult
	var orphanComments []columnCommentResult
	var orphanDropTables []string
	var orphanLikes [][2]string
	dropTableSeen := make(map[string]bool)
	var orphanDropFKs []droppedFKSpec
	sawRecognizedDDL := false
	tableSeen := make(map[string]bool)
	tableIdxByName := make(map[string]int)
	tableRenameMap := make(map[string]string)
	colRenameMap := make(map[string]string)

	resolveTable := func(t string) string {
		cur := t
		for hop := 0; hop < 16; hop++ {
			next, ok := tableRenameMap[cur]
			if !ok || next == "" || next == cur {
				break
			}
			cur = next
		}
		return cur
	}
	resolveCol := func(t, c string) string {
		cur := c
		for hop := 0; hop < 16; hop++ {
			next, ok := colRenameMap[t+"\x00"+cur]
			if !ok || next == "" || next == cur {
				break
			}
			cur = next
		}
		return cur
	}

	applyAlter := func(alterRes alterTableResult, allowCreate bool) bool {
		targetTbl := alterRes.table
		idx, exists := tableIdxByName[targetTbl]
		if !exists {
			if mapped := resolveTable(targetTbl); mapped != targetTbl {
				if mIdx, ok := tableIdxByName[mapped]; ok {
					targetTbl = mapped
					idx = mIdx
					exists = true
				}
			}
		}
		if !exists && allowCreate && len(alterRes.addedFields) > 0 {
			tableSeen[targetTbl] = true
			idx = len(tables)
			tableIdxByName[targetTbl] = idx
			tables = append(tables, schemaTableInput{
				Table:  targetTbl,
				Fields: append([]domain.FieldInfo(nil), alterRes.addedFields...),
			})
			exists = true
		} else if exists && len(alterRes.addedFields) > 0 {
			for _, af := range alterRes.addedFields {
				tables[idx].Fields = mergeModifiedField(tables[idx].Fields, af)
			}
		}
		if !exists {
			return false
		}
		for _, mf := range alterRes.modifiedFields {
			tables[idx].Fields = mergeModifiedField(tables[idx].Fields, mf)
		}
		clearFieldDefaults(tables[idx].Fields, alterRes.defaultClearedCols)
		for _, rf := range alterRes.renamedFields {
			tables[idx].Fields = applyRenamedField(tables[idx].Fields, rf)
			if rf.oldName != "" && rf.oldName != rf.field.Field {
				rewriteFKColumnsOnRename(fks, tables[idx].Table, rf.oldName, rf.field.Field)
				colRenameMap[tables[idx].Table+"\x00"+rf.oldName] = rf.field.Field
			}
		}
		if len(alterRes.droppedCols) > 0 {
			tables[idx].Fields = applyDroppedFields(tables[idx].Fields, alterRes.droppedCols)
			for _, dc := range alterRes.droppedCols {
				fks = filterFKsOnDropColumn(fks, tables[idx].Table, dc)
			}
		}
		if len(alterRes.renamedConstraints) > 0 {
			applyConstraintRenames(tables[idx].Table, &tables[idx].PKConstraint, tables[idx].Fields, fks, alterRes.renamedConstraints)
		}
		dropPKByC := shouldDropPKByConstraint(tables[idx].Table, tables[idx].PKConstraint, tables[idx].Fields, fks, nil, nil, alterRes.droppedConstraints)
		if len(alterRes.droppedFKConstraints) > 0 {
			for _, cName := range alterRes.droppedFKConstraints {
				fks = filterFKsOnDropConstraint(fks, tables[idx].Table, cName)
				orphanDropFKs = append(orphanDropFKs, droppedFKSpec{table: tables[idx].Table, constraint: cName})
			}
		}
		if alterRes.dropPK || dropPKByC {
			clearPrimaryKeys(tables[idx].Fields)
			tables[idx].PKConstraint = ""
		}
		applyTableFieldKeys(tables[idx].Fields, alterRes.pkCols, alterRes.uniqueCols, alterRes.mulCols)
		if alterRes.pkConstraint != "" && len(alterRes.pkCols) > 0 {
			tables[idx].PKConstraint = alterRes.pkConstraint
		}
		if alterRes.newTableName != "" && alterRes.newTableName != tables[idx].Table {
			oldT := tables[idx].Table
			newT := alterRes.newTableName
			tables[idx].Table = newT
			delete(tableIdxByName, oldT)
			tableIdxByName[newT] = idx
			tableSeen[newT] = true
			tableRenameMap[oldT] = newT
			prefix := oldT + "\x00"
			var toCopy [][2]string
			for k, v := range colRenameMap {
				if strings.HasPrefix(k, prefix) {
					toCopy = append(toCopy, [2]string{newT + "\x00" + strings.TrimPrefix(k, prefix), v})
				}
			}
			for _, kv := range toCopy {
				colRenameMap[kv[0]] = kv[1]
			}
			rewriteFKTableOnRename(fks, oldT, newT)
			for i := range orphanDropFKs {
				if orphanDropFKs[i].table == oldT {
					orphanDropFKs[i].table = newT
				}
			}
		}
		return true
	}

	for _, stmt := range stmts {
		if droppedTbls, okDrop := parseDropTableStatement(stmt); okDrop {
			sawRecognizedDDL = true
			for _, dt := range droppedTbls {
				target := dt
				if _, ok := tableIdxByName[target]; !ok {
					if mapped := resolveTable(dt); mapped != dt {
						target = mapped
					}
				}
				if idx, exists := tableIdxByName[target]; exists {
					tables[idx].Fields = nil
					delete(tableIdxByName, target)
					delete(tableSeen, target)
					fks = filterFKsOnDropTable(fks, target)
				} else if !dropTableSeen[dt] {
					dropTableSeen[dt] = true
					orphanDropTables = append(orphanDropTables, dt)
				}
			}
			continue
		}

		if parseDropIndexStatement(stmt) || parseAlterIndexStatement(stmt) || parseTruncateTableStatement(stmt) {
			sawRecognizedDDL = true
			continue
		}

		if parsePartitionOfStatement(stmt) {
			sawRecognizedDDL = true
			continue
		}

		if newTbl, srcTbl, okLike := parseCreateTableLikeStatement(stmt); okLike {
			if !tableSeen[newTbl] {
				srcTarget := srcTbl
				if _, ok := tableIdxByName[srcTarget]; !ok {
					if mapped := resolveTable(srcTbl); mapped != srcTbl {
						srcTarget = mapped
					}
				}
				if sIdx, ok := tableIdxByName[srcTarget]; ok && len(tables[sIdx].Fields) > 0 {
					tableSeen[newTbl] = true
					tableIdxByName[newTbl] = len(tables)
					tables = append(tables, schemaTableInput{
						Table:  newTbl,
						Fields: cloneFieldInfoSlice(tables[sIdx].Fields),
					})
				} else {
					deferredLikes = append(deferredLikes, [2]string{newTbl, srcTbl})
				}
			}
			continue
		}

		ti, tableFKs, ok, err := parseCreateTableStatement(stmt)
		if err != nil {
			return nil, nil, nil, nil, nil, nil, nil, nil, false, err
		}
		if ok {
			if tableSeen[ti.Table] {
				continue
			}
			tableSeen[ti.Table] = true
			tableIdxByName[ti.Table] = len(tables)
			tables = append(tables, ti)
			fks = append(fks, tableFKs...)
			continue
		}

		if alterList, okAlter := parseAlterTableStatements(stmt); okAlter {
			for _, alterRes := range alterList {
				if alterRes.noOpDDL {
					sawRecognizedDDL = true
				}
				fks = append(fks, alterRes.fks...)
				if !applyAlter(alterRes, false) &&
					(len(alterRes.pkCols) > 0 || len(alterRes.uniqueCols) > 0 || len(alterRes.mulCols) > 0 ||
						len(alterRes.addedFields) > 0 || len(alterRes.modifiedFields) > 0 ||
						len(alterRes.defaultClearedCols) > 0 ||
						len(alterRes.renamedFields) > 0 || len(alterRes.renamedConstraints) > 0 || len(alterRes.droppedCols) > 0 ||
						len(alterRes.droppedFKConstraints) > 0 || alterRes.dropPK || alterRes.newTableName != "") {
					deferredAlters = append(deferredAlters, alterRes)
				}
			}
			continue
		}

		if renames, okRen := parseRenameTableStatement(stmt); okRen {
			for _, alterRes := range renames {
				if !applyAlter(alterRes, false) {
					deferredAlters = append(deferredAlters, alterRes)
				}
			}
			continue
		}

		if idxRes, okIdx := parseCreateIndexStatement(stmt); okIdx {
			sawRecognizedDDL = true
			if idxRes.noOp {
				continue
			}
			if idx, exists := tableIdxByName[idxRes.table]; exists {
				applyTableFieldKeys(tables[idx].Fields, nil, idxRes.uniqueCols, idxRes.mulCols)
			} else {
				deferredIndexes = append(deferredIndexes, idxRes)
			}
			continue
		}

		if tbl, col, comment, okCmt := parseCommentOnColumnStatement(stmt); okCmt {
			sawRecognizedDDL = true
			if idx, exists := tableIdxByName[tbl]; exists {
				for fi := range tables[idx].Fields {
					if tables[idx].Fields[fi].Field == col {
						tables[idx].Fields[fi].Comment = comment
						break
					}
				}
			} else {
				deferredComments = append(deferredComments, columnCommentResult{table: tbl, col: col, comment: comment})
			}
		}
	}

	// Resolve deferred CREATE TABLE ... LIKE statements before deferred ALTER/INDEX/COMMENT
	// so forward-referenced LIKE tables receive subsequent edits in the same batch.
	for progressed := true; progressed && len(deferredLikes) > 0; {
		progressed = false
		var remaining [][2]string
		for _, pair := range deferredLikes {
			newTbl, srcTbl := pair[0], pair[1]
			if tableSeen[newTbl] {
				progressed = true
				continue
			}
			srcTarget := resolveTable(srcTbl)
			if sIdx, ok := tableIdxByName[srcTarget]; ok && len(tables[sIdx].Fields) > 0 {
				tableSeen[newTbl] = true
				tableIdxByName[newTbl] = len(tables)
				tables = append(tables, schemaTableInput{
					Table:  newTbl,
					Fields: cloneFieldInfoSlice(tables[sIdx].Fields),
				})
				progressed = true
			} else {
				remaining = append(remaining, [2]string{newTbl, srcTarget})
			}
		}
		deferredLikes = remaining
	}
	orphanLikes = append(orphanLikes, deferredLikes...)

	// Retry deferred ALTER / INDEX / COMMENT statements without allowCreate so ImportDDLWithStore
	// can hydrate existing tables from graphStore before creating new ones.
	for _, alterRes := range deferredAlters {
		if !applyAlter(alterRes, false) {
			if len(alterRes.pkCols) > 0 || len(alterRes.uniqueCols) > 0 || len(alterRes.mulCols) > 0 ||
				len(alterRes.addedFields) > 0 || len(alterRes.modifiedFields) > 0 ||
				len(alterRes.defaultClearedCols) > 0 ||
				len(alterRes.renamedFields) > 0 || len(alterRes.renamedConstraints) > 0 || len(alterRes.droppedCols) > 0 ||
				len(alterRes.droppedFKConstraints) > 0 || alterRes.dropPK || alterRes.newTableName != "" {
				orphanAlters = append(orphanAlters, alterRes)
			}
		}
	}
	for _, idxRes := range deferredIndexes {
		resolvedTbl := resolveTable(idxRes.table)
		resolvedUni := make([]string, len(idxRes.uniqueCols))
		for i, col := range idxRes.uniqueCols {
			resolvedUni[i] = resolveCol(resolvedTbl, col)
		}
		resolvedMul := make([]string, len(idxRes.mulCols))
		for i, col := range idxRes.mulCols {
			resolvedMul[i] = resolveCol(resolvedTbl, col)
		}
		resolvedIdx := createIndexResult{
			table:      resolvedTbl,
			uniqueCols: resolvedUni,
			mulCols:    resolvedMul,
		}
		if idx, exists := tableIdxByName[resolvedTbl]; exists {
			applyTableFieldKeys(tables[idx].Fields, nil, resolvedUni, resolvedMul)
		} else {
			orphanIndexes = append(orphanIndexes, resolvedIdx)
		}
	}
	for _, cmt := range deferredComments {
		resolvedTbl := resolveTable(cmt.table)
		resolvedCol := resolveCol(resolvedTbl, cmt.col)
		resolvedCmt := columnCommentResult{table: resolvedTbl, col: resolvedCol, comment: cmt.comment}
		if idx, exists := tableIdxByName[resolvedTbl]; exists {
			for fi := range tables[idx].Fields {
				if tables[idx].Fields[fi].Field == resolvedCol {
					tables[idx].Fields[fi].Comment = cmt.comment
					break
				}
			}
		} else {
			orphanComments = append(orphanComments, resolvedCmt)
		}
	}

	// Resolve implicit REFERENCES parent (without explicit column list) against parsed PK/UNI columns.
	ordByConstraint := make(map[string]int)
	for i := range fks {
		if fks[i].ReferencedColumnName != "" {
			continue
		}
		ck := fks[i].TableName + "\x00" + fks[i].ConstraintName + "\x00" + fks[i].ReferencedTableName
		ord := ordByConstraint[ck]
		ordByConstraint[ck] = ord + 1

		idx, exists := tableIdxByName[fks[i].ReferencedTableName]
		if !exists {
			continue // leave empty so syncSchemaToGraph can resolve against existing graph PKs
		}
		var pks []string
		var unis []string
		for _, f := range tables[idx].Fields {
			if f.Key == "PRI" {
				pks = append(pks, f.Field)
			} else if f.Key == "UNI" {
				unis = append(unis, f.Field)
			}
		}
		if len(pks) == 0 && len(unis) == 1 {
			pks = unis
		}
		if ord < len(pks) {
			fks[i].ReferencedColumnName = pks[ord]
		} else if len(pks) == 1 {
			fks[i].ReferencedColumnName = pks[0]
		} else {
			fks[i].ReferencedColumnName = "id"
		}
	}

	return tables, fks, orphanAlters, orphanIndexes, orphanComments, orphanDropTables, orphanDropFKs, orphanLikes, sawRecognizedDDL, nil
}

func matchDollarQuoteTag(s string, pos int) string {
	n := len(s)
	if pos >= n || s[pos] != '$' {
		return ""
	}
	j := pos + 1
	if j < n && s[j] == '$' {
		return "$$"
	}
	if j >= n {
		return ""
	}
	c := s[j]
	if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_') {
		return ""
	}
	j++
	for j < n {
		c = s[j]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' {
			j++
			continue
		}
		break
	}
	if j < n && s[j] == '$' {
		return s[pos : j+1]
	}
	return ""
}

func stripSQLComments(sql string) string {
	var b strings.Builder
	b.Grow(len(sql))
	n := len(sql)
	inSingle := false
	inDouble := false
	inBacktick := false

	for i := 0; i < n; i++ {
		ch := sql[i]

		if inSingle {
			b.WriteByte(ch)
			if ch == '\\' && i+1 < n {
				i++
				b.WriteByte(sql[i])
			} else if ch == '\'' {
				if i+1 < n && sql[i+1] == '\'' {
					i++
					b.WriteByte(sql[i])
				} else {
					inSingle = false
				}
			}
			continue
		}
		if inDouble {
			b.WriteByte(ch)
			if ch == '\\' && i+1 < n {
				i++
				b.WriteByte(sql[i])
			} else if ch == '"' {
				if i+1 < n && sql[i+1] == '"' {
					i++
					b.WriteByte(sql[i])
				} else {
					inDouble = false
				}
			}
			continue
		}
		if inBacktick {
			b.WriteByte(ch)
			if ch == '`' {
				if i+1 < n && sql[i+1] == '`' {
					i++
					b.WriteByte(sql[i])
				} else {
					inBacktick = false
				}
			}
			continue
		}

		// PostgreSQL dollar-quoted string $$...$$ or $tag$...$tag$
		if ch == '$' {
			if tag := matchDollarQuoteTag(sql, i); tag != "" {
				b.WriteString(tag)
				i += len(tag)
				endIdx := strings.Index(sql[i:], tag)
				if endIdx >= 0 {
					b.WriteString(sql[i : i+endIdx+len(tag)])
					i += endIdx + len(tag) - 1
				} else {
					b.WriteString(sql[i:])
					break
				}
				continue
			}
		}

		// Block comment /* ... */
		if ch == '/' && i+1 < n && sql[i+1] == '*' {
			end := strings.Index(sql[i+2:], "*/")
			if end >= 0 {
				i += 2 + end + 1
				b.WriteByte(' ')
				continue
			}
			break
		}
		// Line comment -- ... or # ...
		if ch == '#' || (ch == '-' && i+1 < n && sql[i+1] == '-') {
			nl := strings.IndexByte(sql[i:], '\n')
			if nl >= 0 {
				i += nl
				b.WriteByte('\n')
				continue
			}
			break
		}

		switch ch {
		case '\'':
			inSingle = true
		case '"':
			inDouble = true
		case '`':
			inBacktick = true
		}
		b.WriteByte(ch)
	}
	return b.String()
}

func isSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\r' || b == '\n'
}

func splitSQLStatements(sql string) []string {
	var out []string
	var cur strings.Builder
	inSingle := false
	inDouble := false
	inBacktick := false
	depth := 0
	n := len(sql)

	for i := 0; i < n; i++ {
		ch := sql[i]
		if inSingle {
			cur.WriteByte(ch)
			if ch == '\\' && i+1 < n {
				i++
				cur.WriteByte(sql[i])
			} else if ch == '\'' {
				if i+1 < n && sql[i+1] == '\'' {
					i++
					cur.WriteByte(sql[i])
				} else {
					inSingle = false
				}
			}
			continue
		}
		if inDouble {
			cur.WriteByte(ch)
			if ch == '\\' && i+1 < n {
				i++
				cur.WriteByte(sql[i])
			} else if ch == '"' {
				if i+1 < n && sql[i+1] == '"' {
					i++
					cur.WriteByte(sql[i])
				} else {
					inDouble = false
				}
			}
			continue
		}
		if inBacktick {
			cur.WriteByte(ch)
			if ch == '`' {
				if i+1 < n && sql[i+1] == '`' {
					i++
					cur.WriteByte(sql[i])
				} else {
					inBacktick = false
				}
			}
			continue
		}

		// PostgreSQL dollar-quoted string $$...$$ or $tag$...$tag$
		if ch == '$' {
			if tag := matchDollarQuoteTag(sql, i); tag != "" {
				cur.WriteString(tag)
				i += len(tag)
				endIdx := strings.Index(sql[i:], tag)
				if endIdx >= 0 {
					cur.WriteString(sql[i : i+endIdx+len(tag)])
					i += endIdx + len(tag) - 1
				} else {
					cur.WriteString(sql[i:])
					break
				}
				continue
			}
		}

		switch ch {
		case '\'':
			inSingle = true
			cur.WriteByte(ch)
		case '"':
			inDouble = true
			cur.WriteByte(ch)
		case '`':
			inBacktick = true
			cur.WriteByte(ch)
		case '(':
			depth++
			cur.WriteByte(ch)
		case ')':
			if depth > 0 {
				depth--
			}
			cur.WriteByte(ch)
		case ';':
			if depth == 0 {
				if s := strings.TrimSpace(cur.String()); s != "" {
					out = append(out, s)
				}
				cur.Reset()
			} else {
				cur.WriteByte(ch)
			}
		default:
			cur.WriteByte(ch)
		}
	}
	if s := strings.TrimSpace(cur.String()); s != "" {
		out = append(out, s)
	}
	return out
}

func parseCreateTableStatement(stmt string) (schemaTableInput, []domain.ForeignKeyInfo, bool, error) {
	trimmed := strings.TrimSpace(stmt)
	if trimmed == "" {
		return schemaTableInput{}, nil, false, nil
	}

	pos := 0
	tok, nextPos := readWordOrQuoted(trimmed, pos)
	if !strings.EqualFold(tok, "CREATE") {
		return schemaTableInput{}, nil, false, nil
	}
	pos = nextPos
	tok, nextPos = readWordOrQuoted(trimmed, pos)
	for strings.EqualFold(tok, "GLOBAL") ||
		strings.EqualFold(tok, "LOCAL") ||
		strings.EqualFold(tok, "TEMPORARY") ||
		strings.EqualFold(tok, "TEMP") ||
		strings.EqualFold(tok, "UNLOGGED") {
		pos = nextPos
		tok, nextPos = readWordOrQuoted(trimmed, pos)
	}
	if !strings.EqualFold(tok, "TABLE") {
		return schemaTableInput{}, nil, false, nil
	}
	pos = nextPos

	// Optional IF NOT EXISTS
	savePos := pos
	t1, p1 := readWordOrQuoted(trimmed, pos)
	t2, p2 := readWordOrQuoted(trimmed, p1)
	t3, p3 := readWordOrQuoted(trimmed, p2)
	if strings.EqualFold(t1, "IF") && strings.EqualFold(t2, "NOT") && strings.EqualFold(t3, "EXISTS") {
		pos = p3
	} else {
		pos = savePos
	}

	rawTable, pos := readTableIdent(trimmed, pos)
	tableName := cleanTableIdent(rawTable)
	if tableName == "" {
		return schemaTableInput{}, nil, false, fmt.Errorf("missing table name in CREATE TABLE statement")
	}
	if err := myUtils.ValidateIdentifier(tableName); err != nil {
		return schemaTableInput{}, nil, false, fmt.Errorf("invalid table name %q in DDL: %w", tableName, err)
	}

	for pos < len(trimmed) && isSpace(trimmed[pos]) {
		pos++
	}
	if pos >= len(trimmed) || trimmed[pos] != '(' {
		// Skip non-column-list variants: CREATE TABLE x LIKE y, CREATE TABLE x AS SELECT (...), CREATE TABLE x PARTITION OF y (...)
		return schemaTableInput{}, nil, false, nil
	}
	bodyStart := pos + 1
	closeIdx := findMatchingParen(trimmed, pos)
	if closeIdx < 0 {
		return schemaTableInput{}, nil, false, fmt.Errorf("unclosed parenthesis in CREATE TABLE %s", tableName)
	}
	body := trimmed[bodyStart:closeIdx]

	items := splitTopLevelComma(body)
	var fields []domain.FieldInfo
	fieldIdx := make(map[string]int)
	pkSet := make(map[string]bool)
	pkConstraint := ""
	uniqueSet := make(map[string]bool)
	mulSet := make(map[string]bool)
	var fks []domain.ForeignKeyInfo

	for _, item := range items {
		clause := strings.TrimSpace(item)
		if clause == "" {
			continue
		}

		// Strip optional CONSTRAINT <name>
		constraintName := ""
		work := clause
		w1, np1 := readWordOrQuoted(work, 0)
		if strings.EqualFold(w1, "CONSTRAINT") {
			cNameTok, np2 := readWordOrQuoted(work, np1)
			constraintName = unquoteIdent(cNameTok)
			work = strings.TrimSpace(work[np2:])
		}

		kw1, kwEnd1 := readWordOrQuoted(work, 0)
		kw2, _ := readWordOrQuoted(work, kwEnd1)
		upper1 := strings.ToUpper(kw1)
		upper2 := strings.ToUpper(kw2)

		switch {
		case upper1 == "PRIMARY" && upper2 == "KEY":
			if constraintName != "" {
				pkConstraint = constraintName
			}
			cols := extractFirstParenIdentList(work)
			for _, col := range cols {
				pkSet[col] = true
			}
			continue

		case upper1 == "FOREIGN" && upper2 == "KEY":
			parsedFKs, localCols := parseForeignKeyClause(tableName, constraintName, work)
			fks = append(fks, parsedFKs...)
			for _, lcol := range localCols {
				mulSet[lcol] = true
			}
			continue

		case upper1 == "UNIQUE":
			cols, totalItems, _ := extractParenIndexColumns(work)
			if len(cols) == 1 && totalItems == 1 {
				uniqueSet[cols[0]] = true
			} else {
				for _, c := range cols {
					mulSet[c] = true
				}
			}
			continue

		case upper1 == "KEY" || upper1 == "INDEX" || upper1 == "FULLTEXT" || upper1 == "SPATIAL":
			if upper1 == "KEY" || upper1 == "INDEX" {
				cols := extractFirstParenIdentList(work)
				for _, c := range cols {
					mulSet[c] = true
				}
			}
			continue

		case upper1 == "CHECK":
			continue
		}

		// Column definition
		colTok, restStart := readWordOrQuoted(clause, 0)
		colName := unquoteIdent(colTok)
		if colName == "" {
			continue
		}
		if err := myUtils.ValidateIdentifier(colName); err != nil {
			return schemaTableInput{}, nil, false, fmt.Errorf("invalid column name %q in table %s: %w", colName, tableName, err)
		}

		rest := strings.TrimSpace(clause[restStart:])
		fi, inlinePK, inlineUni, inlinePKC, inlineFK := parseColumnDefinition(tableName, colName, rest)
		if inlinePK {
			pkSet[colName] = true
			fi.Null = "NO"
			if inlinePKC != "" {
				pkConstraint = inlinePKC
			}
		}
		if inlineUni {
			uniqueSet[colName] = true
		}
		if inlineFK != nil {
			fks = append(fks, *inlineFK)
			mulSet[colName] = true
		}
		fieldIdx[colName] = len(fields)
		fields = append(fields, fi)
	}

	if len(fields) == 0 {
		return schemaTableInput{}, nil, false, fmt.Errorf("table %q contains no parseable columns", tableName)
	}

	applyTableKeySets(fields, pkSet, uniqueSet, mulSet)

	return schemaTableInput{Table: tableName, Fields: fields, PKConstraint: pkConstraint}, fks, true, nil
}

func clearPrimaryKeys(fields []domain.FieldInfo) int {
	count := 0
	for i := range fields {
		if fields[i].Key == "PRI" {
			fields[i].Key = ""
			count++
		}
	}
	return count
}

func applyTableFieldKeys(fields []domain.FieldInfo, pkCols, uniqueCols, mulCols []string) {
	pkSet := make(map[string]bool, len(pkCols))
	for _, col := range pkCols {
		pkSet[col] = true
	}
	uniqueSet := make(map[string]bool, len(uniqueCols))
	for _, col := range uniqueCols {
		uniqueSet[col] = true
	}
	mulSet := make(map[string]bool, len(mulCols))
	for _, col := range mulCols {
		mulSet[col] = true
	}
	applyTableKeySets(fields, pkSet, uniqueSet, mulSet)
}

func applyTableKeySets(fields []domain.FieldInfo, pkSet, uniqueSet, mulSet map[string]bool) {
	fieldIdx := make(map[string]int, len(fields))
	for i, f := range fields {
		fieldIdx[f.Field] = i
	}
	for col := range mulSet {
		if idx, ok := fieldIdx[col]; ok && fields[idx].Key == "" {
			fields[idx].Key = "MUL"
		}
	}
	for col := range uniqueSet {
		if idx, ok := fieldIdx[col]; ok && fields[idx].Key != "PRI" {
			fields[idx].Key = "UNI"
		}
	}
	for col := range pkSet {
		if idx, ok := fieldIdx[col]; ok {
			fields[idx].Key = "PRI"
			fields[idx].Null = "NO"
		}
	}
}

func parseForeignKeyClause(tableName, constraintName, work string) ([]domain.ForeignKeyInfo, []string) {
	localCols, afterLocal := extractFirstParenIdentListWithPos(work)
	refIdx := findKeywordOutsideQuotes(work[afterLocal:], "REFERENCES")
	if refIdx < 0 {
		return nil, nil
	}
	refTail := strings.TrimSpace(work[afterLocal+refIdx+len("REFERENCES"):])
	rawRefTable, afterRefTbl := readTableIdent(refTail, 0)
	refTable := cleanTableIdent(rawRefTable)
	refCols := extractFirstParenIdentList(refTail[afterRefTbl:])
	if err := myUtils.ValidateIdentifier(refTable); err != nil {
		return nil, nil
	}

	type fkColPair struct {
		lcol string
		rcol string
	}
	var pairs []fkColPair
	var validLocal []string
	for i, lcol := range localCols {
		if err := myUtils.ValidateIdentifier(lcol); err != nil {
			continue
		}
		rcol := ""
		if i < len(refCols) && refCols[i] != "" {
			rcol = refCols[i]
		} else if len(refCols) == 1 && refCols[0] != "" {
			rcol = refCols[0]
		}
		if rcol != "" {
			if err := myUtils.ValidateIdentifier(rcol); err != nil {
				continue
			}
		}
		pairs = append(pairs, fkColPair{lcol: lcol, rcol: rcol})
		validLocal = append(validLocal, lcol)
	}
	if len(pairs) == 0 {
		return nil, nil
	}
	defaultCName := constraintName
	if defaultCName == "" {
		if len(validLocal) == 1 {
			defaultCName = fmt.Sprintf("fk_%s_%s", tableName, validLocal[0])
		} else {
			defaultCName = fmt.Sprintf("fk_%s_%s", tableName, strings.Join(validLocal, "_"))
		}
	}

	fks := make([]domain.ForeignKeyInfo, 0, len(pairs))
	for _, p := range pairs {
		fks = append(fks, domain.ForeignKeyInfo{
			TableName:            tableName,
			ColumnName:           p.lcol,
			ReferencedTableName:  refTable,
			ReferencedColumnName: p.rcol,
			ConstraintName:       defaultCName,
		})
	}
	return fks, validLocal
}

type renamedFieldSpec struct {
	oldName string
	field   domain.FieldInfo
}

type droppedFKSpec struct {
	table      string
	constraint string
}

type alterTableResult struct {
	table                string
	newTableName         string
	fks                  []domain.ForeignKeyInfo
	pkCols               []string
	pkConstraint         string
	uniqueCols           []string
	mulCols              []string
	addedFields          []domain.FieldInfo
	modifiedFields       []domain.FieldInfo
	renamedFields        []renamedFieldSpec
	renamedConstraints   [][2]string
	droppedCols          []string
	droppedFKConstraints []string
	droppedConstraints   []string
	defaultClearedCols   []string
	dropPK               bool
	noOpDDL              bool
}

func applyConstraintRenames(
	curTable string,
	pkConstraint *string,
	fields []domain.FieldInfo,
	fks []domain.ForeignKeyInfo,
	renames [][2]string,
) (pkRenamedTo string) {
	if len(renames) == 0 {
		return ""
	}
	hasPK := false
	for _, f := range fields {
		if f.Key == "PRI" {
			hasPK = true
			break
		}
	}
	for _, pair := range renames {
		oldC, newC := pair[0], pair[1]
		matchedFK := false
		for i := range fks {
			if fks[i].TableName == curTable && fks[i].ConstraintName == oldC {
				fks[i].ConstraintName = newC
				matchedFK = true
			}
		}
		if hasPK && pkConstraint != nil {
			if *pkConstraint == oldC || (!matchedFK && *pkConstraint == "" && strings.EqualFold(oldC, curTable+"_pkey")) {
				*pkConstraint = newC
				pkRenamedTo = newC
			}
		}
	}
	return pkRenamedTo
}

func shouldDropPKByConstraint(
	curTable, curPKConstraint string,
	fields []domain.FieldInfo,
	fks []domain.ForeignKeyInfo,
	egRels []domain.Relation,
	tableNodeIDs map[int64]bool,
	droppedConstraints []string,
) bool {
	if len(droppedConstraints) == 0 {
		return false
	}
	hasPK := false
	for _, f := range fields {
		if f.Key == "PRI" {
			hasPK = true
			break
		}
	}
	if !hasPK {
		return false
	}
	for _, cName := range droppedConstraints {
		isFK := false
		for _, fk := range fks {
			if fk.TableName == curTable && fk.ConstraintName == cName {
				isFK = true
				break
			}
		}
		if !isFK {
			for _, r := range egRels {
				if r.Type != "FK" || r.Properties["constraint"] != cName {
					continue
				}
				fromMatch := r.FromNode != nil && (r.FromNode.Label == curTable || tableNodeIDs[r.FromNode.Id])
				toMatch := r.ToNode != nil && (r.ToNode.Label == curTable || tableNodeIDs[r.ToNode.Id])
				if fromMatch || toMatch {
					isFK = true
					break
				}
			}
		}
		if isFK {
			continue
		}
		if (curPKConstraint != "" && cName == curPKConstraint) ||
			(curPKConstraint == "" && strings.EqualFold(cName, curTable+"_pkey")) {
			return true
		}
	}
	return false
}

func clearFieldDefaults(fields []domain.FieldInfo, cols []string) {
	if len(cols) == 0 {
		return
	}
	set := make(map[string]bool, len(cols))
	for _, c := range cols {
		set[c] = true
	}
	for i := range fields {
		if set[fields[i].Field] {
			fields[i].Default = ""
		}
	}
}

func isQuotedIdentToken(tok string) bool {
	return strings.HasPrefix(tok, `"`) || strings.HasPrefix(tok, "`")
}

func applyDroppedFields(fields []domain.FieldInfo, dropped []string) []domain.FieldInfo {
	if len(dropped) == 0 {
		return fields
	}
	dropSet := make(map[string]bool, len(dropped))
	for _, c := range dropped {
		dropSet[c] = true
	}
	out := make([]domain.FieldInfo, 0, len(fields))
	for _, f := range fields {
		if !dropSet[f.Field] {
			out = append(out, f)
		}
	}
	return out
}

func rewriteFKColumnsOnRename(fks []domain.ForeignKeyInfo, table, oldCol, newCol string) {
	for i := range fks {
		if fks[i].TableName == table && fks[i].ColumnName == oldCol {
			fks[i].ColumnName = newCol
		}
		if fks[i].ReferencedTableName == table && fks[i].ReferencedColumnName == oldCol {
			fks[i].ReferencedColumnName = newCol
		}
	}
}

func filterFKsOnDropColumn(fks []domain.ForeignKeyInfo, table, droppedCol string) []domain.ForeignKeyInfo {
	out := make([]domain.ForeignKeyInfo, 0, len(fks))
	for _, fk := range fks {
		if (fk.TableName == table && fk.ColumnName == droppedCol) ||
			(fk.ReferencedTableName == table && fk.ReferencedColumnName == droppedCol) {
			continue
		}
		out = append(out, fk)
	}
	return out
}

func filterFKsOnDropConstraint(fks []domain.ForeignKeyInfo, table, constraint string) []domain.ForeignKeyInfo {
	out := make([]domain.ForeignKeyInfo, 0, len(fks))
	for _, fk := range fks {
		if fk.TableName == table && fk.ConstraintName == constraint {
			continue
		}
		out = append(out, fk)
	}
	return out
}

func filterFKsOnDropTable(fks []domain.ForeignKeyInfo, table string) []domain.ForeignKeyInfo {
	out := make([]domain.ForeignKeyInfo, 0, len(fks))
	for _, fk := range fks {
		if fk.TableName == table || fk.ReferencedTableName == table {
			continue
		}
		out = append(out, fk)
	}
	return out
}

func parseDropTableStatement(stmt string) ([]string, bool) {
	trimmed := strings.TrimSpace(stmt)
	if trimmed == "" {
		return nil, false
	}
	t1, p1 := readWordOrQuoted(trimmed, 0)
	if isQuotedIdentToken(t1) || !strings.EqualFold(t1, "DROP") {
		return nil, false
	}
	pos := p1
	tok, np := readWordOrQuoted(trimmed, pos)
	if !isQuotedIdentToken(tok) && (strings.EqualFold(tok, "TEMPORARY") || strings.EqualFold(tok, "TEMP")) {
		pos = np
		tok, np = readWordOrQuoted(trimmed, pos)
	}
	if isQuotedIdentToken(tok) || !strings.EqualFold(tok, "TABLE") {
		return nil, false
	}
	pos = np
	tA, pA := readWordOrQuoted(trimmed, pos)
	tB, pB := readWordOrQuoted(trimmed, pA)
	if !isQuotedIdentToken(tA) && strings.EqualFold(tA, "IF") && strings.EqualFold(tB, "EXISTS") {
		pos = pB
	}
	rest := strings.TrimSpace(trimmed[pos:])
	if rest == "" {
		return nil, false
	}
	parts := splitTopLevelComma(rest)
	var dropped []string
	for _, part := range parts {
		rawTbl, _ := readTableIdent(strings.TrimSpace(part), 0)
		tbl := cleanTableIdent(rawTbl)
		if tbl != "" && myUtils.ValidateIdentifier(tbl) == nil {
			dropped = append(dropped, tbl)
		}
	}
	return dropped, len(dropped) > 0
}

func rewriteFKTableOnRename(fks []domain.ForeignKeyInfo, oldTable, newTable string) {
	for i := range fks {
		if fks[i].TableName == oldTable {
			fks[i].TableName = newTable
		}
		if fks[i].ReferencedTableName == oldTable {
			fks[i].ReferencedTableName = newTable
		}
	}
}

func parseRenameTableStatement(stmt string) ([]alterTableResult, bool) {
	trimmed := strings.TrimSpace(stmt)
	if trimmed == "" {
		return nil, false
	}
	t1, p1 := readWordOrQuoted(trimmed, 0)
	t2, p2 := readWordOrQuoted(trimmed, p1)
	if !strings.EqualFold(t1, "RENAME") || !strings.EqualFold(t2, "TABLE") {
		return nil, false
	}
	rest := strings.TrimSpace(trimmed[p2:])
	if rest == "" {
		return nil, false
	}
	parts := splitTopLevelComma(rest)
	var out []alterTableResult
	for _, part := range parts {
		pw := strings.TrimSpace(part)
		rawOld, afterOld := readTableIdent(pw, 0)
		oldTbl := cleanTableIdent(rawOld)
		toTok, afterTo := readWordOrQuoted(pw, afterOld)
		if !strings.EqualFold(toTok, "TO") {
			continue
		}
		rawNew, _ := readTableIdent(pw, afterTo)
		newTbl := cleanTableIdent(rawNew)
		if myUtils.ValidateIdentifier(oldTbl) == nil && myUtils.ValidateIdentifier(newTbl) == nil {
			out = append(out, alterTableResult{table: oldTbl, newTableName: newTbl})
		}
	}
	return out, len(out) > 0
}

func mergeModifiedField(fields []domain.FieldInfo, mf domain.FieldInfo) []domain.FieldInfo {
	for i := range fields {
		if fields[i].Field != mf.Field {
			continue
		}
		if mf.Type != "" {
			fields[i].Type = mf.Type
		}
		if mf.Null != "" {
			fields[i].Null = mf.Null
		}
		if mf.Default != "" {
			fields[i].Default = mf.Default
		}
		if mf.Extra != "" {
			fields[i].Extra = mf.Extra
		}
		if mf.Comment != "" {
			fields[i].Comment = mf.Comment
		}
		if mf.Key != "" {
			fields[i].Key = mf.Key
		}
		return fields
	}
	return append(fields, mf)
}

func applyRenamedField(fields []domain.FieldInfo, rf renamedFieldSpec) []domain.FieldInfo {
	if rf.oldName == "" || rf.oldName == rf.field.Field {
		return mergeModifiedField(fields, rf.field)
	}
	for i := range fields {
		if fields[i].Field != rf.oldName {
			continue
		}
		updated := rf.field
		if updated.Type == "" {
			updated.Type = fields[i].Type
		}
		if updated.Null == "" {
			updated.Null = fields[i].Null
		}
		if updated.Default == "" {
			updated.Default = fields[i].Default
		}
		if updated.Extra == "" {
			updated.Extra = fields[i].Extra
		}
		if updated.Key == "" {
			updated.Key = fields[i].Key
		}
		if updated.Comment == "" {
			updated.Comment = fields[i].Comment
		}
		fields[i] = updated
		return fields
	}
	return mergeModifiedField(fields, rf.field)
}

func parseAlterAddedColumn(tableName, clause string) (fi domain.FieldInfo, isPK, isUni bool, pkConstraint string, fk *domain.ForeignKeyInfo, ok bool) {
	colTok, restStart := readWordOrQuoted(clause, 0)
	colName := unquoteIdent(colTok)
	if colName == "" || myUtils.ValidateIdentifier(colName) != nil {
		return domain.FieldInfo{}, false, false, "", nil, false
	}
	rest := strings.TrimSpace(clause[restStart:])
	if rest == "" {
		return domain.FieldInfo{}, false, false, "", nil, false
	}
	fi, isPK, isUni, pkConstraint, fk = parseColumnDefinition(tableName, colName, rest)
	if fi.Type == "" && !isPK && !isUni && fk == nil && fi.Extra == "" && fi.Default == "" {
		return domain.FieldInfo{}, false, false, "", nil, false
	}
	return fi, isPK, isUni, pkConstraint, fk, true
}

type createIndexResult struct {
	table      string
	uniqueCols []string
	mulCols    []string
	noOp       bool
}

type columnCommentResult struct {
	table   string
	col     string
	comment string
}

func parseCommentOnColumnStatement(stmt string) (table, col, comment string, ok bool) {
	trimmed := strings.TrimSpace(stmt)
	if trimmed == "" {
		return "", "", "", false
	}
	pos := 0
	t1, p1 := readWordOrQuoted(trimmed, pos)
	t2, p2 := readWordOrQuoted(trimmed, p1)
	t3, p3 := readWordOrQuoted(trimmed, p2)
	if !strings.EqualFold(t1, "COMMENT") || !strings.EqualFold(t2, "ON") || !strings.EqualFold(t3, "COLUMN") {
		return "", "", "", false
	}
	pos = p3

	var parts []string
	first, np := readWordOrQuoted(trimmed, pos)
	if first == "" {
		return "", "", "", false
	}
	parts = append(parts, first)
	pos = np
	for {
		tmp := pos
		for tmp < len(trimmed) && isSpace(trimmed[tmp]) {
			tmp++
		}
		if tmp >= len(trimmed) || trimmed[tmp] != '.' {
			break
		}
		nextPart, np2 := readWordOrQuoted(trimmed, tmp+1)
		if nextPart == "" {
			return "", "", "", false
		}
		parts = append(parts, nextPart)
		pos = np2
	}
	if len(parts) < 2 {
		return "", "", "", false
	}
	col = unquoteIdent(parts[len(parts)-1])
	table = unquoteIdent(parts[len(parts)-2])
	if myUtils.ValidateIdentifier(table) != nil || myUtils.ValidateIdentifier(col) != nil {
		return "", "", "", false
	}

	isTok, afterIs := readWordOrQuoted(trimmed, pos)
	if !strings.EqualFold(isTok, "IS") {
		return "", "", "", false
	}
	rest := strings.TrimSpace(trimmed[afterIs:])
	if rest == "" || strings.EqualFold(rest, "NULL") {
		return table, col, "", true
	}
	tokens := tokenizeOutsideQuotes(rest)
	if len(tokens) == 0 {
		return table, col, "", true
	}
	if strings.EqualFold(tokens[0].raw, "E") && len(tokens) > 1 && strings.HasPrefix(tokens[1].raw, "'") {
		return table, col, unquoteCommentLiteral(tokens[1].raw), true
	}
	return table, col, unquoteCommentLiteral(tokens[0].raw), true
}

func isNonEmptyAlterResult(out alterTableResult) bool {
	return len(out.fks) > 0 || len(out.pkCols) > 0 || len(out.uniqueCols) > 0 || len(out.mulCols) > 0 ||
		len(out.addedFields) > 0 || len(out.modifiedFields) > 0 || len(out.defaultClearedCols) > 0 ||
		len(out.renamedFields) > 0 || len(out.renamedConstraints) > 0 || len(out.droppedCols) > 0 || len(out.droppedFKConstraints) > 0 ||
		out.dropPK || out.noOpDDL || out.newTableName != ""
}

func isOnlyAddPKAlter(out alterTableResult) bool {
	return len(out.pkCols) > 0 &&
		len(out.fks) == 0 && len(out.uniqueCols) == 0 && len(out.mulCols) == 0 &&
		len(out.addedFields) == 0 && len(out.modifiedFields) == 0 && len(out.defaultClearedCols) == 0 &&
		len(out.renamedFields) == 0 && len(out.renamedConstraints) == 0 && len(out.droppedCols) == 0 &&
		len(out.droppedFKConstraints) == 0 && len(out.droppedConstraints) == 0 &&
		!out.dropPK && !out.noOpDDL && out.newTableName == ""
}

func parseAlterTableStatements(stmt string) ([]alterTableResult, bool) {
	trimmed := strings.TrimSpace(stmt)
	if trimmed == "" {
		return nil, false
	}

	pos := 0
	tok, nextPos := readWordOrQuoted(trimmed, pos)
	if !strings.EqualFold(tok, "ALTER") {
		return nil, false
	}
	pos = nextPos
	tok, nextPos = readWordOrQuoted(trimmed, pos)
	if !strings.EqualFold(tok, "TABLE") {
		return nil, false
	}
	pos = nextPos

	// Optional IF EXISTS
	savePos := pos
	t1, p1 := readWordOrQuoted(trimmed, pos)
	t2, p2 := readWordOrQuoted(trimmed, p1)
	if strings.EqualFold(t1, "IF") && strings.EqualFold(t2, "EXISTS") {
		pos = p2
	} else {
		pos = savePos
	}

	// Optional PostgreSQL ONLY keyword
	savePos = pos
	tok, nextPos = readWordOrQuoted(trimmed, pos)
	if strings.EqualFold(tok, "ONLY") {
		pos = nextPos
	} else {
		pos = savePos
	}

	rawTable, pos := readTableIdent(trimmed, pos)
	tableName := cleanTableIdent(rawTable)
	if tableName == "" {
		return nil, false
	}
	if err := myUtils.ValidateIdentifier(tableName); err != nil {
		return nil, false
	}

	rest := strings.TrimSpace(trimmed[pos:])
	if rest == "" {
		return nil, false
	}

	actions := splitTopLevelComma(rest)
	var results []alterTableResult
	curTable := tableName
	for _, act := range actions {
		out := parseAlterTableAction(curTable, act)
		if !isNonEmptyAlterResult(out) {
			continue
		}
		if len(results) > 0 && isOnlyAddPKAlter(out) {
			prev := &results[len(results)-1]
			if prev.table == out.table && (prev.dropPK || len(prev.droppedConstraints) > 0) && prev.newTableName == "" {
				prev.pkCols = append(prev.pkCols, out.pkCols...)
				if out.pkConstraint != "" {
					prev.pkConstraint = out.pkConstraint
				}
				continue
			}
		}
		results = append(results, out)
		if out.newTableName != "" {
			curTable = out.newTableName
		}
	}
	if len(results) == 0 {
		return nil, false
	}
	return results, true
}

func parseAlterTableAction(tableName, act string) alterTableResult {
	out := alterTableResult{table: tableName}
	work := strings.TrimSpace(act)
	w1, np1 := readWordOrQuoted(work, 0)
	if strings.EqualFold(w1, "MODIFY") {
		colWork := strings.TrimSpace(work[np1:])
		cw, cp := readWordOrQuoted(colWork, 0)
		if !strings.HasPrefix(cw, `"`) && !strings.HasPrefix(cw, "`") && strings.EqualFold(cw, "COLUMN") {
			colWork = strings.TrimSpace(colWork[cp:])
		}
		fi, isPK, isUni, pkC, fk, okCol := parseAlterAddedColumn(tableName, colWork)
		if okCol {
			if isPK {
				fi.Key = "PRI"
				fi.Null = "NO"
				out.pkCols = append(out.pkCols, fi.Field)
				if pkC != "" {
					out.pkConstraint = pkC
				}
			} else if isUni {
				fi.Key = "UNI"
				out.uniqueCols = append(out.uniqueCols, fi.Field)
			}
			if fk != nil {
				out.fks = append(out.fks, *fk)
				out.mulCols = append(out.mulCols, fi.Field)
			}
			out.modifiedFields = append(out.modifiedFields, fi)
		}
		return out
	}
	if strings.EqualFold(w1, "CHANGE") {
		colWork := strings.TrimSpace(work[np1:])
		cw, cp := readWordOrQuoted(colWork, 0)
		if !strings.HasPrefix(cw, `"`) && !strings.HasPrefix(cw, "`") && strings.EqualFold(cw, "COLUMN") {
			colWork = strings.TrimSpace(colWork[cp:])
		}
		oldTok, afterOld := readWordOrQuoted(colWork, 0)
		oldName := unquoteIdent(oldTok)
		if oldName != "" && myUtils.ValidateIdentifier(oldName) == nil {
			fi, isPK, isUni, pkC, fk, okCol := parseAlterAddedColumn(tableName, strings.TrimSpace(colWork[afterOld:]))
			if okCol {
				if isPK {
					fi.Key = "PRI"
					fi.Null = "NO"
					out.pkCols = append(out.pkCols, fi.Field)
					if pkC != "" {
						out.pkConstraint = pkC
					}
				} else if isUni {
					fi.Key = "UNI"
					out.uniqueCols = append(out.uniqueCols, fi.Field)
				}
				if fk != nil {
					out.fks = append(out.fks, *fk)
					out.mulCols = append(out.mulCols, fi.Field)
				}
				out.renamedFields = append(out.renamedFields, renamedFieldSpec{oldName: oldName, field: fi})
			}
		}
		return out
	}
	if strings.EqualFold(w1, "ALTER") {
		colWork := strings.TrimSpace(work[np1:])
		cw, cp := readWordOrQuoted(colWork, 0)
		if !strings.HasPrefix(cw, `"`) && !strings.HasPrefix(cw, "`") && strings.EqualFold(cw, "COLUMN") {
			colWork = strings.TrimSpace(colWork[cp:])
		}
		colTok, afterCol := readWordOrQuoted(colWork, 0)
		colName := unquoteIdent(colTok)
		if colName != "" && myUtils.ValidateIdentifier(colName) == nil {
			tail := strings.TrimSpace(colWork[afterCol:])
			wNext, npNext := readWordOrQuoted(tail, 0)
			typeRest := ""
			if strings.EqualFold(wNext, "TYPE") {
				typeRest = strings.TrimSpace(tail[npNext:])
			} else if strings.EqualFold(wNext, "SET") {
				w2, np2 := readWordOrQuoted(tail, npNext)
				w3, np3 := readWordOrQuoted(tail, np2)
				if strings.EqualFold(w2, "DATA") && strings.EqualFold(w3, "TYPE") {
					typeRest = strings.TrimSpace(tail[np3:])
				} else if strings.EqualFold(w2, "NOT") && strings.EqualFold(w3, "NULL") {
					out.modifiedFields = append(out.modifiedFields, domain.FieldInfo{Field: colName, Null: "NO"})
				} else if strings.EqualFold(w2, "DEFAULT") {
					defExpr := strings.TrimSpace(tail[np2:])
					if defExpr != "" {
						if strings.EqualFold(defExpr, "NULL") {
							out.defaultClearedCols = append(out.defaultClearedCols, colName)
						} else {
							parsed, _, _, _, _ := parseColumnDefinition(tableName, colName, "TEXT DEFAULT "+defExpr)
							if parsed.Default == "" {
								out.defaultClearedCols = append(out.defaultClearedCols, colName)
							} else {
								out.modifiedFields = append(out.modifiedFields, domain.FieldInfo{Field: colName, Default: parsed.Default})
							}
						}
					}
				}
			} else if strings.EqualFold(wNext, "DROP") {
				w2, np2 := readWordOrQuoted(tail, npNext)
				w3, _ := readWordOrQuoted(tail, np2)
				if strings.EqualFold(w2, "NOT") && strings.EqualFold(w3, "NULL") {
					out.modifiedFields = append(out.modifiedFields, domain.FieldInfo{Field: colName, Null: "YES"})
				} else if strings.EqualFold(w2, "DEFAULT") {
					out.defaultClearedCols = append(out.defaultClearedCols, colName)
				}
			} else if strings.EqualFold(wNext, "ADD") {
				w2, _ := readWordOrQuoted(tail, npNext)
				if strings.EqualFold(w2, "GENERATED") {
					parsed, _, _, _, _ := parseColumnDefinition(tableName, colName, "BIGINT "+strings.TrimSpace(tail[npNext:]))
					if parsed.Extra != "" {
						out.modifiedFields = append(out.modifiedFields, domain.FieldInfo{Field: colName, Extra: parsed.Extra})
					}
				}
			}
			if typeRest != "" {
				fi, _, _, _, _ := parseColumnDefinition(tableName, colName, typeRest)
				fi.Null = ""
				if fi.Type != "" {
					out.modifiedFields = append(out.modifiedFields, fi)
				}
			}
		}
		return out
	}
	if strings.EqualFold(w1, "RENAME") {
		rem := strings.TrimSpace(work[np1:])
		tok1, p1 := readWordOrQuoted(rem, 0)
		if !isQuotedIdentToken(tok1) && (strings.EqualFold(tok1, "TO") || strings.EqualFold(tok1, "AS")) {
			rawNewTbl, _ := readTableIdent(rem, p1)
			newTbl := cleanTableIdent(rawNewTbl)
			if newTbl != "" && myUtils.ValidateIdentifier(newTbl) == nil {
				out.newTableName = newTbl
			}
		} else if !isQuotedIdentToken(tok1) && (strings.EqualFold(tok1, "INDEX") || strings.EqualFold(tok1, "KEY")) {
			oldTok, afterOld := readWordOrQuoted(rem, p1)
			toTok, afterTo := readWordOrQuoted(rem, afterOld)
			newTok, _ := readWordOrQuoted(rem, afterTo)
			oldIdx := unquoteIdent(oldTok)
			newIdx := unquoteIdent(newTok)
			if strings.EqualFold(toTok, "TO") &&
				oldIdx != "" && newIdx != "" &&
				myUtils.ValidateIdentifier(oldIdx) == nil &&
				myUtils.ValidateIdentifier(newIdx) == nil {
				out.noOpDDL = true
			}
		} else if !isQuotedIdentToken(tok1) && strings.EqualFold(tok1, "CONSTRAINT") {
			oldTok, afterOld := readWordOrQuoted(rem, p1)
			toTok, afterTo := readWordOrQuoted(rem, afterOld)
			newTok, _ := readWordOrQuoted(rem, afterTo)
			oldC := unquoteIdent(oldTok)
			newC := unquoteIdent(newTok)
			if strings.EqualFold(toTok, "TO") &&
				oldC != "" && newC != "" && oldC != newC &&
				myUtils.ValidateIdentifier(oldC) == nil &&
				myUtils.ValidateIdentifier(newC) == nil {
				out.renamedConstraints = append(out.renamedConstraints, [2]string{oldC, newC})
			}
		} else if !isQuotedIdentToken(tok1) && strings.EqualFold(tok1, "COLUMN") {
			oldTok, afterOld := readWordOrQuoted(rem, p1)
			toTok, afterTo := readWordOrQuoted(rem, afterOld)
			if strings.EqualFold(toTok, "TO") {
				newTok, _ := readWordOrQuoted(rem, afterTo)
				oldName := unquoteIdent(oldTok)
				newName := unquoteIdent(newTok)
				if oldName != "" && newName != "" &&
					myUtils.ValidateIdentifier(oldName) == nil && myUtils.ValidateIdentifier(newName) == nil {
					out.renamedFields = append(out.renamedFields, renamedFieldSpec{
						oldName: oldName,
						field:   domain.FieldInfo{Field: newName},
					})
				}
			}
		} else {
			toTok, afterTo := readWordOrQuoted(rem, p1)
			if strings.EqualFold(toTok, "TO") {
				newTok, _ := readWordOrQuoted(rem, afterTo)
				oldName := unquoteIdent(tok1)
				newName := unquoteIdent(newTok)
				if oldName != "" && newName != "" &&
					myUtils.ValidateIdentifier(oldName) == nil && myUtils.ValidateIdentifier(newName) == nil {
					out.renamedFields = append(out.renamedFields, renamedFieldSpec{
						oldName: oldName,
						field:   domain.FieldInfo{Field: newName},
					})
				}
			} else if toTok == "" || toTok == "." {
				rawNewTbl, _ := readTableIdent(rem, 0)
				newTbl := cleanTableIdent(rawNewTbl)
				if newTbl != "" && myUtils.ValidateIdentifier(newTbl) == nil {
					out.newTableName = newTbl
				}
			}
		}
		return out
	}
	if strings.EqualFold(w1, "DROP") {
		rem := strings.TrimSpace(work[np1:])
		kw1, kwEnd1 := readWordOrQuoted(rem, 0)
		upper1 := strings.ToUpper(kw1)
		if !isQuotedIdentToken(kw1) && upper1 == "FOREIGN" {
			kw2, kwEnd2 := readWordOrQuoted(rem, kwEnd1)
			if !isQuotedIdentToken(kw2) && strings.EqualFold(kw2, "KEY") {
				cWork := strings.TrimSpace(rem[kwEnd2:])
				tA, pA := readWordOrQuoted(cWork, 0)
				tB, pB := readWordOrQuoted(cWork, pA)
				if !isQuotedIdentToken(tA) && strings.EqualFold(tA, "IF") && strings.EqualFold(tB, "EXISTS") {
					cWork = strings.TrimSpace(cWork[pB:])
				}
				cTok, _ := readWordOrQuoted(cWork, 0)
				cName := unquoteIdent(cTok)
				if cName != "" && myUtils.ValidateIdentifier(cName) == nil {
					out.droppedFKConstraints = append(out.droppedFKConstraints, cName)
				}
			}
			return out
		}
		if !isQuotedIdentToken(kw1) && upper1 == "CONSTRAINT" {
			cWork := strings.TrimSpace(rem[kwEnd1:])
			tA, pA := readWordOrQuoted(cWork, 0)
			tB, pB := readWordOrQuoted(cWork, pA)
			if !isQuotedIdentToken(tA) && strings.EqualFold(tA, "IF") && strings.EqualFold(tB, "EXISTS") {
				cWork = strings.TrimSpace(cWork[pB:])
			}
			cTok, _ := readWordOrQuoted(cWork, 0)
			cName := unquoteIdent(cTok)
			if cName != "" && myUtils.ValidateIdentifier(cName) == nil {
				out.droppedFKConstraints = append(out.droppedFKConstraints, cName)
				out.droppedConstraints = append(out.droppedConstraints, cName)
			}
			return out
		}
		if !isQuotedIdentToken(kw1) && upper1 == "PRIMARY" {
			kw2, _ := readWordOrQuoted(rem, kwEnd1)
			if !isQuotedIdentToken(kw2) && strings.EqualFold(kw2, "KEY") {
				out.dropPK = true
			}
			return out
		}
		if !isQuotedIdentToken(kw1) &&
			(upper1 == "INDEX" || upper1 == "KEY" || upper1 == "CHECK") {
			cWork := strings.TrimSpace(rem[kwEnd1:])
			tA, pA := readWordOrQuoted(cWork, 0)
			tB, pB := readWordOrQuoted(cWork, pA)
			if !isQuotedIdentToken(tA) && strings.EqualFold(tA, "IF") && strings.EqualFold(tB, "EXISTS") {
				cWork = strings.TrimSpace(cWork[pB:])
			}
			cTok, _ := readWordOrQuoted(cWork, 0)
			if name := unquoteIdent(cTok); name != "" && myUtils.ValidateIdentifier(name) == nil {
				out.noOpDDL = true
			}
			return out
		}
		if !isQuotedIdentToken(kw1) && upper1 == "PARTITION" {
			return out
		}
		colWork := rem
		if !isQuotedIdentToken(kw1) && upper1 == "COLUMN" {
			colWork = strings.TrimSpace(rem[kwEnd1:])
		}
		tA, pA := readWordOrQuoted(colWork, 0)
		tB, pB := readWordOrQuoted(colWork, pA)
		if !isQuotedIdentToken(tA) && strings.EqualFold(tA, "IF") && strings.EqualFold(tB, "EXISTS") {
			colWork = strings.TrimSpace(colWork[pB:])
		}
		colTok, _ := readWordOrQuoted(colWork, 0)
		colName := unquoteIdent(colTok)
		if colName != "" && myUtils.ValidateIdentifier(colName) == nil {
			out.droppedCols = append(out.droppedCols, colName)
		}
		return out
	}
	if !strings.EqualFold(w1, "ADD") {
		return out
	}
	rem := strings.TrimSpace(work[np1:])
	constraintName := ""
	cw, cp1 := readWordOrQuoted(rem, 0)
	if strings.EqualFold(cw, "CONSTRAINT") {
		cNameTok, cp2 := readWordOrQuoted(rem, cp1)
		constraintName = unquoteIdent(cNameTok)
		rem = strings.TrimSpace(rem[cp2:])
	}
	kw1, kwEnd1 := readWordOrQuoted(rem, 0)
	kw2, _ := readWordOrQuoted(rem, kwEnd1)
	upper1 := strings.ToUpper(kw1)
	upper2 := strings.ToUpper(kw2)

	switch {
	case upper1 == "FOREIGN" && upper2 == "KEY":
		parsedFKs, localCols := parseForeignKeyClause(tableName, constraintName, rem)
		out.fks = append(out.fks, parsedFKs...)
		out.mulCols = append(out.mulCols, localCols...)

	case upper1 == "PRIMARY" && upper2 == "KEY":
		if constraintName != "" {
			out.pkConstraint = constraintName
		}
		cols := extractFirstParenIdentList(rem)
		out.pkCols = append(out.pkCols, cols...)

	case upper1 == "UNIQUE":
		cols, totalItems, _ := extractParenIndexColumns(rem)
		if len(cols) == 1 && totalItems == 1 {
			out.uniqueCols = append(out.uniqueCols, cols[0])
		} else if len(cols) > 0 {
			out.mulCols = append(out.mulCols, cols...)
		}

	case upper1 == "KEY" || upper1 == "INDEX":
		cols := extractFirstParenIdentList(rem)
		out.mulCols = append(out.mulCols, cols...)

	default:
		if constraintName != "" || upper1 == "CHECK" || upper1 == "EXCLUDE" || upper1 == "FULLTEXT" || upper1 == "SPATIAL" || upper1 == "PARTITION" {
			return out
		}
		colWork := rem
		if !strings.HasPrefix(kw1, `"`) && !strings.HasPrefix(kw1, "`") && upper1 == "COLUMN" {
			colWork = strings.TrimSpace(rem[kwEnd1:])
		}
		tA, pA := readWordOrQuoted(colWork, 0)
		tB, pB := readWordOrQuoted(colWork, pA)
		tC, pC := readWordOrQuoted(colWork, pB)
		if strings.EqualFold(tA, "IF") && strings.EqualFold(tB, "NOT") && strings.EqualFold(tC, "EXISTS") {
			colWork = strings.TrimSpace(colWork[pC:])
		}
		var colClauses []string
		if strings.HasPrefix(colWork, "(") {
			if closeIdx := findMatchingParen(colWork, 0); closeIdx > 0 {
				colClauses = splitTopLevelComma(colWork[1:closeIdx])
			}
		} else if colWork != "" {
			colClauses = []string{colWork}
		}
		for _, cc := range colClauses {
			fi, isPK, isUni, pkC, fk, okCol := parseAlterAddedColumn(tableName, strings.TrimSpace(cc))
			if !okCol {
				continue
			}
			out.addedFields = append(out.addedFields, fi)
			if isPK {
				out.pkCols = append(out.pkCols, fi.Field)
				if pkC != "" {
					out.pkConstraint = pkC
				}
			}
			if isUni {
				out.uniqueCols = append(out.uniqueCols, fi.Field)
			}
			if fk != nil {
				out.fks = append(out.fks, *fk)
				out.mulCols = append(out.mulCols, fi.Field)
			}
		}
	}
	return out
}

func parseCreateIndexStatement(stmt string) (createIndexResult, bool) {
	trimmed := strings.TrimSpace(stmt)
	if trimmed == "" {
		return createIndexResult{}, false
	}

	pos := 0
	tok, nextPos := readWordOrQuoted(trimmed, pos)
	if !strings.EqualFold(tok, "CREATE") {
		return createIndexResult{}, false
	}
	pos = nextPos

	isUnique := false
	isSpecial := false
	tok, nextPos = readWordOrQuoted(trimmed, pos)
	if strings.EqualFold(tok, "UNIQUE") {
		isUnique = true
		pos = nextPos
		tok, nextPos = readWordOrQuoted(trimmed, pos)
	} else if strings.EqualFold(tok, "FULLTEXT") || strings.EqualFold(tok, "SPATIAL") {
		isSpecial = true
		pos = nextPos
		tok, nextPos = readWordOrQuoted(trimmed, pos)
	}
	if !strings.EqualFold(tok, "INDEX") {
		return createIndexResult{}, false
	}
	pos = nextPos

	foundOn := false
	for pos < len(trimmed) {
		w, np := readWordOrQuoted(trimmed, pos)
		if w == "" {
			if np <= pos {
				pos++
			} else {
				pos = np
			}
			continue
		}
		pos = np
		if !strings.HasPrefix(w, `"`) && !strings.HasPrefix(w, "`") && strings.EqualFold(w, "ON") {
			foundOn = true
			break
		}
	}
	if !foundOn {
		return createIndexResult{}, false
	}

	// Optional PostgreSQL ONLY keyword after ON
	savePos := pos
	tok, nextPos = readWordOrQuoted(trimmed, pos)
	if strings.EqualFold(tok, "ONLY") {
		pos = nextPos
	} else {
		pos = savePos
	}

	rawTable, pos := readTableIdent(trimmed, pos)
	tableName := cleanTableIdent(rawTable)
	if tableName == "" {
		return createIndexResult{}, false
	}
	if err := myUtils.ValidateIdentifier(tableName); err != nil {
		return createIndexResult{}, false
	}

	openIdx := strings.IndexByte(trimmed[pos:], '(')
	if openIdx < 0 || findMatchingParen(trimmed[pos:], openIdx) < 0 {
		return createIndexResult{}, false
	}
	cols, totalItems, afterCols := extractParenIndexColumns(trimmed[pos:])
	if len(cols) == 0 || isSpecial {
		return createIndexResult{table: tableName, noOp: true}, true
	}
	hasWhere := findKeywordOutsideQuotes(trimmed[pos+afterCols:], "WHERE") >= 0

	out := createIndexResult{table: tableName}
	if isUnique && len(cols) == 1 && totalItems == 1 && !hasWhere {
		out.uniqueCols = []string{cols[0]}
	} else {
		out.mulCols = cols
	}
	return out, true
}

func readSchemaTableFromTokens(tokens []sqlTok, startIdx int) (string, int) {
	if startIdx >= len(tokens) {
		return "", startIdx
	}
	raw := tokens[startIdx].raw
	next := startIdx + 1
	if strings.HasSuffix(raw, ".") && next < len(tokens) {
		raw += tokens[next].raw
		next++
	} else if next < len(tokens) && tokens[next].raw == "." {
		if next+1 < len(tokens) {
			raw += "." + tokens[next+1].raw
			next += 2
		}
	} else if next < len(tokens) && strings.HasPrefix(tokens[next].raw, ".") {
		raw += tokens[next].raw
		next++
	}
	return cleanTableIdent(raw), next
}

func parseColumnDefinition(tableName, colName, rest string) (fi domain.FieldInfo, isPK, isUni bool, pkConstraint string, fk *domain.ForeignKeyInfo) {
	fi = domain.FieldInfo{
		Field: colName,
		Null:  "YES",
	}

	tokens := tokenizeOutsideQuotes(rest)
	if len(tokens) == 0 {
		return fi, false, false, "", nil
	}

	typeStopWords := map[string]bool{
		"NOT": true, "NULL": true, "DEFAULT": true, "AUTO_INCREMENT": true, "AUTOINCREMENT": true,
		"PRIMARY": true, "UNIQUE": true, "COMMENT": true, "COLLATE": true,
		"CHARSET": true, "GENERATED": true, "AS": true,
		"ON": true, "REFERENCES": true, "CHECK": true, "CONSTRAINT": true,
		"FIRST": true, "AFTER": true, "USING": true,
		"VISIBLE": true, "INVISIBLE": true, "STORAGE": true, "COLUMN_FORMAT": true,
		"COMPRESSION": true, "SRID": true, "ENFORCED": true,
	}

	var typeParts []string
	i := 0
	for i < len(tokens) {
		up := strings.ToUpper(tokens[i].raw)
		if up == "CHARACTER" && i+1 < len(tokens) && strings.ToUpper(tokens[i+1].raw) == "SET" {
			break
		}
		if typeStopWords[up] {
			break
		}
		if (strings.HasPrefix(tokens[i].raw, "(") || strings.HasPrefix(tokens[i].raw, "[")) && len(typeParts) > 0 {
			typeParts[len(typeParts)-1] += tokens[i].raw
		} else {
			typeParts = append(typeParts, tokens[i].raw)
		}
		i++
	}
	fi.Type = strings.ToLower(strings.Join(typeParts, " "))

	inlineConstraintName := ""
	for i < len(tokens) {
		up := strings.ToUpper(tokens[i].raw)
		switch up {
		case "CONSTRAINT":
			if i+1 < len(tokens) {
				inlineConstraintName = unquoteIdent(tokens[i+1].raw)
				i += 2
				continue
			}
		case "NOT":
			if i+1 < len(tokens) && strings.ToUpper(tokens[i+1].raw) == "NULL" {
				inlineConstraintName = ""
				fi.Null = "NO"
				i += 2
				continue
			}
		case "NULL":
			inlineConstraintName = ""
			fi.Null = "YES"
		case "PRIMARY":
			pkC := inlineConstraintName
			inlineConstraintName = ""
			if i+1 < len(tokens) && strings.ToUpper(tokens[i+1].raw) == "KEY" {
				isPK = true
				pkConstraint = pkC
				i += 2
				continue
			}
		case "UNIQUE":
			inlineConstraintName = ""
			isUni = true
			if i+1 < len(tokens) && (strings.ToUpper(tokens[i+1].raw) == "KEY" || strings.ToUpper(tokens[i+1].raw) == "INDEX") {
				i += 2
				continue
			}
		case "AUTO_INCREMENT", "AUTOINCREMENT":
			fi.Extra = "auto_increment"
		case "ON":
			if i+2 < len(tokens) && strings.EqualFold(tokens[i+1].raw, "UPDATE") && strings.HasPrefix(strings.ToUpper(tokens[i+2].raw), "CURRENT_TIMESTAMP") {
				if fi.Extra == "" {
					fi.Extra = "on update CURRENT_TIMESTAMP"
				}
				step := 3
				if i+3 < len(tokens) && strings.HasPrefix(tokens[i+3].raw, "(") {
					step = 4
				}
				i += step
				continue
			}
		case "AFTER":
			if i+1 < len(tokens) {
				i += 2
				continue
			}
		case "COMMENT":
			if i+1 < len(tokens) {
				if strings.EqualFold(tokens[i+1].raw, "E") && i+2 < len(tokens) && strings.HasPrefix(tokens[i+2].raw, "'") {
					fi.Comment = unquoteCommentLiteral(tokens[i+2].raw)
					i += 3
					continue
				}
				fi.Comment = unquoteCommentLiteral(tokens[i+1].raw)
				i += 2
				continue
			}
		case "GENERATED":
			i++
			if i < len(tokens) && strings.ToUpper(tokens[i].raw) == "ALWAYS" {
				i++
			} else if i+1 < len(tokens) && strings.ToUpper(tokens[i].raw) == "BY" && strings.ToUpper(tokens[i+1].raw) == "DEFAULT" {
				i += 2
			}
			if i < len(tokens) && strings.ToUpper(tokens[i].raw) == "AS" {
				i++
			}
			if i < len(tokens) && strings.ToUpper(tokens[i].raw) == "IDENTITY" {
				fi.Extra = "identity"
				i++
				if i < len(tokens) && strings.HasPrefix(tokens[i].raw, "(") {
					i++
				}
			} else if i < len(tokens) && strings.HasPrefix(tokens[i].raw, "(") {
				i++
				extra := "virtual generated"
				if i < len(tokens) {
					upNext := strings.ToUpper(tokens[i].raw)
					if upNext == "STORED" {
						extra = "stored generated"
						i++
					} else if upNext == "VIRTUAL" {
						i++
					}
				}
				if fi.Extra == "" {
					fi.Extra = extra
				}
			}
			continue
		case "AS":
			if i+1 < len(tokens) && strings.HasPrefix(tokens[i+1].raw, "(") {
				i += 2
				extra := "virtual generated"
				if i < len(tokens) {
					upNext := strings.ToUpper(tokens[i].raw)
					if upNext == "STORED" {
						extra = "stored generated"
						i++
					} else if upNext == "VIRTUAL" {
						i++
					}
				}
				if fi.Extra == "" {
					fi.Extra = extra
				}
				continue
			}
		case "DEFAULT":
			if i+1 < len(tokens) {
				if strings.EqualFold(tokens[i+1].raw, "E") && i+2 < len(tokens) && strings.HasPrefix(tokens[i+2].raw, "'") {
					fi.Default = unquoteStringLiteral(tokens[i+2].raw)
					i += 3
					continue
				}
				rawDefault := tokens[i+1].raw
				val := unquoteStringLiteral(rawDefault)
				step := 2
				if !strings.HasPrefix(rawDefault, "'") && !strings.HasPrefix(rawDefault, `"`) && !strings.HasPrefix(rawDefault, "$") &&
					i+2 < len(tokens) && strings.HasPrefix(tokens[i+2].raw, "(") {
					val += tokens[i+2].raw
					step = 3
				}
				fi.Default = val
				i += step
				continue
			}
		case "CHECK":
			inlineConstraintName = ""
			if i+1 < len(tokens) && strings.HasPrefix(tokens[i+1].raw, "(") {
				i += 2
				continue
			}
		case "REFERENCES":
			refTable, nextIdx := readSchemaTableFromTokens(tokens, i+1)
			refCol := ""
			if nextIdx < len(tokens) && strings.HasPrefix(tokens[nextIdx].raw, "(") {
				cols := extractFirstParenIdentList(tokens[nextIdx].raw)
				if len(cols) > 0 {
					refCol = cols[0]
				}
				nextIdx++
			}
			cname := inlineConstraintName
			if cname == "" {
				cname = fmt.Sprintf("fk_%s_%s", tableName, colName)
			}
			inlineConstraintName = ""
			if refTable != "" && myUtils.ValidateIdentifier(refTable) == nil && (refCol == "" || myUtils.ValidateIdentifier(refCol) == nil) {
				fk = &domain.ForeignKeyInfo{
					TableName:            tableName,
					ColumnName:           colName,
					ReferencedTableName:  refTable,
					ReferencedColumnName: refCol,
					ConstraintName:       cname,
				}
			}
			i = nextIdx
			continue
		}
		i++
	}
	return fi, isPK, isUni, pkConstraint, fk
}

type sqlTok struct {
	raw string
}

func tokenizeOutsideQuotes(s string) []sqlTok {
	var out []sqlTok
	n := len(s)
	i := 0
	for i < n {
		for i < n && isSpace(s[i]) {
			i++
		}
		if i >= n {
			break
		}
		start := i
		switch s[i] {
		case '\'':
			i++
			for i < n {
				if s[i] == '\\' && i+1 < n {
					i += 2
					continue
				}
				if s[i] == '\'' {
					i++
					if i < n && s[i] == '\'' {
						i++
						continue
					}
					break
				}
				i++
			}
			out = append(out, sqlTok{raw: s[start:i]})
		case '"':
			i++
			for i < n {
				if s[i] == '\\' && i+1 < n {
					i += 2
					continue
				}
				if s[i] == '"' {
					i++
					if i < n && s[i] == '"' {
						i++
						continue
					}
					break
				}
				i++
			}
			out = append(out, sqlTok{raw: s[start:i]})
		case '`':
			i++
			for i < n {
				if s[i] == '`' {
					i++
					if i < n && s[i] == '`' {
						i++
						continue
					}
					break
				}
				i++
			}
			out = append(out, sqlTok{raw: s[start:i]})
		case '(':
			end := findMatchingParen(s, i)
			if end >= 0 {
				i = end + 1
				out = append(out, sqlTok{raw: s[start:i]})
			} else {
				i++
				out = append(out, sqlTok{raw: s[start:i]})
			}
		case '$':
			if tag := matchDollarQuoteTag(s, i); tag != "" {
				i += len(tag)
				endIdx := strings.Index(s[i:], tag)
				if endIdx >= 0 {
					i += endIdx + len(tag)
				} else {
					i = n
				}
				out = append(out, sqlTok{raw: s[start:i]})
				continue
			}
			for i < n && !isSpace(s[i]) && s[i] != '(' && s[i] != '\'' && s[i] != '"' && s[i] != '`' {
				i++
			}
			out = append(out, sqlTok{raw: s[start:i]})
		default:
			for i < n && !isSpace(s[i]) && s[i] != '(' && s[i] != '\'' && s[i] != '"' && s[i] != '`' {
				i++
			}
			out = append(out, sqlTok{raw: s[start:i]})
		}
	}
	return out
}

func readWordOrQuoted(s string, pos int) (string, int) {
	n := len(s)
	for pos < n && isSpace(s[pos]) {
		pos++
	}
	if pos >= n {
		return "", pos
	}
	if s[pos] == '`' || s[pos] == '"' {
		quote := s[pos]
		start := pos
		pos++
		for pos < n {
			if s[pos] == quote {
				pos++
				if pos < n && s[pos] == quote {
					pos++
					continue
				}
				break
			}
			pos++
		}
		return s[start:pos], pos
	}
	start := pos
	for pos < n && !isSpace(s[pos]) && s[pos] != '(' && s[pos] != ')' && s[pos] != ',' && s[pos] != ';' && s[pos] != '.' {
		pos++
	}
	if pos == start && pos < n {
		pos++
	}
	return s[start:pos], pos
}

func readTableIdent(s string, pos int) (string, int) {
	first, p1 := readWordOrQuoted(s, pos)
	if first == "" {
		return "", p1
	}
	if p1 < len(s) && s[p1] == '.' {
		second, p2 := readWordOrQuoted(s, p1+1)
		return first + "." + second, p2
	}
	// Handle optional spaces before dot
	tmp := p1
	for tmp < len(s) && isSpace(s[tmp]) {
		tmp++
	}
	if tmp < len(s) && s[tmp] == '.' {
		second, p2 := readWordOrQuoted(s, tmp+1)
		return first + "." + second, p2
	}
	return first, p1
}

func cleanTableIdent(raw string) string {
	parts := strings.Split(strings.TrimSpace(raw), ".")
	last := parts[len(parts)-1]
	return unquoteIdent(last)
}

func unquoteIdent(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && s[0] == '`' && s[len(s)-1] == '`' {
		return strings.ReplaceAll(s[1:len(s)-1], "``", "`")
	}
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		return strings.ReplaceAll(s[1:len(s)-1], `""`, `"`)
	}
	return s
}

func unquoteStringLiteral(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && s[0] == '\'' && s[len(s)-1] == '\'' {
		inner := s[1 : len(s)-1]
		inner = strings.ReplaceAll(inner, "''", "'")
		inner = strings.ReplaceAll(inner, `\'`, "'")
		return inner
	}
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		inner := s[1 : len(s)-1]
		inner = strings.ReplaceAll(inner, `\"`, `"`)
		return inner
	}
	return s
}

func unquoteCommentLiteral(s string) string {
	s = strings.TrimSpace(s)
	if tag := matchDollarQuoteTag(s, 0); tag != "" && len(s) >= 2*len(tag) && strings.HasSuffix(s, tag) {
		return s[len(tag) : len(s)-len(tag)]
	}
	return unquoteStringLiteral(s)
}

func findMatchingParen(s string, openIdx int) int {
	n := len(s)
	depth := 0
	inSingle := false
	inDouble := false
	inBacktick := false
	for i := openIdx; i < n; i++ {
		ch := s[i]
		if inSingle {
			if ch == '\\' && i+1 < n {
				i++
			} else if ch == '\'' {
				if i+1 < n && s[i+1] == '\'' {
					i++
				} else {
					inSingle = false
				}
			}
			continue
		}
		if inDouble {
			if ch == '\\' && i+1 < n {
				i++
			} else if ch == '"' {
				if i+1 < n && s[i+1] == '"' {
					i++
				} else {
					inDouble = false
				}
			}
			continue
		}
		if inBacktick {
			if ch == '`' {
				if i+1 < n && s[i+1] == '`' {
					i++
				} else {
					inBacktick = false
				}
			}
			continue
		}
		// PostgreSQL dollar-quoted string $$...$$ or $tag$...$tag$
		if ch == '$' {
			if tag := matchDollarQuoteTag(s, i); tag != "" {
				i += len(tag)
				endIdx := strings.Index(s[i:], tag)
				if endIdx < 0 {
					return -1
				}
				i += endIdx + len(tag) - 1
				continue
			}
		}
		switch ch {
		case '\'':
			inSingle = true
		case '"':
			inDouble = true
		case '`':
			inBacktick = true
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

func splitTopLevelComma(body string) []string {
	var out []string
	var cur strings.Builder
	depth := 0
	inSingle := false
	inDouble := false
	inBacktick := false

	for i := 0; i < len(body); i++ {
		ch := body[i]
		if inSingle {
			cur.WriteByte(ch)
			if ch == '\\' && i+1 < len(body) {
				i++
				cur.WriteByte(body[i])
			} else if ch == '\'' {
				if i+1 < len(body) && body[i+1] == '\'' {
					i++
					cur.WriteByte(body[i])
				} else {
					inSingle = false
				}
			}
			continue
		}
		if inDouble {
			cur.WriteByte(ch)
			if ch == '\\' && i+1 < len(body) {
				i++
				cur.WriteByte(body[i])
			} else if ch == '"' {
				if i+1 < len(body) && body[i+1] == '"' {
					i++
					cur.WriteByte(body[i])
				} else {
					inDouble = false
				}
			}
			continue
		}
		if inBacktick {
			cur.WriteByte(ch)
			if ch == '`' {
				if i+1 < len(body) && body[i+1] == '`' {
					i++
					cur.WriteByte(body[i])
				} else {
					inBacktick = false
				}
			}
			continue
		}
		// PostgreSQL dollar-quoted string $$...$$ or $tag$...$tag$
		if ch == '$' {
			if tag := matchDollarQuoteTag(body, i); tag != "" {
				cur.WriteString(tag)
				i += len(tag)
				endIdx := strings.Index(body[i:], tag)
				if endIdx >= 0 {
					cur.WriteString(body[i : i+endIdx+len(tag)])
					i += endIdx + len(tag) - 1
				} else {
					cur.WriteString(body[i:])
					break
				}
				continue
			}
		}

		switch ch {
		case '\'':
			inSingle = true
			cur.WriteByte(ch)
		case '"':
			inDouble = true
			cur.WriteByte(ch)
		case '`':
			inBacktick = true
			cur.WriteByte(ch)
		case '(':
			depth++
			cur.WriteByte(ch)
		case ')':
			if depth > 0 {
				depth--
			}
			cur.WriteByte(ch)
		case ',':
			if depth == 0 {
				out = append(out, cur.String())
				cur.Reset()
			} else {
				cur.WriteByte(ch)
			}
		default:
			cur.WriteByte(ch)
		}
	}
	if s := strings.TrimSpace(cur.String()); s != "" {
		out = append(out, s)
	}
	return out
}

func extractFirstParenIdentList(s string) []string {
	cols, _ := extractFirstParenIdentListWithPos(s)
	return cols
}

func extractFirstParenIdentListWithPos(s string) ([]string, int) {
	cols, _, after := extractParenIndexColumns(s)
	return cols, after
}

func isValidIndexColumnModifierTail(rem string) bool {
	if rem == "" {
		return true
	}
	inSingle := false
	inDouble := false
	inBacktick := false
	for i := 0; i < len(rem); i++ {
		ch := rem[i]
		if inSingle {
			if ch == '\\' && i+1 < len(rem) {
				i++
			} else if ch == '\'' {
				if i+1 < len(rem) && rem[i+1] == '\'' {
					i++
				} else {
					inSingle = false
				}
			}
			continue
		}
		if inDouble {
			if ch == '\\' && i+1 < len(rem) {
				i++
			} else if ch == '"' {
				if i+1 < len(rem) && rem[i+1] == '"' {
					i++
				} else {
					inDouble = false
				}
			}
			continue
		}
		if inBacktick {
			if ch == '`' {
				if i+1 < len(rem) && rem[i+1] == '`' {
					i++
				} else {
					inBacktick = false
				}
			}
			continue
		}
		switch ch {
		case '\'':
			inSingle = true
		case '"':
			inDouble = true
		case '`':
			inBacktick = true
		default:
			if strings.IndexByte("+-*/%|&^=<>!:?~()", ch) >= 0 {
				return false
			}
		}
	}
	if inSingle || inDouble || inBacktick {
		return false
	}

	pos := 0
	tokCount := 0
	for pos < len(rem) {
		for pos < len(rem) && isSpace(rem[pos]) {
			pos++
		}
		if pos >= len(rem) {
			break
		}
		if rem[pos] == '\'' {
			pos++
			closed := false
			for pos < len(rem) {
				if rem[pos] == '\\' && pos+1 < len(rem) {
					pos += 2
					continue
				}
				if rem[pos] == '\'' {
					pos++
					if pos < len(rem) && rem[pos] == '\'' {
						pos++
						continue
					}
					closed = true
					break
				}
				pos++
			}
			if !closed {
				return false
			}
			tokCount++
			continue
		}
		tok, np := readWordOrQuoted(rem, pos)
		if tok == "" || np <= pos {
			return false
		}
		pos = np
		if tok == "." {
			if tokCount == 0 {
				return false
			}
			continue
		}
		if isQuotedIdentToken(tok) {
			if unquoteIdent(tok) == "" {
				return false
			}
			tokCount++
			continue
		}
		if myUtils.ValidateIdentifier(tok) != nil {
			return false
		}
		tokCount++
	}
	return tokCount > 0
}

func extractParenIndexColumns(s string) ([]string, int, int) {
	openIdx := strings.IndexByte(s, '(')
	if openIdx < 0 {
		return nil, 0, len(s)
	}
	closeIdx := findMatchingParen(s, openIdx)
	if closeIdx < 0 {
		return nil, 0, len(s)
	}
	inner := s[openIdx+1 : closeIdx]
	rawParts := splitTopLevelComma(inner)
	cols := make([]string, 0, len(rawParts))
	totalItems := 0
	for _, p := range rawParts {
		trimmedPart := strings.TrimSpace(p)
		if trimmedPart == "" {
			continue
		}
		totalItems++
		tok, nextPos := readWordOrQuoted(trimmedPart, 0)
		ident := unquoteIdent(tok)
		if ident == "" || myUtils.ValidateIdentifier(ident) != nil {
			continue
		}
		rem := strings.TrimSpace(trimmedPart[nextPos:])
		if strings.HasPrefix(rem, "(") {
			if isQuotedIdentToken(tok) {
				continue
			}
			closeP := findMatchingParen(rem, 0)
			isPrefixLen := false
			if closeP > 1 {
				innerDigits := strings.TrimSpace(rem[1:closeP])
				if innerDigits != "" {
					isPrefixLen = true
					for k := 0; k < len(innerDigits); k++ {
						if innerDigits[k] < '0' || innerDigits[k] > '9' {
							isPrefixLen = false
							break
						}
					}
				}
			}
			if !isPrefixLen {
				continue
			}
			rem = strings.TrimSpace(rem[closeP+1:])
		}
		if !isValidIndexColumnModifierTail(rem) {
			continue
		}
		cols = append(cols, ident)
	}
	return cols, totalItems, closeIdx + 1
}

func findKeywordOutsideQuotes(s, kw string) int {
	n := len(s)
	upperS := strings.ToUpper(s)
	upperKW := strings.ToUpper(kw)
	inSingle := false
	inDouble := false
	inBacktick := false
	for i := 0; i < n; i++ {
		ch := s[i]
		if inSingle {
			if ch == '\\' && i+1 < n {
				i++
			} else if ch == '\'' {
				if i+1 < n && s[i+1] == '\'' {
					i++
				} else {
					inSingle = false
				}
			}
			continue
		}
		if inDouble {
			if ch == '\\' && i+1 < n {
				i++
			} else if ch == '"' {
				if i+1 < n && s[i+1] == '"' {
					i++
				} else {
					inDouble = false
				}
			}
			continue
		}
		if inBacktick {
			if ch == '`' {
				if i+1 < n && s[i+1] == '`' {
					i++
				} else {
					inBacktick = false
				}
			}
			continue
		}
		// PostgreSQL dollar-quoted string $$...$$ or $tag$...$tag$
		if ch == '$' {
			if tag := matchDollarQuoteTag(s, i); tag != "" {
				i += len(tag)
				endIdx := strings.Index(s[i:], tag)
				if endIdx >= 0 {
					i += endIdx + len(tag) - 1
					continue
				}
				break
			}
		}
		switch ch {
		case '\'':
			inSingle = true
		case '"':
			inDouble = true
		case '`':
			inBacktick = true
		default:
			if i+len(upperKW) <= len(upperS) && upperS[i:i+len(upperKW)] == upperKW {
				prevOK := i == 0 || isSpace(s[i-1]) || s[i-1] == ')'
				nextOK := i+len(upperKW) == len(s) || isSpace(s[i+len(upperKW)]) || s[i+len(upperKW)] == '('
				if prevOK && nextOK {
					return i
				}
			}
		}
	}
	return -1
}
