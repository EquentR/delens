// Package archtest 以测试的方式强制包之间的 import 方向，防止核心与协议插件耦合、
// 防止出现包依赖环。规则与 docs/plans/phase-1-implementation.md 第 5.4 节保持一致。
package archtest

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

// Package 是一个 Go 包的 import 信息（仅非测试代码）。
type Package struct {
	ImportPath string
	Imports    []string
}

// Violation 是一条违反依赖方向规则的记录。From、To 均为相对模块根的路径。
type Violation struct {
	From   string
	To     string
	Reason string
}

func (v Violation) String() string {
	if v.To == "" {
		return fmt.Sprintf("%s：%s", v.From, v.Reason)
	}
	return fmt.Sprintf("%s 不得 import %s：%s", v.From, v.To, v.Reason)
}

// Rules 描述每个内部包允许 import 的内部包（相对模块根的路径）。
type Rules struct {
	// Allowed 的键是包路径，值是允许 import 的内部包。未出现在键中的内部包视为"未登记"。
	Allowed map[string][]string
	// Universal 是任何包都可以 import 的通用叶子包。
	Universal []string
}

// DefaultRules 返回第一阶段的包依赖规则。新增内部包时必须在此登记。
func DefaultRules() Rules {
	return Rules{
		Universal: []string{"internal/domain", "internal/trace"},
		Allowed: map[string][]string{
			// 叶子包：不依赖任何其他内部包。
			"internal/domain":   {},
			"internal/trace":    {},
			"internal/config":   {},
			"internal/logging":  {},
			"internal/fixture":  {},
			"internal/extract":  {},
			"internal/webui":    {},
			"internal/archtest": {},

			// 协议插件接口与实现。
			"internal/adapter":             {"internal/fixture"},
			"internal/adapter/adaptertest": {"internal/adapter", "internal/fixture"},
			// 合成协议替身：既验证套件，也供路由等任务编排测试。
			"internal/adapter/adaptertest/fakeadapter": {"internal/adapter", "internal/adapter/adaptertest", "internal/fixture"},
			"internal/adapters/systemone":              {"internal/adapter", "internal/fixture", "internal/extract"}, // ADR-0004 A.1：插件不得 import risk
			"internal/adapters/decisions":              {"internal/adapter", "internal/fixture", "internal/extract"}, // 同上
			// 插件的公共父目录：只有文档与外部测试包 adapters_test（跨协议往返矩阵）。测试 import 不受
			// 本规则检查，这是唯一允许同时 import 两个插件的位置；非测试代码不得 import 任何内部包。
			"internal/adapters": {},

			// 核心业务包：不得 import 任何 adapters/*。
			"internal/rules":    {},
			"internal/risk":     {},
			"internal/snapshot": {"internal/rules", "internal/risk"}, // TASK-13：快照同时包含规则匹配器、分类索引与问题档案集
			// 叶子级能力包：调用方密钥与凭证加解密原语，不依赖其他内部包。
			"internal/callerkey": {},
			"internal/secrets":   {},
			// TASK-14：注入与回填执行；snapshot 提供分类索引，audit 的 QuestionResult 是出参类型
			"internal/custom":          {"internal/risk", "internal/adapter", "internal/snapshot", "internal/audit"},
			"internal/upstream":        {},
			"internal/store":           {"internal/rules", "internal/risk"}, // TASK-10/13：仓库在写入时用 rules/risk 校验；二者本身不得 import store
			"internal/store/storetest": {"internal/store"},
			// TASK-10：热更新监听器；rules 经 snapshot.Input 间接传递，不直接 import。
			// store 用于公开的 ConfigStore 适配器（阶段 5d：取代各使用方复制的 storeSource 适配器）。
			"internal/reload":    {"internal/snapshot", "internal/store"},
			"internal/audit":     {"internal/store"},
			"internal/auditgc":   {"internal/store"},
			"internal/telemetry": {"internal/audit"},
			// TASK-17：extract 用于抽取文本，fixture 仅用 Level 类型；custom 是注入/回填的直接实现，
			// 路由以 custom.Plan 具体类型传递计划（阶段 5 消除 Data any 黑袋）。
			"internal/router":       {"internal/upstream", "internal/audit", "internal/telemetry", "internal/adapter", "internal/snapshot", "internal/extract", "internal/fixture", "internal/custom"},
			"internal/auth":         {"internal/store", "internal/secrets"}, // secrets：加密原语统一（OIDC Crypto 委托 secrets.Cipher）
			"internal/auth/fakeidp": {},                                     // 测试辅助：假 OIDC 提供方，仅依赖标准库

			// 装配层。
			"internal/gateway": {
				"internal/router", "internal/custom", "internal/adapter", "internal/snapshot",
				"internal/extract", "internal/upstream", "internal/audit", "internal/telemetry", "internal/callerkey",
			},
			"internal/server": {"internal/gateway", "internal/auth", "internal/webui", "internal/config"},
			// 管理控制台 API：复用 store 仓储、auth 会话中间件、callerkey/upstream/secrets/telemetry 能力与 rules/risk 配置类型。
			"internal/adminapi": {"internal/store", "internal/auth", "internal/callerkey", "internal/upstream", "internal/secrets", "internal/telemetry", "internal/rules", "internal/risk"},

			// 测试专用包（无非测试代码，非测试 import 为空）。
			"internal/benchmark": {}, // 基准脚手架，只含 _test.go，不引入任何非测试依赖
			// internal/acceptance 只含 //go:build integration 的 _test.go，
			// 无标签时不被 go list 收录，故无需在此注册。
		},
	}
}

