# 企业中的流量录制与回放

流量录制把一次真实交互保存为可复用的样本，用于缺陷复现、自动化回归、迁移验收、构建压测负载和数据重放。保存内容由验收目标决定，可以是一笔订单的请求序列、一段 Kafka 事件、一批离线作业输入，或者一次 Agent 的任务与工具交互。

## 典型场景

| 场景 | 保存什么 | 回放后看什么 |
| --- | --- | --- |
| 线上缺陷复现 | 问题请求、响应、关键依赖回执及调用顺序 | 在隔离环境复现问题。例如支付回调迟到后订单被错误关闭，修复后用相同交互核对订单终态和退款流水。 |
| 自动化回归 | 关键业务及历史缺陷的代表样本，连同测试数据和预期结果 | 在 PR、提测或发布前重复执行，报告哪些字段或业务状态发生变化。[Keploy 录制与回放原理](https://keploy.io/docs/keploy-explained/how-keploy-works/) |
| 服务重构与迁移验收 | 旧服务的代表性请求、响应和相关状态变化 | 将同一输入交给新旧实现，比较响应和状态变化。Netflix 将回放用于播放相关 API 重构和 REST 到 gRPC 的迁移。[Netflix 迁移实践](https://netflixtechblog.com/migrating-critical-traffic-at-scale-with-no-downtime-part-1-ba1c7a1c7835) · [Google SRE 迁移实践](https://sre.google/prodcast/transcripts/sre-prodcast-01-05/) |
| 构建有代表性的压测负载 | 接口比例、请求大小、调用顺序和突发分布 | 按代表性的请求组合发压，测容量和瓶颈。Uber Ballast 支持使用采集流量作为压测输入。[Uber Ballast](https://www.uber.com/us/en/blog/introducing-ballast-an-adaptive-load-test-framework/) |
| 数据重放、补跑与对账 | Kafka 事件、分区和位点范围，或离线批次的输入快照与参数 | 重放指定范围，核对漏记、重复和指标变动。Netflix 使用 Kafka 保留可回放事件，并将历史事件持久化到 Iceberg 以支持回补。[Netflix 实时数据实践](https://netflixtechblog.com/how-and-why-netflix-built-a-real-time-distributed-graph-part-1-ingesting-and-processing-data-80113e124acc) |
| Agent 行为回归 | 任务输入、工具调用与返回、最终输出和任务状态 | 更换模型、提示词或工具后，核对工具选择、证据引用和任务结果。固定工具回执可帮助定位变化来源。[Anthropic Agent 评测实践](https://www.anthropic.com/research/demystifying-evals-for-ai-agents) |

## 按系统类型看回放样本

| 系统 | 代表样本 | 自动断言 |
| --- | --- | --- |
| Java Web | 下单请求与支付回调，配套独立的测试订单和初始库存 | 订单终态、库存扣减次数和扣减流水一致。 |
| 离线数仓 | 某业务日的输入快照、作业参数和口径版本 | 对同一输入运行新旧 SQL，识别哪些业务键或指标变化。 |
| 实时数仓 | 带乱序、迟到或重复事件的 Kafka 样本，保留事件时间、业务键和分区内顺序 | 核对 Flink 窗口结果、迟到更新及下游去重。 |
| Agent 系统 | 一次诊断任务及只读工具回执，配套可查的证据样本 | 核对诊断结论、证据引用、调用范围和任务终态。 |

测试用的录制应保留复现所需的输入、顺序和依赖条件，样本持久化前完成脱敏。涉及写入的回放使用隔离目标，支付和通知等副作用走测试入口。进入自动化回归的样本应有可重复执行的步骤和明确的断言，以便区分真实回归与时间戳、动态 ID 等预期差异。
