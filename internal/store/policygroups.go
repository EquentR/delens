package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/EquentR/delens/internal/domain"
)

var (
	// ErrPolicyGroupNotFound 表示目标策略组不存在。
	ErrPolicyGroupNotFound = errors.New("策略组不存在")
	// ErrPolicyGroupNameExists 表示策略组名称重复。
	ErrPolicyGroupNameExists = errors.New("策略组名称已存在")
	// ErrInvalidPolicyGroup 表示策略组输入字段校验不通过。
	ErrInvalidPolicyGroup = errors.New("策略组参数无效")
)

// ErrPolicyGroupInUse 表示策略组仍被调用方 API Key 绑定，禁止直接删除。
type ErrPolicyGroupInUse struct {
	Name     string
	KeyNames []string
}

func (e *ErrPolicyGroupInUse) Error() string {
	return fmt.Sprintf("策略组 %q 仍被 %d 个 API 密钥绑定，请先解绑后再删除：%s",
		e.Name, len(e.KeyNames), strings.Join(e.KeyNames, "、"))
}

// ErrPolicyGroupUnknownCategories 表示策略组引用了不存在的分类 code。
type ErrPolicyGroupUnknownCategories struct {
	Missing []string
}

func (e *ErrPolicyGroupUnknownCategories) Error() string {
	return fmt.Sprintf("策略组包含不存在的分类标识：%s", strings.Join(e.Missing, "、"))
}

// PolicyGroup 是调用方 API Key 可绑定复用的策略覆写定义（P1-7）。
type PolicyGroup struct {
	ID              int64                `json:"id"`
	Name            string               `json:"name"`
	Description     string               `json:"description"`
	InjectionMode   domain.InjectionMode `json:"injection_mode"`
	CategoryCodes   *[]string            `json:"category_codes"`
	BlindSampleRate *float64             `json:"blind_sample_rate"`
	CreatedAt       time.Time            `json:"created_at"`
	UpdatedAt       time.Time            `json:"updated_at"`
}

// PolicyGroupInput 是创建或更新策略组的输入参数。
type PolicyGroupInput struct {
	Name            string
	Description     string
	InjectionMode   domain.InjectionMode
	CategoryCodes   *[]string
	BlindSampleRate *float64
}

type policyGroupRow struct {
	ID               int64     `gorm:"column:id"`
	Name             string    `gorm:"column:name"`
	Description      string    `gorm:"column:description"`
	InjectionMode    *string   `gorm:"column:injection_mode"`
	CategoryCodesRaw *string   `gorm:"column:category_codes_raw"`
	BlindSampleRate  *float64  `gorm:"column:blind_sample_rate"`
	CreatedAt        time.Time `gorm:"column:created_at"`
	UpdatedAt        time.Time `gorm:"column:updated_at"`
}

const policyGroupColumns = `id, name, description, injection_mode, category_codes::text AS category_codes_raw,
	blind_sample_rate, created_at, updated_at`

func (r policyGroupRow) view() PolicyGroup {
	var mode domain.InjectionMode
	if r.InjectionMode != nil {
		mode = domain.InjectionMode(*r.InjectionMode)
	}
	var cats *[]string
	if r.CategoryCodesRaw != nil {
		parsed := pgArrayToSlice(*r.CategoryCodesRaw)
		cats = &parsed
	}
	return PolicyGroup{
		ID:              r.ID,
		Name:            r.Name,
		Description:     r.Description,
		InjectionMode:   mode,
		CategoryCodes:   cats,
		BlindSampleRate: r.BlindSampleRate,
		CreatedAt:       r.CreatedAt,
		UpdatedAt:       r.UpdatedAt,
	}
}

// PolicyGroupStore 管理调用方策略组的持久化与热更新通知。
type PolicyGroupStore struct {
	s *Store
}

// NewPolicyGroupStore 返回基于 s 的策略组仓储。
func NewPolicyGroupStore(s *Store) *PolicyGroupStore {
	return &PolicyGroupStore{s: s}
}

// NormalizePolicyGroupInput 规范化并校验策略组输入参数（供仓储与管理 API 共用）。
func NormalizePolicyGroupInput(in PolicyGroupInput) (PolicyGroupInput, error) {
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || len([]rune(in.Name)) > 100 {
		return PolicyGroupInput{}, fmt.Errorf("%w：名称不能为空且不超过 100 字", ErrInvalidPolicyGroup)
	}
	in.Description = strings.TrimSpace(in.Description)
	if len([]rune(in.Description)) > 500 {
		return PolicyGroupInput{}, fmt.Errorf("%w：描述不能超过 500 字", ErrInvalidPolicyGroup)
	}
	in.InjectionMode = domain.InjectionMode(strings.TrimSpace(string(in.InjectionMode)))
	if in.InjectionMode != "" && !domain.ValidInjectionMode(in.InjectionMode) {
		return PolicyGroupInput{}, fmt.Errorf("%w：injection_mode 只能为空（继承全局）、append、replace 或 full_replace", ErrInvalidPolicyGroup)
	}
	if in.BlindSampleRate != nil && !ValidSampleRate(*in.BlindSampleRate) {
		return PolicyGroupInput{}, fmt.Errorf("%w：blind_sample_rate 必须在 [0, 1] 之间", ErrInvalidPolicyGroup)
	}
	if in.CategoryCodes != nil {
		seen := make(map[string]struct{}, len(*in.CategoryCodes))
		clean := make([]string, 0, len(*in.CategoryCodes))
		for _, raw := range *in.CategoryCodes {
			code := strings.TrimSpace(raw)
			if code == "" {
				return PolicyGroupInput{}, fmt.Errorf("%w：category_codes 不能包含空分类标识", ErrInvalidPolicyGroup)
			}
			if _, dup := seen[code]; dup {
				continue
			}
			seen[code] = struct{}{}
			clean = append(clean, code)
		}
		in.CategoryCodes = &clean
	}
	return in, nil
}

