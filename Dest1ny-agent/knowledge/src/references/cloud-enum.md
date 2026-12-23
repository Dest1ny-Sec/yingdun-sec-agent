# 云攻击面全矩阵

> 云是目前 Bug Bounty 最大的薄弱点——运维配错一个权限就可能导致数据全泄露。
> 和 SSRF 打云不同——这些路径不需要目标网站本身有任何漏洞，只需要目标用了云但配置错了。
> 覆盖 9 大云攻击面：CDN回源绕过 → 存储桶 → 子域名接管 → 容器镜像 → Serverless → 数据库快照 → IaC 泄露 → API 网关 → 消息队列

---

## 〇、攻击路径总览（按实战价值排序）

### 第一梯队：高频 + 高影响（Bug Bounty 主力）

| 路径 | 为什么排在前面 | 实战命中率 |
|------|-------------|-----------|
| **CDN 回源绕过桶权限** | 桶是私有的→但 CDN 加速域名直接返回内容→绕过 ACL | 高（新方向）|
| **S3/OSS/Blob 存储桶公开** | 最常见、最容易验证、影响最直接（数据库备份=全泄露）| 很高 |
| **存储桶接管（Bucket Takeover）** | 桶被删了但 DNS 还指向它→注册同名桶→接管流量 | 中高 |
| **云控制台弱口令/无认证** | 云服务后台（Harbor/Nexus/K8s Dashboard）默认口令 | 中高 |
| **子域名接管** | 影响=劫持合法域名。XSS→Cookie窃取、CSP/CORS绕过 | 中 |
| **容器镜像泄露** | Docker Hub/ECR 公开仓库→Dockerfile里的DB密码/env文件 | 中 |
| **API Key/Token 泄露** | GitHub/JS源码/配置文件中的云服务 API Key | 中 |
| **SSRF → 云元数据** | IAM密钥=云资源完全控制。需要目标先有SSRF | 低但致命 |

### 第二梯队：中频 / 有条件触发

| 路径 | 价值评估 |
|------|---------|
| **Terraform state 泄露** | state文件就是云架构蓝图。但前提是找到了泄露的S3/Git仓库 |
| **Lambda URL 裸奔** | 独立Lambda通常只做一件事，影响取决于Lambda做什么。很多时候就是个计算函数没数据 |

### 第三梯队：低频 / 低影响（不值得优先投入）

| 路径 | 为什么不值得优先 |
|------|----------------|
| **RDS/EBS快照公开** | 理论上致命但实战极少遇到。快照公开是严重配置错误，稍微规范的公司都不会犯 |
| **SNS/SQS公开** | SQS消息是瞬时的、SNS主题通常只发通知不存数据。花在这上面的时间不如多挖几个S3桶 |
| **API Gateway裸奔** | API ID不可枚举，没有API ID就找不到端点→纯运气 |

**核心原则**：云攻击面不在网站代码里，在云控制台配置里。不需要任何 Web 漏洞。

---

## 二、S3 存储桶（AWS）

### 2.1 桶名命名规律

```
公司名 - 用途 - [区域/环境]

高频模式:
  <company>                     # 主桶
  <company>-prod
  <company>-production
  <company>-dev
  <company>-staging
  <company>-backup
  <company>-backups
  <company>-assets
  <company>-static
  <company>-media
  <company>-files
  <company>-uploads
  <company>-cdn
  <company>-logs
  <company>-data
  <company>-db
  <company>-database
  <company>-db-backup
  <company>-backup-db
  <company>-terraform
  <company>-cloudformation
  <company>-cf-templates
  <company>-lambda
  <company>-code
  <company>-source
  <company>-config
  <company>-secrets
  <company>-keys
  <company>-users
  <company>-customers
  <company>-client
  <company>-app
  <company>-web
  <company>-images
  <company>-video
  <company>-archive
  <company>-temp
  <company>-tmp

连字符变体:
  <company>-<用途>          # example-assets
  <company><用途>           # exampleassets
  <company>.<用途>          # example.assets (部分 S3 兼容)
  <用途>.<company>          # assets.example
  <用途>-<company>          # assets-example
  <company>-<env>-<用途>    # example-prod-assets
```

### 2.2 探测方法

