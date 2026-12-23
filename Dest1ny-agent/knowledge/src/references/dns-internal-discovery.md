# DNS CNAME 内网拓扑发现

> 来源：某校园一卡通云平台 — CNAME 解析链泄露 Git/Jenkins/Wiki 内网 IP

---

## 原理

目标使用 CDN（如阿里云 CDN），DNS 为 `git.company.com → CNAME → cdn.dnsv1.com.cn`。但某些 CDN 配置不当或子域没走 CDN，解析链中直接暴露源站内网 IP。

## 操作步骤

### 1. 全量子域解析
```bash
for sub in $(cat subs.txt); do
  # 先取最终 IP
  ip=$(dig +short "$sub.target.com" | tail -1)
  # 再取 CNAME 链
  cname=$(dig +short "$sub.target.com" CNAME)
  echo "$sub | $ip | $cname"
done
```

### 2. 识别内网 IP
```python
# 10.x.x.x → A类私有
# 172.16-31.x.x → B类私有
# 192.168.x.x → C类私有
```

### 3. 绘制拓扑
```
同一内网 IP 上的多个服务 = 同一个子网
不同内网 IP 段 = 不同网段（防火墙隔离）

示例:
  10.10.10.10: Git + Jenkins → 运维子网
  10.10.20.20: Wiki → 知识管子网
  10.10.30.30: ERP → 业务子网
```

## 价值

- 白拿内网拓扑图 — 后续横向移动的导航
- 不堵边界防火墙 — 知道哪些服务在同一个网段里
- CDN 未隐藏源站 — 可直接绕过 CDN 访问源站

## 关键提醒

- 即使内网 IP 不通公网，拓扑信息本身就值钱
- 重点关注 Git/Jenkins/Confluence 等高价值服务的内网位置
- 同一 IP 承载多服务 = 服务器暴露面大 = 容易被打穿
