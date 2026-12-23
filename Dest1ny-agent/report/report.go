// Package report renders an assessment into a shareable Markdown document.
//
// A pentest deliverable is not a list of tool output: it is a ranked set of
// findings, each with evidence a reviewer can replay. This package turns the
// board's findings plus its fact trail into such a document, and makes the
// dispositions explicit — confirmed findings first, dismissed phenomena listed
// so the reader can see what was ruled out and why.
package report

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/destiny/destiny-agent/core"
)

// Document is the input to rendering.
type Document struct {
	Task      core.Task
	Findings  []core.Finding
	Facts     []core.Fact
	StartedAt time.Time
	EndedAt   time.Time
}

// Render produces a Markdown report.
func Render(d Document) string {
	var b strings.Builder

	b.WriteString("# 安全评估报告\n\n")
	fmt.Fprintf(&b, "**目标**：%s\n\n", d.Task.Objective)
	if d.Task.Scope != nil && len(d.Task.Scope.Targets) > 0 {
		fmt.Fprintf(&b, "**授权范围**：%s\n\n", strings.Join(d.Task.Scope.Targets, ", "))
		if len(d.Task.Scope.Exclude) > 0 {
			fmt.Fprintf(&b, "**排除**：%s\n\n", strings.Join(d.Task.Scope.Exclude, ", "))
		}
		if d.Task.Scope.AuthorisedBy != "" {
			fmt.Fprintf(&b, "**授权方**：%s\n\n", d.Task.Scope.AuthorisedBy)
		}
		if len(d.Task.Scope.RedLines) > 0 {
			fmt.Fprintf(&b, "**红线**：%s\n\n", strings.Join(d.Task.Scope.RedLines, "；"))
		}
	}
	if !d.StartedAt.IsZero() {
		fmt.Fprintf(&b, "**评估时间**：%s", d.StartedAt.Format("2006-01-02 15:04"))
		if !d.EndedAt.IsZero() {
			fmt.Fprintf(&b, " — %s", d.EndedAt.Format("15:04"))
		}
		b.WriteString("\n\n")
	}

	confirmed, dismissed := split(d.Findings)
	b.WriteString("## 摘要\n\n")
	fmt.Fprintf(&b, "- 确认漏洞：**%d** 个\n", len(confirmed))
	fmt.Fprintf(&b, "- 已排除现象：%d 个\n", len(dismissed))
	fmt.Fprintf(&b, "- 记录事实：%d 条\n\n", len(d.Facts))

	if len(confirmed) > 0 {
		b.WriteString("| 严重度 | 漏洞 | 目标 |\n|---|---|---|\n")
		for _, f := range confirmed {
			fmt.Fprintf(&b, "| %s | %s | %s |\n", strings.ToUpper(f.Severity), esc(f.Title), esc(f.Target))
		}
		b.WriteString("\n")
	}

	b.WriteString("## 漏洞详情\n\n")
	if len(confirmed) == 0 {
		b.WriteString("本次评估未确认可利用漏洞。\n\n")
	}
	for i, f := range confirmed {
		fmt.Fprintf(&b, "### %d. %s\n\n", i+1, f.Title)
		fmt.Fprintf(&b, "- **严重度**：%s\n", strings.ToUpper(f.Severity))
		if f.Category != "" {
			fmt.Fprintf(&b, "- **分类**：%s\n", f.Category)
		}
		fmt.Fprintf(&b, "- **目标**：`%s`\n", f.Target)
		if f.Reason != "" {
			fmt.Fprintf(&b, "- **复核结论**：%s\n", f.Reason)
		}
		b.WriteString("\n**影响**\n\n")
		b.WriteString(indent(f.Impact))
		b.WriteString("\n**证据**\n\n")
		b.WriteString(code(f.Evidence))
		b.WriteString("\n**复现步骤**\n\n")
		b.WriteString(code(f.Reproduction))
		if f.Fix != "" {
			b.WriteString("\n**修复建议**\n\n")
			b.WriteString(indent(f.Fix))
		}
		b.WriteString("\n---\n\n")
	}

	if len(dismissed) > 0 {
		b.WriteString("## 已排除项（现象，非漏洞）\n\n")
		b.WriteString("以下问题被记录但未确认为漏洞。列出是为了说明评估覆盖面，避免重复报告。\n\n")
		b.WriteString("| 标题 | 目标 | 排除原因 |\n|---|---|---|\n")
		for _, f := range dismissed {
			fmt.Fprintf(&b, "| %s | %s | %s |\n", esc(f.Title), esc(f.Target), esc(f.Reason))
		}
		b.WriteString("\n")
	}

	if len(d.Facts) > 0 {
		b.WriteString("## 附录：评估事实\n\n")
		for _, f := range d.Facts {
			src := f.Source
			if src == "origin" || src == "goal" {
				continue
			}
			fmt.Fprintf(&b, "- %s\n", esc(clip(f.Description, 300)))
		}
		b.WriteString("\n")
	}

	b.WriteString("\n---\n\n> 本报告由隐盾安全 Agent 自动生成。所有确认项均经过证据复核；")
	b.WriteString("未通过复核的现象已列入「已排除项」。结论以人工复核为准。\n")
	return b.String()
}

func split(all []core.Finding) (confirmed, dismissed []core.Finding) {
	for _, f := range all {
		if f.Status == core.FindingConfirmed {
			confirmed = append(confirmed, f)
		} else if f.Status == core.FindingDismissed {
			dismissed = append(dismissed, f)
		}
	}
	rank := map[string]int{
		core.SeverityCritical: 0, core.SeverityHigh: 1, core.SeverityMedium: 2,
		core.SeverityLow: 3, core.SeverityInfo: 4,
	}
	sort.SliceStable(confirmed, func(i, j int) bool { return rank[confirmed[i].Severity] < rank[confirmed[j].Severity] })
	sort.SliceStable(dismissed, func(i, j int) bool { return dismissed[i].Title < dismissed[j].Title })
	return
}

func code(s string) string { return "```\n" + strings.TrimSpace(s) + "\n```\n" }

func indent(s string) string { return strings.TrimSpace(s) + "\n" }

func esc(s string) string {
	s = strings.ReplaceAll(s, "|", "\\|")
	return strings.ReplaceAll(s, "\n", " ")
}

func clip(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= n {
		return string(r)
	}
	return string(r[:n]) + "…"
}