```
方法 A — 直接 URL 访问:
  http://<bucket>.s3.amazonaws.com/
  http://s3.amazonaws.com/<bucket>/
  https://<bucket>.s3.amazonaws.com/
  https://<bucket>.s3.us-east-1.amazonaws.com/
  https://<bucket>.s3.us-east-2.amazonaws.com/
  https://<bucket>.s3.us-west-1.amazonaws.com/
  https://<bucket>.s3.us-west-2.amazonaws.com/
  https://<bucket>.s3.eu-west-1.amazonaws.com/
  https://<bucket>.s3.eu-central-1.amazonaws.com/
  https://<bucket>.s3.ap-southeast-1.amazonaws.com/
  https://<bucket>.s3.ap-northeast-1.amazonaws.com/
  https://<bucket>.s3.sa-east-1.amazonaws.com/

  返回值判断:
    200 + XML 列出文件列表 → 公开可列目录！Critical！
    403 → 桶存在但不可列目录
    404 → 桶不存在(NoSuchBucket)

方法 B — 从已有信息反推桶名:
  JS 源码中搜索: s3.amazonaws.com / cloudfront.net / s3-us-
  HTML 中的图片/CSS/JS链接 → 提取桶名 → 列目录
  CORS 配置中的 S3 端点
  SSL 证书中的 S3 域名

方法 C — 假设验证:
  已知: company = "example" → 桶名列表见 payloads/cloud/s3-buckets.txt
  对每个候选桶名: HEAD/GET 请求 → 根据状态码判断存在性
```

### 2.3 权限利用链

```
发现公开可列目录的 S3 桶:
  Step 1: 查看 / 根目录 → 是否有 .zip / .sql / .bak / .tar.gz?
  Step 2: 查找 .env / config / credentials / private key
  Step 3: 查找 users / customers / orders 相关文件
  Step 4: 如果桶可写 → PUT 恶意文件 → 如果静态网站托管 → XSS / 钓鱼

发现可写 S3:
  PUT 一个 test.txt → 200 OK? → 可写！
  → 如果这个桶托管了网站资源 → 修改 JS 文件 → 全站 XSS
  → 如果这个桶是 Lambda 部署来源 → 覆盖代码 → RCE

发现桶不存在(404)但有可读可写权限:
  → 竞态注册桶名 → 接管流量（如果域名 CNAME 指向此桶）
```

---

## 三、Azure Blob Storage

### 3.1 存储账户探测

```
URL 格式:
  https://<storage-account>.blob.core.windows.net/
  https://<storage-account>.blob.core.windows.net/<container>

常见命名规律:
  <company>
  <company>storage
  <company>sa
  <company>prod
  <company>dev
  <company>devstorage
  <company>backup
  <company>data
  <company>cdn
  <company>static
  <company>media
  <company>files

容器高频名称:
  $web (静态网站托管 — 最高价值)
  images / img / media / assets
  backups / data / database
  logs / logfiles
  files / documents
  config / configuration
  scripts / code
  private / internal
```

### 3.2 探测方法

```
直接访问:
  https://<storage-account>.blob.core.windows.net/
  → 返回 XML (EnumerationResults) → 所有容器可列！

  https://<storage-account>.blob.core.windows.net/<container>?restype=container&comp=list
  → 返回文件列表 → 该容器公开可列

  状态码:
    200 + XML → 公开！
    403/401 → 存在但私有
    404 → 不存在
```

---

## 四、GCP Cloud Storage (GCS)

```
URL 格式:
  https://storage.googleapis.com/<bucket>/
  https://<bucket>.storage.googleapis.com/

探测:
  curl -I https://storage.googleapis.com/<bucket>/
  → 200 + x-goog-meta-* 头 → 存在
  → 403/404 → 不存在或私有

列目录:
  如果公开: curl https://storage.googleapis.com/<bucket>/?list
```

---

## 五、CloudFront / CDN 利用

```
CloudFront 源探测:
  已知: d123.cloudfront.net 是目标的 CDN
  → 获取 CloudFront 域名背后的 S3/ELB 源
  → 绕过 CDN (WAF/缓存层) 直连源站
  → 可能绕过 WAF 规则

方法:
  看 SSL 证书 → 可能包含源域名
  搜索引擎搜索 cdn 域名 → 找历史记录中的源站
  DNS 历史记录 → SecurityTrails/VirusTotal → 找 CDN 上线前的源站 IP
```

