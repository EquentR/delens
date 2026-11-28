// Package store 提供 PostgreSQL 连接、goose 迁移与审计表结构检查。
//
// 连接分工（ADR-0006）：GORM 连接池负责配置、审计事件、OIDC 配置的 CRUD；
// LISTEN/NOTIFY 使用独立的 pgx 连接（由后续任务建立），不占用 GORM 池。
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Config 是数据库连接配置。
type Config struct {
	// DatabaseURL 是 PostgreSQL 连接串。其中的密码不得出现在日志或错误中。
	DatabaseURL string
	// MaxConns 是 GORM 连接池的最大连接数。
	MaxConns int
}

// Store 持有数据库连接。
type Store struct {
	// DB 是 GORM 句柄。
	DB *gorm.DB

	// dsn 用于建立 LISTEN 专用的独立 pgx 连接，不得出现在日志或错误中。
	dsn string
}

// Open 建立连接并探活。失败时返回的错误已移除连接串中的密码。
func Open(ctx context.Context, cfg Config) (*Store, error) {
	if cfg.DatabaseURL == "" {
		return nil, errors.New("未配置数据库连接串")
	}
	if cfg.MaxConns <= 0 {
		return nil, errors.New("数据库最大连接数必须为正数")
	}

	db, err := gorm.Open(postgres.Open(cfg.DatabaseURL), &gorm.Config{
		// SQL 日志可能包含参数，默认关闭。
		Logger:               logger.Default.LogMode(logger.Silent),
		PrepareStmt:          false,
		DisableAutomaticPing: true,
	})
	if err != nil {
		return nil, fmt.Errorf("连接数据库失败：%s", redact(err.Error(), cfg.DatabaseURL))
	}
	sqlDB, err := db.DB()
	if err != nil {
		return nil, fmt.Errorf("获取数据库句柄失败：%s", redact(err.Error(), cfg.DatabaseURL))
	}
	sqlDB.SetMaxOpenConns(cfg.MaxConns)
	sqlDB.SetMaxIdleConns(cfg.MaxConns)

	s := &Store{DB: db, dsn: cfg.DatabaseURL}
	if err := s.Ping(ctx); err != nil {
		_ = sqlDB.Close()
		return nil, fmt.Errorf("连接数据库失败：%s", redact(err.Error(), cfg.DatabaseURL))
	}
	return s, nil
}

// SQLDB 返回底层的 *sql.DB。
func (s *Store) SQLDB() *sql.DB {
	db, err := s.DB.DB()
	if err != nil {
		// gorm.Open 成功后底层句柄一定存在。
		panic("store: 无法获取底层 sql.DB: " + err.Error())
	}
	return db
}

// Ping 检查数据库连通性，可用作就绪检查。
func (s *Store) Ping(ctx context.Context) error {
	return s.SQLDB().PingContext(ctx)
}

// Close 关闭连接池。
func (s *Store) Close() error {
	return s.SQLDB().Close()
}

// redact 从消息中移除连接串里的密码。
func redact(msg, dsn string) string {
	u, err := url.Parse(dsn)
	if err != nil || u.User == nil {
		return msg
	}
	if pw, ok := u.User.Password(); ok && pw != "" {
		msg = strings.ReplaceAll(msg, pw, "***")
		msg = strings.ReplaceAll(msg, url.QueryEscape(pw), "***")
	}
	return msg
}
