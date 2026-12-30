package memory

import (
	"context"
	"fmt"
	"songKey/domain"
	"songKey/myUtils"
	"sort"
	"strconv"
	"sync"
)

type dbSchema struct {
	tables      []string
	fields      map[string][]domain.FieldInfo
	foreignKeys []domain.ForeignKeyInfo
}

// MemoryStore is a thread-safe in-memory implementation of both dao.GraphStore and dao.RDSStore
// pre-seeded with a realistic multi-table e-commerce schema for demos and tests.
type MemoryStore struct {
	mu        sync.RWMutex
	nextID    int64
	nodes     map[int64]domain.Node
	relations map[int64]domain.Relation

	currentDB string
	databases map[string]dbSchema
}

// NewMemoryStore creates a pre-seeded MemoryStore ready for demo and test use.
func NewMemoryStore() *MemoryStore {
	s := &MemoryStore{
		nextID:    1,
		nodes:     make(map[int64]domain.Node),
		relations: make(map[int64]domain.Relation),
		currentDB: "songkey_demo",
		databases: buildDemoDatabases(),
	}
	s.seedDemoGraph()
	return s
}

// NewEmptyMemoryStore creates an empty MemoryStore (useful for isolated unit tests).
func NewEmptyMemoryStore() *MemoryStore {
	return &MemoryStore{
		nextID:    1,
		nodes:     make(map[int64]domain.Node),
		relations: make(map[int64]domain.Relation),
		currentDB: "songkey_demo",
		databases: buildDemoDatabases(),
	}
}

func buildDemoDatabases() map[string]dbSchema {
	return map[string]dbSchema{
		"songkey_demo": {
			tables: []string{"categories", "order_items", "orders", "products", "roles", "user_roles", "users"},
			fields: map[string][]domain.FieldInfo{
				"users": {
					{Field: "id", Type: "bigint", Null: "NO", Key: "PRI", Extra: "auto_increment", Comment: "用户主键"},
					{Field: "username", Type: "varchar(64)", Null: "NO", Key: "UNI", Comment: "用户名"},
					{Field: "email", Type: "varchar(128)", Null: "YES", Key: "", Comment: "邮箱"},
					{Field: "status", Type: "tinyint", Null: "NO", Key: "", Default: "1", Comment: "状态"},
				},
				"orders": {
					{Field: "id", Type: "bigint", Null: "NO", Key: "PRI", Extra: "auto_increment", Comment: "订单主键"},
					{Field: "user_id", Type: "bigint", Null: "NO", Key: "MUL", Comment: "下单用户ID"},
					{Field: "order_no", Type: "varchar(64)", Null: "NO", Key: "UNI", Comment: "订单号"},
					{Field: "total_amount", Type: "decimal(10,2)", Null: "NO", Key: "", Default: "0.00", Comment: "订单金额"},
					{Field: "created_at", Type: "datetime", Null: "NO", Key: "", Comment: "创建时间"},
				},
				"order_items": {
					{Field: "id", Type: "bigint", Null: "NO", Key: "PRI", Extra: "auto_increment", Comment: "明细主键"},
					{Field: "order_id", Type: "bigint", Null: "NO", Key: "MUL", Comment: "所属订单ID"},
					{Field: "product_id", Type: "bigint", Null: "NO", Key: "MUL", Comment: "商品ID"},
					{Field: "quantity", Type: "int", Null: "NO", Key: "", Comment: "购买数量"},
					{Field: "unit_price", Type: "decimal(10,2)", Null: "NO", Key: "", Comment: "成交单价"},
				},
				"products": {
					{Field: "id", Type: "bigint", Null: "NO", Key: "PRI", Extra: "auto_increment", Comment: "商品主键"},
					{Field: "category_id", Type: "bigint", Null: "NO", Key: "MUL", Comment: "分类ID"},
					{Field: "title", Type: "varchar(128)", Null: "NO", Key: "", Comment: "商品名称"},
					{Field: "price", Type: "decimal(10,2)", Null: "NO", Key: "", Comment: "标价"},
				},
				"categories": {
					{Field: "id", Type: "bigint", Null: "NO", Key: "PRI", Extra: "auto_increment", Comment: "分类主键"},
					{Field: "name", Type: "varchar(64)", Null: "NO", Key: "UNI", Comment: "分类名称"},
				},
				"roles": {
					{Field: "id", Type: "bigint", Null: "NO", Key: "PRI", Extra: "auto_increment", Comment: "角色主键"},
					{Field: "code", Type: "varchar(32)", Null: "NO", Key: "UNI", Comment: "角色编码"},
					{Field: "role_name", Type: "varchar(64)", Null: "NO", Key: "", Comment: "角色名称"},
				},
				"user_roles": {
					{Field: "user_id", Type: "bigint", Null: "NO", Key: "PRI", Comment: "用户ID(复合主键)"},
					{Field: "role_id", Type: "bigint", Null: "NO", Key: "PRI", Comment: "角色ID(复合主键)"},
					{Field: "granted_at", Type: "datetime", Null: "NO", Key: "", Comment: "授权时间(需user_id+role_id)"},
				},
			},
			foreignKeys: []domain.ForeignKeyInfo{
				{TableName: "orders", ColumnName: "user_id", ReferencedTableName: "users", ReferencedColumnName: "id", ConstraintName: "fk_orders_user"},
				{TableName: "order_items", ColumnName: "order_id", ReferencedTableName: "orders", ReferencedColumnName: "id", ConstraintName: "fk_items_order"},
				{TableName: "order_items", ColumnName: "product_id", ReferencedTableName: "products", ReferencedColumnName: "id", ConstraintName: "fk_items_product"},
				{TableName: "products", ColumnName: "category_id", ReferencedTableName: "categories", ReferencedColumnName: "id", ConstraintName: "fk_products_category"},
				{TableName: "user_roles", ColumnName: "user_id", ReferencedTableName: "users", ReferencedColumnName: "id", ConstraintName: "fk_user_roles_user"},
				{TableName: "user_roles", ColumnName: "role_id", ReferencedTableName: "roles", ReferencedColumnName: "id", ConstraintName: "fk_user_roles_role"},
			},
		},
		"analytics_demo": {
			tables: []string{"events", "sessions"},
			fields: map[string][]domain.FieldInfo{
				"sessions": {
					{Field: "id", Type: "bigint", Null: "NO", Key: "PRI", Comment: "会话ID"},
					{Field: "user_id", Type: "bigint", Null: "NO", Key: "MUL", Comment: "用户ID"},
					{Field: "ip_addr", Type: "varchar(45)", Null: "YES", Key: "", Comment: "IP地址"},
				},
				"events": {
					{Field: "id", Type: "bigint", Null: "NO", Key: "PRI", Comment: "事件ID"},
					{Field: "session_id", Type: "bigint", Null: "NO", Key: "MUL", Comment: "会话ID"},
					{Field: "event_name", Type: "varchar(64)", Null: "NO", Key: "", Comment: "事件名"},
				},
			},
			foreignKeys: []domain.ForeignKeyInfo{
				{TableName: "events", ColumnName: "session_id", ReferencedTableName: "sessions", ReferencedColumnName: "id", ConstraintName: "fk_events_session"},
			},
		},
	}
}

