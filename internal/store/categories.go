package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"gorm.io/gorm"

	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/risk"
)

// ErrCategoryNotFound 表示指定 code 的分类不存在。
var ErrCategoryNotFound = errors.New("分类不存在")

// ErrCategoryExists 表示创建分类时 code 已被占用。
var ErrCategoryExists = errors.New("分类 code 已存在")

// CategoryValidationError 表示待写入的分类未通过校验。Report 列出该分类的全部问题。
type CategoryValidationError struct {
	Report risk.Report
}

func (e *CategoryValidationError) Error() string {
	return "分类未通过校验，已拒绝写入：" + strings.Join(exclusionLines("分类", e.Report), "；")
}

// CategoryStore 是自定义分类的持久化仓库。每次写入都在同一事务内校验、递增配置集版本并发出变更通知。
type CategoryStore struct {
	s *Store
}

// NewCategoryStore 返回基于 s 的分类仓库。
func NewCategoryStore(s *Store) *CategoryStore {
	return &CategoryStore{s: s}
}

// categoryRow 是 categories 表的行模型。jsonb 列以原始字节读取，再按 risk 的 JSON 形状解析。
type categoryRow struct {
	Code         string `gorm:"column:code"`
	Name         string `gorm:"column:name"`
	Criteria     string `gorm:"column:criteria"`
	Enabled      bool   `gorm:"column:enabled"`
	Inject       bool   `gorm:"column:inject"`
	AlwaysInject bool   `gorm:"column:always_inject"`
	Priority     int    `gorm:"column:priority"`
	Degrade      string `gorm:"column:degrade"`
	Kind         string `gorm:"column:kind"`
	Question     []byte `gorm:"column:question"`
	Overrides    []byte `gorm:"column:overrides"`
	Backfill     []byte `gorm:"column:backfill"`
}

func (categoryRow) TableName() string { return "categories" }

// category 把行解析为 risk.Category。jsonb 形状不符时返回错误；内容是否合法由 risk 校验判断。
func (r categoryRow) category() (risk.Category, error) {
	c := risk.Category{
		Code: r.Code, Name: r.Name, Criteria: r.Criteria, Enabled: r.Enabled, Inject: r.Inject, AlwaysInject: r.AlwaysInject, Priority: r.Priority,
		Degrade: risk.DegradePolicy(r.Degrade), Kind: domain.QuestionKind(r.Kind),
	}
	if err := json.Unmarshal(r.Question, &c.Question); err != nil {
		return risk.Category{}, fmt.Errorf("question 列无法解析：%w", err)
	}
	if err := json.Unmarshal(r.Overrides, &c.Overrides); err != nil {
		return risk.Category{}, fmt.Errorf("overrides 列无法解析：%w", err)
	}
	if len(c.Overrides) == 0 {
		c.Overrides = nil
	}
	if err := json.Unmarshal(r.Backfill, &c.Backfill); err != nil {
		return risk.Category{}, fmt.Errorf("backfill 列无法解析：%w", err)
	}
	return c, nil
}

// categoryArgs 把分类编码为写入语句的参数（jsonb 列以文本传入并在 SQL 中转换）。
type categoryArgs struct {
	question, overrides, backfill string
}

func encodeCategory(c risk.Category) (categoryArgs, error) {
	q, err := json.Marshal(c.Question)
	if err != nil {
		return categoryArgs{}, fmt.Errorf("编码分类 %q 的问题定义失败：%w", c.Code, err)
	}
	overrides := c.Overrides
	if len(overrides) == 0 {
		overrides = map[domain.Protocol]risk.Override{}
	}
	o, err := json.Marshal(overrides)
	if err != nil {
		return categoryArgs{}, fmt.Errorf("编码分类 %q 的协议覆盖失败：%w", c.Code, err)
	}
	b, err := json.Marshal(c.Backfill) // nil 编码为 JSON null
	if err != nil {
		return categoryArgs{}, fmt.Errorf("编码分类 %q 的回填映射失败：%w", c.Code, err)
	}
	return categoryArgs{string(q), string(o), string(b)}, nil
}

// validateOneCategory 校验单个分类；合法返回 nil。
func validateOneCategory(c risk.Category) *CategoryValidationError {
	if _, report := risk.BuildIndex([]risk.Category{c}); !report.OK() {
		return &CategoryValidationError{Report: report}
	}
	return nil
}