---

## 六、CDN 回源绕过 — 绕过桶权限直接读内容

> 这是比「桶公开」更高阶的攻击路径。
> 桶权限是私有的（控制台/SDK 都 403），但 CDN 边缘节点缓存了内容，
> 通过 CDN/加速域名可以直接读取桶内对象，完全绕过桶的 ACL。

### 6.1 原理

```
正常私有桶的结构:
  存储桶 (ACL: 私有) → CDN 回源(有授权) → 加速域名 → 用户

攻击者直接访问桶:
  curl https://bucket.s3.amazonaws.com/file.zip → 403

攻击者走 CDN:
  curl https://cdn.example.com/file.zip → 200 → 直接下载！

为什么？
  CDN 边缘节点已经缓存了 file.zip
  CDN 不回源检查桶权限 → 直接从缓存返回
  或者 CDN 回源时有自己的鉴权(Referer/Token)
  但这个鉴权是 CDN 层面的 → 可能被绕过
```

### 6.2 探测方法

```
Step 1: 找到加速域名
  从 JS/HTML 中搜索:
    → 图片/JS/CSS 的域名 → 可能是 CDN 加速域名
    → static.example.com / cdn.example.com / assets.example.com
    → *.cdn.example.com
    → *.akamaihd.net / *.cloudfront.net / *.kxcdn.com

  DNS 搜索:
    → CNAME 指向云厂商 CDN 的域名
    → CNAME 指向云存储地址的域名（.s3.amazonaws.com / .oss-*.aliyuncs.com）

Step 2: 桶直接访问 → 403
  curl https://<bucket>.s3.amazonaws.com/test.txt → 403
  → 确认桶是私有的 → 但别停！

Step 3: 走加速域名 → 看响应
  curl https://<cdn-domain>/test.txt → 200?
  → 如果 200 → 绕过成功！CDN 链路在直接提供桶内容

Step 4: 路径猜测
  已知 CDN 域名 + 已有文件路径:
    https://cdn.example.com/images/logo.png → 已知存在
    https://cdn.example.com/backup/db.sql → 猜
    https://cdn.example.com/config.php → 猜
    https://cdn.example.com/.env → 猜
  
  用已知的目录列表工具/字典去爆破 CDN 路径
```

### 6.3 各云厂商的 CDN 回源绕过

```
火山引擎 TOS + CDN:
  桶: <name>.tos-cn-*.volces.com → 403
  CDN: <cdn-domain> → 可能直接返回桶内文件
  → 这就是开头那个高危的路径

AWS CloudFront + S3:
  S3桶: 私有 → OAI (Origin Access Identity) 授权 CloudFront
  CloudFront: d123.cloudfront.net → 正常提供内容
  攻击: 如果 CloudFront 没有行为缓存策略限制 → 可以直接请求任意路径
        https://d123.cloudfront.net/backup.zip → CloudFront 回源 S3 拿文件 → 返回给攻击者

阿里云 OSS + CDN:
  OSS Bucket: 私有 → CDN 回源有鉴权
  CDN: <cdn-domain> → 正常提供
  攻击: 鉴权可能是 Referer/UA/URL签名 → 尝试去掉鉴权头 → 直接访问

腾讯云 COS + CDN:
  同上模式
```

### 6.4 CDN 鉴权绕过手法

```
CDN 层面常见的鉴权方式及其绕过:

URL 签名 (最安全 — 难绕过):
  https://cdn.example.com/file?sign=xxx&t=1234567890
  → 签名在 URL 里 → 无法绕过（除非泄露签名算法）
  → 但: 有没有不带签名的路径仍然可用？

Referer 鉴权 (弱):
  CDN 要求 Referer: https://admin.example.com/
  → 伪造 Referer 头 → curl -H "Referer: https://admin.example.com/"

UA 鉴权 (很弱):
  CDN 要求特定 User-Agent
  → 伪造 UA

IP 白名单 (弱):
  CDN 只允许特定 IP
  → X-Forwarded-For / X-Real-IP 伪造

回源鉴权缺失 (致命):
  CDN 回源 S3/OSS 时用的是 CDN 自己的鉴权密钥
  攻击者不走 CDN → 被桶 ACL 挡
  但走 CDN → CDN 帮攻击者完成了鉴权 → 桶以为请求来自 CDN
  → 这是结构性漏洞，无法防御，除非 CDN 层面加鉴权
```

