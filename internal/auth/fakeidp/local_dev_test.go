package fakeidp

import (
 "fmt"
 "testing"
)

func TestLocalDevOIDC(t *testing.T) {
 s := New(t)
 fmt.Printf("DEV_OIDC_ISSUER=%s\nDEV_OIDC_CLIENT_ID=%s\nDEV_OIDC_CLIENT_SECRET=%s\n", s.Issuer(), s.ClientID, s.ClientSecret)
 select {}
}
