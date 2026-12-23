// Package verifier — SRC adjudication (pentest mode).
//
// The mechanical checker lives in verifier.go. This file adds the
// "phenomenon vs real vulnerability" gate: configuration noise is dismissed
// unless the evidence demonstrates an actual attack result. Distilled from
// yingdun's verifier.py (_REJECT_HINTS / _EXPLOIT_MARKERS / VERIFY_PROMPT).
package verifier

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/destiny/destiny-agent/core"
)

// ---------------------------------------------------------------------------
// SRC adjudication: phenomenon vs. real vulnerability
// ---------------------------------------------------------------------------

// phenomenonHints are issues that SRC programs reject outright *on their own*.
// They are a hard pre-filter applied before any model call, so a weak model
// cannot push scanner noise through. Note what is deliberately absent:
// "internal system reachable" is NOT here — reaching an internal system from
// the internet is reportable IF the tester demonstrated access to data.
var phenomenonHints = []string{
	"cors", "access-control-allow-origin", "missing security header",
	"security header", "hsts", "strict-transport-security", "x-frame-options",
	"x-content-type-options", "tls", "ssl", "http accepted",
	"plain http", "version disclosure", "version leak", "server version",
	"source map", "sourcemap", "self-xss", "open redirect", "rate limit",
	"rate limiting", "directory listing", "directory index", "favicon",
	"user enumeration", "account enumeration", "username enumeration",
	// 中文同义表述：告警/报告多用中文，缺了这些会漏判成"漏洞"
	"账号枚举", "用户枚举", "用户名枚举",
	"版本号", "版本泄露", "版本信息", "指纹", "技术栈",
	"目录遍历", "目录浏览", "目录列表",
	"开放重定向", "跳转", "限流", "频率限制",
	"安全响应头", "响应头缺失", "明文传输", "明文 http", "缺少 hsts",
	"源码泄露", "sourcemap 泄露", "self-xss", "自 xss",
}

// exploitMarkers are words that indicate the evidence shows an actual attack
// result rather than a configuration observation.
var exploitMarkers = []string{
	"accessed", "extracted", "exfiltrated", "read", "bypass", "bypassed",
	"executed", "command", "shell", "token", "jwt", "session", "data of",
	"other user", "admin", "200 ok with", "returned the", "leaked the",
	"contains the", "disclosed the",
	"读取", "获取", "绕过", "执行", "越权", "拿到", "提取", "窃取",
}

// wordBoundaryMarkers must match as whole words. "admin" inside "sysadmin"
// is just an account name in enumeration evidence, not proof of access.
var wordBoundaryMarkers = map[string]bool{"admin": true}

// HasExploitMarker reports whether the finding's text carries an exploit
// marker. "admin" is matched as a whole word so probing 'sysadmin' usernames
// never counts as evidence of privileged access.
func HasExploitMarker(title, evidence, impact string) bool {
	// Deliberately excludes the title: a phenomenon's own title often
	// contains words like "泄露" or "泄漏", which would otherwise
	// self-validate a configuration finding as an exploit.
	_ = title
	text := strings.ToLower(evidence + "\n" + impact)
	for _, m := range exploitMarkers {
		if wordBoundaryMarkers[m] {
			if regexp.MustCompile(`\b` + regexp.QuoteMeta(m) + `\b`).MatchString(text) {
				return true
			}
			continue
		}
		if strings.Contains(text, m) {
			return true
		}
	}
	return false
}

// LooksLikePhenomenon reports whether the title matches a known
// non-vulnerability phenomenon.
func LooksLikePhenomenon(title string) bool {
	low := strings.ToLower(title)
	for _, h := range phenomenonHints {
		if strings.Contains(low, h) {
			return true
		}
	}
	return false
}

// ConfigCap caps severity for configuration-flavoured findings: a config
// issue is at most Low, per SRC norms.
func ConfigCap(title, sev string) string {
	if LooksLikePhenomenon(title) {
		if sev == core.SeverityCritical || sev == core.SeverityHigh {
			return core.SeverityLow
		}
	}
	return sev
}

// PreScreen is the deterministic first pass. It dismisses obvious phenomena
// without spending a model call, and forces config-flavoured findings down to
// Low. It never confirms anything — confirmation requires evidence review.
//
// Returns (dismissed, reason).
func PreScreen(f core.Finding) (bool, string) {
	title := strings.TrimSpace(f.Title)
	evidence := f.Evidence + "\n" + f.Reproduction
	impact := f.Impact

	// No reproduction at all: unreproducible findings are not submittable.
	if strings.TrimSpace(f.Reproduction) == "" && strings.TrimSpace(evidence) == "" {
		return true, "no evidence or reproduction recorded"
	}
	// A phenomenon with no demonstrated exploit is noise.
	if LooksLikePhenomenon(title) && !HasExploitMarker(title, evidence, impact) {
		return true, "configuration phenomenon without demonstrated exploit"
	}
	// A claimed impact that is empty cannot be a vulnerability.
	if strings.TrimSpace(impact) == "" && !HasExploitMarker(title, evidence, impact) {
		return true, "no impact stated and no exploit evidence"
	}
	return false, ""
}