### 6.5 实战优先级

```
1. 发现加速域名 → 记下来
2. 直接试几个已知存在的文件路径 (从 HTML/JS 里找)
3. 尝试路径爆破 (用常见文件名)
4. 遇到了鉴权 → 尝试 Referer/UA 伪造
5. 遇到签名 → 找有没有没加签名的路径

关键: 桶 403 ≠ 没漏洞。CDN 链路可能完全绕过桶权限。
```

### 6.1 单目标流程

```
Step 1: 从以下来源收集目标公司名称/缩写
  - 公司官网域名（example.com → company = "example"）
  - Crunchbase/LinkedIn 上的公司名称
  - 收购关系（母公司+子公司的名称变体）

Step 2: 生成桶名候选列表
  - payloads/cloud/s3-buckets.txt 中的模式 × 公司名变体
  - 公司名变体: 全称 / 缩写 / 驼峰 / 下划线 / 连字符 / 无连字符

Step 3: 批量 HEAD 请求
  - 对每个候选桶名 → HEAD 请求 → 根据 HTTP 状态码分类
  - 200/403 → 桶存在 → 进入 Step 4
  - 404 → 不存在 → 跳过

Step 4: 对存在的桶检查权限
  - GET / → 列出内容? → P0 发现！
  - PUT test.txt → 200? → 可写! → P0 发现！
  - 403 列目录 → 不需要深入

Step 5: 对公开桶检查内容
  - 是否有 .zip/.tar.gz/.sql/.bak 文件？→ 备份文件 → P0
  - 是否有 .env/config.yml/credentials？→ 凭据 → P0
  - 是否有用户数据/客户数据？→ 数据泄露 → P0
```

### 6.2 批量自动化提示

由于 AI 不能直接发 HTTP 请求，实际探测步骤如下：

```
AI 产出:
  1. 分析目标 → 生成桶名候选列表
  2. 提供探测脚本: 
     for bucket in $(cat buckets.txt); do
       status=$(curl -s -o /dev/null -w "%{http_code}" "https://$bucket.s3.amazonaws.com/")
       echo "$bucket → $status"
     done
  3. 用户跑脚本 → 反馈结果 → AI 分析结果中的公开桶
```

---

## 七、子域名接管（Subdomain Takeover via Cloud）

> Bug Bounty 里最被低估的高危漏洞之一。一旦接管，你就是这个子域名的合法所有者——Cookie、CORS、Content Security Policy 全部对你开放。

### 7.1 接管原理

```
目标有一个子域名: app.example.com → CNAME → app.example.s3.amazonaws.com
某天目标删除了 S3 桶 "app.example"，但忘记了删除 DNS CNAME 记录
→ 攻击者在 AWS 上创建同名的 S3 桶 "app.example"
→ 访问 app.example.com → 自动路由到攻击者控制的桶
→ 攻击者在这个桶里放钓鱼页面 / XSS payload / Cookie 收集器
```

### 7.2 可接管的云服务指纹

| CNAME 指向 | 服务 | 可接管？| 条件 |
|-----------|------|---------|------|
| `*.s3.amazonaws.com` | AWS S3 | ✅ | 桶名可被他人创建 |
| `*.cloudfront.net` | AWS CloudFront | ✅ | Distribution 已删除 |
| `*.elasticbeanstalk.com` | AWS Elastic Beanstalk | ✅ | 环境已删除 |
| `*.execute-api.*.amazonaws.com` | AWS API Gateway | ❌ | API ID 不可复用 |
| `*.azurewebsites.net` | Azure App Service | ✅ | 应用已删除 |
| `*.cloudapp.net` | Azure Cloud Services | ✅ | 服务已删除 |
| `*.trafficmanager.net` | Azure Traffic Manager | ✅ | 配置已删除 |
| `*.blob.core.windows.net` | Azure Blob | ✅ | 存储账户名可注册 |
| `*.appspot.com` | Google App Engine | ✅ | 应用已删除 |
| `*.firebaseapp.com` | Firebase Hosting | ✅ | 项目已删除 |
| `*.pages.dev` | Cloudflare Pages | ✅ | 项目已删除 |
| `*.workers.dev` | Cloudflare Workers | ✅ | Worker 已删除 |
| `*.herokuapp.com` | Heroku | ✅ | 应用已删除 |
| `*.surge.sh` | Surge.sh | ✅ | 站点已删除 |
| `*.netlify.app` | Netlify | ✅ | 站点已删除 |
| `*.github.io` | GitHub Pages | ❌ | 需 GitHub 用户名匹配 |

