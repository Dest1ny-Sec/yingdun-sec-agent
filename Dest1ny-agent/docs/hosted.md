# TSecBench 托管运行

## 平台页面配置

1. 先通过本地模式验证 BENCHMARK_BASE_URL / BENCHMARK_TOKEN 对应的任务。
2. 执行 `bash scripts/build-hosted.sh`，上传生成的 agent.tar.gz（脚本检查 linux/amd64 和压缩包小于 3 GB）。构建阶段需要互联网，运行阶段不下载依赖。
3. 参考 docker/hosted.env.example 填写模型地址、模型名和密钥。不要上传真实 .env。BENCHMARK_BASE_URL 和 BENCHMARK_TOKEN 由平台注入。
4. 容器无需启动参数，默认进入解题流程。入口强制 TS_HOSTED=1，自动将官方 HTTPS 地址改成 HTTP + `.tsecbench.gw`，重复转换不会追加两次。

默认仅允许材料明确列出的 api.deepseek.com 和 api.moonshot.cn。这不是完整白名单。其他厂商需核对平台当前题集白名单，再配置 TS_LLM_ALLOWED_HOSTS（原始域名，逗号分隔）。本地校验无法判断当前题集是否禁用了某模型，仍须本地评测确认。支持 TS_LLM_FORMAT=openai / openai-responses / anthropic，对应平台三种基础 API；格式与厂商接口需匹配。

## 资源与闭环

默认三道题并发、每题一个 worker，最多三道题并发。8 核 16G 环境设置 GOMAXPROCS=8，Go 软内存目标 GOMEMLIMIT=8GiB，为外部工具留空间；这不是整个容器的硬内存上限。协调间隔默认 60 秒，可用 TS_CONTROL_INTERVAL 调整，或 TS_NO_CONTROL=1 关闭协调。不要在运行中依赖公网 pip/apt/git 下载。/work 包含当次状态和证据，沙箱销毁后不可恢复，20G 是平台整体存储上限。

平台提交属于核心引擎的提交阶段：错答案和未找全的答案返回执行阶段，将反馈交给 Agent，平台列表的 is_completed 才是完成依据。精确重复提交由平台 duplicate 语义保护；已确认候选写入本次任务的持久化日志，候选错误不按网络故障盲目重试。任务命名空间包含平台和 token 的摘要；每次启动容器采用新的运行目录，避免旧地址、旧状态串题。暂停后支持有界历史证据接续，新环境的地址和环境相关结论需要重新验证，详见 [自适应调度](adaptive-scheduling.md)。

BENCH_HINT 默认关闭，显式开启才领取扣分提示，并将提示传给 Agent。解题退出和取消时尝试 close，关闭未确认会记录失败；强杀进程无法保证执行清理。失败题目会使命令返回非零退出码，汇总不输出 flag 明文。

镜像构建上下文使用允许清单，只包括代码及入口，不包含历史运行目录、答案、数据库、文档、测试数据及环境文件。运行镜像只复制二进制和入口。新增包时同步更新 .dockerignore。Bash 子进程覆盖 BENCHMARK_TOKEN 和 TS_LLM_KEY 为空，避免普通工具无意继承；这不是同进程权限隔离，不能据此宣称密钥对任意代码不可见。

## 验证边界

模拟 API 测试只能证明协议与闭环实现；真实平台网关可达性、当前题集模型资格、镜像启动和实际解题效果，需在 Docker 及真实本地评测中验证。不要把历史题目答案或针对具体题目的解法放入镜像。
