---
name: edusrc
description: |
  EDUSRC 漏洞挖掘专项参考。覆盖资产特征、技术栈、高频漏洞模式、通用组件NDay、
  信息收集技巧、登录绕过、后台深度测试流程。
  每次换目标前读一遍速查卡，进入后台后对照漏洞矩阵逐项测试。
metadata:
  version: 1.0.0
---

# EDUSRC 漏洞挖掘参考手册

> 不是教 AI 怎么测 SQL 注入——AI 本来就会。
> 提供的是：EDU 特有的资产模式、技术栈信号、高频漏洞点、通用组件 NDay。
> AI 训练数据中几乎没有这些实战经验。

---

## 速查卡（进入每个 EDU 目标前重读）

```
资产优先: 证书站 > 非证书站（证书站只收逻辑/信息类，门槛低）
信息收集是基础: 公开公示栏（学号/姓名）可佐证枚举结果，**不作为字典爆破**
登录入口: 用户名枚举 → 前端校验绕过 → Shiro 密钥 → JSEncrypt 公钥重放
后台是金矿: 后台漏洞 > 前台漏洞 10 倍
通用系统通杀: 一个洞刷多校
框架决定打法: Java→越权 .NET→SQL注入 PHP→TOP10
API文档/Swagger = P0: 直接看全量接口
/doc/ /apidoc/ 白页未授权 = 高频捡漏
Vue路由: AntiDebugBreaker 清跳转测未授权
Shiro响应头 rememberMe: 可爆破**密钥**（offline crack，合法）
上传点: 白名单→双重扩展名→SVG XSS→filePath读删联动
每个功能都测: 增删改查一体化，一个接口一个接口过
AI赋能: 绕WAF/构造Payload/生成报告，但思路是人给的

⛔ **禁止对真实账号试默认密码 / 禁止爆破字典**（按 Des-src-master CLAUDE.md 红线 11）
  - 默认密码字典 `default-creds.txt` / `edu-default-creds.txt` 是**知识参考**，**不用于爆破**
  - 弱口令/默认密码只能通过**公开文档/源码泄露**（如厂商手册明文写"初始密码 123456"）确认后再用
  - 用户名枚举响应差异**作为现象**记录，**不作为爆破起点**
```

---

## 一、EDU 资产特征

### 1.1 资产密度

```
一个高校通常包含:
  主站 (www.xxx.edu.cn)
  统一身份认证 (sso.xxx.edu.cn / auth.xxx.edu.cn)
  教务系统 (jw.xxx.edu.cn / jwxt.xxx.edu.cn)
  学工系统 (xg.xxx.edu.cn / student.xxx.edu.cn)
  图书馆 (lib.xxx.edu.cn)
  财务/收费 (cw.xxx.edu.cn / pay.xxx.edu.cn)
  邮箱 (mail.xxx.edu.cn)
  内网门户 (oa.xxx.edu.cn / portal.xxx.edu.cn)
  实验/实训平台 (lab.xxx.edu.cn / sx.xxx.edu.cn)
  招生系统 (zs.xxx.edu.cn / bkzs.xxx.edu.cn)
  研究生系统 (gs.xxx.edu.cn / yjs.xxx.edu.cn)
  网络教学 (mooc.xxx.edu.cn / learning.xxx.edu.cn)
  小程序 / 公众号绑定的 Web 端点
```

### 1.2 信息泄露天然丰富

```
官网公示栏 → 拟录取名单（姓名+身份证+手机号）
学院公告 → 奖学金/转专业名单（姓名+学号）
成绩查询页 → 学号规律
Fofa/Hunter ICP 检索 → 批量捞资产
intelx.io → 域名关联泄露数据
企查查/小蓝本 → 子公司/关联公司资产
Google语法:
  site:xxx.edu.cn intext:管理|后台|登陆|系统
  site:xxx.edu.cn intext:工号|身份证|手机号|优秀员工
  site:xxx.edu.cn inurl:login|admin|manage
```

### 1.3 证书站 vs 非证书站

```
证书站 (edusrc.org.cn 成员高校):
  ✅ 漏洞门槛低：逻辑漏洞/信息泄露即可下证
  ✅ Rank 获取快：一个通用系统洞刷多校
  ❌ 不能交 RCE（证书站一般只收中低危）
  ❌ 单校价值低（敏感数据少）

非证书站 (edusrc 公开提交):
  ✅ 可交 RCE/注入等高危
  ✅ 单校价值更高
  ❌ 需要学校在 edusrc 备案
```