// Create 校验并新增一个分类，返回新的配置集版本。非法分类返回 *CategoryValidationError，
// code 已存在返回 ErrCategoryExists；两种情况下数据库都保持不变。
func (cs *CategoryStore) Create(ctx context.Context, c risk.Category) (int64, error) {
	if verr := validateOneCategory(c); verr != nil {
		return 0, verr
	}
	args, err := encodeCategory(c)
	if err != nil {
		return 0, err
	}
	return cs.write(ctx, func(tx *gorm.DB, version int64) error {
		res := tx.Exec(`
			INSERT INTO categories (code, name, criteria, enabled, inject, always_inject, priority, degrade, kind, question, overrides, backfill, version)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?::jsonb, ?::jsonb, ?::jsonb, ?)
			ON CONFLICT (code) DO NOTHING`,
			c.Code, c.Name, c.Criteria, c.Enabled, c.Inject, c.AlwaysInject, c.Priority, string(c.Degrade), string(c.Kind),
			args.question, args.overrides, args.backfill, version)
		if res.Error != nil {
			return fmt.Errorf("写入分类 %q 失败：%w", c.Code, res.Error)
		}
		if res.RowsAffected == 0 {
			return fmt.Errorf("%w：%q", ErrCategoryExists, c.Code)
		}
		return nil
	})
}

// Update 校验并更新一个已存在的分类（按 code），返回新的配置集版本。
// 非法分类返回 *CategoryValidationError，分类不存在返回 ErrCategoryNotFound。
func (cs *CategoryStore) Update(ctx context.Context, c risk.Category) (int64, error) {
	if verr := validateOneCategory(c); verr != nil {
		return 0, verr
	}
	args, err := encodeCategory(c)
	if err != nil {
		return 0, err
	}
	return cs.write(ctx, func(tx *gorm.DB, version int64) error {
		res := tx.Exec(`
			UPDATE categories SET name = ?, criteria = ?, enabled = ?, inject = ?, always_inject = ?, priority = ?, degrade = ?, kind = ?,
				question = ?::jsonb, overrides = ?::jsonb, backfill = ?::jsonb, version = ?, updated_at = now()
			WHERE code = ?`,
			c.Name, c.Criteria, c.Enabled, c.Inject, c.AlwaysInject, c.Priority, string(c.Degrade), string(c.Kind),
			args.question, args.overrides, args.backfill, version, c.Code)
		if res.Error != nil {
			return fmt.Errorf("更新分类 %q 失败：%w", c.Code, res.Error)
		}
		if res.RowsAffected == 0 {
			return fmt.Errorf("%w：%q", ErrCategoryNotFound, c.Code)
		}
		return nil
	})
}

// ErrCategoryReferenced 表示分类仍被规则引用，拒绝删除（避免静默失联）。
// References 列出引用该分类的规则 id。
type ErrCategoryReferenced struct {
	Code       string
	References []string
}

func (e *ErrCategoryReferenced) Error() string {
	return fmt.Sprintf("分类 %q 仍被 %d 条规则引用，无法删除：%s", e.Code, len(e.References), strings.Join(e.References, "、"))
}

// Delete 删除一个分类，返回新的配置集版本；分类不存在返回 ErrCategoryNotFound。
// 仍有规则引用其 code 时拒绝删除并返回 *ErrCategoryReferenced（含引用规则列表），数据库不变。
func (cs *CategoryStore) Delete(ctx context.Context, code string) (int64, error) {
	return cs.write(ctx, func(tx *gorm.DB, _ int64) error {
		var refs []string
		if err := tx.Raw(`SELECT id FROM rules WHERE category_code = ? ORDER BY id`, code).Scan(&refs).Error; err != nil {
			return fmt.Errorf("检查分类引用失败：%w", err)
		}
		if len(refs) > 0 {
			return &ErrCategoryReferenced{Code: code, References: refs}
		}
		res := tx.Exec(`DELETE FROM categories WHERE code = ?`, code)
		if res.Error != nil {
			return fmt.Errorf("删除分类 %q 失败：%w", code, res.Error)
		}
		if res.RowsAffected == 0 {
			return fmt.Errorf("%w：%q", ErrCategoryNotFound, code)
		}
		return nil
	})
}

// write 在一个事务内递增配置集版本、执行 fn 并发出分类变更通知；任何一步失败都整体回滚（含版本与通知）。
func (cs *CategoryStore) write(ctx context.Context, fn func(tx *gorm.DB, version int64) error) (int64, error) {
	var version int64
	err := cs.s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var err error
		if version, err = bumpRevision(tx); err != nil {
			return err
		}
		if err := fn(tx, version); err != nil {
			return err
		}
		if err := notifyChange(tx, categoryChangeScope, version); err != nil {
			return fmt.Errorf("发出分类变更通知失败：%w", err)
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return version, nil
}

// Get 按 code 读取一个分类；不存在返回 ErrCategoryNotFound。
// 读出的分类是库中原样的内容，不保证通过当前的校验。
func (cs *CategoryStore) Get(ctx context.Context, code string) (risk.Category, error) {
	var rows []categoryRow
	if err := cs.s.DB.WithContext(ctx).Where("code = ?", code).Find(&rows).Error; err != nil {
		return risk.Category{}, fmt.Errorf("读取分类 %q 失败：%w", code, err)
	}
	if len(rows) == 0 {
		return risk.Category{}, fmt.Errorf("%w：%q", ErrCategoryNotFound, code)
	}
	c, err := rows[0].category()
	if err != nil {
		return risk.Category{}, fmt.Errorf("分类 %q 无法解析：%w", code, err)
	}
	return c, nil
}

// List 读取全部分类（含已禁用的），按 code 升序。任何一行无法解析时返回错误。
func (cs *CategoryStore) List(ctx context.Context) ([]risk.Category, error) {
	var out []risk.Category
	err := cs.s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		cats, skipped, err := loadCategories(tx)
		if err != nil {
			return err
		}
		if len(skipped) > 0 {
			return errors.New(strings.Join(skipped, "；"))
		}
		out = cats
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("读取分类列表失败：%w", err)
	}
	return out, nil
}

