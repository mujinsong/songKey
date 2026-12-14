package global

import (
	"github.com/neo4j/neo4j-go-driver/v5/neo4j"
	"gorm.io/gorm"
	"songKey/dao"
)

var (
	InitResult                          = false
	Neo4jDriver neo4j.DriverWithContext = nil
	RdsDb       *gorm.DB                = nil
	KVMap       map[string]interface{}  = nil
	Graph       dao.GraphStore          = nil
	RDS         dao.RDSStore            = nil
)