---

## 二、EDU 技术栈指纹

### 2.1 语言/框架判断 → 决定打法

| 技术信号 | 技术栈 | 优先攻击方向 |
|---------|--------|-------------|
| `.ashx` 后缀 | .NET | SQL注入(报错/盲注) |
| `.jsp` + Shiro 头 | Java + Shiro | 弱密钥/rememberMe 伪造 |
| `thinkphp_` cookie | ThinkPHP | Debug cookie 泄露 SQL |
| Vue 路由 (`#/` 或 `/xxx` 不刷新) | Vue SPA | AntiDebugBreaker 测未授权 |
| `jmreport` 路径 | 积木报表 | 搜 CVE → SSTI/未授权 |
| `ruoyi` / `ry` cookie | 若依 | 默认口令 + 历史 CVE |
| `jeecg` 路径 | JeecgBoot | 接口未授权 + 历史 RCE |
| `bladex` / `blade` | Blade | 默认口令 + 注入 |
| `.aspx` + ViewState | ASP.NET | ViewState 反序列化 |

### 2.2 Shiro 识别与利用

```
识别:
  Response Header: Set-Cookie: rememberMe=xxx
  Request Body: rememberMe=xxx

利用流程:
  1. 登录 → 抓 rememberMe cookie
  2. 已知 key 测试:
     - kPH+bIxk5D2deZiIxcaaaA==
     - wGiHplD2Ik720Ql14M/J1l9Nyk4qUnEcSrKcChIJ43I=
     - 4DC3V5q5qRz1cF1d5Kz9gQ==
  3. 无 key → 爆破 key（ysoserial + shiro_attack）
  4. 有 key → 反序列化 RCE (ysoserial CommonsBeanutils1)
```

### 2.3 ThinkPHP Debug Cookie

```
所有 ThinkPHP 目标先试:

Cookie: thinkphp_show_page_trace=1|1

成功标志:
  页面底部出现调试面板
  → SHOW FULL COLUMNS FROM 表名
  → SELECT * FROM 表名 WHERE ...
  → 服务器绝对路径
  → 运行时间/内存/文件加载数
```

---

## 三、高频漏洞矩阵（后台 > 前台）

### 3.1 按漏洞类型排序

| 优先级 | 漏洞类型 | 高频位置 | 测试要点 |
|--------|---------|---------|---------|
| P0 | 未授权访问 | /doc/ /apidoc/ /export/ /api/ | 删 Cookie 直接测 |
| P0 | 信息泄露 | 导出功能、批量查询接口 | 提取全量数据 |
| P0 | 默认/弱口令 | 登录框、统一身份认证 | **仅公开文档佐证**（按 CLAUDE.md 红线 11）|
| P1 | SQL注入 | 公告/邮件/查询接口 id 参数 | 报错注入(dl_name()) / 盲注(1=1→200) |
| P1 | IDOR越权 | 所有带 id/rid 的查询接口 | 改 id 看别人数据 |
| P1 | 任意文件读取 | 下载/预览 filePath 参数 | filePath=C:/windows/win.ini |
| P1 | XSS | 富文本编辑器 | 抓包去掉前端校验字段 |
| P2 | CSRF | 增删改接口 | 删 origin/referer 测试 |
| P2 | 文件上传 | 头像/附件上传 | 白名单→双扩展名→SVG XSS |
| P2 | SSTI | 模板渲染（积木报表等） | 构造模板注入 payload |
| P2 | 路径遍历 | 下载/预览路径参数 | ../../etc/passwd |

### 3.2 后台测试流程（进后台后必做）

```
Step 1: 判断框架/语言
  → 页面特征 / Cookie / URL 后缀 / 响应头

Step 2: 提取所有接口
  → 熊猫头 / Finder / API Extractor 插件
  → 抓包记录所有请求

Step 3: 删 Cookie 测未授权
  → 每个接口删 Cookie 发请求
  → 返回 302 → 有鉴权
  → 返回 200 + 数据 → 未授权！

Step 4: 逐一功能测试
  □ 查询类接口 → 改 id 测越权 + 注入
  □ 增删改接口 → 测 CSRF（删 origin/referer）
  □ 上传接口 → 全套绕过测试
  □ 导出接口 → 看能导出多少数据
  □ 所有带参数的接口 → 重点测

Step 5: 搜索敏感路径
  □ /doc/ /apidoc/ /swagger/ /api-docs/
  □ /export/ /download/ /file/ /upload/
  □ /jmreport/ /report/ /print/
  □ /actuator/ /env/ /heapdump/ (Java)
  □ /druid/ (Druid Monitor)
  □ /nacos/ (Nacos)

Step 6: AI 辅助审计
  → 把接口列表丢给 AI → 分类哪些值得测
  → 把响应包丢给 AI → 找绕过方式
  → 把报错信息丢给 AI → 构造 WAF 绕过 payload
```

