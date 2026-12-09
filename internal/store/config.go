package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"gorm.io/gorm"

	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/risk"
	"github.com/EquentR/delens/internal/rules"
)

// ConfigSet 是一组配置：规则、自定义分类、问题档案与全局策略。它既是 CLI 导入/导出的内容，
// 也是热更新加载的结果。
type ConfigSet struct {
	Rules                   []rules.Definition
	Categories              []risk.Category
	Profiles                []risk.Profile
	PolicyGroups            []PolicyGroup
	InjectionMode           domain.InjectionMode
	BlindSampleRate         *float64
	CaptureTriggeredPayload bool
}

// ConfigState 是某一读视图下的配置集版本与全部配置。
type ConfigState struct {
	Version int64
	Config  ConfigSet
	// Warnings 是加载时已被跳过的行（例如 jsonb 无法解析的分类），每条是不含内容的中文说明。
	Warnings []string
}

// ConfigValidationError 表示配置未通过校验：包含规则、分类、问题档案与全局配置的全部问题。
type ConfigValidationError struct {
	RuleErrors     []rules.BuildError
	Categories     risk.Report
	Profiles       risk.Report
	SettingsErrors []string
}

// Problems 返回全部问题，每个问题一行中文说明，带配置项标识与它在输入中的位置（从 1 开始）。
func (e *ConfigValidationError) Problems() []string {
	var out []string
	out = append(out, e.SettingsErrors...)
	for _, re := range e.RuleErrors {
		out = append(out, re.Error())
	}
	out = append(out, exclusionLines("分类", e.Categories)...)
	out = append(out, exclusionLines("问题档案", e.Profiles)...)
	return out
}

func (e *ConfigValidationError) Error() string {
	problems := e.Problems()
	return fmt.Sprintf("配置未通过校验，已拒绝写入（共 %d 个问题）：%s", len(problems), strings.Join(problems, "；"))
}

// ValidateConfig 校验一组配置，返回全部问题；全部合法返回 nil。
// 校验与热更新构建快照所用的规则完全一致（rules.Build、risk.BuildIndex、risk.BuildProfiles），
// 因此通过校验的配置不会在加载时被排除。
func ValidateConfig(set ConfigSet) *ConfigValidationError {
	var settingsErrs []string
	if set.InjectionMode != "" && !domain.ValidInjectionMode(set.InjectionMode) {
		settingsErrs = append(settingsErrs, fmt.Sprintf("injection_mode %q 非法：只能是 append、replace 或 full_replace", set.InjectionMode))
	}
	if set.BlindSampleRate != nil && !ValidSampleRate(*set.BlindSampleRate) {
		settingsErrs = append(settingsErrs, fmt.Sprintf("blind_sample_rate %v 非法：必须是 0 到 1 之间的有限数字", *set.BlindSampleRate))
	}
	_, ruleErrs := rules.Build(set.Rules)
	_, catReport := risk.BuildIndex(set.Categories)
	_, profReport := risk.BuildProfiles(set.Profiles)
	if len(settingsErrs) == 0 && len(ruleErrs) == 0 && catReport.OK() && profReport.OK() {
		return nil
	}
	return &ConfigValidationError{
		RuleErrors:     ruleErrs,
		Categories:     catReport,
		Profiles:       profReport,
		SettingsErrors: settingsErrs,
	}
}

// ApplyOptions 控制 Apply 的删除行为。默认（全部为 false）按键合并：只新增与更新，绝不删除。
// 某一项为 true 时，对应一节被整体替换：库中不在输入里的条目被删除。
type ApplyOptions struct {
	PruneRules      bool
	PruneCategories bool
	PruneProfiles   bool
}

// SectionStats 是一类配置在一次 Apply 中的统计：Changed 是新增或实际有改动的条目数
// （内容相同的条目不计），Deleted 是被删除的条目数。
type SectionStats struct {
	Changed int
	Deleted int
}

// ApplySummary 是一次 Apply 的结果。
type ApplySummary struct {
	// Version 是写入后的配置集版本。
	Version    int64
	Rules      SectionStats
	Categories SectionStats
	Profiles   SectionStats
}

// ConfigStore 对规则、分类与问题档案做整体的读取与批量写入（CLI 导入/导出使用）。
type ConfigStore struct {
	s *Store
}

