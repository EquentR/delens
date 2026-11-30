package domain_test

import (
	"testing"

	"github.com/EquentR/delens/internal/domain"
)

func TestInjectedID(t *testing.T) {
	if got := domain.InjectedID("fraud_risk"); got != "__delens_fraud_risk" {
		t.Fatalf("InjectedID = %q", got)
	}
}

func TestIsInjectedID(t *testing.T) {
	cases := map[string]bool{
		"__delens_fraud": true,
		"__delens_":      true,
		"q1":             false,
		"":               false,
		"_delens_x":      false,
		"x__delens_":     false,
	}
	for id, want := range cases {
		if got := domain.IsInjectedID(id); got != want {
			t.Errorf("IsInjectedID(%q) = %v，期望 %v", id, got, want)
		}
	}
}

func TestInjectedCode(t *testing.T) {
	code, ok := domain.InjectedCode("__delens_fraud_risk")
	if !ok || code != "fraud_risk" {
		t.Fatalf("InjectedCode = %q, %v", code, ok)
	}
	if _, ok := domain.InjectedCode("q1"); ok {
		t.Fatal("非注入题号不应解析出 code")
	}
}

func TestRouteEnumsAreDistinct(t *testing.T) {
	states := []domain.RouteState{
		domain.RouteHitUpstream, domain.RouteMissSampledUpstream, domain.RouteMissBypass,
		domain.RouteMissForward, domain.RouteUpstreamFallback,
	}
	seen := map[domain.RouteState]bool{}
	for _, s := range states {
		if s == "" || seen[s] {
			t.Fatalf("路由状态重复或为空：%q", s)
		}
		seen[s] = true
	}
	if len(states) != 5 {
		t.Fatalf("路由状态应为五态，实际 %d", len(states))
	}

	reasons := []domain.RouteReason{
		domain.ReasonUnknownQuestionType, domain.ReasonSafeValueUndeclared, domain.ReasonExtractTruncated,
		domain.ReasonUnsupportedFeature, domain.ReasonUnparseable, domain.ReasonInjectionSkipped,
	}
	seenR := map[domain.RouteReason]bool{}
	for _, r := range reasons {
		if r == "" || seenR[r] {
			t.Fatalf("原因码重复或为空：%q", r)
		}
		seenR[r] = true
	}
}

func TestInjectionModeValidation(t *testing.T) {
	if !domain.ValidInjectionMode(domain.InjectionModeAppend) {
		t.Fatal("append 应为合法注入模式")
	}
	if !domain.ValidInjectionMode(domain.InjectionModeReplace) {
		t.Fatal("replace 应为合法注入模式")
	}
	if domain.ValidInjectionMode("") || domain.ValidInjectionMode("hybrid") {
		t.Fatal("非法注入模式应返回 false")
	}
	q := domain.Question{ID: "q1", Kind: domain.KindOrdinal, LevelCount: 4, OptionCount: 0}
	if q.LevelCount != 4 || q.OptionCount != 0 {
		t.Fatalf("Question 应支持 OptionCount/LevelCount，实际：%+v", q)
	}
}