---

## 四、登录点测试（前台核心入口）

### 4.1 测试顺序（按优先级）

```
1. 用户名枚举（30 秒，观察响应差异，不作为爆破起点）
   → admin111 / admin → "账号不存在" vs "密码错误"
   → 枚举成功 = 现象（按 Des-src-master §1 速查卡"现象不是漏洞"，记到侦察报告）
   → **禁止**用枚举结果触发后续爆破

2. 万能密码（注入型弱口令）
   → asp/aspx: 'or'='or'
   → php: 'or 1=1--
   → jsp: 1'or'1'='1
   → 仅在**未授权注入**场景（不验证登录）下使用 → 测 SQL 注入

3. 默认/弱口令（仅**公开文档验证**的场景）
   → 厂商文档明文写"初始密码 admin/123456"→ 可作为**已公开事实**记录
   → 用户公开提交的工单/演示账号 → 可作为**已公开事实**记录
   → **禁止**：固定密码爆破用户、固定用户爆破密码、对真实账号试字典

4. 前端校验绕过（统一身份认证通杀）
   → 忘记密码 → 抓返回包
   → flag:false → true / msg:0 → 2
   → 绕过前端校验直接重置密码

5. Shiro 弱密钥爆破
   → 抓 rememberMe → 用 known key 测试
```

### 4.2 前端泄露默认密码

```
1. F12 全局搜索: 账号/密码/user/passwd/password
2. 登录框 type="password" → 改 type="text" 看明文
3. 默认填写好的账号密码直接点登录
4. 手册/默认说明中的默认口令
```

### 4.3 通用系统默认口令（后台）

| 系统 | 账号 | 密码 | 影响 |
|------|------|------|------|
| XXL-JOB | admin | 123456 | 任务调度 → RCE |
| Zabbix | Admin | zabbix | 监控 → 反弹 shell |
| Grafana | admin | admin | 监控面板 |
| Nacos | nacos | nacos | 配置中心 → 所有服务配置 |
| Tomcat | admin | **仅公开文档/源码明文写默认** | 管理界面 |
| ActiveMQ | admin | admin | 消息队列 |
| Weblogic | weblogic | weblogic | 应用服务器 → RCE |
| RabbitMQ | admin | guest | 消息队列 |
| RuoYi | ruoyi | 123456 | 后台管理 |
| RuoYi | admin | admin123 | 后台管理 |
| 若依 | 13888888888 | 123456 | 后台管理 |
| Druid | admin | 123456 | SQL监控 |

---

## 五、EDU 通用系统 NDay 清单

### 5.1 框架/组件 CVE

| 组件 | 版本 | CVE | 利用方式 |
|------|------|-----|---------|
| 积木报表(JMReport) | < 1.9.0 | CVE-2023-23752 | 未授权获取数据库敏感信息 |
| JeecgBoot | 4.x | CVE-2023-???? | 接口未授权 + RCE |
| RuoYi | 4.x | 多枚 | 默认口令 + 注入 |
| ThinkPHP | 5.x | CVE-2018-20062 | 未授权远程代码执行 |
| Shiro | < 1.2.5 | CVE-2016-4437 | 反序列化 RCE |
| Shiro | < 1.5.3 | CVE-2020-11989 | 路径绕过 |
| Shiro | < 1.6.0 | CVE-2021-41303 | 身份验证绕过 |
| ActiveMQ | < 5.15.16 | CVE-2015-5254 | 反序列化 RCE |
| ActiveMQ | < 5.17.5 | CVE-2023-46604 | RCE |
| Tomcat | < 9.0.31 | CVE-2020-9484 | Session 持久化 RCE |
| Nacos | < 2.2.3 | CVE-2021-44228 | 默认口令 + 信息泄露 |
| WebLogic | 10.3.6 | CVE-2023-21979 | RCE |
| WebLogic | 10.3.6 | CVE-2023-21987 | 权限绕过 |
| WebLogic | 10.3.6 | CVE-2024-20938 | RCE |
| RabbitMQ | < 3.12.0 | CVE-2023-46119 | 信息泄露 |

