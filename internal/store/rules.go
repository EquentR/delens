package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"gorm.io/gorm"

	"github.com/EquentR/delens/internal/rules"
)

// RuleStore 是规则的持久化仓库。
//
// 规则集被当作一个整体：Save 整体替换、Load 在单一事务快照中读取整套规则与版本，
// 从而不会读到半新半旧的规则集。
type RuleStore struct {
	s *Store
}

// NewRuleStore 返回基于 s 的规则仓库。
func NewRuleStore(s *Store) *RuleStore {
	return &RuleStore{s: s}
}

// ruleRow 是 rules 表的行模型。
type ruleRow struct {
	ID           string `gorm:"column:id"`
	Kind         string `gorm:"column:kind"`
	Pattern      string `gorm:"column:pattern"`
	Enabled      bool   `gorm:"column:enabled"`
	CategoryCode string `gorm:"column:category_code"`
	Priority     int    `gorm:"column:priority"`
}

func (ruleRow) TableName() string { return "rules" }

func (r ruleRow) definition() rules.Definition {
	return rules.Definition{
		ID:           r.ID,
		Kind:         rules.Kind(r.Kind),
		Pattern:      r.Pattern,
		Enabled:      r.Enabled,
		CategoryCode: r.CategoryCode,
		Priority:     r.Priority,
	}
}

// RuleValidationError 表示待保存的规则集未通过校验。Errors 包含全部校验错误。
type RuleValidationError struct {
	Errors []rules.BuildError
}

func (e *RuleValidationError) Error() string {
	msgs := make([]string, 0, len(e.Errors))
	for _, be := range e.Errors {
		msgs = append(msgs, be.Error())
	}
	return fmt.Sprintf("规则未通过校验，已拒绝写入（共 %d 项）：%s", len(e.Errors), strings.Join(msgs, "；"))
}

// Save 先校验 defs，再用它整体替换规则集，并返回新的规则集版本。
// 非法规则使整次保存被拒绝（返回 *RuleValidationError），数据库保持不变。
func (rs *RuleStore) Save(ctx context.Context, defs []rules.Definition) (int64, error) {
	if _, errs := rules.Build(defs); len(errs) > 0 {
		return 0, &RuleValidationError{Errors: errs}
	}
	var version int64
	err := rs.s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var err error
		if version, err = bumpRevision(tx); err != nil {
			return err
		}
		if _, _, err := replaceRules(tx, defs, version, true); err != nil {
			return err
		}
		// 通知与写入在同一事务内，提交后才会投递；载荷只含范围与版本。
		if err := notifyRuleChange(tx, version); err != nil {
			return fmt.Errorf("发出规则变更通知失败：%w", err)
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return version, nil
}

// Load 在同一个只读的可重复读事务中读取规则集版本与全部规则（含已禁用的规则）。
func (rs *RuleStore) Load(ctx context.Context) (int64, []rules.Definition, error) {
	var (
		version int64
		defs    []rules.Definition
	)
	err := rs.s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Raw(`SELECT version FROM rules_revision`).Scan(&version).Error; err != nil {
			return fmt.Errorf("读取规则集版本失败：%w", err)
		}
		var err error
		defs, err = loadRules(tx)
		return err
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return 0, nil, err
	}
	return version, defs, nil
}

// replaceRules 在事务 tx 内按 id 写入 defs（不变的规则不产生写入）。prune 为 true 时先删除不在 defs 中的规则，
// 即整体替换；否则只新增与更新。返回实际变更（新增、修改）与删除的规则数。
func replaceRules(tx *gorm.DB, defs []rules.Definition, version int64, prune bool) (changed, deleted int, err error) {
	if prune {
		// 空集合时 NOT IN 需要特殊处理，直接清空。
		var del *gorm.DB
		if len(defs) == 0 {
			del = tx.Exec(`DELETE FROM rules`)
		} else {
			ids := make([]string, 0, len(defs))
			for _, d := range defs {
				ids = append(ids, d.ID)
			}
			del = tx.Exec(`DELETE FROM rules WHERE id NOT IN ?`, ids)
		}
		if err := del.Error; err != nil {
			return 0, 0, fmt.Errorf("删除已移除的规则失败：%w", err)
		}
		deleted = int(del.RowsAffected)
	}
	for _, d := range defs {
		res := tx.Exec(`
			INSERT INTO rules (id, kind, pattern, enabled, category_code, priority, version)
			VALUES (?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (id) DO UPDATE SET
				kind = EXCLUDED.kind, pattern = EXCLUDED.pattern, enabled = EXCLUDED.enabled,
				category_code = EXCLUDED.category_code, priority = EXCLUDED.priority,
				version = EXCLUDED.version, updated_at = now()
			WHERE (rules.kind, rules.pattern, rules.enabled, rules.category_code, rules.priority)
			      IS DISTINCT FROM (EXCLUDED.kind, EXCLUDED.pattern, EXCLUDED.enabled, EXCLUDED.category_code, EXCLUDED.priority)`,
			d.ID, string(d.Kind), d.Pattern, d.Enabled, d.CategoryCode, d.Priority, version)
		if res.Error != nil {
			return 0, 0, fmt.Errorf("写入规则 %q 失败：%w", d.ID, res.Error)
		}
		changed += int(res.RowsAffected)
	}
	return changed, deleted, nil
}

