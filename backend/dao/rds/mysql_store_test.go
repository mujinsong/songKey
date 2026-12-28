package rds

import (
	"context"
	"songKey/config"
	"songKey/global"
	"testing"
)

func TestMySQLStoreGuardsAndValidation(t *testing.T) {
	ctx := context.Background()

	if _, err := NewMySQLStore(nil); err == nil {
		t.Fatalf("expected error from NewMySQLStore(nil)")
	}
	if _, err := NewMySQLStore(&config.Config{RDSDBName: "bad;db"}); err == nil {
		t.Fatalf("expected error for invalid RDS database name")
	}

	var s MySQLStore
	if s.DB() != nil {
		t.Fatalf("expected nil DB on zero-value MySQLStore")
	}
	if s.CurrentDB() != "" {
		t.Fatalf("expected empty CurrentDB on zero-value MySQLStore")
	}
	if err := s.Close(); err != nil {
		t.Fatalf("expected nil error closing zero-value MySQLStore, got %v", err)
	}
	if err := s.Ping(ctx); err == nil {
		t.Fatalf("expected error pinging nil MySQLStore")
	}
	if _, err := s.GetTables(ctx); err == nil {
		t.Fatalf("expected error calling GetTables on nil MySQLStore")
	}
	if _, err := s.GetFields(ctx, "bad;table"); err == nil {
		t.Fatalf("expected identifier error calling GetFields with invalid table")
	}
	if _, err := s.GetFields(ctx, "users"); err == nil {
		t.Fatalf("expected nil connection error calling GetFields")
	}
	if _, err := s.GetForeignKeys(ctx, []string{"bad;table"}); err == nil {
		t.Fatalf("expected identifier error calling GetForeignKeys with invalid table")
	}
	if _, err := s.GetForeignKeys(ctx, []string{"users"}); err == nil {
		t.Fatalf("expected nil connection error calling GetForeignKeys")
	}
	if err := s.ChangeDB(ctx, "bad;db"); err == nil {
		t.Fatalf("expected identifier error calling ChangeDB with invalid db")
	}
	if err := s.ChangeDB(ctx, "valid_db"); err == nil {
		t.Fatalf("expected nil config error calling ChangeDB on zero-value MySQLStore")
	}
}

func TestRDSPackageHelpersWithNilGlobal(t *testing.T) {
	prev := global.RDS
	global.RDS = nil
	t.Cleanup(func() { global.RDS = prev })

	if _, err := ConnectRDS(nil); err == nil {
		t.Fatalf("expected error from ConnectRDS(nil)")
	}
	if ok, err := ChangeDb("songkey"); ok || err == nil {
		t.Fatalf("expected ChangeDb to fail when global.RDS is nil")
	}
	if tables := GetTableMes(); len(tables) != 0 {
		t.Fatalf("expected empty tables when global.RDS is nil, got %v", tables)
	}
	if fields := GetFieldMes("users"); fields != nil {
		t.Fatalf("expected nil fields when global.RDS is nil, got %v", fields)
	}
}
