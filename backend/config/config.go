package config

import (
	"bufio"
	"fmt"
	"os"
	"strings"
)

const (
	StorageModeNeo4j  = "neo4j"
	StorageModeMemory = "memory"
)

// Config holds application runtime settings loaded from environment variables or .env files.
type Config struct {
	ServerAddr      string
	StorageMode     string
	Neo4jURI        string
	Neo4jUsername   string
	Neo4jPassword   string
	Neo4jDatabase   string
	RDSHost         string
	RDSUsername     string
	RDSPassword     string
	RDSDBName       string
	RDSParams       string
	RDSOptional     bool
	QueryCypherPath string
}

// Load reads configuration from .env (without overriding existing OS env vars) and environment variables.
func Load() *Config {
	loadDotEnv(".env")
	loadDotEnv("../.env")

	mode := strings.ToLower(strings.TrimSpace(getEnv("SONGKEY_STORAGE_MODE", StorageModeNeo4j)))
	if mode != StorageModeMemory {
		mode = StorageModeNeo4j
	}

	return &Config{
		ServerAddr:      getEnv("SONGKEY_ADDR", ":8888"),
		StorageMode:     mode,
		Neo4jURI:        getEnv("NEO4J_URI", "bolt://localhost:7687"),
		Neo4jUsername:   getEnv("NEO4J_USERNAME", "neo4j"),
		Neo4jPassword:   getEnv("NEO4J_PASSWORD", ""),
		Neo4jDatabase:   getEnv("NEO4J_DATABASE", ""),
		RDSHost:         getEnv("RDS_HOST", "127.0.0.1:3306"),
		RDSUsername:     getEnv("RDS_USERNAME", "root"),
		RDSPassword:     getEnv("RDS_PASSWORD", ""),
		RDSDBName:       getEnv("RDS_DB_NAME", "songkey"),
		RDSParams:       getEnv("RDS_PARAMS", "charset=utf8mb4&parseTime=True&loc=Local"),
		RDSOptional:     parseBoolEnv("RDS_OPTIONAL"),
		QueryCypherPath: strings.TrimSpace(os.Getenv("SONGKEY_QUERY_CYPHER_PATH")),
	}
}

func parseBoolEnv(key string) bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv(key)))
	return v == "true" || v == "1" || v == "yes"
}

// BuildRDSDSN builds a MySQL DSN string for the specified database name (or Config.RDSDBName if empty).
func (c *Config) BuildRDSDSN(dbName string) string {
	targetDB := strings.TrimSpace(dbName)
	if targetDB == "" {
		targetDB = c.RDSDBName
	}
	params := strings.TrimPrefix(strings.TrimSpace(c.RDSParams), "?")
	if params != "" {
		params = "?" + params
	}
	return fmt.Sprintf("%s:%s@tcp(%s)/%s%s", c.RDSUsername, c.RDSPassword, c.RDSHost, targetDB, params)
}

func getEnv(key, fallback string) string {
	if val, ok := os.LookupEnv(key); ok {
		return val
	}
	return fallback
}

func loadDotEnv(path string) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "export ") {
			line = strings.TrimSpace(strings.TrimPrefix(line, "export "))
		}
		idx := strings.IndexByte(line, '=')
		if idx <= 0 {
			continue
		}
		key := strings.TrimSpace(line[:idx])
		val := parseDotEnvValue(line[idx+1:])
		if _, exists := os.LookupEnv(key); !exists {
			_ = os.Setenv(key, val)
		}
	}
}

func parseDotEnvValue(raw string) string {
	val := strings.TrimSpace(raw)
	if len(val) > 0 && (val[0] == '"' || val[0] == '\'') {
		quote := val[0]
		var b strings.Builder
		for i := 1; i < len(val); i++ {
			ch := val[i]
			if quote == '"' && ch == '\\' && i+1 < len(val) {
				next := val[i+1]
				if next == '"' || next == '\\' {
					b.WriteByte(next)
					i++
					continue
				}
			}
			if ch == quote {
				return b.String()
			}
			b.WriteByte(ch)
		}
		return b.String()
	}
	for i := 0; i < len(val); i++ {
		if val[i] == '#' && (i == 0 || val[i-1] == ' ' || val[i-1] == '\t') {
			val = strings.TrimSpace(val[:i])
			break
		}
	}
	return val
}