func verifyPolicyGroupCategoriesTx(tx *gorm.DB, codes *[]string) error {
	if codes == nil || len(*codes) == 0 {
		return nil
	}
	var existing []string
	if err := tx.Raw(`SELECT code FROM categories WHERE code IN ?`, *codes).Scan(&existing).Error; err != nil {
		return fmt.Errorf("校验策略组分类存在性失败：%w", err)
	}
	found := make(map[string]struct{}, len(existing))
	for _, c := range existing {
		found[c] = struct{}{}
	}
	var missing []string
	for _, want := range *codes {
		if _, ok := found[want]; !ok {
			missing = append(missing, want)
		}
	}
	if len(missing) > 0 {
		return &ErrPolicyGroupUnknownCategories{Missing: missing}
	}
	return nil
}

func nullableInjectionModeArg(m domain.InjectionMode) any {
	if m == "" {
		return nil
	}
	return string(m)
}

func nullableCategoryCodesArg(codes *[]string) sql.NullString {
	if codes == nil {
		return sql.NullString{Valid: false}
	}
	return sql.NullString{String: EncodePGTextArray(*codes), Valid: true}
}

// EncodePGTextArray 把字符串切片编码为 PostgreSQL text[] 字面量；nil 编码为空数组。
func EncodePGTextArray(items []string) string {
	var b strings.Builder
	b.WriteByte('{')
	for i, s := range items {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteByte('"')
		for _, r := range s {
			if r == '\\' || r == '"' {
				b.WriteByte('\\')
			}
			b.WriteRune(r)
		}
		b.WriteByte('"')
	}
	b.WriteByte('}')
	return b.String()
}

// List 按名称/ID 顺序返回所有策略组。
func (p *PolicyGroupStore) List(ctx context.Context) ([]PolicyGroup, error) {
	rows := []policyGroupRow{}
	if err := p.s.DB.WithContext(ctx).Raw(`SELECT ` + policyGroupColumns + ` FROM policy_groups ORDER BY id ASC`).Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("读取策略组列表失败：%w", err)
	}
	out := make([]PolicyGroup, len(rows))
	for i, r := range rows {
		out[i] = r.view()
	}
	return out, nil
}

// Get 按 ID 获取单个策略组，不存在时返回 ErrPolicyGroupNotFound。
func (p *PolicyGroupStore) Get(ctx context.Context, id int64) (PolicyGroup, error) {
	var row policyGroupRow
	q := p.s.DB.WithContext(ctx).Raw(`SELECT `+policyGroupColumns+` FROM policy_groups WHERE id = ?`, id).Scan(&row)
	if q.Error != nil {
		return PolicyGroup{}, fmt.Errorf("读取策略组失败：%w", q.Error)
	}
	if q.RowsAffected == 0 {
		return PolicyGroup{}, ErrPolicyGroupNotFound
	}
	return row.view(), nil
}

// Create 校验、创建策略组并发布配置热更新通知。
func (p *PolicyGroupStore) Create(ctx context.Context, in PolicyGroupInput) (PolicyGroup, error) {
	norm, err := NormalizePolicyGroupInput(in)
	if err != nil {
		return PolicyGroup{}, err
	}
	var out PolicyGroup
	err = p.s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := verifyPolicyGroupCategoriesTx(tx, norm.CategoryCodes); err != nil {
			return err
		}
		version, err := bumpRevision(tx)
		if err != nil {
			return err
		}
		var row policyGroupRow
		if err := tx.Raw(
			`INSERT INTO policy_groups (name, description, injection_mode, category_codes, blind_sample_rate)
			 VALUES (?, ?, ?, ?::text[], ?)
			 RETURNING `+policyGroupColumns,
			norm.Name, norm.Description, nullableInjectionModeArg(norm.InjectionMode),
			nullableCategoryCodesArg(norm.CategoryCodes), norm.BlindSampleRate,
		).Scan(&row).Error; err != nil {
			if isPGCode(err, "23505") {
				return ErrPolicyGroupNameExists
			}
			return fmt.Errorf("创建策略组失败：%w", err)
		}
		if err := notifyChange(tx, policyGroupChangeScope, version); err != nil {
			return fmt.Errorf("发出策略组变更通知失败：%w", err)
		}
		out = row.view()
		return nil
	})
	if err != nil {
		return PolicyGroup{}, err
	}
	return out, nil
}

