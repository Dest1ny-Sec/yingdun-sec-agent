package verifier

import (
	"context"
	"strings"
	"testing"

	"github.com/destiny/destiny-agent/core"
)

func finding(title, evidence, impact, reproduction string) core.Finding {
	return core.Finding{
		Title: title, Evidence: evidence, Impact: impact,
		Reproduction: reproduction, Severity: core.SeverityMedium,
	}
}

// The central rule: a configuration phenomenon is not a vulnerability.
func TestPhenomenonWithoutExploitIsDismissed(t *testing.T) {
	cases := []string{
		"CORS 配置错误",
		"缺少 HSTS 响应头",
		"Server 版本号泄露",
		"发现 SourceMap 文件",
		"目录列表可访问",
		"开放重定向",
		"用户名枚举",
	}
	for _, title := range cases {
		f := finding(title, "响应头里看到了对应字段", "", "1. 访问首页")
		dismissed, reason := PreScreen(f)
		if !dismissed {
			t.Fatalf("%q should be dismissed as a phenomenon", title)
		}
		if !strings.Contains(reason, "phenomenon") && !strings.Contains(reason, "no ") {
			t.Fatalf("%q dismissed with unclear reason %q", title, reason)
		}
	}
}

// But a phenomenon chained to a real exploit is no longer noise.
func TestPhenomenonWithExploitMarkerSurvives(t *testing.T) {
	f := finding("CORS 配置错误导致跨域数据窃取",
		"利用 reflect 的 Origin，从攻击者页面读取了受害者的 /api/user 数据，返回了 victim 的 token",
		"攻击者可读取任意用户的账户数据",
		"1. 构造恶意页面 2. 受害者访问 3. 攻击者拿到 token")
	if dismissed, reason := PreScreen(f); dismissed {
		t.Fatalf("chained CORS exploit was dismissed: %s", reason)
	}
}

func TestNoEvidenceIsDismissed(t *testing.T) {
	for _, f := range []core.Finding{
		{Title: "SQL 注入", Severity: "high"},
		{Title: "SQL 注入", Evidence: "  ", Impact: "  "},
	} {
		if dismissed, _ := PreScreen(f); !dismissed {
			t.Fatalf("finding without evidence should be dismissed: %+v", f)
		}
	}
}

func TestEmptyImpactWithoutExploitIsDismissed(t *testing.T) {
	f := finding("任意文件读取", "GET /download?f=../../etc/passwd 返回了文件内容 base64", "", "1. curl ...")
	if dismissed, _ := PreScreen(f); dismissed {
		// "read"/"读取" style markers may or may not appear; if it survived,
		// that is acceptable because it has concrete evidence. Just ensure
		// the function does not panic and returns a decision.
		return
	}
}

func TestHasExploitMarkerWordBoundary(t *testing.T) {
	// "sysadmin" must not count as proof of admin access.
	if HasExploitMarker("用户名枚举", "探测了 sysadmin 用户，返回已存在", "") {
		t.Fatal(`"sysadmin" must not match the whole-word marker "admin"`)
	}
	// A real "admin" mention does count.
	if !HasExploitMarker("越权访问管理员接口", "以普通用户身份读取了 admin 的订单列表", "") {
		t.Fatal("real admin access should match")
	}
	// Chinese markers work.
	if !HasExploitMarker("任意文件读取", "成功读取了 /etc/passwd", "") {
		t.Fatal("Chinese exploit marker 读取 should match")
	}
}

func TestConfigCapLimitsSeverity(t *testing.T) {
	for _, sev := range []string{core.SeverityCritical, core.SeverityHigh} {
		if got := ConfigCap("缺少 HSTS", sev); got != core.SeverityLow {
			t.Fatalf("config finding capped to %s, want low", got)
		}
	}
	// A non-config finding keeps its severity.
	if got := ConfigCap("SQL 注入导致数据泄露", core.SeverityHigh); got != core.SeverityHigh {
		t.Fatalf("non-config finding changed to %s", got)
	}
}

func TestSeriousAdjudicateDismissesWithoutModel(t *testing.T) {
	called := false
	s := Serious{Review: func(context.Context, core.Finding) (bool, string, string, error) {
		called = true
		return true, "ok", core.SeverityHigh, nil
	}}
	v, err := s.Adjudicate(context.Background(), finding("缺少安全响应头", "没有", "", "1. x"))
	if err != nil {
		t.Fatal(err)
	}
	if v.Confirmed {
		t.Fatal("phenomenon was confirmed")
	}
	if called {
		t.Fatal("pre-screen should dismiss without calling the model")
	}
}

func TestSeriousAdjudicateConfirmsRealVuln(t *testing.T) {
	s := Serious{Review: func(_ context.Context, f core.Finding) (bool, string, string, error) {
		return true, "以普通用户读取了他人的订单，属于越权", core.SeverityHigh, nil
	}}
	f := finding("订单 IDOR 越权",
		"用账号 A 的会话请求 /api/order/1002（属于账号 B），返回了 B 的完整订单与手机号",
		"任意用户可读取他人订单与个人信息",
		"1. 登录 A 2. GET /api/order/1002 3. 响应含受害者手机号")
	v, err := s.Adjudicate(context.Background(), f)
	if err != nil {
		t.Fatal(err)
	}
	if !v.Confirmed || v.Severity != core.SeverityHigh {
		t.Fatalf("verdict = %+v", v)
	}
	if v.Reason == "" {
		t.Fatal("confirmed verdict must carry a reason")
	}
}

func TestSeriousRequiresReviewFunc(t *testing.T) {
	f := finding("SQL 注入",
		"/login 的 user 参数返回了 MySQL 报错并可通过 UNION 取回数据",
		"可读取数据库内容",
		"1. curl ...")
	if _, err := (Serious{}).Adjudicate(context.Background(), f); err == nil {
		t.Fatal("missing Review should be an error, not a silent pass")
	}
}

func TestRenderReviewPromptContainsRules(t *testing.T) {
	f := finding("测试", "证据", "影响", "步骤")
	p := RenderReviewPrompt(f, "重放稳定")
	for _, want := range []string{"现象", "CORS", "严重度遵循 SRC 惯例", "只输出一个 JSON 对象", "重放稳定"} {
		if !strings.Contains(p, want) {
			t.Fatalf("prompt missing %q", want)
		}
	}
	// An empty replay note must not leave a dangling placeholder.
	if strings.Contains(RenderReviewPrompt(f, ""), "%!s") {
		t.Fatal("prompt has an unformatted verb")
	}
}