func (s *MemoryStore) seedDemoGraph() {
	ctx := context.Background()
	schema := s.databases[s.currentDB]
	nodeIDs := make(map[string]int64)

	for _, table := range schema.tables {
		pkCount := 0
		for _, field := range schema.fields[table] {
			if field.Key == "PRI" {
				pkCount++
			}
		}
		for _, field := range schema.fields[table] {
			deg := 1
			if pkCount > 1 && field.Key != "PRI" {
				deg = pkCount
			}
			isUnique := field.Key == "UNI" || (field.Key == "PRI" && pkCount == 1)
			nd, _ := s.MergeFieldNode(ctx, &domain.Node{
				Label:    table,
				Name:     field.Field,
				IsUnique: isUnique,
				Degree:   deg,
				Properties: map[string]string{
					"name":    field.Field,
					"type":    field.Type,
					"key":     field.Key,
					"comment": field.Comment,
				},
			})
			nodeIDs[table+"."+field.Field] = nd.Id
		}
	}

	// Intra-table SAME_TABLE links
	linkSame := func(table, fromField, toField string, toUnique bool) {
		fromID := nodeIDs[table+"."+fromField]
		toID := nodeIDs[table+"."+toField]
		if fromID > 0 && toID > 0 {
			_, _ = s.MergeRelation(ctx, fromID, toID, "SAME_TABLE", map[string]string{"table": table}, toUnique)
		}
	}

	// users
	linkSame("users", "id", "username", true)
	linkSame("users", "id", "email", false)
	linkSame("users", "id", "status", false)
	linkSame("users", "username", "id", true)

	// orders
	linkSame("orders", "id", "user_id", false)
	linkSame("orders", "id", "order_no", true)
	linkSame("orders", "id", "total_amount", false)
	linkSame("orders", "id", "created_at", false)
	linkSame("orders", "user_id", "id", true)
	linkSame("orders", "order_no", "id", true)

	// order_items
	linkSame("order_items", "id", "order_id", false)
	linkSame("order_items", "id", "product_id", false)
	linkSame("order_items", "id", "quantity", false)
	linkSame("order_items", "id", "unit_price", false)
	linkSame("order_items", "order_id", "id", true)
	linkSame("order_items", "product_id", "id", true)

	// products
	linkSame("products", "id", "category_id", false)
	linkSame("products", "id", "title", false)
	linkSame("products", "id", "price", false)
	linkSame("products", "category_id", "id", true)

	// categories
	linkSame("categories", "id", "name", true)
	linkSame("categories", "name", "id", true)

	// roles
	linkSame("roles", "id", "code", true)
	linkSame("roles", "id", "role_name", false)
	linkSame("roles", "code", "id", true)

	// user_roles (composite key converging into granted_at with degree=2)
	linkSame("user_roles", "user_id", "granted_at", false)
	linkSame("user_roles", "role_id", "granted_at", false)

	// Foreign key links (bidirectional)
	for _, fk := range schema.foreignKeys {
		fromID := nodeIDs[fk.TableName+"."+fk.ColumnName]
		toID := nodeIDs[fk.ReferencedTableName+"."+fk.ReferencedColumnName]
		if fromID > 0 && toID > 0 {
			_, _ = s.MergeRelation(ctx, fromID, toID, "FK", map[string]string{"constraint": fk.ConstraintName}, true)
			_, _ = s.MergeRelation(ctx, toID, fromID, "FK", map[string]string{"constraint": fk.ConstraintName}, false)
		}
	}
}