// Update 按 ID 更新策略组并发布配置热更新通知。
func (p *PolicyGroupStore) Update(ctx context.Context, id int64, in PolicyGroupInput) (PolicyGroup, error) {
	norm, err := NormalizePolicyGroupInput(in)
	if err != nil {
		return PolicyGroup{}, err
	}
	var out PolicyGroup
	err = p.s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := verifyPolicyGroupCategoriesTx(tx, norm.CategoryCodes); err != nil {
			return err
		}
		version, err := bumpRevision(tx)
		if err != nil {
			return err
		}
		var row policyGroupRow
		q := tx.Raw(
			`UPDATE policy_groups
			 SET name = ?, description = ?, injection_mode = ?, category_codes = ?::text[],
			     blind_sample_rate = ?, updated_at = now()
			 WHERE id = ?
			 RETURNING `+policyGroupColumns,
			norm.Name, norm.Description, nullableInjectionModeArg(norm.InjectionMode),
			nullableCategoryCodesArg(norm.CategoryCodes), norm.BlindSampleRate, id,
		).Scan(&row)
		if q.Error != nil {
			if isPGCode(q.Error, "23505") {
				return ErrPolicyGroupNameExists
			}
			return fmt.Errorf("更新策略组失败：%w", q.Error)
		}
		if q.RowsAffected == 0 {
			return ErrPolicyGroupNotFound
		}
		if err := notifyChange(tx, policyGroupChangeScope, version); err != nil {
			return fmt.Errorf("发出策略组变更通知失败：%w", err)
		}
		out = row.view()
		return nil
	})
	if err != nil {
		return PolicyGroup{}, err
	}
	return out, nil
}

func listPolicyGroupReferrerKeys(db *gorm.DB, groupID int64) ([]string, error) {
	var refs []string
	if err := db.Raw(`SELECT COALESCE(NULLIF(name, ''), '#' || id::text) FROM api_keys WHERE policy_group_id = ? ORDER BY id`, groupID).Scan(&refs).Error; err != nil {
		return nil, fmt.Errorf("检查策略组引用失败：%w", err)
	}
	return refs, nil
}

// Delete 删除策略组；若仍被 API Key 引用则返回 *ErrPolicyGroupInUse 拒绝删除。
func (p *PolicyGroupStore) Delete(ctx context.Context, id int64) error {
	var needRefLookup bool
	var groupName string
	err := p.s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var cur struct {
			Name string `gorm:"column:name"`
		}
		qCur := tx.Raw(`SELECT name FROM policy_groups WHERE id = ? FOR UPDATE`, id).Scan(&cur)
		if qCur.Error != nil {
			return fmt.Errorf("读取策略组失败：%w", qCur.Error)
		}
		if qCur.RowsAffected == 0 {
			return ErrPolicyGroupNotFound
		}
		groupName = cur.Name
		// 外键 ON DELETE RESTRICT 会在并发重绑时阻塞等待上面的父表 FOR UPDATE 锁；此处不加 FOR UPDATE，避免与 SetPolicyGroup 的子->父锁序交叉。
		refs, err := listPolicyGroupReferrerKeys(tx, id)
		if err != nil {
			return err
		}
		if len(refs) > 0 {
			return &ErrPolicyGroupInUse{Name: cur.Name, KeyNames: refs}
		}
		version, err := bumpRevision(tx)
		if err != nil {
			return err
		}
		res := tx.Exec(`DELETE FROM policy_groups WHERE id = ?`, id)
		if res.Error != nil {
			if isPGCode(res.Error, "23503") {
				// 该事务已因 SQL 错误中止，退出事务后再查询当前引用密钥列表。
				needRefLookup = true
				return &ErrPolicyGroupInUse{Name: cur.Name}
			}
			return fmt.Errorf("删除策略组失败：%w", res.Error)
		}
		if res.RowsAffected == 0 {
			return ErrPolicyGroupNotFound
		}
		if err := notifyChange(tx, policyGroupChangeScope, version); err != nil {
			return fmt.Errorf("发出策略组变更通知失败：%w", err)
		}
		return nil
	})
	if err != nil && needRefLookup {
		refs, _ := listPolicyGroupReferrerKeys(p.s.DB.WithContext(ctx), id)
		return &ErrPolicyGroupInUse{Name: groupName, KeyNames: refs}
	}
	return err
}

func loadPolicyGroups(tx *gorm.DB) ([]PolicyGroup, error) {
	rows := []policyGroupRow{}
	if err := tx.Raw(`SELECT ` + policyGroupColumns + ` FROM policy_groups ORDER BY id ASC`).Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("加载策略组失败：%w", err)
	}
	if len(rows) == 0 {
		return nil, nil
	}
	out := make([]PolicyGroup, len(rows))
	for i, r := range rows {
		out[i] = r.view()
	}
	return out, nil
}