// Check 检查 pkgs 的内部 import 是否符合规则。modulePath 是 go.mod 中的模块路径。
// 只检查 internal/ 下的包；标准库与第三方依赖被忽略。
func Check(modulePath string, pkgs []Package, rules Rules) []Violation {
	universal := toSet(rules.Universal)
	prefix := modulePath + "/"

	var out []Violation
	for _, p := range pkgs {
		from := strings.TrimPrefix(p.ImportPath, prefix)
		if !strings.HasPrefix(from, "internal/") {
			continue
		}
		allowed, registered := rules.Allowed[from]
		if !registered {
			out = append(out, Violation{From: from, Reason: "包未登记，请在 archtest.DefaultRules 中声明其允许依赖的内部包"})
			continue
		}
		allowedSet := toSet(allowed)
		for _, imp := range p.Imports {
			if !strings.HasPrefix(imp, prefix) {
				continue
			}
			to := strings.TrimPrefix(imp, prefix)
			if !strings.HasPrefix(to, "internal/") || to == from {
				continue
			}
			if _, ok := universal[to]; ok {
				continue
			}
			if _, ok := allowedSet[to]; ok {
				continue
			}
			out = append(out, Violation{From: from, To: to, Reason: "违反包依赖方向规则"})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].From != out[j].From {
			return out[i].From < out[j].From
		}
		return out[i].To < out[j].To
	})
	return out
}

// ModuleRoot 从当前目录向上查找包含 go.mod 的目录。
func ModuleRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errors.New("未找到 go.mod")
		}
		dir = parent
	}
}

// ListPackages 用 `go list` 列出 root 模块 internal/ 下所有包的非测试 import。
func ListPackages(root string) (modulePath string, pkgs []Package, err error) {
	modOut, err := goCmd(root, "list", "-m")
	if err != nil {
		return "", nil, err
	}
	modulePath = strings.TrimSpace(string(modOut))

	out, err := goCmd(root, "list", "-json=ImportPath,Imports", "./internal/...")
	if err != nil {
		return "", nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(out))
	for {
		var p Package
		if err := dec.Decode(&p); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return "", nil, fmt.Errorf("解析 go list 输出失败：%w", err)
		}
		pkgs = append(pkgs, p)
	}
	return modulePath, pkgs, nil
}

func goCmd(dir string, args ...string) ([]byte, error) {
	cmd := exec.Command("go", args...)
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("go %s 失败：%w\n%s", strings.Join(args, " "), err, stderr.String())
	}
	return out, nil
}

func toSet(s []string) map[string]struct{} {
	m := make(map[string]struct{}, len(s))
	for _, v := range s {
		m[v] = struct{}{}
	}
	return m
}