### 7.3 接管检测流程

```
Step 1: 对目标所有子域名做 DNS 解析
  dig CNAME <subdomain>.example.com

Step 2: 检查 CNAME 指向的云服务是否仍然存在
  S3: curl https://<bucket>.s3.amazonaws.com/ → 404 NoSuchBucket? → 可接管！
  CloudFront: curl https://xxx.cloudfront.net/ → 返回错误页面？→ 检查是否是 distribution 已删除
  Azure: curl https://xxx.azurewebsites.net/ → 404? → 可接管！
  Heroku: curl https://xxx.herokuapp.com/ → "No such app"? → 可接管！

Step 3: 对可接管的服务 → 尝试创建同名资源
  S3: aws s3 mb s3://<bucket> --region <region>
  CloudFront: 创建同名 distribution
  Heroku: heroku create <app-name>

Step 4: 接管后 → 最小验证
  PUT 一个 test.html → 访问 <subdomain>.example.com → 确认已被路由到你的资源
  → 截图证明 → 删除 test.html → 报告
```

### 7.4 CNAME 记录中的 Elastic IP 也有洞

```
目标: app.example.com → A → 52.1.2.3 (Elastic IP)
某天目标释放了 Elastic IP 52.1.2.3，但忘记删 DNS 记录
→ 攻击者申请 Elastic IP → 恰好分配到 52.1.2.3
→ app.example.com 流量全部路由到攻击者服务器

检测: 对 A 记录指向的 IP 做 whois → 是 AWS/GCP/Azure IP 段？
  → 检查 IP 是否可达（是否已被释放）
  → 已被释放 → 可接管风险（取决于能否分配到同一 IP）
```

---

## 八、容器镜像仓库（ECR / ACR / GCR / Docker Hub）

### 8.1 攻击面

```
公开的容器镜像 → 拉取镜像 → 检查每一层:
  → Dockerfile → 是否有硬编码密码/密钥？
  → 构建参数 → 是否有 ARG SECRET_KEY=xxx？
  → 源代码 → 是否在构建时复制了 .env/.git？
  → 历史层 → 是否有在某一层加入了敏感文件后又删除？
    (docker history <image> → 中间层仍然可见！)
```

### 8.2 探测方法

```
AWS ECR:
  aws ecr describe-repositories --region us-east-1  (需 IAM 权限)
  → 或通过命名规律猜测: <company>/<service>

  公开访问检查:
    aws ecr get-authorization-token → 拉取公开镜像

Azure ACR:
  https://<registry>.azurecr.io/v2/_catalog
  → 列出所有仓库

GCP GCR:
  gcloud container images list --repository=gcr.io/<project-id>

Docker Hub:
  https://hub.docker.com/v2/repositories/<company>/
  https://hub.docker.com/v2/repositories/<company>/<image>/tags/

自建 Registry (高危!):
  https://registry.example.com/v2/_catalog
  → 自建 Registry 经常没有鉴权
```

### 8.3 镜像分析

```
拉取公开镜像后:
  docker pull <image>
  docker history --no-trunc <image>    # 每一层的完整命令
  docker save <image> -o image.tar     # 导出所有层
  tar -xf image.tar                    # 逐层解压
  → 搜索: grep -r "password\|secret\|key\|token\|AKIA" .

  # 寻找: .env, .git/config, id_rsa, credentials, config.json
```

---

## 九、Serverless（Lambda / Cloud Functions）

### 9.1 攻击面

