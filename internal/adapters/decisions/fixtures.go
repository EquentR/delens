package decisions

import (
	"embed"
	"io/fs"

	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/fixture"
)

// Protocol 是 Decisions 协议标识，同时用作 fixture 的 protocol 字段。
const Protocol = domain.ProtocolDecisions

//go:embed testdata/fixtures/*.json
var fixtureFS embed.FS

// Fixtures 加载并校验插件内嵌的 fixture 集合。
//
// fixture 全部为 doc-derived（源自 OpenAI 官方文档的示例与 schema），当前没有真实抓包
// （信息缺口 I-01），因此不构成字节级兼容的依据。错误体形状未核实，保持 pending。
func Fixtures() (fixture.Set, error) {
	sub, err := fs.Sub(fixtureFS, "testdata/fixtures")
	if err != nil {
		return fixture.Set{}, err
	}
	return fixture.Load(sub)
}
