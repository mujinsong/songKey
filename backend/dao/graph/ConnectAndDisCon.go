package graph

import (
	"context"
	"fmt"
	"log"
	"songKey/config"
	global2 "songKey/global"
	"time"

	"github.com/neo4j/neo4j-go-driver/v5/neo4j"
)

// ConnectNeo4j initializes global2.Neo4jDriver from cfg and verifies connectivity.
func ConnectNeo4j(cfg *config.Config) error {
	if cfg == nil {
		return fmt.Errorf("neo4j config is nil")
	}
	driver, err := CreateDriver(cfg.Neo4jURI, cfg.Neo4jUsername, cfg.Neo4jPassword)
	if err != nil {
		log.Println("neo4j: init fail:", err)
		return err
	}
	pingCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := driver.VerifyConnectivity(pingCtx); err != nil {
		_ = driver.Close(context.Background())
		log.Println("neo4j: connectivity check fail:", err)
		return err
	}
	global2.Neo4jDriver = driver
	return nil
}

// CreateDriver builds a Neo4j v5 DriverWithContext.
func CreateDriver(uri, username, password string) (neo4j.DriverWithContext, error) {
	return neo4j.NewDriverWithContext(uri, neo4j.BasicAuth(username, password, ""))
}

// CloseDriver closes a Neo4j DriverWithContext.
func CloseDriver(ctx context.Context, driver neo4j.DriverWithContext) error {
	if driver == nil {
		return nil
	}
	return driver.Close(ctx)
}