// bumpRevision 在事务 tx 内递增配置集版本并返回新值。规则、分类、问题档案共用这一个版本；
// 对该行的更新同时充当写者之间的互斥锁，使并发写入串行化。
func bumpRevision(tx *gorm.DB) (int64, error) {
	var version int64
	if err := tx.Raw(
		`UPDATE rules_revision SET version = version + 1, updated_at = now() RETURNING version`,
	).Scan(&version).Error; err != nil {
		return 0, fmt.Errorf("递增配置集版本失败：%w", err)
	}
	return version, nil
}

// ErrRuleNotFound 表示指定 id 的规则不存在。
var ErrRuleNotFound = errors.New("规则不存在")

// ErrRuleCategoryNotFound 表示规则引用的分类不存在（写入时校验，ADR-0008 A.4 缺口的补齐）。
var ErrRuleCategoryNotFound = errors.New("规则引用的分类不存在")

// Upsert 校验并写入单条规则（按 id 新增或更新），返回新的配置集版本。
//
// 校验分两层：规则自身的形状用 rules.Build 对单条规则校验；category_code 非空时必须
// 引用已存在的分类（写入时收紧，加载时不额外拒绝存量悬空引用）。任一校验失败数据库不变。
func (rs *RuleStore) Upsert(ctx context.Context, def rules.Definition) (int64, error) {
	if _, errs := rules.Build([]rules.Definition{def}); len(errs) > 0 {
		return 0, &RuleValidationError{Errors: errs}
	}
	var version int64
	err := rs.s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var err error
		if version, err = bumpRevision(tx); err != nil {
			return err
		}
		if def.CategoryCode != "" {
			var exists bool
			if err := tx.Raw(`SELECT EXISTS (SELECT 1 FROM categories WHERE code = ?)`, def.CategoryCode).Scan(&exists).Error; err != nil {
				return fmt.Errorf("检查分类引用失败：%w", err)
			}
			if !exists {
				return fmt.Errorf("%w：%q", ErrRuleCategoryNotFound, def.CategoryCode)
			}
		}
		if _, _, err := replaceRules(tx, []rules.Definition{def}, version, false); err != nil {
			return err
		}
		if err := notifyRuleChange(tx, version); err != nil {
			return fmt.Errorf("发出规则变更通知失败：%w", err)
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return version, nil
}

// Delete 删除单条规则，返回新的配置集版本；规则不存在返回 ErrRuleNotFound。
func (rs *RuleStore) Delete(ctx context.Context, id string) (int64, error) {
	var version int64
	err := rs.s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var err error
		if version, err = bumpRevision(tx); err != nil {
			return err
		}
		res := tx.Exec(`DELETE FROM rules WHERE id = ?`, id)
		if res.Error != nil {
			return fmt.Errorf("删除规则 %q 失败：%w", id, res.Error)
		}
		if res.RowsAffected == 0 {
			return fmt.Errorf("%w：%q", ErrRuleNotFound, id)
		}
		if err := notifyRuleChange(tx, version); err != nil {
			return fmt.Errorf("发出规则变更通知失败：%w", err)
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return version, nil
}

// loadRules 在事务 tx 内读取全部规则（含已禁用的规则），按 id 升序。
func loadRules(tx *gorm.DB) ([]rules.Definition, error) {
	var rows []ruleRow
	if err := tx.Order("id").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("读取规则失败：%w", err)
	}
	defs := make([]rules.Definition, 0, len(rows))
	for _, r := range rows {
		defs = append(defs, r.definition())
	}
	return defs, nil
}
