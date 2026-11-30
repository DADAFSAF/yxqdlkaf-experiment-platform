# 全链路压测工具选型

适用范围为[四项目场景目录](scenarios.md)的 34 条场景。已登记的分类及当前主工具以场景目录为准。

| 项目 | 主力与现有入口 | 专项与备选 |
| --- | --- | --- |
| Web | k6 本地 CLI 驱动业务流量。Java 项目提供业务结果、JVM、连接池及下游指标 | Locust、JMeter、Gatling 随实际协议缺口或既有脚本评估 |
| 离线数仓 | 复用现有调度及实际部署的 Hive Beeline 或 Spark 作业入口。项目维护受控输入、分区发布与 SQL 对账 | TPC-DS 用于计算基线，HiBench 保留为引擎对比备选 |
| 实时数仓 | Kafka 自带性能工具建立消息层基线。实际验收使用受控业务事件、真实 Flink 作业和下游对账 | Nexmark 用于流处理基准。OpenMessaging Benchmark 留作消息系统对比 |
| Agent–MCP–Harness | k6 从任务接口施压。按 run_id 串联排队、执行、MCP 调用、终态和诊断证据。先测零模型任务 | 单测兼容模型服务时评估 vllm bench serve，端到端流式任务按实测协议选择方案 |

k6 脚本与负载配置随项目版本管理。安装体积、内存和并发容量在部署版本及目标 VMware 环境实测。复用原生入口仍需准备测试数据、隔离资源和取证脚本。

## 评审补充

### 发压端与被测端分别取证

记录发压端 CPU、内存、网络和发压进程资源，以及计划到达率、实际发出量、有效完成量和丢弃迭代。注意丢弃迭代也可能由被测端响应变慢和虚拟用户额度不足造成。发压机饱和、负载未如约送达或因同机竞争无法归因时，标记为未能确认被测端容量。先用现有观测或系统进程与主机指标，缺宿主机指标时再评估 node_exporter。k6 输出负责 k6 指标，宿主机指标单独采集。负载上限和资源留量通过本机基线确认。 [k6 大规模测试指南](https://grafana.com/docs/k6/latest/testing-guides/running-large-tests/) · [丢弃迭代](https://grafana.com/docs/k6/latest/using-k6/scenarios/concepts/dropped-iterations/) · [node_exporter](https://prometheus.io/docs/guides/node-exporter/)

### Agent 流式协议

先核对正式入口是任务提交与轮询、SSE 还是 WebSocket。轮询仍按任务提交、排队与终态计时。WebSocket 优先验证内置 k6/websockets。SSE 有专项需求时再评估扩展或轻量异步客户端。流式验收记录连接建立、首个业务数据事件、结束及断开回收。有协议或服务端证据时单列首 Token 延迟。模型服务基准和 Harness 端到端结果分别记录。 [k6 WebSocket 文档](https://grafana.com/docs/k6/latest/using-k6/protocols/websockets/) · [SSE 扩展候选](https://github.com/phymbert/xk6-sse) · [vLLM 基准](https://docs.vllm.ai/en/latest/benchmarking/cli/)

### 小文件生成

先在隔离路径生成同一份逻辑数据的不同文件布局，记录总行数、文件数、大小分布、格式和压缩。优先复用现有造数脚本或引擎写出能力。缺可控 Parquet 生成入口时，再评估 PyArrow 小脚本。ORC 按项目实际格式及写出能力决定。对 HDFS 场景单独观测 NameNode 元数据访问与调度开销。数据准备先于计时执行，测试文件按批次归属回收。 [PyArrow Parquet 文档](https://arrow.apache.org/docs/python/parquet.html)

### 实时消息编解码对照

在 STREAM-08 下加入项目实际支持的 JSON、Avro 或 Protobuf 对照。固定逻辑事件、到达率、分区及下游批量，记录实际字节速率、生产端与 Flink 编解码 CPU、端到端延迟和输出对账。消息格式变化导致的字节量差异单独记录，以辅助区分编解码和网络成本。
