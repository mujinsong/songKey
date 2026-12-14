package domain

// FieldInfo describes a column in a relational database table.
type FieldInfo struct {
	Field   string `json:"Field"`
	Type    string `json:"Type"`
	Null    string `json:"Null"`
	Key     string `json:"Key"`
	Default string `json:"Default"`
	Extra   string `json:"Extra"`
	Comment string `json:"Comment,omitempty"`
}

// ForeignKeyInfo describes a declared foreign-key constraint in MySQL.
type ForeignKeyInfo struct {
	TableName            string `json:"table_name"`
	ColumnName           string `json:"column_name"`
	ReferencedTableName  string `json:"referenced_table_name"`
	ReferencedColumnName string `json:"referenced_column_name"`
	ConstraintName       string `json:"constraint_name"`
}
