package rds

import (
	"context"
	"fmt"
	"log"
	"os"
	"songKey/config"
	"songKey/domain"
	"songKey/global"
	"songKey/myUtils"
	"sync"
	"time"

	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

// MySQLStore implements dao.RDSStore backed by MySQL via GORM with thread-safe database switching.
type MySQLStore struct {
	mu     sync.RWMutex
	cfg    *config.Config
	db     *gorm.DB
	dbName string
}

// NewMySQLStore connects to MySQL using cfg, verifies connectivity, and returns a MySQLStore.
func NewMySQLStore(cfg *config.Config) (*MySQLStore, error) {
	if cfg == nil {
		return nil, fmt.Errorf("rds config is nil")
	}
	if cfg.RDSDBName != "" {
		if err := myUtils.ValidateIdentifier(cfg.RDSDBName); err != nil {
			return nil, fmt.Errorf("invalid RDS database name: %w", err)
		}
	}
	cfgCopy := *cfg
	db, err := openAndPing(cfgCopy.BuildRDSDSN(cfgCopy.RDSDBName))
	if err != nil {
		return nil, err
	}
	return &MySQLStore{
		cfg:    &cfgCopy,
		db:     db,
		dbName: cfgCopy.RDSDBName,
	}, nil
}

func openAndPing(dsn string) (*gorm.DB, error) {
	stderrLogger := gormlogger.New(
		log.New(os.Stderr, "\r\n", log.LstdFlags),
		gormlogger.Config{
			SlowThreshold:             time.Second,
			LogLevel:                  gormlogger.Warn,
			IgnoreRecordNotFoundError: true,
			Colorful:                  false,
		},
	)
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{Logger: stderrLogger})
	if err != nil {
		return nil, err
	}
	sqlDB, err := db.DB()
	if err != nil {
		return nil, err
	}
	sqlDB.SetMaxOpenConns(25)
	sqlDB.SetMaxIdleConns(10)
	sqlDB.SetConnMaxLifetime(5 * time.Minute)
	sqlDB.SetConnMaxIdleTime(2 * time.Minute)
	pingCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := sqlDB.PingContext(pingCtx); err != nil {
		_ = sqlDB.Close()
		return nil, err
	}
	return db, nil
}

// Close releases the underlying MySQL connection pool.
func (s *MySQLStore) Close() error {
	s.mu.Lock()
	db := s.db
	s.db = nil
	s.mu.Unlock()
	if db == nil {
		return nil
	}
	sqlDB, err := db.DB()
	if err != nil || sqlDB == nil {
		return err
	}
	return sqlDB.Close()
}

// DB returns the active *gorm.DB handle safely.
func (s *MySQLStore) DB() *gorm.DB {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.db
}

func (s *MySQLStore) CurrentDB() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.dbName
}

func (s *MySQLStore) Ping(ctx context.Context) error {
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	if db == nil {
		return fmt.Errorf("rds connection is nil")
	}
	sqlDB, err := db.DB()
	if err != nil {
		return err
	}
	return sqlDB.PingContext(ctx)
}

func (s *MySQLStore) GetTables(ctx context.Context) ([]string, error) {
	s.mu.RLock()
	db := s.db
	dbName := s.dbName
	s.mu.RUnlock()
	if db == nil {
		return nil, fmt.Errorf("rds connection is nil")
	}

	var tables []string
	err := db.WithContext(ctx).Raw(
		`SELECT TABLE_NAME FROM information_schema.TABLES WHERE TABLE_SCHEMA = ? AND TABLE_TYPE = 'BASE TABLE' ORDER BY TABLE_NAME`,
		dbName,
	).Scan(&tables).Error
	if err != nil {
		return nil, err
	}
	return tables, nil
}