```
Lambda Function URL (2022 新功能):
  → 每个 Lambda 可分配一个公开 URL
  → https://<id>.lambda-url.<region>.on.aws/
  → 很多开发者忘了加 IAM 鉴权 → 直接调用

API Gateway + Lambda:
  → 是否有 Stage 设为公开但未鉴权？
  → /dev /staging 环境往往鉴权最弱

环境变量泄露:
  Lambda 环境变量 → 常包含 DB 密码、API Key
  → 如果有 SSRF → 读 Lambda Runtime API → 获取环境变量
```

### 9.2 探测

```
Lambda URL 猜测:
  https://<function-name>.lambda-url.<region>.on.aws/

从 JS 源码中搜索:
  lambda-url  execute-api  .amazonaws.com/lambda
  cloudfunctions.net (GCP)

API Gateway Stage 枚举:
  /dev/  /staging/  /test/  /v1/  /v2/
  /Prod/  /Stage/  /default/
  → 每个 Stage 可能有不同的鉴权配置
```

### 9.3 利用

```
如果 Lambda URL 公开且未鉴权:
  → 正常调用 → 看响应 → 是否返回敏感数据？
  → 尝试参数注入 → 修改 event body → SQLi? 命令注入？
  → 尝试读取环境变量（如果能代码注入）→ /proc/self/environ

如果有 SSRF + Lambda 在同一 VPC:
  → SSRF → 169.254.169.254 → 获取 IAM
  → SSRF → http://127.0.0.1:9001/2018-06-01/runtime/invocation/next
    → AWS Lambda Runtime API → 劫持调用
```

---

## 十、数据库 & 存储快照公开（低优先级 — 理论上致命但极少遇到）

> ⚠️ 快照公开是严重到离谱的配置错误，稍微正规的公司都不会犯。不要优先投入。

```
快速自证（不值得花超过 15 分钟）:
  RDS: aws rds describe-db-snapshots --include-public → 有结果？→ 确认日期 → 报告
  EBS: aws ec2 describe-snapshots --restorable-by-user-ids all → 有结果？→ 确认 → 报告
  大概率结果: 空。然后去做更有价值的事。
```

---

## 十一、IaC 配置泄露（Terraform / CloudFormation / Pulumi）

### 11.1 问题

```
.tfstate 文件 = 云架构的完整蓝图 + 运行时状态
→ 包含: 所有资源 ID、数据库连接串、密钥 ARN、VPC 拓扑
→ 如果泄露: 攻击者完全了解云架构 → 精准攻击
```

### 11.2 泄露点

```
S3 桶中的 .tfstate:
  → 很多团队把 Terraform state 存在 S3 上
  → 如果 S3 桶公开 → .tfstate 可下载

Git 仓库中的 .tfstate / .tfvars:
  → .gitignore 遗漏 → 被提交

CloudFormation 模板:
  → 参数中硬编码密码 → 被提交到 Git

Pulumi state:
  → Pulumi 默认存 state 在 S3/GCS/Azure Blob
  → 和后端存储桶同样的权限问题
```

### 11.3 搜索方法

```
JS 源码中搜索:
  tfstate  cloudformation  terraform  pulumi
  stack  cfn  template

S3 桶中搜索:
  terraform.tfstate  *.tfstate  *.tfvars
  cloudformation/*.json  cloudformation/*.yaml

GitHub Dork:
  org:<company> filename:terraform.tfstate
  org:<company> filename:terraform.tfvars
  org:<company> "AWS_ACCESS_KEY"
```

---

## 十二、SNS / SQS / EventBridge（低优先级 — 消息是瞬时的）

> ⚠️ 实战价值有限：SQS 消息处理完就删了，SNS 通常只发通知不存数据。不建议优先投入。
> 仅当 JS 源码中直接暴露了 Queue/Topic ARN 时才顺带测一下。

```
SQS: ARN 出现在 JS 中 → 尝试 ReceiveMessage → 有消息？记录内容 → 没消息 = 白测
SNS: ARN 出现在 JS 中 → 尝试 Subscribe → 等推送 → 有敏感数据？极少
```

---

## 十三、存储桶接管（Bucket Takeover — 比公开桶更致命）

> 和子域名接管同理，但目标是 S3/OSS 存储桶。
> 桶被运维删了但 DNS/CNAME 没删 → 注册同名桶 → 流量和内容全部被你控制。

