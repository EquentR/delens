package fakeidp

import (
	"fmt"
	"os"
	"testing"
)

// TestLocalDevOIDC 是本机开发辅助：启动一个假 IdP 并打印连接信息后停住，
// 供手动联调 OIDC 流程使用。默认跳过，设置 DELENS_DEV_FAKEIDP=1 时才会运行（永不退出）。
func TestLocalDevOIDC(t *testing.T) {
	if os.Getenv("DELENS_DEV_FAKEIDP") == "" {
		t.Skip("本机联调辅助默认跳过；设置 DELENS_DEV_FAKEIDP=1 后手动运行")
	}
	s := New(t)
	fmt.Printf("DEV_OIDC_ISSUER=%s\nDEV_OIDC_CLIENT_ID=%s\nDEV_OIDC_CLIENT_SECRET=%s\n", s.Issuer(), s.ClientID, s.ClientSecret)
	select {}
}