// loadCategories 在 tx 内读取全部分类，按 code 升序。无法解析的行被跳过并以说明返回（不含原文内容）。
func loadCategories(tx *gorm.DB) (cats []risk.Category, skipped []string, err error) {
	var rows []categoryRow
	if err := tx.Order("code").Find(&rows).Error; err != nil {
		return nil, nil, fmt.Errorf("读取分类失败：%w", err)
	}
	cats = make([]risk.Category, 0, len(rows))
	for _, r := range rows {
		c, err := r.category()
		if err != nil {
			skipped = append(skipped, fmt.Sprintf("分类 %q 无法解析，已跳过：%v", r.Code, err))
			continue
		}
		cats = append(cats, c)
	}
	return cats, skipped, nil
}

// replaceCategories 在事务 tx 内按 code 写入 cats（不变的分类不产生写入）。prune 为 true 时先删除
// 不在 cats 中的分类。返回实际变更（新增、修改）与删除的分类数。cats 应已通过校验。
func replaceCategories(tx *gorm.DB, cats []risk.Category, version int64, prune bool) (changed, deleted int, err error) {
	if prune {
		var del *gorm.DB
		if len(cats) == 0 {
			del = tx.Exec(`DELETE FROM categories`)
		} else {
			codes := make([]string, 0, len(cats))
			for _, c := range cats {
				codes = append(codes, c.Code)
			}
			del = tx.Exec(`DELETE FROM categories WHERE code NOT IN ?`, codes)
		}
		if del.Error != nil {
			return 0, 0, fmt.Errorf("删除已移除的分类失败：%w", del.Error)
		}
		deleted = int(del.RowsAffected)
	}
	for _, c := range cats {
		args, err := encodeCategory(c)
		if err != nil {
			return 0, 0, err
		}
		res := tx.Exec(`
			INSERT INTO categories (code, name, criteria, enabled, inject, always_inject, priority, degrade, kind, question, overrides, backfill, version)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?::jsonb, ?::jsonb, ?::jsonb, ?)
			ON CONFLICT (code) DO UPDATE SET
				name = EXCLUDED.name, criteria = EXCLUDED.criteria, enabled = EXCLUDED.enabled, inject = EXCLUDED.inject,
				always_inject = EXCLUDED.always_inject, priority = EXCLUDED.priority, degrade = EXCLUDED.degrade, kind = EXCLUDED.kind,
				question = EXCLUDED.question, overrides = EXCLUDED.overrides, backfill = EXCLUDED.backfill,
				version = EXCLUDED.version, updated_at = now()
			WHERE (categories.name, categories.criteria, categories.enabled, categories.inject, categories.always_inject, categories.priority, categories.degrade,
			       categories.kind, categories.question, categories.overrides, categories.backfill)
			      IS DISTINCT FROM (EXCLUDED.name, EXCLUDED.criteria, EXCLUDED.enabled, EXCLUDED.inject, EXCLUDED.always_inject, EXCLUDED.priority, EXCLUDED.degrade,
			       EXCLUDED.kind, EXCLUDED.question, EXCLUDED.overrides, EXCLUDED.backfill)`,
			c.Code, c.Name, c.Criteria, c.Enabled, c.Inject, c.AlwaysInject, c.Priority, string(c.Degrade), string(c.Kind),
			args.question, args.overrides, args.backfill, version)
		if res.Error != nil {
			return 0, 0, fmt.Errorf("写入分类 %q 失败：%w", c.Code, res.Error)
		}
		changed += int(res.RowsAffected)
	}
	return changed, deleted, nil
}

// exclusionLines 把 Report 中的每个被排除项展开为一行一个问题的中文说明，位置从 1 开始。
// label 是配置项的名称（"分类"、"问题档案"）。
func exclusionLines(label string, r risk.Report) []string {
	var out []string
	for _, ex := range r.Excluded {
		for _, is := range ex.Issues {
			out = append(out, fmt.Sprintf("%s %q（第 %d 项）%s", label, ex.Key, ex.Position+1, is))
		}
	}
	return out
}
