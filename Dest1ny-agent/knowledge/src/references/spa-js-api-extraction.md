# SPA 前端 JS 爆破 — API 全量提取

> 来源：某校园一卡通云平台渗透实录（376个API端点从4.6MB JS中提取）

---

## 核心方法论

**SPA（Vue/React/Angular）所有后端 API 端点必定出现在前端 JS 中。翻 JS 胜于猜路径。**

## 提取步骤

### 1. 定位关键文件
```
Vue:    chunk-vendors.xxx.js (框架+axios) → app.xxx.js (路由+业务) → chunk-xxx.js (模块)
React:  main.xxx.js → chunk-xxx.js
Angular: main.xxx.js → polyfills.xxx.js → 各模块 js
```

### 2. 定位请求封装层
```
搜索: axios.create | baseURL | apiClient | fetch | http.post | $http
提取: baseURL 前缀 + 所有请求路径
```

### 3. 提取路由表
```
Vue:    搜索 router | routes: | path: | component:
React:  搜索 BrowserRouter | Route path=
Angular:搜索 RouterModule | path:
```

### 4. 提取 API 端点
```python
# 正则匹配模式（按优先级）
patterns = [
    r'baseURL\s*:\s*["\']([^"\']+)["\']',       # axios baseURL
    r'(?:post|get|put|delete)\s*\(\s*["\']([^"\']+)["\']',  # http method calls
    r'url\s*:\s*["\']([^"\']+)["\']',            # url config
    r'path\s*:\s*["\'](/[^"\']+)["\']',          # route paths
    r'["\'](/api/[^"\'\s]+)["\']',               # API path strings
]
```

### 5. 分类评分
| 功能域 | 风险 | 关键词 |
|--------|------|--------|
| 文件管理 | 极高 | /file/upload, /file/delete, /upload |
| 认证授权 | 高 | /auth/login, /auth/token, /oauth |
| 数据导出 | 高 | /export, /download, /report |
| 系统配置 | 极高 | /system/config, /admin/param, /backup |
| 用户管理 | 高 | /user/list, /member/info |

---

## 实战指标

| 指标 | 典型值 |
|------|--------|
| JS 总大小 | 2-6 MB（压缩后） |
| 提取耗时 | 30-60 min（含交叉验证） |
| 端点数量 | 30-400+ |
| 命中率 | 95%+（所有真实使用的 API） |

---

## 关键提醒

- **安装源映射**: 如果有 `.js.map` 文件，下载后用 `source-map` 库还原未压缩源码
- **交叉验证**: 同一个端点可能出现在路由表、服务层、 axios 调用三处，交叉比对去重
- **硬编码凭据**: 搜索 `token | password | key | secret | admin | test `
- **内网地址**: 搜索 `127.0.0.1 | 10. | 192.168. | :[0-9]{4}`
- **开发环境配置**: `VUE_APP_ | process.env. | development | mock`