// NewConfigStore 返回基于 s 的配置仓库。
func NewConfigStore(s *Store) *ConfigStore {
	return &ConfigStore{s: s}
}

// Apply 校验 set，并在单个事务内写入、递增配置集版本、发出一次变更通知。
// 校验失败返回 *ConfigValidationError（含全部问题），任何内容都不写入；事务中途失败则全部回滚。
//
// 校验只依赖输入本身（各类配置的键由数据库主键保证唯一），所以先于事务执行与在事务内执行等价，
// 这样不会为必然失败的输入占用连接与写锁。
func (cs *ConfigStore) Apply(ctx context.Context, set ConfigSet, opts ApplyOptions) (ApplySummary, error) {
	if verr := ValidateConfig(set); verr != nil {
		return ApplySummary{}, verr
	}
	var sum ApplySummary
	err := cs.s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		version, err := bumpRevision(tx)
		if err != nil {
			return err
		}
		sum = ApplySummary{Version: version}
		if sum.Rules.Changed, sum.Rules.Deleted, err = replaceRules(tx, set.Rules, version, opts.PruneRules); err != nil {
			return err
		}
		if sum.Categories.Changed, sum.Categories.Deleted, err = replaceCategories(tx, set.Categories, version, opts.PruneCategories); err != nil {
			return err
		}
		if sum.Profiles.Changed, sum.Profiles.Deleted, err = replaceProfiles(tx, set.Profiles, version, opts.PruneProfiles); err != nil {
			return err
		}
		if set.InjectionMode != "" {
			if err := saveInjectionMode(tx, set.InjectionMode, version); err != nil {
				return err
			}
		}
		if set.BlindSampleRate != nil {
			if err := saveBlindSampleRate(tx, *set.BlindSampleRate, version); err != nil {
				return err
			}
		}
		if err := notifyChange(tx, configChangeScope, version); err != nil {
			return fmt.Errorf("发出配置变更通知失败：%w", err)
		}
		return nil
	})
	if err != nil {
		return ApplySummary{}, err
	}
	return sum, nil
}

// Load 在同一个只读的可重复读事务中读取配置集版本与全部规则、分类、问题档案（含已禁用的）。
// 读出的内容是库中原样的数据，不保证通过当前的校验：非法分类/档案由快照构建排除并告警。
// jsonb 无法解析的行被跳过并记入 Warnings。这是热更新使用的宽松读取。
func (cs *ConfigStore) Load(ctx context.Context) (ConfigState, error) {
	var st ConfigState
	err := cs.s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Raw(`SELECT version FROM rules_revision`).Scan(&st.Version).Error; err != nil {
			return fmt.Errorf("读取配置集版本失败：%w", err)
		}
		var err error
		if st.Config.Rules, err = loadRules(tx); err != nil {
			return err
		}
		var skipped []string
		if st.Config.Categories, skipped, err = loadCategories(tx); err != nil {
			return err
		}
		st.Warnings = append(st.Warnings, skipped...)
		if st.Config.Profiles, skipped, err = loadProfiles(tx); err != nil {
			return err
		}
		st.Warnings = append(st.Warnings, skipped...)
		if st.Config.InjectionMode, err = loadInjectionMode(tx); err != nil {
			return err
		}
		rate, err := loadBlindSampleRate(tx)
		if err != nil {
			return err
		}
		st.Config.BlindSampleRate = &rate
		if st.Config.CaptureTriggeredPayload, err = loadCaptureTriggeredPayload(tx); err != nil {
			return err
		}
		if st.Config.PolicyGroups, err = loadPolicyGroups(tx); err != nil {
			return err
		}
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return ConfigState{}, err
	}
	return st, nil
}

// Export 读取当前全部配置用于导出。与 Load 不同，库中存在无法解析的行时返回错误：
// 拒绝悄悄生成缺项的备份。
func (cs *ConfigStore) Export(ctx context.Context) (ConfigState, error) {
	st, err := cs.Load(ctx)
	if err != nil {
		return ConfigState{}, err
	}
	if len(st.Warnings) > 0 {
		return ConfigState{}, fmt.Errorf("库中存在无法解析的配置，拒绝导出：%s", strings.Join(st.Warnings, "；"))
	}
	return st, nil
}
