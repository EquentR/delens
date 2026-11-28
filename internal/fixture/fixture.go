// Package fixture 定义协议 fixture 的格式、加载与覆盖率查询。
//
// ADR-0002 要求只对有 fixture 覆盖的问题类型启用短路。本包把"是否覆盖"变成可测试、
// 可审计的机制：fixture 必须带出处（provenance），未核实的 fixture 标为 pending 且不计入覆盖。
// 本包只提供框架；具体协议的 fixture 内容由各协议插件自带。
package fixture

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Kind 是 fixture 的类别。
type Kind string

const (
	KindRequest      Kind = "request"
	KindResponse     Kind = "response"
	KindError        Kind = "error"
	KindSafeResponse Kind = "safe_response"
)

// Status 是 fixture 的核实状态。
type Status string

const (
	// StatusVerified 表示该 fixture 已核实，可计入覆盖。
	StatusVerified Status = "verified"
	// StatusPending 表示尚未核实，不计入覆盖。
	StatusPending Status = "pending"
)

// Level 是 fixture 的出处等级。
type Level string

const (
	// LevelDocDerived 表示源自官方文档示例。它不构成字节级兼容的依据。
	LevelDocDerived Level = "doc-derived"
	// LevelCaptured 表示来自脱敏后的真实请求/响应抓包。
	LevelCaptured Level = "captured"
)

func (l Level) rank() int {
	switch l {
	case LevelDocDerived:
		return 1
	case LevelCaptured:
		return 2
	default:
		return 0
	}
}

// Valid 判断等级是否为已知值。
func (l Level) Valid() bool { return l.rank() > 0 }

// AtLeast 判断 l 是否不低于 min。
func (l Level) AtLeast(min Level) bool { return l.rank() >= min.rank() }

// Provenance 记录 fixture 的出处。
type Provenance struct {
	Level       Level    `json:"level"`
	Sources     []string `json:"sources"`
	RetrievedAt string   `json:"retrievedAt"`
	Upstream    string   `json:"upstream,omitempty"`
}

// Fixture 是一个协议 fixture。
type Fixture struct {
	ID           string          `json:"id"`
	Protocol     string          `json:"protocol"`
	QuestionType string          `json:"questionType,omitempty"`
	Kind         Kind            `json:"kind"`
	Status       Status          `json:"status"`
	Provenance   Provenance      `json:"provenance"`
	Body         json.RawMessage `json:"body,omitempty"`
	ValueDomain  json.RawMessage `json:"valueDomain,omitempty"`
	Notes        string          `json:"notes,omitempty"`
}

var idPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)

// validate 返回该 fixture 的全部问题，路径为字段路径。
func (f Fixture) validate() []string {
	var issues []string
	if f.ID == "" {
		issues = append(issues, "字段 id 缺失")
	} else if !idPattern.MatchString(f.ID) {
		issues = append(issues, fmt.Sprintf("字段 id %q 非法（仅允许小写字母、数字、点、下划线、连字符）", f.ID))
	}
	if f.Protocol == "" {
		issues = append(issues, "字段 protocol 缺失")
	}
	switch f.Kind {
	case KindRequest, KindResponse, KindError, KindSafeResponse:
	default:
		issues = append(issues, fmt.Sprintf("字段 kind %q 非法", f.Kind))
	}
	if f.Kind != KindError && f.QuestionType == "" {
		issues = append(issues, "字段 questionType 缺失（仅 error 类 fixture 可省略）")
	}
	switch f.Status {
	case StatusVerified, StatusPending:
	default:
		issues = append(issues, fmt.Sprintf("字段 status %q 非法", f.Status))
	}
	if f.Status == StatusVerified && len(bytes.TrimSpace(f.Body)) == 0 {
		issues = append(issues, "已验证（verified）的 fixture 必须提供 body")
	}

	p := f.Provenance
	if !p.Level.Valid() {
		issues = append(issues, fmt.Sprintf("字段 provenance.level %q 非法或缺失（provenance 必填）", p.Level))
	}
	if len(p.Sources) == 0 {
		issues = append(issues, "字段 provenance.sources 不能为空")
	}
	for _, s := range p.Sources {
		if strings.TrimSpace(s) == "" {
			issues = append(issues, "字段 provenance.sources 含空项")
			break
		}
	}
	if _, err := time.Parse("2006-01-02", p.RetrievedAt); err != nil {
		issues = append(issues, fmt.Sprintf("字段 provenance.retrievedAt %q 必须是 YYYY-MM-DD", p.RetrievedAt))
	}
	return issues
}

// Set 是一组已通过校验的 fixture，按 ID 排序。
type Set struct {
	fixtures []Fixture
}

// All 返回集合中的全部 fixture（按 ID 排序的副本）。
func (s Set) All() []Fixture {
	out := make([]Fixture, len(s.fixtures))
	copy(out, s.fixtures)
	return out
}

// Load 从 fsys 递归读取全部 .json 文件，每个文件包含一个 fixture。
// 任一文件非法都会使整体失败，错误中包含文件路径与字段。
func Load(fsys fs.FS) (Set, error) {
	var (
		fixtures []Fixture
		errs     []error
		seen     = map[string]string{} // id -> 文件
	)

	walkErr := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || path.Ext(p) != ".json" {
			return nil
		}
		data, err := fs.ReadFile(fsys, p)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s：读取失败：%w", p, err))
			return nil
		}

		dec := json.NewDecoder(bytes.NewReader(data))
		dec.DisallowUnknownFields()
		var f Fixture
		if err := dec.Decode(&f); err != nil {
			errs = append(errs, fmt.Errorf("%s：解析失败：%w", p, err))
			return nil
		}
		if dec.More() {
			errs = append(errs, fmt.Errorf("%s：文件只能包含一个 fixture", p))
			return nil
		}
		if issues := f.validate(); len(issues) > 0 {
			for _, issue := range issues {
				errs = append(errs, fmt.Errorf("%s：%s", p, issue))
			}
			return nil
		}
		if prev, dup := seen[f.ID]; dup {
			errs = append(errs, fmt.Errorf("%s：fixture id %q 与 %s 重复", p, f.ID, prev))
			return nil
		}
		seen[f.ID] = p
		fixtures = append(fixtures, f)
		return nil
	})
	if walkErr != nil {
		errs = append(errs, walkErr)
	}
	if len(errs) > 0 {
		return Set{}, errors.Join(errs...)
	}

	sort.Slice(fixtures, func(i, j int) bool { return fixtures[i].ID < fixtures[j].ID })
	return Set{fixtures: fixtures}, nil
}

// LoadDir 从磁盘目录加载 fixture，主要用于测试。
func LoadDir(dir string) (Set, error) {
	return Load(os.DirFS(dir))
}