func (s *MySQLStore) GetFields(ctx context.Context, tableName string) ([]domain.FieldInfo, error) {
	if err := myUtils.ValidateIdentifier(tableName); err != nil {
		return nil, err
	}
	s.mu.RLock()
	db := s.db
	dbName := s.dbName
	s.mu.RUnlock()
	if db == nil {
		return nil, fmt.Errorf("rds connection is nil")
	}

	var fields []domain.FieldInfo
	err := db.WithContext(ctx).Raw(
		`SELECT
			COLUMN_NAME AS Field,
			COLUMN_TYPE AS Type,
			IS_NULLABLE AS `+"`Null`"+`,
			COLUMN_KEY AS `+"`Key`"+`,
			COALESCE(CAST(COLUMN_DEFAULT AS CHAR), '') AS `+"`Default`"+`,
			EXTRA AS Extra,
			COLUMN_COMMENT AS Comment
		FROM information_schema.COLUMNS
		WHERE TABLE_SCHEMA = ? AND TABLE_NAME = ?
		ORDER BY ORDINAL_POSITION`,
		dbName, tableName,
	).Scan(&fields).Error
	if err != nil {
		return nil, err
	}
	return fields, nil
}

func (s *MySQLStore) GetForeignKeys(ctx context.Context, tables []string) ([]domain.ForeignKeyInfo, error) {
	for _, t := range tables {
		if err := myUtils.ValidateIdentifier(t); err != nil {
			return nil, err
		}
	}
	s.mu.RLock()
	db := s.db
	dbName := s.dbName
	s.mu.RUnlock()
	if db == nil {
		return nil, fmt.Errorf("rds connection is nil")
	}

	var fks []domain.ForeignKeyInfo
	query := `SELECT
		TABLE_NAME AS table_name,
		COLUMN_NAME AS column_name,
		REFERENCED_TABLE_NAME AS referenced_table_name,
		REFERENCED_COLUMN_NAME AS referenced_column_name,
		CONSTRAINT_NAME AS constraint_name
	FROM information_schema.KEY_COLUMN_USAGE
	WHERE TABLE_SCHEMA = ? AND REFERENCED_TABLE_NAME IS NOT NULL
	  AND (REFERENCED_TABLE_SCHEMA IS NULL OR REFERENCED_TABLE_SCHEMA = TABLE_SCHEMA)`

	var err error
	if len(tables) > 0 {
		query += ` AND (TABLE_NAME IN ? OR REFERENCED_TABLE_NAME IN ?) ORDER BY TABLE_NAME, CONSTRAINT_NAME, ORDINAL_POSITION`
		err = db.WithContext(ctx).Raw(query, dbName, tables, tables).Scan(&fks).Error
	} else {
		query += ` ORDER BY TABLE_NAME, CONSTRAINT_NAME, ORDINAL_POSITION`
		err = db.WithContext(ctx).Raw(query, dbName).Scan(&fks).Error
	}
	if err != nil {
		return nil, err
	}
	return fks, nil
}

func (s *MySQLStore) ChangeDB(ctx context.Context, dbName string) error {
	if err := myUtils.ValidateIdentifier(dbName); err != nil {
		return fmt.Errorf("invalid database name: %w", err)
	}

	s.mu.RLock()
	var cfgCopy config.Config
	hasCfg := s.cfg != nil
	if hasCfg {
		cfgCopy = *s.cfg
	}
	s.mu.RUnlock()
	if !hasCfg {
		return fmt.Errorf("rds config is nil")
	}

	newDSN := cfgCopy.BuildRDSDSN(dbName)
	newDB, err := openAndPing(newDSN)
	if err != nil {
		return err
	}
	if sqlDB, err := newDB.DB(); err == nil {
		if pingErr := sqlDB.PingContext(ctx); pingErr != nil {
			_ = sqlDB.Close()
			return pingErr
		}
	}

	s.mu.Lock()
	oldDB := s.db
	s.db = newDB
	s.dbName = dbName
	cfgCopy.RDSDBName = dbName
	s.cfg = &cfgCopy
	global.RdsDb = newDB
	s.mu.Unlock()

	if oldDB != nil {
		if oldSQLDB, err := oldDB.DB(); err == nil && oldSQLDB != nil {
			_ = oldSQLDB.Close()
		}
	}
	return nil
}
