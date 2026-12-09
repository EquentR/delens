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

// ErrProfileNotFound 表示指定匹配键的问题档案不存在。
var ErrProfileNotFound = errors.New("问题档案不存在")

// ProfileValidationError 表示待写入的问题档案未通过校验。Report 列出该档案的全部问题。
type ProfileValidationError struct {
	Report risk.Report
}

func (e *ProfileValidationError) Error() string {
	return "问题档案未通过校验，已拒绝写入：" + strings.Join(exclusionLines("问题档案", e.Report), "；")
}

// ProfileStore 是问题档案的持久化仓库。档案以 (协议, 题号, 标准类型) 为唯一键；
// 每次写入都在同一事务内校验、递增配置集版本并发出变更通知。
type ProfileStore struct {
	s *Store
}

// NewProfileStore 返回基于 s 的问题档案仓库。
func NewProfileStore(s *Store) *ProfileStore {
	return &ProfileStore{s: s}
}

// profileRow 是 question_profiles 表的行模型。
type profileRow struct {
	Protocol   string `gorm:"column:protocol"`
	QuestionID string `gorm:"column:question_id"`
	Kind       string `gorm:"column:kind"`
	SourceType string `gorm:"column:source_type"`
	Safe       []byte `gorm:"column:safe"`
	Synthesize bool   `gorm:"column:synthesize"`
}

func (profileRow) TableName() string { return "question_profiles" }

func (r profileRow) profile() (risk.Profile, error) {
	p := risk.Profile{
		Protocol: domain.Protocol(r.Protocol), QuestionID: r.QuestionID,
		SourceType: r.SourceType, Kind: domain.QuestionKind(r.Kind),
		Synthesize: r.Synthesize,
	}
	if err := json.Unmarshal(r.Safe, &p.Safe); err != nil {
		return risk.Profile{}, fmt.Errorf("safe 列无法解析：%w", err)
	}
	return p, nil
}

func profileKeyLabel(p risk.Profile) string {
	return fmt.Sprintf("%s/%s/%s", p.Protocol, p.QuestionID, p.Kind)
}

// validateOneProfile 校验单个问题档案；合法返回 nil。
func validateOneProfile(p risk.Profile) *ProfileValidationError {
	if _, report := risk.BuildProfiles([]risk.Profile{p}); !report.OK() {
		return &ProfileValidationError{Report: report}
	}
	return nil
}

// Put 校验并写入一个问题档案：匹配键已存在则更新，否则新增。返回新的配置集版本。
// 非法档案返回 *ProfileValidationError，数据库保持不变。
func (ps *ProfileStore) Put(ctx context.Context, p risk.Profile) (int64, error) {
	if verr := validateOneProfile(p); verr != nil {
		return 0, verr
	}
	return ps.write(ctx, func(tx *gorm.DB, version int64) error {
		_, _, err := replaceProfiles(tx, []risk.Profile{p}, version, false)
		return err
	})
}

// Delete 删除一个问题档案，返回新的配置集版本；档案不存在返回 ErrProfileNotFound。
func (ps *ProfileStore) Delete(ctx context.Context, protocol domain.Protocol, questionID string, kind domain.QuestionKind) (int64, error) {
	return ps.write(ctx, func(tx *gorm.DB, _ int64) error {
		res := tx.Exec(`DELETE FROM question_profiles WHERE protocol = ? AND question_id = ? AND kind = ?`,
			string(protocol), questionID, string(kind))
		if res.Error != nil {
			return fmt.Errorf("删除问题档案失败：%w", res.Error)
		}
		if res.RowsAffected == 0 {
			return fmt.Errorf("%w：%s/%s/%s", ErrProfileNotFound, protocol, questionID, kind)
		}
		return nil
	})
}

