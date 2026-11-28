package store

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"

	"github.com/pressly/goose/v3"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// MigrationStatus 描述一次迁移的应用状态。
type MigrationStatus struct {
	Version int64
	Name    string
	Applied bool
}

func provider(s *Store) (*goose.Provider, error) {
	sub, err := fs.Sub(migrationsFS, "migrations")
	if err != nil {
		return nil, err
	}
	p, err := goose.NewProvider(goose.DialectPostgres, s.SQLDB(), sub)
	if err != nil {
		return nil, fmt.Errorf("初始化迁移器失败：%w", err)
	}
	return p, nil
}

// MigrateUp 把数据库升级到最新版本；已是最新时无操作。
func MigrateUp(ctx context.Context, s *Store) error {
	p, err := provider(s)
	if err != nil {
		return err
	}
	if _, err := p.Up(ctx); err != nil {
		return fmt.Errorf("执行迁移失败：%w", err)
	}
	return nil
}

// MigrateDown 回滚最近一次迁移；没有可回滚的迁移时无操作。
func MigrateDown(ctx context.Context, s *Store) error {
	p, err := provider(s)
	if err != nil {
		return err
	}
	if _, err := p.Down(ctx); err != nil && !errors.Is(err, goose.ErrNoNextVersion) {
		return fmt.Errorf("回滚迁移失败：%w", err)
	}
	return nil
}

// MigrateDownAll 回滚全部迁移，使数据库回到空库状态（仅用于测试与受控恢复）。
func MigrateDownAll(ctx context.Context, s *Store) error {
	p, err := provider(s)
	if err != nil {
		return err
	}
	if _, err := p.DownTo(ctx, 0); err != nil {
		return fmt.Errorf("回滚全部迁移失败：%w", err)
	}
	return nil
}

// MigrateStatus 返回每个迁移文件的应用状态，按版本升序。
func MigrateStatus(ctx context.Context, s *Store) ([]MigrationStatus, error) {
	p, err := provider(s)
	if err != nil {
		return nil, err
	}
	list, err := p.Status(ctx)
	if err != nil {
		return nil, fmt.Errorf("查询迁移状态失败：%w", err)
	}
	out := make([]MigrationStatus, 0, len(list))
	for _, m := range list {
		out = append(out, MigrationStatus{
			Version: m.Source.Version,
			Name:    m.Source.Path,
			Applied: m.State == goose.StateApplied,
		})
	}
	return out, nil
}
