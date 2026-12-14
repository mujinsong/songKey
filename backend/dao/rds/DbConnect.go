package rds

import (
	"context"
	"fmt"
	"log"
	"songKey/config"
	"songKey/global"
)

// ConnectRDS initializes global.RDS and global.RdsDb from cfg.
func ConnectRDS(cfg *config.Config) (*MySQLStore, error) {
	if cfg == nil {
		return nil, fmt.Errorf("rds config is nil")
	}
	store, err := NewMySQLStore(cfg)
	if err != nil {
		log.Println("RDS Init Fail:", err)
		return nil, err
	}
	global.RdsDb = store.DB()
	global.RDS = store
	return store, nil
}

// ChangeDb switches the active RDS database safely.
func ChangeDb(dbName string) (bool, error) {
	if global.RDS == nil {
		return false, fmt.Errorf("rds store is not initialized")
	}
	if err := global.RDS.ChangeDB(context.Background(), dbName); err != nil {
		log.Println("Change DB Fail:", err)
		return false, err
	}
	return true, nil
}