func cloneNode(n domain.Node) domain.Node {
	props := make(map[string]string, len(n.Properties))
	for k, v := range n.Properties {
		props[k] = v
	}
	n.Properties = props
	n.Normalize()
	return n
}

func cloneRelation(r domain.Relation, nodes map[int64]domain.Node) domain.Relation {
	props := make(map[string]string, len(r.Properties))
	for k, v := range r.Properties {
		props[k] = v
	}
	var fromPtr, toPtr *domain.Node
	if r.FromNode != nil {
		if fn, ok := nodes[r.FromNode.Id]; ok {
			cp := cloneNode(fn)
			fromPtr = &cp
		} else {
			cp := cloneNode(*r.FromNode)
			fromPtr = &cp
		}
	}
	if r.ToNode != nil {
		if tn, ok := nodes[r.ToNode.Id]; ok {
			cp := cloneNode(tn)
			toPtr = &cp
		} else {
			cp := cloneNode(*r.ToNode)
			toPtr = &cp
		}
	}
	return domain.Relation{
		Id:             r.Id,
		FromNode:       fromPtr,
		ToNode:         toPtr,
		ToNodeIsUnique: r.ToNodeIsUnique,
		Type:           r.Type,
		Properties:     props,
	}
}

func (s *MemoryStore) allocID() int64 {
	id := s.nextID
	s.nextID++
	return id
}

func (s *MemoryStore) Ping(ctx context.Context) error {
	return nil
}

func (s *MemoryStore) CreateNode(ctx context.Context, node *domain.Node) (*domain.Result, error) {
	if node == nil || myUtils.IsEmpty(node.Label) {
		return nil, fmt.Errorf("node label is required")
	}
	if node.Degree < 0 {
		return nil, fmt.Errorf("node degree must be >= 1 (got %d)", node.Degree)
	}
	if err := myUtils.ValidateIdentifier(node.Label); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	cp := cloneNode(*node)
	delete(cp.Properties, "unique")
	if colName := cp.DisplayName(); colName != "" {
		if err := myUtils.ValidateIdentifier(colName); err != nil {
			return nil, err
		}
	}
	for k := range cp.Properties {
		if err := myUtils.ValidateIdentifier(k); err != nil {
			return nil, err
		}
	}
	if colName := cp.DisplayName(); colName != "" {
		ids := make([]int64, 0, len(s.nodes))
		for id := range s.nodes {
			ids = append(ids, id)
		}
		sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
		for _, id := range ids {
			existing := s.nodes[id]
			if existing.Label == cp.Label && existing.DisplayName() == colName {
				return nil, fmt.Errorf("%w: %s.%s already exists (id=%d)", domain.ErrDuplicateNode, cp.Label, colName, id)
			}
		}
	}
	cp.Id = s.allocID()
	if cp.Degree <= 0 {
		cp.Degree = 1
	}
	cp.Properties["degree"] = strconv.Itoa(cp.Degree)
	s.nodes[cp.Id] = cp
	return &domain.Result{
		Nodes:     []domain.Node{cloneNode(cp)},
		Relations: make([]domain.Relation, 0),
	}, nil
}

func validateNodeFilter(n *domain.Node) error {
	if n == nil {
		return nil
	}
	if n.Degree < 0 {
		return fmt.Errorf("node degree must be >= 1 (got %d)", n.Degree)
	}
	if n.Label != "" {
		if err := myUtils.ValidateIdentifier(n.Label); err != nil {
			return err
		}
	}
	for k := range n.Properties {
		if k == "unique" || k == "degree" {
			continue
		}
		if err := myUtils.ValidateIdentifier(k); err != nil {
			return err
		}
	}
	return nil
}

func validateRelationFilter(r *domain.Relation) error {
	if r == nil {
		return nil
	}
	if r.Type != "" {
		if err := myUtils.ValidateIdentifier(r.Type); err != nil {
			return err
		}
	}
	for k := range r.Properties {
		if k == "unique" {
			continue
		}
		if err := myUtils.ValidateIdentifier(k); err != nil {
			return err
		}
	}
	if err := validateNodeFilter(r.FromNode); err != nil {
		return err
	}
	return validateNodeFilter(r.ToNode)
}