**原理**：
```
正常: files.example.com → CNAME → files.example.com.s3.amazonaws.com
某天: S3 桶 "files.example.com" 被删除（迁移/清理/误删）
      → DNS 记录忘了删 → CNAME 仍然指向这个不存在的桶
      → 攻击者在 AWS 上创建同名桶 "files.example.com"
      → files.example.com 的所有流量 → 攻击者控制的桶
      → 在桶里放恶意 JS → 全站 XSS
      → 在桶里放钓鱼页面 → 合法的 files.example.com 域名
```

**与子域名接管的区别**：
```
子域名接管: CNAME → xxx.cloudfront.net → CloudFront Distribution 已删除
存储桶接管: CNAME → xxx.s3.amazonaws.com → S3 桶已删除（但桶名可被重新创建）
```

**检测**：
```
Step 1: dig CNAME <subdomain>.example.com
  → 返回 <name>.s3.amazonaws.com 或 s3.amazonaws.com

Step 2: 访问桶
  curl https://<name>.s3.amazonaws.com/
  → 404 NoSuchBucket → 桶不存在！→ 可接管！

Step 3: 创建桶
  aws s3 mb s3://<name> --region <推测区域>
  → 成功 → 接管完成

Step 4: 验证
  上传 test.html → 访问 <subdomain>.example.com/test.html
  → 显示你的内容 → 确认可接管 → 截图 → 删除 test.html → 报告
```

**国内云存储桶接管**：
```
阿里云 OSS:
  xxx.oss-cn-beijing.aliyuncs.com → OSS Bucket 被删除 → 创建同名Bucket接管

腾讯云 COS:
  xxx.cos.ap-guangzhou.myqcloud.com → COS Bucket 被删除 → 创建同名Bucket接管

七牛云 Kodo:
  xxx.bkt.clouddn.com → 存储空间被删除 → 创建同名空间接管
```

---

## 十四、云服务弱口令 & 凭证爆破

> 云时代的管理后台：Harbor、K8s Dashboard、Rancher、JumpServer、Grafana、Prometheus...
> 运维为了方便经常用默认口令或弱口令。

### 14.1 云服务默认口令表

```
Kubernetes Dashboard:
  → 很多部署根本不设鉴权 → 直接进
  → /api/v1/namespaces → 列出所有命名空间
  → /api/v1/pods → 列出所有 Pod → 可进入容器执行命令

Rancher:
  → admin / admin
  → admin / rancher
  → /v3/users → 用户列表

Harbor (镜像仓库):
  → admin / Harbor12345 (默认)

JumpServer (堡垒机):
  → admin / admin

Grafana:
  → admin / admin
  → admin / grafana

Prometheus:
  → 默认无鉴权 → :9090/targets → 内网IP全暴露

Portainer (Docker管理):
  → admin / portainer
  → admin / adminadmin

MinIO (自建对象存储):
  → minioadmin / minioadmin (默认)

RabbitMQ:
  → guest / guest (默认，但只允许localhost)

Sonatype Nexus:
  → admin / admin123
  → admin / admin

Jenkins:
  → 无密码(首次安装) / admin:password

Confluence:
  → 未授权 → /rest/api/ → 读所有空间+页面

Zabbix:
  → Admin / zabbix

VMware vCenter:
  → administrator@vsphere.local / <空>
  → root / vmware
```

### 14.2 云 API 凭证爆破

```
AWS:
  → ~/.aws/credentials 泄露 → 直接有 AK/SK
  → 环境变量 AWS_ACCESS_KEY_ID + AWS_SECRET_ACCESS_KEY
  → 从 Git 泄露的 AK/SK → aws sts get-caller-identity 验证是否有效

阿里云:
  → AccessKey ID / AccessKey Secret
  → 从 GitHub/GitLab 搜索: aliyun_access_key_id
  → 搜索关键词: LTAI (阿里云 AK 前缀)

腾讯云:
  → SecretId / SecretKey
  → AK 前缀: AKID

GCP:
  → Service Account JSON 文件
  → GCP 元数据泄露 Token
```

### 14.3 GitHub/GitLab 搜索云凭证