### 5.2 发现 CVE 后必做

```
1. 确认漏洞版本是否匹配
2. 用 PoC/EXP 验证（仅做验证，不破坏）
3. 评估是否通杀 → FOFA/Shodan 批量检索同类资产
4. 报告只包含授权范围内的目标
```

---

## 六、证书站快速出证流程

### 6.1 白页/错误页 → 接口文档 → 批量泄露

```
看到 404 / 白页 / 维护中 → 不要放弃
  ↓
目录探测:
  /doc/     → Swagger/Knife4j 未授权？
  /apidoc/  → 接口文档有密码？
  /swagger/ → Swagger UI
  /api-docs/ → OpenAPI JSON
  ↓
未授权拿到接口文档:
  → 批量导出师生数据 → 信息泄露
  → 找到高危操作接口 → 越权/注入
```

### 6.2 统一身份认证绕过流程

```
1. 默认/弱口令（**仅**有公开文档佐证的场景）
   → 厂商手册明文写"初始密码 admin/123456" → 可作事实
   → **禁止**用学号/身份证后6位等个人信息对真实账号试密码
2. 找不到默认/弱口令 → 跳过，改测其他攻击面
3. 统一身份认证 → 走"忘记密码"端点的认证绕过（Host 头毒、SSRF、SSO 重定向），不是爆破
4. 抓返回包 → flag:false→true / msg:0→2
5. 绕过前端校验 → 重置密码 → 登录
6. 进后台 → 深度测试
```

### 6.3 后台快速打包

```
进后台后:
  □ 提取所有接口 → 分类
  □ 删 Cookie 测未授权
  □ 查询接口改 id 测越权
  □ 导出功能看能拿多少数据
  □ 上传点测全套
  □ SQL 注入测报错/盲注
  □ 富文本编辑器测 XSS
  ↓
一般能出 3-5 个洞 → 打包提交
```

---

## 七、AI 赋能场景

| 场景 | 给 AI 什么 | 要 AI 输出什么 |
|------|-----------|---------------|
| 前端 JS 绕过 | 校验 JS 代码 | 绕过后的等效代码 |
| SQL 注入绕 WAF | 报错信息 + 数据库类型 | 绕过 WAF 的 payload |
| 路径拼接 | 上传后的路径数据包 | 正确访问 URL 构造 |
| 接口审计 | 提取的所有接口列表 | 哪些值得测 / 漏洞分类 |
| 弱口令字典 | 学校名/年份/地域 | **公开文档/演示账号佐证**（禁止对真实账号爆破）|
| 报告编写 | 漏洞复现数据 | 标准格式报告 |
| 漏洞原理分析 | 数据包 + 响应 | 漏洞成因 + 修复建议 |

### AI 使用守则

```
✅ 把思路给人，让 AI 跑细节
✅ 数据包丢给 AI 分析绕过方式
✅ 接口列表丢给 AI 分类优先级
❌ 不要完全依赖 AI 的思路（容易漏掉非标路径）
❌ AI 说的"没有漏洞" → 换视角再测一轮
```

---

## 八、EDU 漏洞报告要点

### 8.1 证书站报告

```
重点:
  ✅ 信息泄露（师生数据批量导出）
  ✅ 越权（查看/修改他人信息）
  ✅ 逻辑漏洞（密码重置绕过）
  ✅ XSS（富文本编辑器）
  ❌ 避免交 RCE（证书站不收）
  ❌ 避免交低危（信息泄露单条 = LOW，批量 = 中危）
```

### 8.2 影响描述写法

```
❌ "可能导致数据泄露"
✅ "未授权接口返回该校 8 万条师生姓名、学号、身份证等敏感信息"

❌ "存在 SQL 注入风险"
✅ "通过 id 参数注入成功获取数据库名 xxx，可进一步提取全表数据"

❌ "可能存在越权"
✅ "将 id=123 改为 id=124 后成功获取其他用户的家庭住址信息"
```

---

## 九、实战案例拆解

### 案例一：职业技术学院 — 小程序 + 后台综合挖掘（4 个漏洞）

```
目标: 某职业技术学院（非证书站）
入口: 微信小程序（充电缴费）
产出: 支付逻辑漏洞 + 存储桶任意文件操作 + 2个XSS + SQL注入
```

#### 漏洞 1：支付 — 四舍五入逻辑漏洞

