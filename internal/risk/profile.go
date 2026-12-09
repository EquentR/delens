package risk

import (
	"sort"

	"github.com/EquentR/delens/internal/domain"
)

// Profile 是问题档案（ADR-0007 第 2 条）：部署方声明"某协议的某个调用方问题的安全值"。
// 没有档案的问题不会被短路。
//
// 匹配规则：协议相同、题号/name 精确相等、问题的标准类型等于 Kind，且 SourceType 非空时
// 问题的源类型必须与之相等。Kind 同时声明安全值所属的标准类型，故不会出现"类型对不上的安全值"。
// 带 JSON 标签，供 jsonb 持久化与 CLI 导入。
type Profile struct {
	Protocol   domain.Protocol `json:"protocol"`
	QuestionID string          `json:"question_id"`
	// SourceType 是可选的类型约束：协议原生的问题类型（noul、predicate、choice、score）。
	SourceType string              `json:"source_type,omitempty"`
	Kind       domain.QuestionKind `json:"kind"`
	// Safe 是以标准层表示的安全值；值域按 Kind 检查（概率 0..1、等级 0..9、选中值为非空 string 或 bool）。
	Safe Value `json:"safe"`
	// Synthesize 是合成许可（ADR-0011）：为 true 时，完全替换映射模式下未被分类接管的该题不发往上游，
	// 直接以 Safe 合成答案。它不影响安全值在短路与整体降级 Fail-Open 中的用途。
	Synthesize bool `json:"synthesize"`
}

// 协议原生问题类型与标准类型、所属协议的对应关系（ADR-0005 / 研究文档 §4.3.1）。
var sourceTypes = map[string]struct {
	kind      domain.QuestionKind
	protocols []domain.Protocol // 空表示所有协议
}{
	"noul":      {domain.KindBinary, []domain.Protocol{domain.ProtocolSystemOne}},
	"predicate": {domain.KindBinary, []domain.Protocol{domain.ProtocolDecisions}},
	"choice":    {domain.KindCategorical, nil},
	"score":     {domain.KindOrdinal, nil},
}

// ValidateProfile 校验一个问题档案并返回全部问题（空表示合法）。档案之间的冲突由 BuildProfiles 检测。
func ValidateProfile(p Profile) []Issue {
	var out []Issue
	add := func(is ...Issue) { out = append(out, is...) }

	protoOK := knownProtocols[p.Protocol]
	if !protoOK {
		add(issuef(CodeProfileProtocolInvalid, "protocol", "协议 %q 未知", p.Protocol))
	}
	switch {
	case !validIdentifier(p.QuestionID):
		add(issuef(CodeProfileQuestionIDInvalid, "question_id",
			"题号/name %q 不合法：须非空、不含首尾空白与控制字符、不超过 %d 个字符", p.QuestionID, MaxSelectorLength))
	case domain.IsInjectedID(p.QuestionID):
		add(issuef(CodeProfileQuestionIDInjected, "question_id",
			"题号/name %q 位于注入题命名空间 %s：档案只能描述调用方问题", p.QuestionID, domain.InjectedPrefix))
	}

	kindOK := validKind(p.Kind)
	if !kindOK {
		add(issuef(CodeProfileKindInvalid, "kind", "标准问题类型 %q 不合法：只能是 binary、categorical 或 ordinal", p.Kind))
	}

	if p.SourceType != "" {
		st, known := sourceTypes[p.SourceType]
		switch {
		case !known:
			add(issuef(CodeProfileSourceTypeInvalid, "source_type", "源问题类型 %q 未知：只能是 noul、predicate、choice 或 score", p.SourceType))
		case kindOK && st.kind != p.Kind:
			add(issuef(CodeProfileSourceTypeMismatch, "source_type", "源问题类型 %s 对应标准类型 %s，与档案声明的 %s 不符", p.SourceType, st.kind, p.Kind))
		case protoOK && len(st.protocols) > 0 && !containsProtocol(st.protocols, p.Protocol):
			add(issuef(CodeProfileSourceTypeMismatch, "source_type", "源问题类型 %s 不属于协议 %s", p.SourceType, p.Protocol))
		}
	}

	if kindOK {
		add(validateSafe(p.Kind, p.Safe)...)
	} else if p.Safe.IsZero() {
		add(issuef(CodeProfileSafeValueMissing, "safe", "必须声明安全值"))
	}
	return out
}

func containsProtocol(ps []domain.Protocol, p domain.Protocol) bool {
	for _, x := range ps {
		if x == p {
			return true
		}
	}
	return false
}

func validateSafe(kind domain.QuestionKind, v Value) []Issue {
	return validateTargetValue(kind, v, "safe", "安全值", valueErrorCodes{
		missing:     CodeProfileSafeValueMissing,
		mismatch:    CodeProfileSafeValueMismatch,
		outOfRange:  CodeProfileSafeValueOutOfRange,
		typeInvalid: CodeProfileSafeValueTypeInvalid,
	})
}