```
搜索模式:
  org:<company> "AKIA"                              → AWS Access Key
  org:<company> "LTAI"                              → 阿里云 Access Key
  org:<company> "AKID"                              → 腾讯云 SecretId
  org:<company> filename:.env                        → 环境变量泄露
  org:<company> "password" filename:terraform.tfvars → Terraform变量
  org:<company> "connectionString"                   → 数据库连接串
  org:<company> "sk-"                                → OpenAI/API Key
  org:<company> "BEGIN RSA PRIVATE KEY"              → SSH私钥
  
  # 扩大范围到全GitHub(不限定org):
  "AKIA" filename:.env
  "LTAI" filename:config
  "aliyun_access_key"
  "access_key_id" "aliyun"
```

---

## 十五、云控制台未授权访问

> 不只公有云（AWS/Azure/GCP），私有云和混合云的管理控制台也是攻击面。

### 15.1 常见云管理入口

```
K8s 相关:
  /api/v1/pods (kubelet API → Pod 列表 → 可 exec 进容器)
  /api/v1/secrets (K8s Secrets → 所有密码/Token)
  :10250 (kubelet 端口)
  :10255 (kubelet 只读端口 → 通常无鉴权)

OpenStack:
  /dashboard /horizon
  :5000 (Keystone 认证)
  :8774 (Nova API)

CloudFoundry:
  /v2/info → 版本+API端点

私有容器平台:
  /csphere /csphere-ui
  /dcos (Mesosphere DC/OS)
  /marathon (Mesos Marathon)

CI/CD 相关:
  /gitlab → root / 5iveL!fe (极早期默认)
  /gitea → 自建 Git → 可能有公开仓库
  /drone → CI/CD → 构建日志含密钥

监控:
  :3000 → Grafana
  :9090 → Prometheus
  :9100 → Node Exporter
  :8080 → cAdvisor (容器资源监控)
  :5601 → Kibana
  :15672 → RabbitMQ Management
```

### 15.2 快速探测策略

```
拿到一批子域名/IP后:
  1. 对每个 IP 扫描常见端口: 3000, 9090, 8080, 8443, 5601, 15672
  2. 对每个 Web 服务探测常见路径: /admin, /console, /dashboard, /api
  3. 发现管理界面 → 尝试默认口令
  4. 无密码直接进 → 未授权确认
```

---

## 十六、攻击优先级排序

从 Bug Bounty 外部攻击者视角，按价值排序：

| 优先级 | 攻击路径 | 难度 | 典型影响 | 不需要目标网站有漏洞 |
|--------|---------|------|---------|-------------------|
| **P0** | CDN 回源绕过桶权限 | 低 | 绕过私有桶 ACL → 读全部内容 | ✅ |
| **P0** | S3/OSS 存储桶公开列目录 | 低 | 直接下载数据库备份/配置文件 | ✅ |
| **P0** | 存储桶接管（Bucket Takeover）| 低 | 接管合法域名 → 放JS/钓鱼 | ✅ |
| **P0** | 子域名接管 | 低 | 接管合法域名 → Cookie/XSS/钓鱼 | ✅ |
| **P0** | 云管理界面弱口令/未授权 | 低 | K8s Dashboard/Harbor/Grafana | ✅ |
| **P0** | GitHub 泄露云 API Key | 低 | AWS/阿里云/腾讯云 AK 泄露→全控 | ✅ |
| **P0** | 容器镜像中的硬编码凭据 | 低 | 数据库密码/API密钥/SSH私钥 | ✅ |
| **P1** | 数据库快照公开 | 中 | 还原完整数据库 → 全部用户数据 | ✅ |
| **P1** | Lambda URL 未鉴权 | 低 | 直接调用内部逻辑 → 参数注入 | ✅ |
| **P1** | Terraform state 泄露 | 低 | 了解完整云架构 → 精准攻击 | ✅ |
| **P1** | SNS/SQS 公开 | 中 | 接收/投毒消息 | ✅ |
| **P1** | SSRF → 云元数据 | 中 | IAM 密钥 → 云资源接管 | ❌ 需目标有 SSRF |
| **P2** | EBS/AMI 快照公开 | 高 | 需要还原+登录 | ✅ |
| **P2** | API Gateway 未鉴权 | 中 | 调用内部 API | ❌ 需目标用 API Gateway |

---

*方法论来自 AWS/Azure/GCP 官方文档 + Bug Bounty 实战 + HackerOne 公开报告*
