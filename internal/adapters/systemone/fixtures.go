package systemone

import (
	"embed"
	"io/fs"

	"github.com/EquentR/delens/internal/domain"
	"github.com/EquentR/delens/internal/fixture"
)

// Protocol 是 System One 协议标识，同时用作 fixture 的 protocol 字段。
const Protocol = domain.ProtocolSystemOne

//go:embed testdata/fixtures/*.json
var fixtureFS embed.FS

// Fixtures 加载并校验插件内嵌的 fixture 集合。
//
// fixture 全部为 doc-derived（源自官方 OpenAPI 示例），当前没有真实抓包（信息缺口 I-01），
// 因此不构成字节级兼容的依据。未核实的类型（box）与错误体保持 pending，不计入覆盖。
func Fixtures() (fixture.Set, error) {
	sub, err := fs.Sub(fixtureFS, "testdata/fixtures")
	if err != nil {
		return fixture.Set{}, err
	}
	return fixture.Load(sub)
}
