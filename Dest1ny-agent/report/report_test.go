package report

import (
	"strings"
	"testing"
	"time"

	"github.com/destiny/destiny-agent/core"
)

func doc() Document {
	return Document{
		Task: core.Task{
			Objective: "评估 target.example.com",
			Scope: &core.Scope{
				Targets:      []string{"https://target.example.com"},
				Exclude:      []string{"https://target.example.com/pay"},
				RedLines:     []string{"禁止 DoS"},
				AuthorisedBy: "安全负责人",
			},
		},
		Findings: []core.Finding{
			{
				Title: "订单 IDOR 越权", Severity: core.SeverityHigh, Status: core.FindingConfirmed,
				Target: "https://t/api/order/1002", Category: "idor",
				Evidence: "GET /api/order/1002 返回受害者手机号", Impact: "任意用户可读他人订单",
				Reproduction: "1. 登录A\n2. GET /api/order/1002", Fix: "校验订单归属", Reason: "实际读取到了他人数据",
			},
			{
				Title: "缺少 HSTS", Severity: core.SeverityInfo, Status: core.FindingDismissed,
				Target: "https://t", Reason: "configuration phenomenon without demonstrated exploit",
			},
			{
				Title: "SQL 注入", Severity: core.SeverityCritical, Status: core.FindingConfirmed,
				Target: "https://t/login", Evidence: "UNION 取回数据", Impact: "拖库",
				Reproduction: "1. curl", Reason: "可执行注入",
			},
		},
		Facts: []core.Fact{
			{Source: "origin", Description: "origin"},
			{Source: "intent:x", Description: "发现 /api/order 接口"},
		},
		StartedAt: time.Date(2026, 11, 22, 10, 0, 0, 0, time.UTC),
		EndedAt:   time.Date(2026, 11, 22, 11, 30, 0, 0, time.UTC),
	}
}

func TestRenderContainsKeySections(t *testing.T) {
	md := Render(doc())
	for _, want := range []string{
		"# 安全评估报告", "授权范围", "摘要", "漏洞详情", "已排除项",
		"订单 IDOR 越权", "SQL 注入", "缺少 HSTS", "修复建议", "附录：评估事实",
	} {
		if !strings.Contains(md, want) {
			t.Fatalf("report missing %q", want)
		}
	}
}

func TestConfirmedSortedBySeverity(t *testing.T) {
	md := Render(doc())
	crit := strings.Index(md, "SQL 注入")
	high := strings.Index(md, "订单 IDOR 越权")
	if crit < 0 || high < 0 || crit > high {
		t.Fatal("critical finding should be listed before high")
	}
}

func TestDismissedListedSeparately(t *testing.T) {
	md := Render(doc())
	i := strings.Index(md, "已排除项")
	if i < 0 {
		t.Fatal("missing dismissed section")
	}
	if !strings.Contains(md[i:], "缺少 HSTS") {
		t.Fatal("dismissed finding not listed under 已排除项")
	}
	// A dismissed item must not appear in the confirm table.
	table := md[:i]
	if strings.Contains(table, "| 缺少 HSTS") {
		t.Fatal("dismissed finding leaked into the confirmed table")
	}
}

func TestNoFindingsSaysSo(t *testing.T) {
	d := doc()
	d.Findings = nil
	md := Render(d)
	if !strings.Contains(md, "未确认可利用漏洞") {
		t.Fatal("empty report should state that no vulnerability was confirmed")
	}
}

func TestPipeEscaping(t *testing.T) {
	d := Document{Findings: []core.Finding{{
		Title: "a|b", Severity: core.SeverityLow, Status: core.FindingConfirmed,
		Target: "t|x", Evidence: "e", Impact: "i", Reproduction: "r",
	}}}
	md := Render(d)
	if strings.Contains(md, "| a|b |") {
		t.Fatal("pipe in title was not escaped and breaks the table")
	}
}