```
测试路径: 小程序 → 充电余额 → 充值
攻击面: money 参数（客户端传入，服务端未校验金额有效性）

步骤:
  1. 注册账号 → 进入充电余额充值页面
  2. 拦截请求 → 找到 money 字段
  3. 修改 money=0.016 → 发送到手机端支付
  4. 手机端实际支付 0.01 元 → 账户到账 0.02 元
  5. 四舍五入逻辑缺陷确认

原理: 服务端对金额做四舍五入，未校验最小充值单位
影响: 以低于实际金额的价格充值，造成平台经济损失
```

**支付漏洞通用测试思路:**
```
□ money/price/amount 参数 → 小数位测试（0.001 / 0.016）
□ 负数金额（-1 / -0.01）
□ 优惠券/折扣参数 → 替换为别人的优惠券 ID
□ 并发提交 → 同一订单多次支付
□ 修改状态参数 → status/state 从 pending 改为 paid
```

#### 漏洞 2：云存储桶 — 任意文件上传/覆盖/删除

```
测试路径: 小程序首页搜索 → 输入 % → 点击充电站
发现: 历史数据包暴露存储桶路径

步骤:
  1. 搜索 % → 数据包中出现存储桶 URL（如 https://xxx.oss-cn.xxx.aliyuncs.com/）
  2. 直接上传文件到桶 → 访问 URL 可下载
  3. 再次上传同名文件 → 原文件被覆盖
  4. 删除文件 → 再次访问确认已删除
  5. 遍历桶路径 → 可删除桶内所有内容

原理: 存储桶配置允许任意上传/删除，未做鉴权
影响: 篡改或删除业务文件，或上传恶意文件
```

#### 漏洞 3：XSS — 意见反馈/故障报修上传

```
测试路径: 意见反馈 / 故障报修（文件上传功能）
攻击面: 上传 SVG/HTML 文件 → 访问时触发 XSS

步骤:
  1. 意见反馈 → 上传 SVG 文件（含 <script>alert(1)</script>）
  2. 获取返回 URL → 浏览器访问 → 弹窗确认
  3. 故障报修 → 上传 HTML 文件 → 同样触发

注意: 返回完整 URL（含日期目录），正常图片无法显示时不要放弃
      可能只是 Content-Type 问题，直接浏览器访问即可触发
```

#### 漏洞 4：SQL 注入 — 资讯 sortField 参数

```
测试路径: 资讯列表 → sortField 参数
攻击面: sortField 直接拼接到 SQL 查询

步骤:
  1. 点击资讯 → 抓包 → 找到 sortField 参数
  2. 单引号测试 → 触发 SQL 报错
  3. 报错注入提取数据:
     - 获取数据库名: sortField=1'and+1=db_name()--
     - 获取 MySQL 版本: sortField=1'and+1=version()--
  4. 确认注入类型 → 进一步提取表数据

要点: 小程序流量也要抓包！很多师傅只测 Web 忽略小程序
```

#### 本案例收获

```
1. 小程序也是主战场 → 必须抓包测试
2. 数据包里的 URL/路径不要忽略 → 暴露存储桶
3. 上传功能配合访问路径 → XSS / 文件操作
4. 查询参数 sortField/orderBy → 高频 SQL 注入
5. 一个目标打出 4 个不同类型漏洞 → 思路比技术重要
```

---

## 十、EDU 专属 Payload 参考

| 资源 | 说明 |
|------|------|
| `payloads/auth/edu-default-creds.txt` | EDU 系统专用弱口令字典（200+ 条） |
| `payloads/auth/edu-cert-site-enum.xlsx` | 证书站资产收集表（学校域名/系统/学号/身份证等） |

---

## 十一、常见踩坑点

```
1. 白页/404 不放弃 → 目录探测可能找到未授权接口文档
2. Vue SPA 大量 200 → AntiDebugBreaker 清跳转再测
3. Shiro 登录成功返回 hash → 记下来，可能有用
4. 上传后无路径 → 跟第二个数据包（查询上传记录的接口）
5. 统一身份认证 → 前端校验靠返回包字段，改 flag/msg 绕过
6. 通用系统通杀 → 一个洞测多校
7. 后台漏洞 > 前台 → 进后台后全面测
8. 每个功能都测 → 不同接口可能不同开发，校验不一样
9. 证书站点到为止 → 不要过度深入
10. AI 收尾 → 自己漏的让 AI 补，但思路要自己把控
```
