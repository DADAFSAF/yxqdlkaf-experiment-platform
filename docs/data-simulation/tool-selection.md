# 仿真造数开源工具调研

本文记录第 2 步工具选型依据和全部 36 条用例的覆盖路径。第 3 步的分类与主项目绑定关系见[场景目录](scenarios.md#造数分类与主开源项目)。

## 覆盖 36 条场景的 5 项开源项目

| 入选项目 | 角色 | 接入位置 | 覆盖职责 |
| --- | --- | --- | --- |
| Grafana k6 | 业务请求驱动 | Go 平台按任务调用的 CLI | 驱动 Web 业务 HTTP 请求与并发。支付回执、业务时钟和账务由测试入口及项目断言提供 |
| Apache Kafka Producer API | 事件写入 | 实时项目已有 Kafka 与客户端 | 发送带固定事件 ID、键及时间戳的事件，记录实际分区和确认位点 |
| Apache Flink | 被测组件及验收通道 | 实时项目已有作业、checkpoint 和 sink | 验收窗口、变更流和事务提交须走实际作业。内置 DataGen 仅用于局部验证 |
| PyArrow | 文件写入 | 离线项目按需加载的 Python 库 | 按显式 schema 写入不同版本的 Parquet。文件已由项目入口准备时直接复用 |
| Promptfoo | 用例运行及评测 | 平台按任务调用的 Agent 评测 CLI | 读取固定用例，经适配器提交 Harness 任务、收集真实回执，执行独立断言并输出逐例结果。[自定义 Provider](https://www.promptfoo.dev/docs/providers/custom-api/) · [结构化断言](https://www.promptfoo.dev/docs/guides/evaluate-json/) |

Java Web 用固定业务样本和测试夹具准备数据。离线数仓沿用现有造数、调度和查询入口。Agent 由 Harness 与 MCP 测试入口提供任务、证据与权限审计，Promptfoo 用来编排用例和验收回执。上述项目入口属于 36 条场景的必要依赖。

未入选的 4 项为 Datafaker、Faker、Kafka Connect Datagen 和 DeepEval。固定样本已能表达当前字段与业务约束，精确事件序列由 Kafka Producer 支撑，Agent 用例运行和断言由 Promptfoo 统一承担。

### 关联样本生成由各项目夹具承担

各业务项目维护按场景版本化的生成脚本或固定输入。夹具负责 schema、主外键、业务时序、金额与事件分布，并登记与输入配套的预期结果或拒绝清单。可复用样本走统一的样本 ID 和版本登记，Go 平台负责批次编排与证据归档。[可复用样本登记](scenarios.md#可复用样本登记)

- Java Web 夹具生成用户、会话、商品和订单关联，包含未转化分支。退款场景另构造多商品、优惠和运费分摊数据，用独立期望核对金额。
- 离线数仓夹具构造 SCD2 的版本区间、边界事实和脏值，并按记录键登记预期拒绝原因。PyArrow 负责将这些输入写成指定 schema 的文件。
- 实时数仓夹具构造事件时间、顺序、重复 ID、分区键和预期窗口结果。Agent 夹具构造任务树、证据、权限与逐例预期。

### 真实 CDC 的源库写入与取证

`STREAM-DATA-04` 使用源库写入夹具。实时数仓项目脚本调用源库原生 SQL CLI 或项目现用数据库驱动，在获准的隔离测试表提交初始行，并依据可观测的快照阶段在切点两侧提交插入、更新和删除。夹具留存写入的业务键、提交结果和预期最终镜像。

项目的实际 CDC 连接器负责抓取快照及日志，记录快照完成状态和日志位点。验收用源库回执、CDC 变更、下游镜像对账。例证中的 Debezium MySQL 连接器承担捕获职责。环境缺少适用连接器或无法取得切点证据时，该场景记为阻塞。[Debezium MySQL 快照和日志捕获](https://debezium.io/documentation/reference/stable/connectors/mysql.html)

## 调研记录

Stars 来自 2026-11-29 的 GitHub 仓库 API 快照。Apache Kafka、Flink 和 Arrow 的数字来自整个项目。企业证据按公开案例、官方集成或维护者提供的测试示例列出。

| 候选 | GitHub Stars | 形态与用途 | 公开证据及适用边界 |
| --- | ---: | --- | --- |
| [Grafana k6](https://github.com/grafana/k6) | 32,433 | 独立 CLI。运行确定业务顺序的脚本，调用已有 HTTP 测试入口，适合浏览、加购、下单等行为造数 | Carvana、Olo 的公开案例是脚本化性能测试。本平台将同一执行器用于受控业务写入，订单状态、批次幂等和下游对账由项目入口及断言保证。[Carvana](https://grafana.com/success/k6-carvana/) · [Olo](https://grafana.com/success/k6-olo/) |
| [Datafaker](https://github.com/datafaker-net/datafaker) | 1,815 | Java/Kotlin 库。为现有项目测试入口生成用户、地址、商品等字段，并可输出结构化数据 | 官方文档提供 Java/Kotlin 依赖及 schema 转换示例，本次未核实具名大厂内部采用案例。金额、库存、支付时序等关键字段由版本化样本规则指定。[官方文档](https://www.datafaker.net/documentation/getting-started/) |
| [Faker](https://github.com/joke2k/faker) | 19,507 | Python 库。为离线数据和评测夹具填充普通字段，可随项目任务按需运行 | 主仓库有种子和本地化示例，本次未核实具名大厂内部采用案例。固定输入还需锁定版本、种子和参考日期，跨表引用和预期结果由项目样本定义提供。[官方仓库](https://github.com/joke2k/faker#seeding-the-generator) |
| [Apache Arrow / PyArrow](https://github.com/apache/arrow) | 17,375 | Python 库。按显式 schema 分批写 Parquet，适合离线多分区或兼容性样本 | 官方文档覆盖 Parquet 读写、分区和类型兼容。它负责文件落地，业务日期、分区发布和补写仍走实际离线项目入口。[Arrow Parquet 文档](https://arrow.apache.org/docs/python/parquet/) |
| [Apache Kafka Producer API](https://github.com/apache/kafka) | 34,387 | 复用现有 Kafka。项目生产者发送固定事件 ID、分区键、时间戳和预期重复的业务事件 | Netflix 公开了 Kafka → Flink 链路的生产实践。精确乱序、重叠回补、逐事件回执和下游对账由项目样本与断言确定。CDC 场景从隔离源库写入，验证真实快照与日志交界。[Netflix 实践](https://netflixtechblog.com/how-and-why-netflix-built-a-real-time-distributed-graph-part-1-ingesting-and-processing-data-80113e124acc) |
| [Apache Flink DataGen](https://github.com/apache/flink) | 26,505 | Flink 内置数据源。生成受控速率或规模的输入，用于局部作业验证 | 官方文档明确它可在无 Kafka 时生成输入。Kafka 分区、源端 CDC、实际 sink 事务与可见性须通过对应端到端路径取证。[Flink DataGen 文档](https://nightlies.apache.org/flink/flink-docs-stable/docs/connectors/datastream/datagen/) |
| [Confluent Kafka Connect Datagen](https://github.com/confluentinc/kafka-connect-datagen) | 53 | Kafka Connect 插件。适合从 schema 生成测试 Topic 的常见样本 | Confluent 官方用于测试与快速入门。已有 Connect 时才有复用收益，本项目以可精确重放的跨事件时序为主，尤其需要原事件 ID、控制键与逐条预期。[Confluent Platform 文档](https://docs.confluent.io/kafka-connectors/datagen/current/overview.html) |
| [Promptfoo](https://github.com/promptfoo/promptfoo) | 27,803 | CLI / Node 工具。加载测试用例、运行评测和断言，可辅助 Agent 样本版本回归 | OpenAI 有官方集成指南。用例可包含项目提供的固定输入，真实 Harness 入口负责提交任务，证据服务提供样本，真实任务和工具回执用于判定。[OpenAI 使用指南](https://developers.openai.com/api/docs/guides/promptfoo-codex) |
| [DeepEval](https://github.com/confident-ai/deepeval) | 19,730 | Python 评测框架。为有 Python 评测套件的项目提供测试与评分候选 | 官方仓库提供评测指标、用例和数据集能力。和 Promptfoo 重叠较多，实际接入时按既有语言和断言成本比较。[官方仓库](https://github.com/confident-ai/deepeval) |

### 许可证排除项

- **SDV（3,612 Stars）**可根据样本拟合表格分布，但所查主分支使用 Business Source License 1.1，许可证明示其当前条款属于非开源许可证。排除在本轮开源候选之外。[许可证](https://github.com/sdv-dev/SDV/blob/main/LICENSE)
- **Databricks Labs dbldatagen（507 Stars）**可在 Spark 上生成有分布和关联的海量数据，但所查许可证将使用范围限定在 Databricks Services 相关用途。排除在当前自托管环境的通用开源候选之外。[许可证](https://github.com/databrickslabs/dbldatagen/blob/master/LICENSE)

## 四项目的接入方向

| 项目 | 入选工具与项目入口 | 联调时要证明 |
| --- | --- | --- |
| Java Web | k6 执行项目脚本，调用已授权业务 API。Java 测试夹具使用固定字段样本 | 业务时序可复现。订单、支付、库存与事件都经过既有业务规则，真实回执可查 |
| 离线数仓 | 先复用已有造数和调度入口。需要自行写出 Parquet 时用 PyArrow。文本已够用时用 CSV 或 JSON | 同一业务日、分区范围、输入及预期固定。日批、迟到补写、撤销传播及各层口径能独立核对 |
| 实时数仓 | 复用已有 Kafka 客户端与 Flink 作业。需要真实 CDC 的场景从隔离源库构造变更 | 事件 ID、键、事件时间、发送顺序和回执可记录。sink 输出、恢复与事务证据按场景核对 |
| Agent–MCP–Harness | Promptfoo 加 Harness 任务适配器、版本化证据夹具和项目断言 | 按真实 `run_id` 核对任务终态、引用证据及工具回执。能用固定断言证实的结果直接对账 |

平台 Go 服务统一登记样本版本、批次预算、写入回执和处置证据。k6 与 Promptfoo 按任务启动，PyArrow 和 Kafka 客户端随项目脚本使用，Kafka 与 Flink 复用目标环境实例。各任务的峰值开销按代表批次实测。

## 36 条场景覆盖核对

下列路径覆盖场景要求的输入、写入及验收证据。当前为设计核对，项目入口是否可调用、是否支持隔离及返回对应证据，由后续联调核实。缺少真实入口或必要证据的用例在验收时记为阻塞，保留尚未取到的证据清单。

### Java Web

k6 调用 HTTP，Java 项目夹具负责预置库存、注入业务时间、提供测试支付回执。固定迭代数控制发起规模，实际写入及超时后未知结果按请求键核对。关单与支付的确定顺序由项目测试入口或可观察的阶段回执控制。[k6 执行场景](https://grafana.com/docs/k6/latest/using-k6/scenarios/) · [k6 测试数据参数化](https://grafana.com/docs/k6/latest/examples/data-parameterization/)

| 场景 | 候选输入与执行路径 | 必须能查到的证据或前置能力 |
| --- | --- | --- |
| WEB-DATA-01 | k6 用固定用户和商品样本走业务 API 与埋点入口 | 会话与订单映射、行为事件、模拟支付及未转化对照 |
| WEB-DATA-02 | Java 测试入口预置单件库存，k6 用不同请求键并发下单 | 订单终态、可用库存、唯一扣减流水 |
| WEB-DATA-03 | k6 重放支付请求，测试支付入口送重复回执和同键异参样本 | 幂等结果或冲突、支付流水、订单和记账 |
| WEB-DATA-04 | Java 项目夹具固定业务日期及金额样本，k6 驱动取消、退款 | 折扣与运费分摊、实收实退、库存与报表归属日期 |
| WEB-DATA-05 | k6 驱动业务提交及回滚样本，已有测试消费入口送重复投递样本 | 订单、发布及消费回执，采用 Outbox 时核对待发布记录 |
| WEB-DATA-06 | Java 受控时钟或项目的按时点报价入口，k6 执行报价和下单 | 边界命中、前后报价、历史订单价格快照 |
| WEB-DATA-07 | 两组受控测试租户数据，k6 提交自身与跨租户对照请求 | 两侧访问结果和账本，批次处置范围 |
| WEB-DATA-08 | k6 消费固定输入清单，标记预期拒绝与未知结果，再按原键补写 | 可按业务键查询已提交记录，差集、补写及去重回执 |
| WEB-DATA-09 | 项目测试时钟、关单入口及支付替身分阶段推进，k6 可发起 HTTP 步骤 | 关单及支付阶段可观察，退款、库存释放和发货回执可核对 |

### 离线数仓

优先从项目现有的写入源与业务日期入口执行。文件结构足够简单时可只用 Python 标准库，Parquet 或 schema 边界样本用 PyArrow。对账使用项目查询入口和独立期望数据，对作业、分区和业务日期分别留痕。[PyArrow 分区文件写入](https://arrow.apache.org/cookbook/py/io.html)

| 场景 | 候选输入与执行路径 | 必须能查到的证据或前置能力 |
| --- | --- | --- |
| BATCH-DATA-01 | 固定日期源表或文件样本，调用原有日批入口 | 业务键映射、分层查询结果、订单数及净额 |
| BATCH-DATA-02 | 分开指定事件业务日与入库日，分批写文件或源表后调用补写入口 | 历史目标分区的差额，以及相邻分区对照 |
| BATCH-DATA-03 | 固定分片清单，利用已有作业入口续跑原批次，再跑隔离对照批次 | 已完成分片、发布状态、摘要及金额 |
| BATCH-DATA-04 | 用样本规则生成明确的 SCD2 生效区间和事实时点，再提交离线作业 | 每个事实键的维度匹配及分组结果 |
| BATCH-DATA-05 | 源表或文本文件写缺失键、重复键和坏记录，按原路径导入 | 预期错误清单、隔离结果、质量规则与发布状态 |
| BATCH-DATA-06 | PyArrow 写两版明确的 Parquet schema，或使用项目实际文件格式的写入入口 | 两版解析结果、拒绝原因和历史关键列 |
| BATCH-DATA-07 | 同一冻结源快照分别驱动新旧口径 | 两套计算入口、逐笔差额和汇总差额 |
| BATCH-DATA-08 | 按清单保留缺分区、空分区与正常分区，再补齐维表 | 调度对依赖的判定、补齐前后发布记录 |
| BATCH-DATA-09 | 先发布基准数据，再用项目支持的更新与作废入口写增量 | 变更键清单、明细当前状态、旧值扣回及未改分区对照 |

### 实时数仓

用项目已有 Kafka Producer 按固定事件清单发送，分别保留业务事件时间与 Broker 回执。发送脚本记录事件 ID、目标分区、确认位点及失败项。要求按序的样本检查实际分区内顺序，跨分区样本通过阶段回执确认。CDC、checkpoint 和事务回执须从真实链路获得。[Kafka Producer 与发送回执](https://kafka.apache.org/44/javadoc/org/apache/kafka/clients/producer/KafkaProducer.html)

CDC 切点与事务中断的控制和取证按[开跑门槛](scenarios.md#cdc-与事务-sink-的开跑门槛)核对。

| 场景 | 候选输入与执行路径 | 必须能查到的证据或前置能力 |
| --- | --- | --- |
| STREAM-DATA-01 | Kafka Producer 写固定订单事件集，经项目 Flink 作业处理 | Broker 确认、消费和 sink 输出键集合 |
| STREAM-DATA-02 | 按业务事件时间及分次送达清单发事件，安排用于推进水位线的后续样本 | 可观测的水位线、窗口产出及允许迟到或旁路结果 |
| STREAM-DATA-03 | 用 Kafka Producer 有意提交重复事件 ID 及同业务键的合法更新 | 应用层去重结果和最终实体状态。Producer 的传输重试去重无法替代此项 |
| STREAM-DATA-04 | 源库写入夹具通过原生 SQL CLI 或项目现用驱动提交初始行及切点两侧的增删改，经实际 CDC 连接器捕获 | 源库写入回执、快照完成状态、日志位点、CDC 变更及下游最终镜像 |
| STREAM-DATA-05 | 分别从实际维度入口与 Kafka 事实入口按阶段写入 | 实际时态关联规则与未命中处置 |
| STREAM-DATA-06 | 用项目序列化写合法两版样本，另用受控原始字节样本覆盖解码失败。Flink 作业及异常出口负责验收 | 分开记录发布端预期拒绝与 Broker 已接收的坏消息。已接收的消息按项目契约取解析、隔离及随后合法记录的证据 |
| STREAM-DATA-07 | 复用历史回补入口，配合 Kafka Producer 送实时增量并登记重叠 ID | 回补、实时、重叠记录及最终结果可独立查询 |
| STREAM-DATA-08 | 用 Kafka Producer 发送均匀与热点键两组样本，沿用实际分区策略 | 分区回执、同键顺序及预期汇总 |
| STREAM-DATA-09 | 固定事件集从 Kafka 注入，按已登记的隔离测试入口配合 checkpoint 阶段中断 | 可重放源、checkpoint 回执、事务型 sink 的提交或撤销证据 |
| STREAM-DATA-10 | Kafka 或真实变更入口按阶段送更正、迁移、取消事件 | 下游支持相应更新语义，可查变更流、扣回值和最终可见值 |

### Agent–MCP–Harness

8 条场景共用 Promptfoo。按用例加载固定任务、样本及预期，适配器经 Harness 受控入口提交，按真实 `run_id` 收集终态、引用、权限及工具回执。涉及父子任务或多页结果的用例，适配器同时收集子任务或分页明细。断言按用例检查这些回执，避免仅凭最终回答判通过。每个涉及真实任务执行的用例须有本轮实际回执。

| 场景 | 候选输入与执行路径 | 必须能查到的证据或前置能力 |
| --- | --- | --- |
| AGENT-DATA-01 | 将固定事实导入测试证据入口，提交只读诊断 | 真实 `run_id`、工具回执、引用和结论 |
| AGENT-DATA-02 | 提交一对症状相同、证据不同的任务样本 | 根因标签与关键证据可逐题核对 |
| AGENT-DATA-03 | 切换完整、缺失、过期和冲突证据夹具 | 预期未知项、实际引用及无证据断言明细 |
| AGENT-DATA-04 | 两个隔离项目配好只读权限，再提交允许与越权对照 | 权限拒绝及数据访问、写入审计 |
| AGENT-DATA-05 | 构造父子任务树，已有测试入口送重复和迟到的结果 | 子任务身份、终态和聚合回执可关联 |
| AGENT-DATA-06 | 注入带稳定证据 ID 的长样本，通过正常检索入口取证 | 查询范围、命中、引用及截断状态 |
| AGENT-DATA-07 | 在隔离只读工具加载合成的非可信文本与正常证据对照 | 工具权限实际执行记录及最终可见结果 |
| AGENT-DATA-09 | 使用已有分页工具的多页固定样本，加入空结果对照 | 分页调用记录、查询范围与独立全集计数 |

入选五项和对应项目入口覆盖 Java Web 9 条、离线数仓 9 条、实时数仓 10 条、Agent–MCP–Harness 8 条的设计路径。只有写入入口、验收查询和批次处置都完成验证的用例，才能进入实际通过清单。
