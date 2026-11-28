package store

import (
	"context"
	"database/sql"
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
		if err := tx.Raw(
			`UPDATE rules_revision SET version = version + 1, updated_at = now() RETURNING version`,
		).Scan(&version).Error; err != nil {
			return fmt.Errorf("递增规则集版本失败：%w", err)
		}

		// 删除不在新集合中的规则。空集合时 NOT IN 需要特殊处理，直接清空。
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
			return fmt.Errorf("删除已移除的规则失败：%w", err)
		}
		for _, d := range defs {
			if err := tx.Exec(`
				INSERT INTO rules (id, kind, pattern, enabled, category_code, priority, version)
				VALUES (?, ?, ?, ?, ?, ?, ?)
				ON CONFLICT (id) DO UPDATE SET
					kind = EXCLUDED.kind, pattern = EXCLUDED.pattern, enabled = EXCLUDED.enabled,
					category_code = EXCLUDED.category_code, priority = EXCLUDED.priority,
					version = EXCLUDED.version, updated_at = now()
				WHERE (rules.kind, rules.pattern, rules.enabled, rules.category_code, rules.priority)
				      IS DISTINCT FROM (EXCLUDED.kind, EXCLUDED.pattern, EXCLUDED.enabled, EXCLUDED.category_code, EXCLUDED.priority)`,
				d.ID, string(d.Kind), d.Pattern, d.Enabled, d.CategoryCode, d.Priority, version,
			).Error; err != nil {
				return fmt.Errorf("写入规则 %q 失败：%w", d.ID, err)
			}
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
		var rows []ruleRow
		if err := tx.Order("id").Find(&rows).Error; err != nil {
			return fmt.Errorf("读取规则失败：%w", err)
		}
		defs = make([]rules.Definition, 0, len(rows))
		for _, r := range rows {
			defs = append(defs, r.definition())
		}
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return 0, nil, err
	}
	return version, defs, nil
}
