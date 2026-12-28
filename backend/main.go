package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"songKey/config"
	"songKey/dao/graph"
	"songKey/dao/memory"
	"songKey/dao/rds"
	"songKey/global"
	"songKey/manage"
	"songKey/mcpserver"
	"songKey/resource"
	"strings"
	"syscall"

	"github.com/neo4j/neo4j-go-driver/v5/neo4j"
)

func initStores(cfg *config.Config) (*rds.MySQLStore, error) {
	global.ActiveConfig = cfg
	if err := manage.InitGlobalMap(); err != nil {
		return nil, err
	}

	if cfg.StorageMode == config.StorageModeMemory {
		mem := memory.NewMemoryStore()
		global.Graph = mem
		global.RDS = mem
		global.InitResult = true
		log.Println("songKey initialized in MEMORY demo mode (pre-seeded e-commerce schema)")
		return nil, nil
	}

	if err := graph.ConnectNeo4j(cfg); err != nil {
		return nil, err
	}

	queryTpl := resource.QueryPathCypher
	if cyMap, ok := global.KVMap["cypher"].(map[string]interface{}); ok {
		if content, ok := cyMap["QueryPathContent"].(string); ok && content != "" {
			queryTpl = content
		}
	}
	global.Graph = graph.NewNeo4jStore(global.Neo4jDriver, cfg.Neo4jDatabase, queryTpl)

	mysqlStore, err := rds.ConnectRDS(cfg)
	if err != nil {
		if cfg.RDSOptional {
			log.Printf("WARN: RDS connection unavailable (%v), continuing in graph-only mode because RDS_OPTIONAL=true", err)
			global.RDS = nil
			global.RdsDb = nil
			global.InitResult = true
			return nil, nil
		}
		return nil, err
	}

	global.InitResult = true
	log.Println("songKey initialized in NEO4J + MYSQL mode")
	return mysqlStore, nil
}

func isMCPStdioMode(args []string) bool {
	for _, arg := range args {
		if arg == "--mcp" || arg == "mcp" {
			return true
		}
	}
	return strings.EqualFold(strings.TrimSpace(os.Getenv("SONGKEY_RUN_MODE")), "mcp")
}

func main() {
	mcpMode := isMCPStdioMode(os.Args[1:])
	if mcpMode {
		// Stdio MCP requires stdout strictly reserved for JSON-RPC messages.
		log.SetOutput(os.Stderr)
	}

	cfg := config.Load()
	mysqlStore, err := initStores(cfg)
	if err != nil {
		log.Fatalln("Init Fail:", err)
	}

	if global.Neo4jDriver != nil {
		defer func(driver neo4j.DriverWithContext, ctx context.Context) {
			if err := driver.Close(ctx); err != nil {
				log.Println("Neo4jDriver close err:", err)
			}
		}(global.Neo4jDriver, context.Background())
	}
	if mysqlStore != nil {
		defer func() {
			if err := mysqlStore.Close(); err != nil {
				log.Println("MySQLStore close err:", err)
			}
		}()
	}

	if mcpMode {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		srv := mcpserver.NewServer(global.Graph, global.RDS, cfg.StorageMode)
		srv.RDSOptional = cfg.RDSOptional
		if err := srv.ServeStdio(ctx, os.Stdin, os.Stdout); err != nil {
			log.Fatalln("MCP Stdio Fail:", err)
		}
		return
	}

	StartRouter()
}
