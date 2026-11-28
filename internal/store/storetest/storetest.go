// Package storetest 为集成测试提供临时 PostgreSQL 数据库。
//
// 使用环境变量 DELENS_TEST_DATABASE_URL 指向的服务器，每个测试创建独立的临时库并在结束时删除。
// 变量缺失时：在 CI 环境（CI 变量非空）中测试失败，本地则跳过。
package storetest

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"net/url"
	"os"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib" // 注册 "pgx" 驱动，用于创建/删除临时库

	"github.com/EquentR/delens/internal/store"
)

// EnvURL 是指向测试 PostgreSQL 服务器的环境变量名。
const EnvURL = "DELENS_TEST_DATABASE_URL"

// MaxConns 是测试 Store 的连接池上限。
const MaxConns = 4

// NewDatabaseURL 创建一个空的临时数据库并返回其连接串，测试结束时删除该库。
// 供需要自行连接数据库的测试（例如经环境变量运行 CLI 子命令）使用。
func NewDatabaseURL(t *testing.T) string {
	t.Helper()
	dsn := os.Getenv(EnvURL)
	if dsn == "" {
		if os.Getenv("CI") != "" {
			t.Fatalf("CI 环境缺少 %s，集成测试不得静默跳过", EnvURL)
		}
		t.Skipf("未设置 %s，跳过集成测试", EnvURL)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	admin, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("连接测试数据库服务器失败：%v", err)
	}
	defer admin.Close()

	name := "delens_it_" + randHex(6)
	if _, err := admin.ExecContext(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatalf("创建临时数据库失败：%v", err)
	}
	t.Cleanup(func() {
		dropCtx, dropCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer dropCancel()
		cleaner, err := sql.Open("pgx", dsn)
		if err != nil {
			return
		}
		defer cleaner.Close()
		_, _ = cleaner.ExecContext(dropCtx, "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)")
	})

	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("解析 %s 失败：%v", EnvURL, err)
	}
	u.Path = "/" + name
	return u.String()
}

// NewStore 创建一个空的临时数据库并返回其 Store。
func NewStore(t *testing.T) *store.Store {
	t.Helper()
	dsn := NewDatabaseURL(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	s, err := store.Open(ctx, store.Config{DatabaseURL: dsn, MaxConns: MaxConns})
	if err != nil {
		t.Fatalf("打开临时数据库失败：%v", err)
	}
	// 清理按后进先出执行：先关闭连接池，再由 NewDatabaseURL 注册的清理删除数据库。
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// NewMigratedStore 创建临时数据库并执行全部迁移。
func NewMigratedStore(t *testing.T) *store.Store {
	t.Helper()
	s := NewStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := store.MigrateUp(ctx, s); err != nil {
		t.Fatalf("执行迁移失败：%v", err)
	}
	return s
}

func randHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}