func (ps *ProfileStore) write(ctx context.Context, fn func(tx *gorm.DB, version int64) error) (int64, error) {
	var version int64
	err := ps.s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var err error
		if version, err = bumpRevision(tx); err != nil {
			return err
		}
		if err := fn(tx, version); err != nil {
			return err
		}
		if err := notifyChange(tx, profileChangeScope, version); err != nil {
			return fmt.Errorf("发出问题档案变更通知失败：%w", err)
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return version, nil
}

// Get 按匹配键读取一个问题档案；不存在返回 ErrProfileNotFound。
func (ps *ProfileStore) Get(ctx context.Context, protocol domain.Protocol, questionID string, kind domain.QuestionKind) (risk.Profile, error) {
	var rows []profileRow
	err := ps.s.DB.WithContext(ctx).
		Where("protocol = ? AND question_id = ? AND kind = ?", string(protocol), questionID, string(kind)).
		Find(&rows).Error
	if err != nil {
		return risk.Profile{}, fmt.Errorf("读取问题档案失败：%w", err)
	}
	if len(rows) == 0 {
		return risk.Profile{}, fmt.Errorf("%w：%s/%s/%s", ErrProfileNotFound, protocol, questionID, kind)
	}
	p, err := rows[0].profile()
	if err != nil {
		return risk.Profile{}, fmt.Errorf("问题档案 %s/%s/%s 无法解析：%w", protocol, questionID, kind, err)
	}
	return p, nil
}

// List 读取全部问题档案，按协议、题号、类型升序。任何一行无法解析时返回错误。
func (ps *ProfileStore) List(ctx context.Context) ([]risk.Profile, error) {
	var out []risk.Profile
	err := ps.s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		profiles, skipped, err := loadProfiles(tx)
		if err != nil {
			return err
		}
		if len(skipped) > 0 {
			return errors.New(strings.Join(skipped, "；"))
		}
		out = profiles
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("读取问题档案列表失败：%w", err)
	}
	return out, nil
}

// loadProfiles 在 tx 内读取全部问题档案，按协议、题号、类型升序。无法解析的行被跳过并以说明返回。
func loadProfiles(tx *gorm.DB) (profiles []risk.Profile, skipped []string, err error) {
	var rows []profileRow
	if err := tx.Order("protocol, question_id, kind").Find(&rows).Error; err != nil {
		return nil, nil, fmt.Errorf("读取问题档案失败：%w", err)
	}
	profiles = make([]risk.Profile, 0, len(rows))
	for _, r := range rows {
		p, err := r.profile()
		if err != nil {
			skipped = append(skipped, fmt.Sprintf("问题档案 %s/%s/%s 无法解析，已跳过：%v", r.Protocol, r.QuestionID, r.Kind, err))
			continue
		}
		profiles = append(profiles, p)
	}
	return profiles, skipped, nil
}

// replaceProfiles 在事务 tx 内按匹配键写入 profiles（不变的档案不产生写入）。prune 为 true 时先删除
// 不在 profiles 中的档案。返回实际变更与删除的档案数。profiles 应已通过校验。
func replaceProfiles(tx *gorm.DB, profiles []risk.Profile, version int64, prune bool) (changed, deleted int, err error) {
	if prune {
		var del *gorm.DB
		if len(profiles) == 0 {
			del = tx.Exec(`DELETE FROM question_profiles`)
		} else {
			keys := make([][]any, 0, len(profiles))
			for _, p := range profiles {
				keys = append(keys, []any{string(p.Protocol), p.QuestionID, string(p.Kind)})
			}
			del = tx.Exec(`DELETE FROM question_profiles WHERE (protocol, question_id, kind) NOT IN ?`, keys)
		}
		if del.Error != nil {
			return 0, 0, fmt.Errorf("删除已移除的问题档案失败：%w", del.Error)
		}
		deleted = int(del.RowsAffected)
	}
	for _, p := range profiles {
		safe, err := json.Marshal(p.Safe)
		if err != nil {
			return 0, 0, fmt.Errorf("编码问题档案 %s 的安全值失败：%w", profileKeyLabel(p), err)
		}
		res := tx.Exec(`
			INSERT INTO question_profiles (protocol, question_id, kind, source_type, safe, synthesize, version)
			VALUES (?, ?, ?, ?, ?::jsonb, ?, ?)
			ON CONFLICT (protocol, question_id, kind) DO UPDATE SET
				source_type = EXCLUDED.source_type, safe = EXCLUDED.safe, synthesize = EXCLUDED.synthesize,
				version = EXCLUDED.version, updated_at = now()
			WHERE (question_profiles.source_type, question_profiles.safe, question_profiles.synthesize)
			      IS DISTINCT FROM (EXCLUDED.source_type, EXCLUDED.safe, EXCLUDED.synthesize)`,
			string(p.Protocol), p.QuestionID, string(p.Kind), p.SourceType, string(safe), p.Synthesize, version)
		if res.Error != nil {
			return 0, 0, fmt.Errorf("写入问题档案 %s 失败：%w", profileKeyLabel(p), res.Error)
		}
		changed += int(res.RowsAffected)
	}
	return changed, deleted, nil
}
