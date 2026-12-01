package risk

import (
	"sort"

	"github.com/EquentR/delens/internal/domain"
)

// Index 是通过校验的分类集合，按优先级稳定排序（数值越大越优先，同优先级按 code 升序）。
// 构建后不可变；返回的 Category 与索引共享底层数据，调用方只可读取。
// 零值是空索引。
type Index struct {
	cats   []Category
	byCode map[string]int
}

// BuildIndex 校验全部分类并构建索引：校验失败的分类不进入索引，Report 列出被排除分类及其全部问题，
// 其余分类不受影响。code 重复的分类全部被排除（无法判断以哪一个为准）。
// 索引持有入参的深拷贝，之后修改入参不影响索引。
func BuildIndex(categories []Category) (Index, Report) {
	var report Report

	count := map[string]int{}
	for _, c := range categories {
		if codePattern.MatchString(c.Code) {
			count[c.Code]++
		}
	}

	var kept []Category
	for i, c := range categories {
		issues := ValidateCategory(c)
		if count[c.Code] > 1 && codePattern.MatchString(c.Code) {
			issues = append([]Issue{issuef(CodeCategoryCodeDuplicate, "code", "分类 code %q 重复：同一 code 只能配置一个分类", c.Code)}, issues...)
		}
		if len(issues) > 0 {
			report.Excluded = append(report.Excluded, Exclusion{Position: i, Key: c.Code, Issues: issues})
			continue
		}
		kept = append(kept, cloneCategory(c))
	}

	sort.SliceStable(kept, func(i, j int) bool {
		if kept[i].Priority != kept[j].Priority {
			return kept[i].Priority > kept[j].Priority
		}
		return kept[i].Code < kept[j].Code
	})
	byCode := make(map[string]int, len(kept))
	for i, c := range kept {
		byCode[c.Code] = i
	}
	return Index{cats: kept, byCode: byCode}, report
}

// Len 返回索引中的分类数。
func (ix Index) Len() int { return len(ix.cats) }

// All 返回全部分类（含禁用的），按优先级排序。返回切片是副本，元素只可读取。
func (ix Index) All() []Category {
	if len(ix.cats) == 0 {
		return nil
	}
	return append([]Category(nil), ix.cats...)
}

// Enabled 返回启用的分类，按优先级排序。
func (ix Index) Enabled() []Category {
	var out []Category
	for _, c := range ix.cats {
		if c.Enabled {
			out = append(out, c)
		}
	}
	return out
}

// Injectable 返回已启用且开启参与上游注入（Enabled && Inject）的分类，按优先级排序（ADR-0010）。
func (ix Index) Injectable() []Category {
	var out []Category
	for _, c := range ix.cats {
		if c.Enabled && c.Inject {
			out = append(out, c)
		}
	}
	return out
}

// AlwaysInjectable 返回已启用、开启参与注入且开启无规则始终注入（Enabled && Inject && AlwaysInject）的分类，按优先级排序。
func (ix Index) AlwaysInjectable() []Category {
	var out []Category
	for _, c := range ix.cats {
		if c.Enabled && c.Inject && c.AlwaysInject {
			out = append(out, c)
		}
	}
	return out
}

// Get 按 code 查找分类。
func (ix Index) Get(code string) (Category, bool) {
	i, ok := ix.byCode[code]
	if !ok {
		return Category{}, false
	}
	return ix.cats[i], true
}

func cloneCategory(c Category) Category {
	out := c
	out.Question.Options = append([]Option(nil), c.Question.Options...)
	out.Question.Levels = append([]Level(nil), c.Question.Levels...)
	if c.Overrides != nil {
		out.Overrides = make(map[domain.Protocol]Override, len(c.Overrides))
		for p, o := range c.Overrides {
			o.Options = append([]Option(nil), o.Options...)
			o.Levels = append([]Level(nil), o.Levels...)
			out.Overrides[p] = o
		}
	}
	if c.Backfill != nil {
		b := *c.Backfill
		b.Trigger = cloneTrigger(b.Trigger)
		b.HighRisk = cloneValue(b.HighRisk)
		b.Safe = cloneValue(b.Safe)
		out.Backfill = &b
	}
	return out
}

func cloneTrigger(t Trigger) Trigger {
	if t.MinProbability != nil {
		v := *t.MinProbability
		t.MinProbability = &v
	}
	if t.MinLevel != nil {
		v := *t.MinLevel
		t.MinLevel = &v
	}
	t.Values = append([]any(nil), t.Values...)
	return t
}

func cloneValue(v Value) Value {
	if v.Probability != nil {
		p := *v.Probability
		v.Probability = &p
	}
	if v.Level != nil {
		l := *v.Level
		v.Level = &l
	}
	return v
}