// profileKey 是档案的匹配键：同一键下至多一个档案。
type profileKey struct {
	protocol domain.Protocol
	id       string
	kind     domain.QuestionKind
}

// ProfileSet 是通过校验、且互不冲突的问题档案集合。构建后不可变，可并发使用。
// *ProfileSet 满足 adapter.SafeValues（结构化类型，risk 不依赖 adapter）；nil 与零值是空集合。
type ProfileSet struct {
	profiles []Profile // 按 协议、题号、类型 升序
	byKey    map[profileKey]int
}

// BuildProfiles 校验全部档案并构建集合：非法档案不进入集合；匹配条件冲突的档案（同协议、同题号、
// 同标准类型，含完全重复）全部被排除——"没有档案就不短路"是安全方向。Report 列出被排除的档案及全部问题。
// 集合持有入参的拷贝。
func BuildProfiles(profiles []Profile) (*ProfileSet, Report) {
	var report Report
	valid := make([]bool, len(profiles))
	issues := make([][]Issue, len(profiles))
	groups := map[profileKey][]int{}

	for i, p := range profiles {
		issues[i] = ValidateProfile(p)
		if len(issues[i]) == 0 {
			valid[i] = true
			k := profileKey{p.Protocol, p.QuestionID, p.Kind}
			groups[k] = append(groups[k], i)
		}
	}
	for _, idxs := range groups {
		if len(idxs) < 2 {
			continue
		}
		for _, i := range idxs {
			valid[i] = false
			issues[i] = append(issues[i], issuef(CodeProfileConflict, "question_id",
				"档案与另外 %d 个档案的匹配条件冲突（协议 %s、题号 %q、类型 %s 相同）", len(idxs)-1, profiles[i].Protocol, profiles[i].QuestionID, profiles[i].Kind))
		}
	}

	var kept []Profile
	for i, p := range profiles {
		if !valid[i] {
			report.Excluded = append(report.Excluded, Exclusion{Position: i, Key: profileLabel(p), Issues: issues[i]})
			continue
		}
		p.Safe = cloneValue(p.Safe)
		kept = append(kept, p)
	}
	sort.SliceStable(kept, func(i, j int) bool {
		a, b := kept[i], kept[j]
		if a.Protocol != b.Protocol {
			return a.Protocol < b.Protocol
		}
		if a.QuestionID != b.QuestionID {
			return a.QuestionID < b.QuestionID
		}
		return a.Kind < b.Kind
	})
	set := &ProfileSet{profiles: kept, byKey: make(map[profileKey]int, len(kept))}
	for i, p := range kept {
		set.byKey[profileKey{p.Protocol, p.QuestionID, p.Kind}] = i
	}
	return set, report
}

func profileLabel(p Profile) string { return string(p.Protocol) + "/" + p.QuestionID }

// Len 返回集合中的档案数。
func (s *ProfileSet) Len() int {
	if s == nil {
		return 0
	}
	return len(s.profiles)
}

// Profiles 返回全部档案（按协议、题号、类型升序）的副本。
func (s *ProfileSet) Profiles() []Profile {
	if s == nil || len(s.profiles) == 0 {
		return nil
	}
	return append([]Profile(nil), s.profiles...)
}

// SafeValue 返回问题 q 在协议 p 下已声明的安全值；没有匹配的档案时 ok 为 false。
// 没有题号/name 或标准类型未知的问题不会匹配任何档案。
func (s *ProfileSet) SafeValue(p domain.Protocol, q domain.Question) (domain.StandardValue, bool) {
	prof, ok := s.match(p, q)
	if !ok {
		return domain.StandardValue{}, false
	}
	return prof.Safe.Standard(prof.Kind), true
}

// SynthesisValue 返回问题 q 在协议 p 下可用于档案合成的安全值（ADR-0011）：仅当存在匹配的档案
// 且该档案开启了合成许可时 ok 为 true。匹配规则与 SafeValue 相同。
func (s *ProfileSet) SynthesisValue(p domain.Protocol, q domain.Question) (domain.StandardValue, bool) {
	prof, ok := s.match(p, q)
	if !ok || !prof.Synthesize {
		return domain.StandardValue{}, false
	}
	return prof.Safe.Standard(prof.Kind), true
}

func (s *ProfileSet) match(p domain.Protocol, q domain.Question) (Profile, bool) {
	if s == nil || q.ID == "" || q.Kind == "" {
		return Profile{}, false
	}
	i, ok := s.byKey[profileKey{p, q.ID, q.Kind}]
	if !ok {
		return Profile{}, false
	}
	prof := s.profiles[i]
	if prof.SourceType != "" && prof.SourceType != q.SourceType {
		return Profile{}, false
	}
	return prof, true
}
