# 弹药库索引（Des-src-master 实战 payload + 参考）

实战 payload 文件 + AI 编不出的特定知识文档。**按测试意图匹配，不一次全加载**（来自 bounty-hunter 设计原则）。

## 使用约定

- 当前在测什么 → 加载什么（不要全加载，浪费 token）
- payload 文件是给工具直接 `-w` 调用的，**不是清单** — 现场要按上下文自己选/自己变
- reference 文件都是实战文档，遇到对应场景才打开

## 按测试意图匹配速查

| 当前在测什么 | 加载什么 |
|-------------|---------|
| 支付/金额/优惠券 | `payloads/auth/` + `references/bypass-compendium.md` |
| 登录/注册/密码重置 | `payloads/auth/` + `references/edusrc.md`（EDU 目标）|
| IDOR/API 越权 | `payloads/auth/` |
| 文件上传/下载 | `references/bypass-compendium.md`（§文件上传绕过）|
| SSRF/URL 跳转 | `payloads/ssrf/` + `references/cloud-enum.md` |
| SQL 注入 | `payloads/sql/` |
| XSS | `payloads/xss/` |
| SSTI | `payloads/ssti/` |
| 路径遍历 | `payloads/traversal/` |
| WAF/过滤绕过 | `references/bypass-compendium.md` + `payloads/sql/waf-bypass.txt` |
| 云存储/子域名 | `references/cloud-enum.md` + `payloads/cloud/` |
| 企业组件/管理后台 | `references/enterprise-components.md` + `payloads/enterprise/` |
| 云凭证/API Key | `payloads/cloud/github-dorks.txt` + `cloud-creds.txt` |
| CDN 回源绕过 | `references/cloud-enum.md`（§六）|
| 403 绕过 | `references/bypass-compendium.md`（§四）|
| JWT 默认密钥 | 发现开源组件后查 GitHub 源码 `config.js` → 找 `JWT_SECRET` / `APP_KEY` |
| ThinkPHP Debug | Cookie: `thinkphp_show_page_trace=1\|1` → 直接看 SQL+路径 |
| JS 白名单暴露 | grep `(noAuth\|requireAuth\|whiteList\|publicPaths\|ignoreAuth)` JS → 白名单接口=公开面 |
| EDU 目标 | `references/edusrc.md` + `payloads/auth/edu-default-creds.txt` + `payloads/auth/edu-cert-site-enum.xlsx` |

## Payload 文件（21 .txt + 1 .xlsx）

```
payloads/sql/      → time-based / error-based / union / waf-bypass
payloads/xss/      → reflected / bypass
payloads/ssrf/     → cloud-metadata / internal-ports
payloads/ssti/     → detection (6 种模板引擎 RCE)
payloads/traversal/ → linux-paths / windows-paths
payloads/auth/     → jwt / oauth / default-creds / edu-default-creds
payloads/cloud/    → s3-buckets / subdomain-takeover / cloud-creds / github-dorks
payloads/enterprise/ → endpoints (组件路径字典)
payloads/auth/edu-cert-site-enum.xlsx  → 证书站资产收集表
```

## Reference 文件（4 篇 · 全是 AI 不知道的实战知识）

| 文件 | 大小 | 内容 | 何时加载 |
|------|-----:|------|---------|
| `references/bypass-compendium.md` | 11K | WAF 绕过+403 绕过+文件上传绕过+CSP 绕过 | 被拦截时 |
| `references/cloud-enum.md` | 28K | CDN 回源绕过+S3 桶+子域名接管+弱口令+GitHub dork | 目标用云服务 |
| `references/edusrc.md` | 16K | EDU 资产特征、技术栈、高频漏洞矩阵、登录绕过、NDay、证书站出证流程 | 目标是 .edu.cn / EDUSRC |
| `references/enterprise-components.md` | 12K | 13 种企业组件路径+默认口令+利用方式 | 发现非标准端口/管理路径 |

## EDU 目标专项速查（来自 `references/edusrc.md`）

```
白页/404 → 目录探测 /doc/ /apidoc/ 可能是未授权接口文档 ★
.ashx 后缀 → .NET → SQL 注入优先
Shiro rememberMe → 密钥爆破 → 反序列化 RCE
Vue SPA → AntiDebugBreaker 清跳转 → 测未授权
进后台 → 提取所有接口 → 删 Cookie 测未授权 → 逐功能测试
小程序 → 抓包！sortField/orderBy 参数 → SQL 注入
数据包中的 URL/路径 → 可能是云存储桶暴露
上传功能 → SVG/HTML → XSS / 文件覆盖删除
money/price 参数 → 四舍五入 / 负数 / 并发支付逻辑漏洞
参考资产表 → payloads/auth/edu-cert-site-enum.xlsx
```

## 无 FOFA 时的降级方案（Mavis 实际工作模式）

无 FOFA MCP 时，按以下顺序收集资产：

1. **web_search 公开情报**：
   - `"<target>" 漏洞` `"CVE <version>"`
   - `"<target>" SRC` `"<target>" 数据泄露`
   - `"<target>" 技术栈` `"<target>" 框架`
   - `site:<target> filetype:pdf`（历史文档 / 报告 / 用户手册）
   - APT 报告：Proofpoint / Mandiant / CNCERT 公开报告

2. **DNS 探测**（dig）：
   - 子域爆破：`dig +short <sub>.<target>`
   - 5-10 个常见前缀（api/admin/login/mail/cms/static/img/portal/...）

3. **HTTP 摸底**（curl + 浏览器 UA）：
   - 主页 + 4-5 个常见路径（/api /admin /login /swagger /actuator）
   - robots.txt / .well-known / favicon.ico / sitemap.xml
   - 头部：Server / Set-Cookie / X-Powered-By / HSTS / CORS 头（只看，不挖 CORS）

4. **JS 抓取**：
   - 主页所有 `<script src>` → 抓 → grep 关键字（url/api/action/login/token/demo/test）
   - 重点 JS：登录页（jdJsencrypt / RSA / Login）→ 找公钥 + demo 凭据

5. **公开漏洞库**：
   - `avd.aliyun.com`（阿里云漏洞库）
   - `CNVD.org.cn`（国家信息安全漏洞共享平台）
   - `cve.org` / `nvd.nist.gov`
   - 公众号 / SRC 历史报告

## 无登录态时的优先路径

进站发现需要登录（无测试号），按以下顺序走：

1. **找业务面**：本 host 网关 / 跳转后的 host / mobile 子域
2. **测公开端点**：/api /sso/login /download /slogin 报"参数不能为空" / 静态资源 CDN
3. **公开 CVE**：web_search 找该平台/框架 CNVD/CVE，挑可未授权利用的
4. **JS 逆向**：抓登录页 JS 找 demo 凭据、默认 salt、写死公钥
5. **仍卡 → 侦察阶段报告 + 复盘 + 换种**（按 §3.1 红线）