func (s *MemoryStore) SetNode(ctx context.Context, node *domain.Node) (*domain.Result, error) {
	if node == nil || node.Id < 0 {
		return nil, fmt.Errorf("valid node id >= 0 is required")
	}
	if node.Degree < 0 {
		return nil, fmt.Errorf("node degree must be >= 1 (got %d)", node.Degree)
	}
	incoming := cloneNode(*node)
	if incoming.Label != "" {
		if err := myUtils.ValidateIdentifier(incoming.Label); err != nil {
			return nil, err
		}
	}
	if colName := incoming.DisplayName(); colName != "" {
		if err := myUtils.ValidateIdentifier(colName); err != nil {
			return nil, err
		}
	}
	for k := range incoming.Properties {
		if k == "unique" || k == "degree" {
			continue
		}
		if err := myUtils.ValidateIdentifier(k); err != nil {
			return nil, err
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	cur, ok := s.nodes[incoming.Id]
	if !ok {
		return &domain.Result{Nodes: make([]domain.Node, 0), Relations: make([]domain.Relation, 0)}, nil
	}
	existing := cloneNode(cur)
	if incoming.Label != "" {
		existing.Label = incoming.Label
	}
	if !incoming.UniqueOmitted() {
		existing.IsUnique = incoming.IsUnique
	}
	if incoming.Degree > 0 {
		existing.Degree = incoming.Degree
	}
	if incoming.Name != "" {
		existing.Name = incoming.Name
	}
	if incoming.ReplaceProperties {
		existing.Properties = make(map[string]string)
	}
	for k, v := range incoming.Properties {
		if k == "unique" || k == "degree" {
			continue
		}
		existing.Properties[k] = v
	}
	existing.Normalize()
	if colName := existing.DisplayName(); colName != "" {
		ids := make([]int64, 0, len(s.nodes))
		for id := range s.nodes {
			ids = append(ids, id)
		}
		sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
		for _, otherID := range ids {
			if otherID == existing.Id {
				continue
			}
			other := s.nodes[otherID]
			if other.Label == existing.Label && other.DisplayName() == colName {
				return nil, fmt.Errorf("%w: %s.%s already exists (id=%d)", domain.ErrDuplicateNode, existing.Label, colName, otherID)
			}
		}
	}
	s.nodes[incoming.Id] = existing
	return &domain.Result{
		Nodes:     []domain.Node{cloneNode(existing)},
		Relations: make([]domain.Relation, 0),
	}, nil
}

func (s *MemoryStore) MatchNode(ctx context.Context, node *domain.Node) (*domain.Result, error) {
	var filter *domain.Node
	if node != nil {
		if err := validateNodeFilter(node); err != nil {
			return nil, err
		}
		cp := cloneNode(*node)
		filter = &cp
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	var matched []domain.Node
	ids := make([]int64, 0, len(s.nodes))
	for id := range s.nodes {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })

	for _, id := range ids {
		candidate := s.nodes[id]
		if matchesNodeFilter(candidate, filter) {
			matched = append(matched, cloneNode(candidate))
		}
	}
	if matched == nil {
		matched = make([]domain.Node, 0)
	}
	return &domain.Result{Nodes: matched, Relations: make([]domain.Relation, 0)}, nil
}

func matchesNodeFilter(candidate domain.Node, filter *domain.Node) bool {
	if filter == nil {
		return true
	}
	if filter.Id >= 0 && candidate.Id != filter.Id {
		return false
	}
	if filter.Label != "" && candidate.Label != filter.Label {
		return false
	}
	if filter.Name != "" && candidate.DisplayName() != filter.Name {
		return false
	}
	if (filter.IsUnique || filter.HasExplicitUnique()) && candidate.IsUnique != filter.IsUnique {
		return false
	}
	if filter.Degree > 0 && candidate.EffectiveDegree() != filter.Degree {
		return false
	}
	for k, v := range filter.Properties {
		if k == "unique" || k == "degree" {
			continue
		}
		if k == "name" {
			if candidate.DisplayName() != v {
				return false
			}
			continue
		}
		if candidate.Properties[k] != v {
			return false
		}
	}
	return true
}

func (s *MemoryStore) DeleteNodes(ctx context.Context, nodes []*domain.Node) (*domain.Result, error) {
	if len(nodes) == 0 {
		return nil, domain.ErrEmptySelector
	}
	filters := make([]*domain.Node, 0, len(nodes))
	for _, filter := range nodes {
		if !filter.HasSelector() {
			return nil, domain.ErrEmptySelector
		}
		if err := validateNodeFilter(filter); err != nil {
			return nil, err
		}
		cp := cloneNode(*filter)
		filters = append(filters, &cp)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	ids := make([]int64, 0, len(s.nodes))
	for id := range s.nodes {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })

	deleted := make([]domain.Node, 0)
	for _, filter := range filters {
		for _, id := range ids {
			candidate, exists := s.nodes[id]
			if !exists {
				continue
			}
			if matchesNodeFilter(candidate, filter) {
				deleted = append(deleted, cloneNode(candidate))
				delete(s.nodes, id)
				for rid, rel := range s.relations {
					if (rel.FromNode != nil && rel.FromNode.Id == id) || (rel.ToNode != nil && rel.ToNode.Id == id) {
						delete(s.relations, rid)
					}
				}
			}
		}
	}
	return &domain.Result{Nodes: deleted, Relations: make([]domain.Relation, 0)}, nil
}

func (s *MemoryStore) CreateRelation(ctx context.Context, relation *domain.Relation) (*domain.Result, error) {
	if relation == nil || relation.FromNode == nil || relation.ToNode == nil {
		return nil, fmt.Errorf("from_node and to_node are required")
	}
	if relation.FromNode.Id < 0 || relation.ToNode.Id < 0 {
		return nil, fmt.Errorf("valid from_node.id and to_node.id >= 0 are required")
	}
	if myUtils.IsEmpty(relation.Type) {
		return nil, fmt.Errorf("relation type is required")
	}
	if err := myUtils.ValidateIdentifier(relation.Type); err != nil {
		return nil, err
	}
	for k := range relation.Properties {
		if k == "unique" {
			continue
		}
		if err := myUtils.ValidateIdentifier(k); err != nil {
			return nil, err
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	fromNode, okFrom := s.nodes[relation.FromNode.Id]
	toNode, okTo := s.nodes[relation.ToNode.Id]
	if !okFrom || !okTo {
		return &domain.Result{Nodes: make([]domain.Node, 0), Relations: make([]domain.Relation, 0)}, nil
	}

	props := make(map[string]string, len(relation.Properties))
	for k, v := range relation.Properties {
		if k == "unique" {
			continue
		}
		props[k] = v
	}
	var toUnique bool
	switch {
	case relation.HasExplicitToUnique():
		toUnique = relation.ToNodeIsUnique
	case relation.ToUniqueOmitted():
		toUnique = toNode.IsUnique
	default:
		toUnique = relation.ToNodeIsUnique || relation.ToNode.IsUnique
	}
	relIDs := make([]int64, 0, len(s.relations))
	for id := range s.relations {
		relIDs = append(relIDs, id)
	}
	sort.Slice(relIDs, func(i, j int) bool { return relIDs[i] < relIDs[j] })
	for _, id := range relIDs {
		existing := s.relations[id]
		if existing.FromNode != nil && existing.ToNode != nil &&
			existing.FromNode.Id == fromNode.Id && existing.ToNode.Id == toNode.Id && existing.Type == relation.Type {
			existing.ToNodeIsUnique = toUnique
			for k, v := range props {
				existing.Properties[k] = v
			}
			s.relations[id] = existing
			return &domain.Result{
				Nodes:     []domain.Node{cloneNode(fromNode), cloneNode(toNode)},
				Relations: []domain.Relation{cloneRelation(existing, s.nodes)},
			}, nil
		}
	}
	rel := domain.Relation{
		Id:             s.allocID(),
		FromNode:       &fromNode,
		ToNode:         &toNode,
		ToNodeIsUnique: toUnique,
		Type:           relation.Type,
		Properties:     props,
	}
	s.relations[rel.Id] = rel
	return &domain.Result{
		Nodes:     []domain.Node{cloneNode(fromNode), cloneNode(toNode)},
		Relations: []domain.Relation{cloneRelation(rel, s.nodes)},
	}, nil
}

func (s *MemoryStore) MatchRelation(ctx context.Context, relation *domain.Relation) (*domain.Result, error) {
	if err := validateRelationFilter(relation); err != nil {
		return nil, err
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	ids := make([]int64, 0, len(s.relations))
	for id := range s.relations {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })

	rels := make([]domain.Relation, 0)
	nodeSeen := make(map[int64]bool)
	nodes := make([]domain.Node, 0)
	for _, id := range ids {
		rel := s.relations[id]
		if matchesRelationFilter(rel, s.nodes, relation) {
			cr := cloneRelation(rel, s.nodes)
			rels = append(rels, cr)
			if cr.FromNode != nil && !nodeSeen[cr.FromNode.Id] {
				nodeSeen[cr.FromNode.Id] = true
				nodes = append(nodes, *cr.FromNode)
			}
			if cr.ToNode != nil && !nodeSeen[cr.ToNode.Id] {
				nodeSeen[cr.ToNode.Id] = true
				nodes = append(nodes, *cr.ToNode)
			}
		}
	}
	return &domain.Result{Nodes: nodes, Relations: rels}, nil
}

func resolveLiveNode(ep *domain.Node, nodes map[int64]domain.Node) (domain.Node, bool) {
	if ep == nil {
		return domain.Node{}, false
	}
	if n, ok := nodes[ep.Id]; ok {
		return cloneNode(n), true
	}
	return cloneNode(*ep), true
}

func matchesRelationFilter(candidate domain.Relation, nodes map[int64]domain.Node, filter *domain.Relation) bool {
	if filter == nil {
		return true
	}
	if filter.Id >= 0 && candidate.Id != filter.Id {
		return false
	}
	if filter.Type != "" && candidate.Type != filter.Type {
		return false
	}
	if (filter.ToNodeIsUnique || filter.HasFilterToUnique()) && candidate.ToNodeIsUnique != filter.ToNodeIsUnique {
		return false
	}
	if filter.FromNode != nil && filter.FromNode.HasSelector() {
		liveFrom, ok := resolveLiveNode(candidate.FromNode, nodes)
		if !ok {
			return false
		}
		fnFilter := cloneNode(*filter.FromNode)
		if !matchesNodeFilter(liveFrom, &fnFilter) {
			return false
		}
	}
	if filter.ToNode != nil && filter.ToNode.HasSelector() {
		liveTo, ok := resolveLiveNode(candidate.ToNode, nodes)
		if !ok {
			return false
		}
		tnFilter := cloneNode(*filter.ToNode)
		if !matchesNodeFilter(liveTo, &tnFilter) {
			return false
		}
	}
	for k, v := range filter.Properties {
		if k == "unique" {
			continue
		}
		if candidate.Properties[k] != v {
			return false
		}
	}
	return true
}

func (s *MemoryStore) SetRelation(ctx context.Context, relation *domain.Relation) (*domain.Result, error) {
	if relation == nil || relation.Id < 0 {
		return nil, fmt.Errorf("valid relation id >= 0 is required")
	}
	for k := range relation.Properties {
		if k == "unique" {
			continue
		}
		if err := myUtils.ValidateIdentifier(k); err != nil {
			return nil, err
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	existing, ok := s.relations[relation.Id]
	if !ok {
		return &domain.Result{Nodes: make([]domain.Node, 0), Relations: make([]domain.Relation, 0)}, nil
	}
	var props map[string]string
	if relation.ReplaceProperties {
		props = make(map[string]string, len(relation.Properties))
	} else {
		props = make(map[string]string, len(existing.Properties)+len(relation.Properties))
		for k, v := range existing.Properties {
			props[k] = v
		}
	}
	for k, v := range relation.Properties {
		if k == "unique" {
			continue
		}
		props[k] = v
	}
	existing.Properties = props
	switch {
	case relation.ToUniqueOmitted():
		// preserve existing.ToNodeIsUnique
	case relation.HasExplicitToUnique():
		existing.ToNodeIsUnique = relation.ToNodeIsUnique
	default:
		existing.ToNodeIsUnique = relation.ToNodeIsUnique || (relation.ToNode != nil && relation.ToNode.IsUnique)
	}
	s.relations[relation.Id] = existing
	return &domain.Result{
		Nodes:     make([]domain.Node, 0),
		Relations: []domain.Relation{cloneRelation(existing, s.nodes)},
	}, nil
}

func (s *MemoryStore) DeleteRelations(ctx context.Context, req *domain.DeleteRelationsRequest) (*domain.Result, error) {
	if req == nil || (len(req.Ids) == 0 && len(req.Relations) == 0) {
		return nil, domain.ErrEmptySelector
	}
	for _, id := range req.Ids {
		if id < 0 {
			return nil, domain.ErrEmptySelector
		}
	}
	for _, filter := range req.Relations {
		if !filter.HasSelector() {
			return nil, domain.ErrEmptySelector
		}
		if err := validateRelationFilter(filter); err != nil {
			return nil, err
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	deleted := make([]domain.Relation, 0)
	for _, id := range req.Ids {
		if rel, ok := s.relations[id]; ok {
			deleted = append(deleted, cloneRelation(rel, s.nodes))
			delete(s.relations, id)
		}
	}
	if len(req.Relations) > 0 {
		relIDs := make([]int64, 0, len(s.relations))
		for id := range s.relations {
			relIDs = append(relIDs, id)
		}
		sort.Slice(relIDs, func(i, j int) bool { return relIDs[i] < relIDs[j] })

		for _, filter := range req.Relations {
			for _, id := range relIDs {
				rel, exists := s.relations[id]
				if !exists {
					continue
				}
				if matchesRelationFilter(rel, s.nodes, filter) {
					deleted = append(deleted, cloneRelation(rel, s.nodes))
					delete(s.relations, id)
				}
			}
		}
	}
	return &domain.Result{Nodes: make([]domain.Node, 0), Relations: deleted}, nil
}

func (s *MemoryStore) GetAllGraph(ctx context.Context) (*domain.Result, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	nodeIDs := make([]int64, 0, len(s.nodes))
	for id := range s.nodes {
		nodeIDs = append(nodeIDs, id)
	}
	sort.Slice(nodeIDs, func(i, j int) bool { return nodeIDs[i] < nodeIDs[j] })

	nodes := make([]domain.Node, 0, len(nodeIDs))
	for _, id := range nodeIDs {
		nodes = append(nodes, cloneNode(s.nodes[id]))
	}

	relIDs := make([]int64, 0, len(s.relations))
	for id := range s.relations {
		relIDs = append(relIDs, id)
	}
	sort.Slice(relIDs, func(i, j int) bool { return relIDs[i] < relIDs[j] })

	rels := make([]domain.Relation, 0, len(relIDs))
	for _, id := range relIDs {
		rels = append(rels, cloneRelation(s.relations[id], s.nodes))
	}
	return &domain.Result{Nodes: nodes, Relations: rels}, nil
}

func (s *MemoryStore) ClearGraph(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nodes = make(map[int64]domain.Node)
	s.relations = make(map[int64]domain.Relation)
	return nil
}

func (s *MemoryStore) QueryRawPaths(ctx context.Context, startIDs, endIDs []int64, minHops, maxHops, limit int) ([]domain.RawPath, error) {
	if len(startIDs) == 0 || len(endIDs) == 0 {
		return nil, fmt.Errorf("start_node and end_node must not be empty")
	}
	if minHops <= 0 {
		minHops = 1
	}
	if maxHops <= 0 {
		maxHops = 6
	}
	if maxHops > 15 {
		maxHops = 15
	}
	if minHops > maxHops {
		return nil, fmt.Errorf("min hops (%d) cannot exceed max hops (%d)", minHops, maxHops)
	}
	if limit <= 0 {
		limit = 200
	} else if limit > 1000 {
		limit = 1000
	}

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	endSet := make(map[int64]bool, len(endIDs))
	validEnds := make([]int64, 0, len(endIDs))
	for _, id := range endIDs {
		if endSet[id] {
			continue
		}
		if _, ok := s.nodes[id]; ok {
			endSet[id] = true
			validEnds = append(validEnds, id)
		}
	}
	if len(validEnds) == 0 {
		return nil, nil
	}

	// Build deterministic adjacency list
	adj := make(map[int64][]domain.Relation)
	for _, rel := range s.relations {
		if rel.FromNode != nil && rel.ToNode != nil {
			adj[rel.FromNode.Id] = append(adj[rel.FromNode.Id], rel)
		}
	}
	for k := range adj {
		list := adj[k]
		sort.Slice(list, func(i, j int) bool { return list[i].Id < list[j].Id })
		adj[k] = list
	}

	type bfsState struct {
		currID    int64
		visited   map[int64]bool
		pathNodes []domain.Node
		pathRels  []domain.Relation
	}

	startSeen := make(map[int64]bool, len(startIDs))
	uniqueStarts := make([]int64, 0, len(startIDs))
	for _, id := range startIDs {
		if !startSeen[id] {
			startSeen[id] = true
			uniqueStarts = append(uniqueStarts, id)
		}
	}

	queue := make([]bfsState, 0, len(uniqueStarts))
	for _, startID := range uniqueStarts {
		startNode, ok := s.nodes[startID]
		if !ok {
			continue
		}
		queue = append(queue, bfsState{
			currID:    startID,
			visited:   map[int64]bool{startID: true},
			pathNodes: []domain.Node{cloneNode(startNode)},
			pathRels:  nil,
		})
	}

	const maxExpandedStates = 200000
	expanded := 0
	var results []domain.RawPath
	for len(queue) > 0 && len(results) < limit {
		if expanded%256 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		expanded++
		if expanded > maxExpandedStates {
			break
		}
		cur := queue[0]
		queue = queue[1:]

		depth := len(cur.pathRels)
		if depth >= minHops && endSet[cur.currID] {
			nCopy := make([]domain.Node, len(cur.pathNodes))
			copy(nCopy, cur.pathNodes)
			rCopy := make([]domain.Relation, len(cur.pathRels))
			copy(rCopy, cur.pathRels)
			results = append(results, domain.RawPath{Nodes: nCopy, Relations: rCopy})
			if len(results) >= limit {
				break
			}
		}
		hasUnvisitedEnd := false
		for _, eid := range validEnds {
			if !cur.visited[eid] {
				hasUnvisitedEnd = true
				break
			}
		}
		if !hasUnvisitedEnd {
			continue
		}
		if depth >= maxHops {
			continue
		}

		for _, rel := range adj[cur.currID] {
			nextID := rel.ToNode.Id
			if cur.visited[nextID] {
				continue
			}
			nextNode, ok := s.nodes[nextID]
			if !ok {
				continue
			}

			nextVisited := make(map[int64]bool, len(cur.visited)+1)
			for k, v := range cur.visited {
				nextVisited[k] = v
			}
			nextVisited[nextID] = true

			nextNodes := make([]domain.Node, len(cur.pathNodes)+1)
			copy(nextNodes, cur.pathNodes)
			nextNodes[len(cur.pathNodes)] = cloneNode(nextNode)

			nextRels := make([]domain.Relation, len(cur.pathRels)+1)
			copy(nextRels, cur.pathRels)
			nextRels[len(cur.pathRels)] = cloneRelation(rel, s.nodes)

			queue = append(queue, bfsState{
				currID:    nextID,
				visited:   nextVisited,
				pathNodes: nextNodes,
				pathRels:  nextRels,
			})
		}
	}
	return results, nil
}

func (s *MemoryStore) MergeFieldNode(ctx context.Context, node *domain.Node) (*domain.Node, error) {
	if node == nil || myUtils.IsEmpty(node.Label) {
		return nil, fmt.Errorf("node label is required")
	}
	if err := myUtils.ValidateIdentifier(node.Label); err != nil {
		return nil, err
	}
	cp := cloneNode(*node)
	name := cp.DisplayName()
	if name == "" {
		return nil, fmt.Errorf("field node name is required")
	}
	if err := myUtils.ValidateIdentifier(name); err != nil {
		return nil, err
	}
	for k := range cp.Properties {
		if err := myUtils.ValidateIdentifier(k); err != nil {
			return nil, err
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	nodeIDs := make([]int64, 0, len(s.nodes))
	for id := range s.nodes {
		nodeIDs = append(nodeIDs, id)
	}
	sort.Slice(nodeIDs, func(i, j int) bool { return nodeIDs[i] < nodeIDs[j] })
	for _, id := range nodeIDs {
		existing := s.nodes[id]
		if existing.Label == cp.Label && existing.DisplayName() == name {
			existing.IsUnique = cp.IsUnique
			// Preserve user-customized higher degree unless incoming degree is strictly greater
			if cp.EffectiveDegree() > existing.EffectiveDegree() {
				existing.Degree = cp.EffectiveDegree()
			} else if existing.Degree <= 0 {
				existing.Degree = cp.EffectiveDegree()
			}
			for k, v := range cp.Properties {
				if k == "degree" || k == "unique" {
					continue
				}
				existing.Properties[k] = v
			}
			existing.Normalize()
			s.nodes[id] = existing
			out := cloneNode(existing)
			return &out, nil
		}
	}

	cp.Id = s.allocID()
	if cp.Degree <= 0 {
		cp.Degree = 1
	}
	cp.Normalize()
	s.nodes[cp.Id] = cp
	out := cloneNode(cp)
	return &out, nil
}

func (s *MemoryStore) MergeRelation(ctx context.Context, fromID, toID int64, relType string, props map[string]string, toUnique bool) (*domain.Relation, error) {
	if err := myUtils.ValidateIdentifier(relType); err != nil {
		return nil, err
	}
	for k := range props {
		if k == "unique" {
			continue
		}
		if err := myUtils.ValidateIdentifier(k); err != nil {
			return nil, err
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	fromNode, okFrom := s.nodes[fromID]
	toNode, okTo := s.nodes[toID]
	if !okFrom || !okTo {
		return nil, fmt.Errorf("cannot merge relation: node %d or %d not found", fromID, toID)
	}

	relIDs := make([]int64, 0, len(s.relations))
	for id := range s.relations {
		relIDs = append(relIDs, id)
	}
	sort.Slice(relIDs, func(i, j int) bool { return relIDs[i] < relIDs[j] })
	for _, id := range relIDs {
		existing := s.relations[id]
		if existing.FromNode != nil && existing.ToNode != nil &&
			existing.FromNode.Id == fromID && existing.ToNode.Id == toID && existing.Type == relType {
			existing.ToNodeIsUnique = toUnique
			for k, v := range props {
				if k == "unique" {
					continue
				}
				existing.Properties[k] = v
			}
			s.relations[id] = existing
			out := cloneRelation(existing, s.nodes)
			return &out, nil
		}
	}

	cpProps := make(map[string]string, len(props))
	for k, v := range props {
		if k == "unique" {
			continue
		}
		cpProps[k] = v
	}
	rel := domain.Relation{
		Id:             s.allocID(),
		FromNode:       &fromNode,
		ToNode:         &toNode,
		ToNodeIsUnique: toUnique,
		Type:           relType,
		Properties:     cpProps,
	}
	s.relations[rel.Id] = rel
	out := cloneRelation(rel, s.nodes)
	return &out, nil
}

// --- RDSStore methods ---

func (s *MemoryStore) CurrentDB() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.currentDB
}

func (s *MemoryStore) GetTables(ctx context.Context) ([]string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	schema, ok := s.databases[s.currentDB]
	if !ok {
		return []string{}, nil
	}
	out := make([]string, len(schema.tables))
	copy(out, schema.tables)
	return out, nil
}

func (s *MemoryStore) GetFields(ctx context.Context, tableName string) ([]domain.FieldInfo, error) {
	if err := myUtils.ValidateIdentifier(tableName); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	schema, ok := s.databases[s.currentDB]
	if !ok {
		return nil, fmt.Errorf("database %q not found", s.currentDB)
	}
	fields, ok := schema.fields[tableName]
	if !ok {
		return nil, fmt.Errorf("table %q not found in database %q", tableName, s.currentDB)
	}
	out := make([]domain.FieldInfo, len(fields))
	copy(out, fields)
	return out, nil
}

func (s *MemoryStore) GetForeignKeys(ctx context.Context, tables []string) ([]domain.ForeignKeyInfo, error) {
	for _, t := range tables {
		if err := myUtils.ValidateIdentifier(t); err != nil {
			return nil, err
		}
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	schema, ok := s.databases[s.currentDB]
	if !ok {
		return []domain.ForeignKeyInfo{}, nil
	}
	if len(tables) == 0 {
		out := make([]domain.ForeignKeyInfo, len(schema.foreignKeys))
		copy(out, schema.foreignKeys)
		return out, nil
	}
	filter := make(map[string]bool, len(tables))
	for _, t := range tables {
		filter[t] = true
	}
	var out []domain.ForeignKeyInfo
	for _, fk := range schema.foreignKeys {
		if filter[fk.TableName] || filter[fk.ReferencedTableName] {
			out = append(out, fk)
		}
	}
	return out, nil
}

func (s *MemoryStore) ChangeDB(ctx context.Context, dbName string) error {
	if err := myUtils.ValidateIdentifier(dbName); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.databases[dbName]; !ok {
		return fmt.Errorf("database %q does not exist in memory store", dbName)
	}
	s.currentDB = dbName
	return nil
}
