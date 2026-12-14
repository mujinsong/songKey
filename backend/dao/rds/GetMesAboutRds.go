package rds

import (
	"context"
	"log"
	"songKey/domain"
	"songKey/global"
)

// GetFieldMes returns column metadata for tableName via parameterized information_schema query.
func GetFieldMes(tableName string) []domain.FieldInfo {
	if global.RDS == nil {
		return nil
	}
	fields, err := global.RDS.GetFields(context.Background(), tableName)
	if err != nil {
		log.Println("GetFieldMes error:", err)
		return nil
	}
	return fields
}

// GetTableMes returns table names in the active RDS database.
func GetTableMes() []string {
	if global.RDS == nil {
		return []string{}
	}
	tables, err := global.RDS.GetTables(context.Background())
	if err != nil {
		log.Println("GetTableMes error:", err)
		return []string{}
	}
	return tables
}
