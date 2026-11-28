package fixture

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
)

// Registry 汇集各协议插件注册的 fixture 集合，并回答覆盖率查询。
type Registry struct {
	mu       sync.RWMutex
	byID     map[string]Fixture
	byTarget map[target][]Fixture
}

type target struct {
	protocol     string
	questionType string
}

// NewRegistry 创建空注册表。
func NewRegistry() *Registry {
	return &Registry{
		byID:     map[string]Fixture{},
		byTarget: map[target][]Fixture{},
	}
}

// Register 注册一个集合。任何 fixture ID 与已注册的重复时整体拒绝，不产生部分注册。
func (r *Registry) Register(set Set) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	for _, f := range set.fixtures {
		if _, dup := r.byID[f.ID]; dup {
			return fmt.Errorf("fixture id %q 已被注册", f.ID)
		}
	}
	for _, f := range set.fixtures {
		r.byID[f.ID] = f
		t := target{f.Protocol, f.QuestionType}
		r.byTarget[t] = append(r.byTarget[t], f)
	}
	return nil
}

// Coverage 描述某协议某问题类型的 fixture 覆盖情况。
type Coverage struct {
	// Covered 为 true 当且仅当存在已验证的请求 fixture 与响应 fixture，
	// 且两者的出处等级都不低于查询的最小等级。
	Covered bool
	// Level 是请求与响应各自最高等级中较低者；缺少任一方时为空。
	// 即使 Covered 为 false 也如实报告实际达到的等级。
	Level Level
	// FixtureIDs 在 Covered 时列出满足最小等级的已验证请求/响应 fixture（已排序）。
	FixtureIDs []string
}

// Coverage 查询 protocol 下 questionType 的覆盖情况。pending 与 safe_response、error 类
// fixture 不参与覆盖判定。
func (r *Registry) Coverage(protocol, questionType string, min Level) Coverage {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.coverage(target{protocol, questionType}, min)
}

func (r *Registry) coverage(t target, min Level) Coverage {
	var bestReq, bestResp Level
	for _, f := range r.byTarget[t] {
		if f.Status != StatusVerified {
			continue
		}
		switch f.Kind {
		case KindRequest:
			if f.Provenance.Level.rank() > bestReq.rank() {
				bestReq = f.Provenance.Level
			}
		case KindResponse:
			if f.Provenance.Level.rank() > bestResp.rank() {
				bestResp = f.Provenance.Level
			}
		}
	}
	if bestReq == "" || bestResp == "" {
		return Coverage{}
	}

	level := bestReq
	if bestResp.rank() < level.rank() {
		level = bestResp
	}
	cov := Coverage{Level: level}
	if !level.AtLeast(min) {
		return cov
	}

	cov.Covered = true
	for _, f := range r.byTarget[t] {
		if f.Status == StatusVerified && (f.Kind == KindRequest || f.Kind == KindResponse) && f.Provenance.Level.AtLeast(min) {
			cov.FixtureIDs = append(cov.FixtureIDs, f.ID)
		}
	}
	sort.Strings(cov.FixtureIDs)
	return cov
}

// HasSafeResponse 判断 protocol 下 questionType 是否存在已验证、且出处等级不低于 min 的
// safe_response fixture。它独立于 Coverage：安全响应的存在是短路的必要条件之一，
// 但不改变请求/响应覆盖的判定。
func (r *Registry) HasSafeResponse(protocol, questionType string, min Level) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, f := range r.byTarget[target{protocol, questionType}] {
		if f.Kind == KindSafeResponse && f.Status == StatusVerified && f.Provenance.Level.AtLeast(min) {
			return true
		}
	}
	return false
}

// ReportEntry 是覆盖率报告中的一行。QuestionType 为空表示协议级 fixture（例如错误体）。
type ReportEntry struct {
	Protocol     string `json:"protocol"`
	QuestionType string `json:"questionType"`
	Covered      bool   `json:"covered"`
	Level        Level  `json:"level"`
	Verified     int    `json:"verified"`
	Pending      int    `json:"pending"`
}

// Report 是覆盖率报告，条目按协议、问题类型排序。
type Report struct {
	MinLevel Level         `json:"minLevel"`
	Entries  []ReportEntry `json:"entries"`
}

// Report 生成覆盖率报告，Covered 以 min 为最小出处等级判定。
func (r *Registry) Report(min Level) Report {
	r.mu.RLock()
	defer r.mu.RUnlock()

	rep := Report{MinLevel: min}
	for t, fs := range r.byTarget {
		e := ReportEntry{Protocol: t.protocol, QuestionType: t.questionType}
		for _, f := range fs {
			if f.Status == StatusVerified {
				e.Verified++
			} else {
				e.Pending++
			}
		}
		cov := r.coverage(t, min)
		e.Covered, e.Level = cov.Covered, cov.Level
		rep.Entries = append(rep.Entries, e)
	}
	sort.Slice(rep.Entries, func(i, j int) bool {
		a, b := rep.Entries[i], rep.Entries[j]
		if a.Protocol != b.Protocol {
			return a.Protocol < b.Protocol
		}
		return a.QuestionType < b.QuestionType
	})
	return rep
}

// JSON 返回机器可读的报告。
func (rep Report) JSON() []byte {
	b, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		// Report 只含基本类型，序列化不会失败。
		panic(err)
	}
	return b
}

// Text 返回可读的报告，明确标注 pending 与出处等级。
func (rep Report) Text() string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "Fixture 覆盖率报告（最小出处等级：%s）\n", rep.MinLevel)
	fmt.Fprintf(&sb, "%-14s %-14s %-8s %-12s %-9s %s\n", "协议", "问题类型", "覆盖", "等级", "verified", "pending")
	for _, e := range rep.Entries {
		qt := e.QuestionType
		if qt == "" {
			qt = "(协议级)"
		}
		covered := "否"
		if e.Covered {
			covered = "是"
		}
		level := string(e.Level)
		if level == "" {
			level = "-"
		}
		fmt.Fprintf(&sb, "%-14s %-14s %-8s %-12s %-9d %d\n", e.Protocol, qt, covered, level, e.Verified, e.Pending)
	}
	return sb.String()
}
