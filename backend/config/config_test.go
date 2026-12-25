package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadDefaultsAndEnvOverrides(t *testing.T) {
	tmp := t.TempDir()
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	if err := os.Chdir(tmp); err != nil {
		t.Fatalf("chdir: %v", err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })

	// Clean relevant env vars for deterministic defaults
	for _, k := range []string{
		"SONGKEY_ADDR", "SONGKEY_STORAGE_MODE", "NEO4J_URI", "NEO4J_USERNAME",
		"NEO4J_PASSWORD", "NEO4J_DATABASE", "RDS_HOST", "RDS_USERNAME",
		"RDS_PASSWORD", "RDS_DB_NAME", "RDS_PARAMS", "RDS_OPTIONAL",
	} {
		t.Setenv(k, "")
		_ = os.Unsetenv(k)
	}

	cfg := Load()
	if cfg.ServerAddr != ":8888" || cfg.StorageMode != StorageModeNeo4j || cfg.RDSOptional {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}

	t.Setenv("SONGKEY_ADDR", ":19000")
	t.Setenv("SONGKEY_STORAGE_MODE", "MEMORY")
	t.Setenv("RDS_OPTIONAL", "true")
	t.Setenv("RDS_DB_NAME", "custom_db")

	cfg2 := Load()
	if cfg2.ServerAddr != ":19000" || cfg2.StorageMode != StorageModeMemory || !cfg2.RDSOptional {
		t.Fatalf("unexpected overrides: %+v", cfg2)
	}
	dsn := cfg2.BuildRDSDSN("")
	if !strings.Contains(dsn, "/custom_db?") {
		t.Fatalf("expected custom_db in DSN, got %q", dsn)
	}
	dsn2 := cfg2.BuildRDSDSN("other_db")
	if !strings.Contains(dsn2, "/other_db?") {
		t.Fatalf("expected other_db in DSN, got %q", dsn2)
	}
}

func TestLoadDotEnvDoesNotOverrideExistingEnv(t *testing.T) {
	tmp := t.TempDir()
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	if err := os.Chdir(tmp); err != nil {
		t.Fatalf("chdir: %v", err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })

	envContent := "SONGKEY_ADDR=:9999\nexport RDS_DB_NAME=\"dotenv_db\"\nRDS_OPTIONAL=1\n"
	if err := os.WriteFile(filepath.Join(tmp, ".env"), []byte(envContent), 0o600); err != nil {
		t.Fatalf("write .env: %v", err)
	}

	// Ensure SONGKEY_ADDR is already set in process env, while RDS_DB_NAME and RDS_OPTIONAL come from .env
	t.Setenv("SONGKEY_ADDR", ":7777")
	t.Setenv("RDS_DB_NAME", "")
	_ = os.Unsetenv("RDS_DB_NAME")
	t.Setenv("RDS_OPTIONAL", "")
	_ = os.Unsetenv("RDS_OPTIONAL")
	t.Cleanup(func() {
		_ = os.Unsetenv("RDS_DB_NAME")
		_ = os.Unsetenv("RDS_OPTIONAL")
	})

	cfg := Load()
	if cfg.ServerAddr != ":7777" {
		t.Fatalf("expected existing env SONGKEY_ADDR=:7777 to win over .env, got %q", cfg.ServerAddr)
	}
	if cfg.RDSDBName != "dotenv_db" || !cfg.RDSOptional {
		t.Fatalf("expected .env values applied when unset, got db=%q optional=%v", cfg.RDSDBName, cfg.RDSOptional)
	}
}

func TestLoadDotEnvStripsInlineCommentsAndPreservesHashPasswords(t *testing.T) {
	tmp := t.TempDir()
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	if err := os.Chdir(tmp); err != nil {
		t.Fatalf("chdir: %v", err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })

	envContent := strings.Join([]string{
		`SONGKEY_STORAGE_MODE=memory # inline comment`,
		`RDS_PASSWORD=pass#123 # trailing comment`,
		`NEO4J_PASSWORD="quoted#val\"x" # comment`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(tmp, ".env"), []byte(envContent), 0o600); err != nil {
		t.Fatalf("write .env: %v", err)
	}

	for _, k := range []string{"SONGKEY_STORAGE_MODE", "RDS_PASSWORD", "NEO4J_PASSWORD"} {
		t.Setenv(k, "")
		_ = os.Unsetenv(k)
		t.Cleanup(func() { _ = os.Unsetenv(k) })
	}

	cfg := Load()
	if cfg.StorageMode != StorageModeMemory {
		t.Fatalf("expected memory mode after stripping inline comment, got %q", cfg.StorageMode)
	}
	if cfg.RDSPassword != "pass#123" {
		t.Fatalf("expected unquoted pass#123 preserved, got %q", cfg.RDSPassword)
	}
	if cfg.Neo4jPassword != `quoted#val"x` {
		t.Fatalf("expected escaped quoted password preserved, got %q", cfg.Neo4jPassword)
	}
}
