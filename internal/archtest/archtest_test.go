package archtest_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/EquentR/delens/internal/archtest"
)

const mod = "github.com/EquentR/delens"

func pkg(path string, imports ...string) archtest.Package {
	full := make([]string, 0, len(imports))
	for _, i := range imports {
		full = append(full, mod+"/"+i)
	}
	return archtest.Package{ImportPath: mod + "/" + path, Imports: full}
}

func TestCheck_合规的依赖方向通过(t *testing.T) {
	pkgs := []archtest.Package{
		pkg("internal/domain"),
		pkg("internal/risk", "internal/domain"),
		pkg("internal/adapter", "internal/domain", "internal/fixture"),
		pkg("internal/fixture"),
	}
	assert.Empty(t, archtest.Check(mod, pkgs, archtest.DefaultRules()))
}

func TestCheck_忽略外部依赖与标准库(t *testing.T) {
	pkgs := []archtest.Package{{
		ImportPath: mod + "/internal/domain",
		Imports:    []string{"fmt", "github.com/gin-gonic/gin"},
	}}
	assert.Empty(t, archtest.Check(mod, pkgs, archtest.DefaultRules()))
}

func TestCheck_核心包import插件包被拒绝(t *testing.T) {
	pkgs := []archtest.Package{
		pkg("internal/router", "internal/adapters/systemone"),
	}
	v := archtest.Check(mod, pkgs, archtest.DefaultRules())
	require.Len(t, v, 1)
	assert.Equal(t, "internal/router", v[0].From)
	assert.Equal(t, "internal/adapters/systemone", v[0].To)
	assert.Contains(t, v[0].String(), "internal/router")
	assert.Contains(t, v[0].String(), "internal/adapters/systemone")
}

func TestCheck_插件之间互相import被拒绝(t *testing.T) {
	pkgs := []archtest.Package{
		pkg("internal/adapters/decisions", "internal/adapters/systemone"),
	}
	assert.Len(t, archtest.Check(mod, pkgs, archtest.DefaultRules()), 1)
}

func TestCheck_叶子包不得依赖其他内部包(t *testing.T) {
	for _, leaf := range []string{"domain", "fixture", "extract", "config", "trace"} {
		pkgs := []archtest.Package{pkg("internal/"+leaf, "internal/risk")}
		assert.Len(t, archtest.Check(mod, pkgs, archtest.DefaultRules()), 1, leaf)
	}
}

func TestCheck_domain与trace是通用叶子可被任意包引用(t *testing.T) {
	pkgs := []archtest.Package{
		pkg("internal/upstream", "internal/domain", "internal/trace"),
	}
	assert.Empty(t, archtest.Check(mod, pkgs, archtest.DefaultRules()))
}

func TestCheck_未登记的包被报告(t *testing.T) {
	pkgs := []archtest.Package{pkg("internal/newthing")}
	v := archtest.Check(mod, pkgs, archtest.DefaultRules())
	require.Len(t, v, 1)
	assert.Contains(t, v[0].String(), "未登记")
}

func TestCheck_允许同包子路径引用自身与测试套件(t *testing.T) {
	pkgs := []archtest.Package{
		pkg("internal/adapter/adaptertest", "internal/adapter", "internal/domain"),
	}
	assert.Empty(t, archtest.Check(mod, pkgs, archtest.DefaultRules()))
}

// TestRepoArchitecture 对真实仓库的包依赖执行规则。
func TestRepoArchitecture(t *testing.T) {
	root, err := archtest.ModuleRoot()
	require.NoError(t, err)
	modPath, pkgs, err := archtest.ListPackages(root)
	require.NoError(t, err)

	violations := archtest.Check(modPath, pkgs, archtest.DefaultRules())
	for _, v := range violations {
		t.Error(v.String())
	}
}

func TestCheck_分阶段约束与包边界收紧(t *testing.T) {
	cases := []struct {
		name string
		from string
		to   string
	}{
		{"snapshot 在 TASK-13 之前不得依赖 risk", "internal/snapshot", "internal/risk"},
		{"router 只能经 snapshot 访问规则", "internal/router", "internal/rules"},
		{"router 不得依赖 risk", "internal/router", "internal/risk"},
		{"gateway 不得直接依赖 rules", "internal/gateway", "internal/rules"},
		{"gateway 不得直接依赖 risk", "internal/gateway", "internal/risk"},
		{"rules 不得依赖 risk", "internal/rules", "internal/risk"},
		{"rules 不得依赖 store", "internal/rules", "internal/store"},
		{"reload 不得直接依赖 store", "internal/reload", "internal/store"},
		{"store 不得依赖 snapshot", "internal/store", "internal/snapshot"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v := archtest.Check(mod, []archtest.Package{pkg(tc.from, tc.to)}, archtest.DefaultRules())
			require.Len(t, v, 1)
			assert.Equal(t, tc.to, v[0].To)
		})
	}
}