// Serious is the SRC adjudicator. It combines the deterministic pre-screen
// with an evidence-review step performed by the caller (a read-only model
// session). The model is asked to be skeptical and to only confirm findings
// that demonstrate a concrete result.
type Serious struct {
	// Review, when non-nil, performs the evidence review and returns
	// (confirmed, reason, severity). Callers implement it by prompting a
	// read-only model session with ReviewPrompt.
	Review func(ctx context.Context, f core.Finding) (bool, string, string, error)
}

// Verdict for one finding.
type FindingVerdict struct {
	Confirmed bool
	Severity  string
	Reason    string
}

// Adjudicate runs the pre-screen then the review.
func (s Serious) Adjudicate(ctx context.Context, f core.Finding) (FindingVerdict, error) {
	if dismissed, reason := PreScreen(f); dismissed {
		return FindingVerdict{Confirmed: false, Severity: core.SeverityInfo, Reason: reason}, nil
	}
	if s.Review == nil {
		return FindingVerdict{}, fmt.Errorf("verifier: Serious requires a Review function")
	}
	ok, reason, sev, err := s.Review(ctx, f)
	if err != nil {
		return FindingVerdict{}, err
	}
	if !core.ValidSeverity(sev) {
		sev = f.Severity
	}
	final := ConfigCap(f.Title, core.NormalizeSeverity(sev))
	if !ok {
		return FindingVerdict{Confirmed: false, Severity: core.SeverityInfo, Reason: reason}, nil
	}
	return FindingVerdict{Confirmed: true, Severity: final, Reason: reason}, nil
}

// ReviewSystem is the fixed system prompt for the evidence review. It is
// intentionally small: the rules live in the user message so the run's
// (token-heavy) red lines and knowledge do not get forwarded per call.
const ReviewSystem = "你是 SRC 漏洞复核评审。严格按用户消息中的判定规则判断，只输出一个 JSON 对象。"

// ReviewPrompt renders the user message for the evidence review.
//
// It encodes the "phenomenon is not a vulnerability; a vulnerability is a
// RESULT" rule: only demonstrated data access / auth bypass / code execution
// is confirmable; configuration noise is dismissed unless chained to harm.
const ReviewTemplate = `# 任务
你是渗透测试平台的 SRC 漏洞复核员。下面是一个待复核的发现。请按真实 SRC 的验收标准判断。
你要保持怀疑：自动化产出的大多数所谓"发现"都是噪声。

## 判定规则（牢记）
只有同时具备【攻击结果】和【证据】的发现才能确认：
  - 未授权访问到其他用户或受保护的数据（不是"返回 200"）
  - 认证/授权绕过，且真正获得了访问能力
  - 注入导致取回数据或执行代码
  - 任何可复现、其 PoC 能展示实际危害的具体利用

以下"现象/配置噪声"一律驳回，即使技术上属实：
  - CORS 配置（除非证明可实施跨域数据窃取；单独的反射 Access-Control-Allow-Origin 不是漏洞）
  - 缺失/弱安全响应头、HSTS、TLS 或"接受明文 HTTP"
  - 版本号 / 指纹 / 框架 / 技术栈泄露
  - 仅证明端点存在、API 路径可枚举、"graphql 可达"
  - 开放重定向（除非已串联到实际危害）
  - 限流缺失、Self-XSS、目录列表、SourceMap 暴露

内部系统的关键区分：
  - "从公网可访问到内部系统"本身不自动等于噪声。如果测试者【实际访问到了数据或未授权功能】
    （例如"进入后台读到用户记录"、"调用内部 API 拿到数据"），可以确认。
  - 如果只是一个报错页/横幅/响应头泄露了内部主机名或用户名，没有数据访问，属信息级，驳回。

严重度遵循 SRC 惯例：配置类问题最高 LOW。只有已证明数据访问 / 认证绕过 / 代码执行的
才可以是 HIGH 或 CRITICAL。实际通过它访问到数据的内部系统通常为 HIGH。

没有复现步骤、无法说明危害的发现一律驳回。

## 待复核发现
标题：%s
报告严重度：%s
目标：%s
分类：%s

## 证据（测试者记录的实际请求与响应）
%s

## 影响（测试者声称的攻击者收益）
%s

## 复现步骤（测试者声称可复现的操作）
%s

（若下方有机械重放结果，请一并参考：重放显示端点不可达说明发现可能已失效，应驳回；
重放不稳定说明同一请求结果不一致，属时变噪声，除非能解释为该端点固有行为，否则驳回。）

%s

## 输出 —— 只输出一个 JSON 对象
{"confirm": true, "reason": "<一句话说明为何确认，指出具体危害>", "severity": "<critical|high|medium|low|info>"}
或
{"confirm": false, "reason": "<一句话说明为何是噪声/未被证明>"}
`

// RenderReviewPrompt builds the user message for one finding. replayNote may
// be empty.
func RenderReviewPrompt(f core.Finding, replayNote string) string {
	return fmt.Sprintf(ReviewTemplate,
		clip(f.Title, 300),
		f.Severity,
		clip(f.Target, 300),
		clip(f.Category, 100),
		clip(f.Evidence, 2000),
		clip(f.Impact, 1000),
		clip(f.Reproduction, 1500),
		replayNote,
	)
}

func clip(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= n {
		return string(r)
	}
	return string(r[:n]) + "…"
}
