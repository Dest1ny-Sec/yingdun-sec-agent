# 自适应调度镜像验证记录（2026-11-22）

- 镜像：destiny-agent:hosted，linux/amd64。
- Image ID：sha256:61f7610d14597176720f763797d2538c913f051e3343e4b90b7b80b3e9bfd3ac
- 镜像大小：521649024 字节；上传包：127094370 字节。
- 上传包 SHA256：9f93c8b2f77b8048440ed1ec84c26304db4c0c82e9c941edc6d0f3dda5984837
- gzip 完整性检查和 docker load 导入通过，导入前后 Image ID 一致。
- 全量 go test -race ./... 与 go vet ./... 通过。
- 新增回归：检查点措辞变化仍触发复核；允许有进展的探索超过复核间隔；虚构事实 ID 与缺少复核决定会被拒绝；SDK 片段收尾保留证据和检查点；三槽并发上限、FIFO 换题、暂存状态、新环境历史导入和答案日志延续；启动 pending 等待、临时资源错误重试、关闭未确认时停止派发。
- 最终镜像断网端到端一：错误答案→部分正确→独立复核继续→全部正确，已接受候选不重复提交，列表确认完成，释放资源成功。
- 最终镜像断网端到端二：环境 pending→available；难题 A blocked→独立复核暂存→关闭 A→先完成 B→重开 A；新地址和失败历史进入 planner，最终两题完成，A Attempts=2，Failed=0，Paused=0，全部 close 确认。
- DeepSeek 原始 HTTPS 地址被转换成 HTTP 网关域名；模拟数据只在临时测试挂载中，不包含在镜像里。
- 旧代码和旧上传包备份：/private/tmp/destiny-before-adaptive-20261122-165851；旧镜像保留为 destiny-agent:before-adaptive。

默认三道题并发、每题一 worker。24 工具轮次是保存检查点的片段，三个片段后复核，不是题目总轮数限制。有依据的探索可持续；暂无可信路线则暂存让位，默认后续回访一次，可调 BENCH_REVISITS。回访后仍无方向则明确 Paused、未完成并非零退出。

恢复是同一进程评测期间的新环境有界证据接续，不是虚拟机/进程快照；完整旧运行目录保留在当次 /work。跨进程调度队列和平台销毁沙箱后的自动恢复未实现。复核包含模型判断，无法保证识别所有语义重复或保证解出题目。本机 Docker VM 约 8GB，未做真实 16GB 平台负载测试。尚未使用真实 DeepSeek 密钥和真实平台任务完成正式本地评测，因此这些结果不是官方题集成绩。

详见 [自适应调度](adaptive-scheduling.md) 和 docker/hosted.env.example。
