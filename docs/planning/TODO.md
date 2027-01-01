# 实验平台后续事项

首版进度见 [V3 施工手册](proving-ground-v3-implementation.md#当前交付状态)。本页维护后续需求和扩展场景，复选框表示该项扩展的验收状态。文末的[能力盘点](#capability-inventory)、[历史暂缓项](#deferred-work)和[新建议](#proposals)分别记录当前差距、历史取舍与待讨论的想法，不增加首版验收门槛。

先逐项讨论[实机联调前能做的场景](#before-live)。[九个设计专题](proving-ground-v3-phases-and-warmup.md#discussion-order)另行讨论，通用预热已确认[失败与分支推进](proving-ground-v3-phases-and-warmup.md#warmup-failure)及[预热等待上限](proving-ground-v3-phases-and-warmup.md#warmup-timeout)，[同场景历史估算](proving-ground-v3-phases-and-warmup.md#warmup-history)先做回测，[正式窗口统计](proving-ground-v3-phases-and-warmup.md#warmup-stats)已确认标签规则，不阻塞已有能力的演练。

继续设计讨论时，先读[六栏标准与长对话接续步骤](proving-ground-v3-phases-and-warmup.md#topic-format)，再查[最后确认和当前议题](proving-ground-v3-phases-and-warmup.md#decisions)。双方原文、决定、详细设计、实施依赖与验收依据在原议题维护。

**跨仓待办**　[Harness H03 故障注入与超时验证](#harness-h03-faults)由实验平台统一提供故障注入能力。

**Harness 协作**　[通用异步任务接入](#harness-task-contract) · [H04 容量压测与长稳验证](#harness-h04-load) · [后续可复用场景](#harness-experiment-candidates)

<a id="startup-ownership"></a>

## 实验平台启动时自行加载配置和初始化收单状态（已推送，待 node8 验收）

**实现和离线复验已完成，提交 `81b381d` 已推送至 `origin/main`。node8 正式部署与验收待完成。** [启动命令、Run ID 与输出](../knowledge/evidence/2027-01-01-startup/README.md)。配置覆盖、补齐执行器、重启接新任务、人工暂停拒绝、状态损坏与丢失均已验证。以下勾选保留给实际制品和 node8 复验。

部署运行 `4799ac0f56cb2a58667ac17184fb38b0` 中，node8 的 `/healthz` 返回 200，`/readyz` 连续 12 次返回 503 和 `v3_not_initialized`。进程没有收到数据库连接和恢复世代。这个现象只能说明应用未就绪，无法据此判断数据库为空。排查时先核对应用实际加载的配置，不能靠重复部署或重新导入数据库解决。

**职责边界**　Infra 负责通用构建、分发、服务启停和心跳检查。 应用可部署到满足运行条件的 Linux 主机，node8 是本轮现场验收目标。制品、启动参数（含数据目录）和就绪探针由项目根目录的 `infra-deploy.yml` 统一声明。实验平台直接启动、重启和经 Infra 发布时，统一走项目自己的启动入口。沿用现有配置加载、执行器装配和收单逻辑，先验证已有行为，只补缺失环节。

- [ ] **启动加载配置。** 由实验平台读取内置 `config/application.yml`、Linux 默认站点文件 `/etc/yxqdlkaf-experiment-platform/application.yml`（可由 `PROVING_GROUND_CONFIG` 指定其他绝对路径）及已有环境变量覆盖项。换工作目录启动也能加载。配置无效时指出缺失项或错误来源，日志不得输出凭据。Infra 无需识别业务字段、指定中间件机器或调用项目专属初始化钩子。
- [x] **本轮数据库准备已完成。** 已核验 node2 的 `experiment` 库、20 张表、001～007 迁移和运行账号授权。当前部署复用该库，在目标机站点配置填写连接信息及原恢复世代 `experiment-001`。

  **全新数据库的准备规则。** 管理员按[数据库安装说明](../../sql/README.md)提前导入。普通启动核对连接、库结构和恢复世代，不自动建表、迁移或重复导入。缺少必要条件时禁止接单，保留可排查的错误。部署流程不调用 `--initialize-db` 或 `--intake init/open`。
- [ ] **首次启动自动接单。** 仅在确认是新安装、数据库检查通过且已有可用执行器时，由应用自行初始化本地 `intake.json` 并开放收单。用有效计划向 `POST /api/v3/runs` 提交一次，确认返回 202、取得 Run ID 且能查到任务。仅有心跳 200 不算接单验收通过。
- [ ] **执行器尚未配置。** 保持现有查询模式，提交任务返回 503。补齐实际需要的执行绑定后重启，之前仅因等待执行器而暂停的新安装应自动接单。普通 HTTP 任务不强制配置录制工具，不虚构执行目标。
- [ ] **重启不重置业务状态。** 已开放的实例正常重启后继续接单。人工暂停后重启或再次发布仍保持暂停。已有实例的状态文件丢失、损坏或世代不符时，拒绝新任务，按[收单恢复规程](proving-ground-v3-implementation.md#deployment-intake-state)处理，禁止当成首次安装自动开放。

**启动顺序复核**　[CASE-EXP-0528](../error-knowledge-base.md#case-exp-0528) 已验证端口冲突时在数据库装配前退出。服务先绑定回环端口，装配完成才处理 HTTP。端口能连接不能代替就绪检查和实际任务验收。

**验收记录**　复用 [TestFirstDeployment](../../cmd/platform/first_start_linux_test.go) 和[收单状态测试](../../internal/instance/intake_test.go)，补录实机启动、提交和重启的命令及脱敏输出。保留现有本地存储和执行器架构。本项不涉及收单状态迁库、集群调度或新增中间件。

### 站点配置切换和实际接单验证（离线通过，待 node8 联调）

**离线验证已通过，现场验收保留。** [绑定切换、失败回退与三种收单状态的命令和日志](../knowledge/evidence/2027-01-01-startup/binding-switch.md)。node2 已从开发机只读核验 20 张表、7 条迁移及运行权限。node8 仍需用正式服务账号验证配置可读性、远程连接、进程重启和实际收单。

**背景与目标**　查询模式和人工暂停期间都可能返回 200。用同一制品区分配置是否生效、服务能否查询、当前是否允许提交，避免把暂停误判为部署失败或在重启时误开收单。

- [ ] 固定数据库和恢复世代，分别用 `PROVING_GROUND_CONFIG` 与环境覆盖选择不同的测试绑定文件。修改后重启，核对实际加载的绑定，再撤销覆盖复核。文件缺失或不可读时记录错误，不自动改写本地收单状态。
- [ ] 复用上面的首次部署场景，对照仅查询、首次具备执行能力、人工暂停后三种状态。逐项记录心跳、只读查询和同一类有效任务的提交结果。只有允许接单的场景应生成新 Run，暂停时重启不得产生额外任务或执行数据库初始化。

**配置生效的三种做法**　[Grafana](https://grafana.com/docs/grafana/latest/setup-grafana/configure-grafana/) 允许按配置项覆盖默认值，适合验证优先级。[GitLab](https://docs.gitlab.com/omnibus/settings/configuration/) 通过显式重新配置应用变更，便于追溯生效时间。[Gitea](https://docs.gitea.com/administration/config-cheat-sheet/) 以配置文件和重启为边界，便于回退。这里优先复用项目已有入口，验证重启或下一次启动后的实际行为，不增加配置中心。

**可用性验证的三种做法**　[Azure](https://learn.microsoft.com/en-us/azure/architecture/patterns/health-endpoint-monitoring) 按检查目的选择健康信号，[GitLab](https://docs.gitlab.com/administration/monitoring/health_check/) 区分存活、就绪和依赖检查，[AWS CloudWatch](https://docs.aws.amazon.com/AmazonCloudWatch/latest/monitoring/CloudWatch_Synthetics_Canaries.html) 用模拟用户操作验证完整路径。项目侧保留脱敏的配置来源、版本、请求结果和恢复记录，业务验证不放入 Infra 心跳。

<a id="before-live"></a>

## 实机联调前能做的场景

下表按建议顺序讨论，每次确认一项。现有测试提供输入和预期结果，接下来要核对能否在 Console 复用同一份场景配置、改绑定后再跑，并从报告查回证据。已有配置和记录能满足要求就直接引用，只补缺项。项目脚本和业务断言由项目提供，平台不按项目名写分支。

| 顺序 | 现在能做什么 | 需要核对的结果 | 已有用例 |
|---|---|---|---|
| 1 | 隔离样本造数 → 只读回放 → 导出 → 对账 | 有效范围满足才回放。核对未齐、重复、缺失能否从报告区分 | [TestSingleRunSampleChain](../../cmd/platform/sample_chain_linux_test.go) |
| 2 | 通用 HTTP 任务受理后丢回执，用合同服务模拟超时和重启 | 按原任务查回，只启动一次。取消已受理但释放未确认时保留占用，补证后查回原结果 | [TestHTTPTaskContract](../../cmd/platform/http_task_linux_test.go) |
| 3 | 本机 HTTP 目标持续发压，代理限时注入响应延迟 | 前置失败不发压，负载未稳定不注入。提前退出要撤销，正常撤销后保持负载再判断恢复。监控标出缺测和止损时点 | [TestK6InterventionContract](../../cmd/platform/load_intervention_linux_test.go) |
| 4 | 固定任务集和两组上下文，用合同服务返回评分、轨迹引用和模拟用量 | 同一任务逐对比较。缺评分、来源不符或用量缺失时能定位缺口，模拟费用不计入真实成本 | [TestHTTPTaskModelPair](../../cmd/platform/http_task_model_linux_test.go) |
| 5 | 把已跑通的配置从隔离项目 A 复制到 B，重选目标和样本 | 引用 A 的受限文件时预检拒绝。改绑后报告只关联 B 的执行证据，原报告仍可查 | [TestK6ProjectCopy](../../cmd/platform/load_project_linux_test.go)、[TestHTTPTaskProjectRules](../../cmd/platform/task_project_fields_linux_test.go) |

<a id="sample-chain-batches"></a>

### 第一项的改动批次

按[步骤间数据传递](proving-ground-v3-implementation.md#step-dataset-handoff)分批推进。沿用现有能力和文件合同，先修已有链路，再扩展可读取的输入。每批完成定向验证再进入下一批。

1. [x] **已有链路的预检和收单。** 对照实际绑定识别造数、回放、查询与对账。拒绝漏绑或错绑范围、漏等任一回放成功、右侧允许部分结果。返回出错步骤和字段。保留单独回放、双来源对账、串并行和兼容的回放声明。[预检及收单校验测试](../../internal/bootstrap/extension_test.go)与[组合测试](../../internal/bootstrap/comparison_batch_test.go)已通过，未进行实机联调。
2. [x] **数据集实际交接。** [冻结与收单](../../internal/bootstrap/script_datasets_test.go)、[独立消费门槛](../../internal/runtime/traffic_inputs_test.go)、[使用记录](../../internal/persistence/dataset_input_test.go)、[工具读取](../../internal/provider/script_dataset_test.go)、[中断恢复](../../internal/runtime/load_preservation_test.go)和[证据判定](../../internal/evaluation/worker_test.go)定向通过。Python 实际读取并转换 JSONL，Node 使用本地替身验证 k6 入口读取的版本与内容。隔离 PostgreSQL 验证错误来源、版本和已释放引用会被拒绝。原固定样本和未绑定时的参数保持不变。实际 k6 发压与商城联调留在第四批。
3. [x] **Console 操作与报告。** 区分放行范围与工具输入，按槽位筛选来源。复制保留绑定，重选清除原门槛，预检拒绝错接的回执。带回放的对账右侧要求完整导出，独立对账保留部分条件。报告区分未放行、导出未齐、重复和缺失。Console 的 `browser-tests/experiment/sample-chain.spec.mjs` 已通过接口替身和离线原型定向验证。[冻结步骤角色](../../internal/persistence/sample_roles_test.go)和[历史报告及证据过期](../../internal/evaluation/worker_test.go)定向通过。真实执行链留到第四批。
4. [ ] **联合验收。** 用下列样本从页面配置到报告查回，验证同源多消费者、跨项目拒绝、取消、超时、重启及原操作恢复。分别记录离线用例、实际工具、真实商城证据。全量及竞态检查留在本批。

前三批复核已覆盖带范围回放的录制来源定位、条数不足、必需键缺失、超时与中断的区分。隔离 PostgreSQL 验证报告读取原阻断步骤，Console 合同替身验证日志刷新、异常筛选和报告展示。未进入第四批联合验收。

补充复核覆盖两条路径。[造数和对账恢复测试](../../internal/persistence/data_publication_test.go)在隔离 PostgreSQL 中验证重连、超时、原操作与文件归属、左右输入槽位及补采前出现发布记录。只剩造数清单时保留待核对。Console 的 `sample-chain.spec.mjs` 以接口替身验证逐行输入必需键、另存与冻结前的条件校验。数据库重连不能证明真实进程重启后全链路可恢复，该项留到第四批。

前三批再次复核了部分消费条件。预检与收单均拒绝未等原生产步骤终结、必需键重复以及给固定文件或录制输出设置行数条件。Console 保存、另存和预检共用样本输入检查。历史条件由用户明确清除，保留原来源和执行依赖。定向验证覆盖原回放声明、兼容声明、两侧独立消费和历史配置另存。第二批复读了放行、使用记录、文件读取和原操作恢复代码，未重复运行未受影响的测试。

输入合同复核见 [Planner 输入校验](../../internal/planner/input_contracts.go)。预检与收单共用目录校验，拒绝未声明、缺失、来源冲突和类型或版本不符的输入。第二批复核了文件保护、原操作恢复和评测证据归属，未改动交接代码。第三批用 Console 接口替身核对历史输入移除、复制、混合报告回放归属、证据到期和中断后查回，五个定向用例通过。

**第四批进行中，定向验证记录如下。**

- [多消费者读取](../../internal/persistence/dataset_input_test.go)使用隔离 PostgreSQL，调用正式的 `StoreIntent` 和 `ConfirmIntent`。两个消费者并发解析同一版本，一个过期或释放后另一个仍能取回原引用。错槽、错类型、串用启动意图、已有句柄、停止、中断待核对和结束后均禁止再次准备数据集。
- [压测汇总恢复](../../internal/persistence/load_summary_identity_test.go)验证数据库重连后按原操作查回。首次未发布可进入原操作补采路径，已确认的版本、摘要或操作不符及文件索引缺失时不得换文件。两项合计 3 个定向用例通过。

- [真实 k6 读取](../../internal/provider/k6_dataset_loopback_test.go)使用临时 k6 v1.0.0 Windows 可执行文件。Provider 生成原入口和参数，本机回环端收到 5 次带固定样本及第 7 版 JSONL 内容的请求，汇总发起数一致，采集到 4 个闭合窗口。此为单次实测值。文件使用记录与进程准备由测试夹具提供。
- [跨进程恢复](../../internal/runtime/dataset_restart_process_test.go)在独立 Go 子进程内用测试汇总调用正式采集与核验路径，写入隔离 PostgreSQL 后、提交步骤前退出。另一进程用 `TrafficRecovery.Sweep` 复读本地文件。缺失、损坏均保留未决，恢复原内容后只核对原记录，保留一份汇总及一条核验记录，步骤仍为 `recovery_result_unconfirmed`。计划、进程组释放和终态写入使用替身。
- [对账取消](../../internal/runtime/data_comparison_test.go)在解析完成后送入取消信号，确认当轮未释放、未清理，下一轮核验原版本并在提交后清理。造数和压测恢复的持久化用例另验证过期、清理中和未纳入备份的文件不可重新放行。

- [样本对账证据复核](../../internal/evaluation/sample_chain_test.go)经评测 Worker 入口验证初评和重评。14 个分支通过，涵盖错绑、缺证、未齐、并列回放乱序、超时、中断、过期及旧报告兼容。Console 的 `sample-chain.spec.mjs` 两个定向用例验证未放行、未下发、恢复结果未确认、固定版本查回与跨 Run 切换。评测存储和页面接口使用替身。
- [回放与对账联合判定](../../internal/evaluation/sample_chain.go)补查了初评和重评的优先顺序。已核实的 HTTP 差异不能由对账一致抵消。原回执不齐、结果未知或对账行数与来源不符时不能判通过。22 个受影响的定向分支通过，包含并列回放、取消及超时后的固定输入。此处用存储和文件读取替身，未重跑实机或跨进程验收。

待验收项包括 Linux 正式 Executor 与进程组、平台服务整体重启、真实商城目标及从页面到固定报告的三组操作。跨项目拒绝沿用已有单项记录。本轮仅做定向验证，全量、竞态与联合验收集中到最后一批，未将本轮离线验证计为联合验收。

### 第一项怎么跑

沿用 [PG-08.5](proving-ground-v3-implementation.md#pg-08-5)，准备一份项目生成器、一份与业务键匹配的 `http-capture@v1` 只读录制文件和一个只读导出脚本。生成的 JSONL 用于核对样本范围及对账，回放读取录制文件。先跑以下三种情况。

1. **允许部分结果。** 计划生成 10 条，实际核实键 1 至 7。回放配置为等待造数结束，明确允许部分结果，要求至少 7 条且包含这 7 个键。沿用现有用例的 7 个串行回放步骤，每个键只请求一次。报告应显示回放匹配 7 条，对账无重复、无缺失。
2. **拦住不满足条件的输入。** 只把最低条数改成 8，或改为必须包含键 8。两次分别验证回放请求数为零，页面说明未满足的条件。
3. **区分未齐和错误。** 一轮让导出结果未齐，确认没有提前生成对账结论。另一轮让导出结果齐备，7 条记录中重复键 6、缺少键 7，确认总数相同仍能查出两项差异。

每项留下可复制的场景版本、所需绑定、输入引用、Run、固定报告版本和异常分支证据。标明合同替身或本机工具，换目标时重新预检。若只能通过测试代码组装，记下具体缺少的页面字段或接口，不把测试通过当作页面已跑通。

[对账重评定向测试](../../internal/evaluation/sample_chain_test.go)覆盖有步骤链、独立对账和旧报告。无键异常时，两侧各 7 行仅比较 6 行不能判为一致。缺失键数为负、零重复键却有额外重复行时也显示未核实，保留原始计数。

[对账采集定向测试](../../internal/provider/data_comparison_result_test.go)核对每个差异键的左右行数。缺失或 null 不能代替明确的零。同一侧的无效键行不能参与字段差异比较，两个差异键不能引用同一侧同一行。左右文件可使用相同行号，空行不计入记录数。

[造数清单](../../internal/provider/data_generator_test.go)中 `reported_rows` 必须明确且唯一，显式零仍是有效自报值。对账文件的顶层、摘要和差异明细均拒绝重复字段。首次采集与已发布文件读回复用相同校验，本次未启动完整服务。

### 第二项的补证与查回

按 [PG-09](proving-ground-v3-implementation.md#pg-09) 和[待核对的收尾入口](proving-ground-v3-implementation.md#v3-review-handoff)检查通用 HTTP 任务。

- **受理与重启。** [隔离库测试](../../internal/persistence/reconciliation_recovery_test.go)核对新键引用的原调用及完整回执。原调用摘要缺失、回执正文多出未登记字段时拒绝关联新键。已受理请求仍可按原键查回同一核对 ID 和截止时间。并发合并、受理中断回滚、过期后重复投递和同一操作的不同异常分别复验通过。
- **查询与释放。** [运行时测试](../../internal/runtime/manual_review_test.go)使用可控时钟和查询替身。重启时核对已过期则零调用，查询过程中到期则保留本次只读查询记录。两者均标记核对超时。取消已受理但仍在运行时保持待核对，保留执行槽，不补发启动或停止。
- **补证记录一致性。** 隔离 PostgreSQL 18 复核查回、重启扫描及[派发前检查](../../internal/persistence/task_case_review_test.go)。状态或归属冲突时不派发，已结束的核对收到重复请求仍返回原结果。旧轮次时间损坏不阻断有效轮次。4 组定向测试通过，重启以重建存储对象及重新扫描已提交记录验证。
- **验收边界。** 本次只验证受影响的补证逻辑。原启动次数、失联定位及进程重启沿用 PG-09 已有隔离记录。真实远端独立计数、现场释放证据及联合验收仍待交付时核验。

### 第三项的延迟撤销与带压恢复

按 [PG-08.1 至 PG-08.4](proving-ground-v3-implementation.md#pg-08-1) 复核本机持续发压和代理延迟干预。

- **发压与注入。** 沿生产代码检查前置失败跳过、稳定负载放行、断流撤销许可和独立清理预算。监控沿用窗口缺测与错误率止损事件。本轮未修改这些入口。
- **撤销与恢复。** [撤销凭据](../../internal/persistence/proxy_removal.go)按原尝试核对创建证据、后续独立查询和查无原规则的回执。最后一次看到规则后只允许一份有效确认，再次看到原规则会使更早的确认失效。恢复样本须在确认后入账，窗口起点不得早于提交返回时间。缺失样本不推翻已核实的解除事实。
- **定向复验。** [TestTerminalLoadCoverage](../../internal/persistence/load_coverage_test.go) 在隔离 PostgreSQL 18 验证时间边界、错绑、重复提交、超时后命中证据、采集中断与报告冻结。[TestHTTPTaskEffectTime](../../internal/persistence/task_receipt_test.go) 验证同一重启查询的通用 HTTP 任务分支。
- **并发与中断。** [TestProxyRemovalRestart](../../internal/persistence/proxy_restart_test.go) 验证行锁等待超时、两个独立连接争用同一 Run、新进程只读查回原确认时间，以及规则再次出现后重新撤销并核实。[TestInterventionRestartAtDispatchBoundary](../../internal/runtime/load_intervention_test.go) 验证已提交解除时重启不再发请求，缺少有效确认且预算耗尽时保留待核对。完整服务重启、真实商城带压与联合验收仍待验证。

### 第四项的固定任务与上下文对照

按 [PG-11.2](proving-ground-v3-implementation.md#pg-11-2) 至 [PG-11.4](proving-ground-v3-implementation.md#pg-11-4) 复核任务查询、独立判据和分组统计。

- **回执与用量。** [本机 HTTP 合同测试](../../internal/provider/http_task_model_test.go)分别验证明确零、缺测、数值越界和重复计量字段。模拟金额由[目标登记](proving-ground-v3-implementation.md#pg-11-1)中的 `model.simulated_cost` 控制，默认关闭。已验证返回相同顶层金额的被测任务和评分任务并行查询时，开启开关的目标不保存费用与对应的证据映射，其余目标保留原金额。调用数、Token 和原评分记录保留。[绑定测试](../../internal/bootstrap/http_task_test.go)覆盖默认值、变更及重新加载。
- **评分输入归属。** [隔离 PostgreSQL 测试](../../internal/persistence/task_receipt_test.go)验证评分前复读原步骤。已写明的执行尝试必须匹配，同一尝试的多份完成记录不能放行。历史错配结果不进入本轮计量，保留该侧额度。旧记录仅在缺少内层执行编号时沿用原步骤事件的编号。
- **独立评分与配对。** [评分复算](../../internal/evaluation/scoring_test.go)保留来源不符、缺输出、结构不符和超限的原始原因，评分未下发另列。必需轨迹缺失或无效时排除配对，保留原断言。[计量覆盖](../../internal/evaluation/comparison_test.go)按冻结 Attempt 统计，缺测不补零，也不借用旧任务的费用。
- **中断与恢复。** 过期和取消的查询均未发出请求。重建客户端后只查一次原任务。[并行复算](../../internal/evaluation/worker_test.go)从各自固定输入读取结果。此次为分段定向验证，未重启完整服务，未做页面、真实评分服务与数据库的联合验收。

### 第五项的跨项目复制

- **确认计划已保存。** 按 [POST /plans 合同](proving-ground-v3-implementation.md#scenario-version-flow)，复制配置后冻结计划和原样重发刷新计划都只接受 201。浏览器替身已验证，200、202 即使返回完整计划信息也不会用于发起演练。201 仍需核对步骤绑定或重发来源和当前运行状态。

- **核对冻结目标。** 点击核对时，Console 按步骤对照冻结计划中的目标 ID 与本次预览请求。填写了本次目标就按覆盖值核对，否则按场景目标核对。目标不符时指出步骤并暂停提交，重新核对一致或重新冻结后可继续。浏览器替身已覆盖两种错配、重新查回和换项目清空覆盖。

- **保存副本与修订。** Console 仅在收到 201 并核对直接来源场景 ID、版本和源 Run 后接受保存回执。按场景另存不沿用更早的 Run，修订副本保留原来源。旧会话缺少来源时先查回编辑基线。已用浏览器和接口替身验证跨项目另存、来源缺失或错配、刷新恢复、超时不写入与重复点击只提交一次。
- **换项目并重新预检。** Console 切换项目时清空原目标、目标覆盖、文件选择和重置配置，保留步骤关系。后端按新项目检查目标，再读取脚本、参数模板和样本。[压测与造数定向测试](../../internal/bootstrap/project_copy_test.go)验证目标不符时不读取旧项目文件，重新绑定后可冻结，收单复核保留超时、取消原因。
- **执行前核对输入。** [隔离 PostgreSQL 测试](../../internal/persistence/project_input_test.go)验证上传文件按上传项目核对，历史产物按生产 Run 的计划核对。归属不符时整笔登记回滚，重连后也不能确认或打开错配的文件。恢复正确归属后可按原 Attempt 读取。
- **查回原报告。** 隔离库中用两份固定报告并行查回，验证相同步骤名、文件版本号和内容摘要不会混用证据。[Linux k6 用例](../../cmd/platform/load_project_linux_test.go)已补充先执行 A、从原 Run 复制到 B、改绑并执行 B、双向查回报告与证据。本批仅交叉编译该用例。真实重启、Console 与两个执行目标的联合验收留到最后一批。

### 实机和交付时还缺什么

- **候选制品与入口。** 按[当前交付状态](proving-ground-v3-implementation.md#当前交付状态)核实真实项目与目标选择、T01 至 T09 的证据、T10 备份恢复、切换回退及 Console、CLI、API、MCP 接力。使用 Docker 或 K8s 时另核受审镜像、原实例查停与回收。
- **真实业务与观测。** 上表第 1、3 项分别补商城样本读回和带压恢复证据，另验真实观测源、缺测与止损。第 2 项补远端执行次数及释放证明，第 4 项补真实模型轨迹、评分和计费。按[首版交付记录](proving-ground-v3-implementation.md#first-release-acceptance)分别登记 T11.samples、T11.load、T12、T14，证据不齐保持停收。
- **按需启用与后置。** [独立重置](proving-ground-v3-implementation.md#infra-reset-handoff)默认关闭，启用前核验独占、证据保护和就绪，不调用 Infra 部署或重置。PG-10 批流专项后置。[运维扩展](#ops-drills)可先准备清单和断言，有隔离环境再验证实际中断与恢复。
- **进度记录。** 施工手册有些未勾选步骤已有隔离复验记录。逐项核对原步骤的验收条件和证据，缺哪一项就记哪一项。只在原步骤更新验收结论，避免按空框数量估算缺少的功能。

<a id="warmup"></a>

## 通用预热（部分设计已确认，暂不实施）

详细设计保留在[演练阶段与通用预热讨论稿](proving-ground-v3-phases-and-warmup.md#step-purpose)。已确认七种步骤用途、依赖与观测窗口分工、三种预热方式及[工具可选配置](proving-ground-v3-phases-and-warmup.md#warmup-options)。[完成判据](proving-ground-v3-phases-and-warmup.md#warmup-evidence)已确认按场景取证。预热作为通用基础能力提供各方向的默认方案，页面允许调整。[默认方案维护方式已选 B](proving-ground-v3-phases-and-warmup.md#warmup-presets)。Git 中的 YAML 声明公共默认值，页面调整场景或仅本次参数，预览解析并冻结有效值。后续按[六栏规范](proving-ground-v3-phases-and-warmup.md#topic-format)逐项记录。历史估算先用加权函数回测，生产参数和自动采用策略尚未确定。

- [ ] **按场景选用预热。** 在演练主链路中按需安排预热，未启用的场景沿用现有执行顺序。通用基础能力和专业领域能力都可以承担预热。同一能力可以在不同场景中用于预热或正式执行，具体动作由场景选择已登记的工具或项目脚本完成。

设计时用以下情况核对复用范围。

- **可独立执行。** 例如用少量 HTTP 回放填充被测服务缓存，再开始正式压测。可复用步骤依赖，预热完成后再放行依赖它的步骤。
- **必须共享状态。** 例如同一进程的连接池、同一模型实例的首次推理、同一流作业的状态准备。需要连续使用原实例时，由同一次能力调用区分预热和正式窗口。另起进程或切换实例后不能沿用原预热结论。
- **结果分开看。** 保留预热耗时、失败原因、资源消耗和证据。正式统计和对照评分只取正式窗口。整轮预算、取消、止损和清理仍覆盖预热期间。
- **完成判据。** 只要求完成动作时核对工具执行结果。还要求目标达标时核对目标侧证据，缺测不能放行。现有压测稳定判据用于决定何时可注入故障，不能单独证明预热完成。
- **[预热失败后的分支处理](proving-ground-v3-phases-and-warmup.md#warmup-failure)已确认。** 沿用 Runtime 原有依赖、超时、取消和清理规则。要求预热成功的后继不得启动，符合条件的独立分支继续，必需步骤失败仍计入整轮结论。不自动重跑预热、不降级为冷启动、不增设专属失败策略。七类验收场景已列出，尚未实施验证。
- **[工具内预热等待上限](proving-ground-v3-phases-and-warmup.md#warmup-timeout)已确认。** 平台根据可用预算预留正式测量时间，页面可以调短。状态达标可提前开测，到期仍未达标按失败规则处理。
- **[历史估算](proving-ground-v3-phases-and-warmup.md#warmup-history)已确认先做回测。** 新预览重算加权耗时和波动余量，评估误停、节省和样本覆盖。冻结计划不重算。未完成真实回测，暂不自动缩短等待上限。
- **[正式窗口统计](proving-ground-v3-phases-and-warmup.md#warmup-stats)标签规则已确认。** 自动给混合指标值加“含预热”标签。正式统计仅使用可核验的正式窗口数据，混合值只供参考，其他指标沿用既有验收和对比规则。 场景步骤可选枚举 `step_purpose` 为字段设计建议，实际指标范围从证据确定。

<a id="ops-drills"></a>

## 运维演练为交付、观测和容灾提供可复用场景

以下是后续扩展待办。首版运维验收以 [PG-09 远程超时与现场对账](proving-ground-v3-implementation.md#pg-09) 为准。扩展场景先在隔离环境手工跑通，再按 V3 场景、计划、运行和报告流程接入。每项完成时附场景版本、运行回执、业务验收和复跑结果。

### 第一个场景 · Gitea 提交中断后核对写入结果

- [ ] 准备独立测试仓库和 PostgreSQL。记录 Infra 项目、目标身份、版本和恢复点，生成带编号的分支、标签和提交清单。先完成 push，再从空目录 clone 验证 SHA。
- [ ] 跑三轮。第一轮确认正常基线，第二轮中断依赖并核对客户端未收到回执的提交，第三轮从干净环境重建。逐笔区分已写入、未写入和待核对，重试前查远端历史。
- [ ] 让同一场景支持正常结束、提前取消、执行进程重启。按原任务身份核对执行状态，记录停止请求、实际撤销、读写恢复三个时间点。状态未知时隔离目标并保留待核对项。
- [ ] 验收失败分支。基线读写失败时跳过故障步骤，独立读回缺失时标明证据缺口，清理后核对代理配置、流量停止和测试环境健康。

### 六项公共能力在运维场景中的复用验收

- [ ] **业务造数**　登记样本版本、固定输入、数量、唯一编号与预期结果。重复运行时核对残留和重复记录。
- [ ] **流量模拟**　复用 Online Boutique 自带交易流量或已登记脚本，保存基线、峰值、持续时间、成功率和 p95。
- [ ] **故障注入**　先支持单个隔离目标的限时依赖延迟。冻结目标范围、对照请求、停止阈值与撤销办法，报告实际命中对象。
- [ ] **变更模拟**　覆盖错误入口配置、部分客户端不兼容和回退。在已准备好的隔离环境中模拟，保存原任务引用和变更前后的现场证据。演练不触发部署。需要重置时按[独立重置合同](proving-ground-v3-implementation.md#infra-reset-handoff)执行，默认关闭，缺少有效绑定时预检拒绝，不能转调 Infra。
- [ ] **恢复验证**　核对提交、文件摘要、数据水位或报表口径。分别记录接口可用、数据正确与恢复耗时，对照 RTO 和允许的数据丢失范围。
- [ ] **故障复盘**　报告关联变更、告警、用户影响、处置依据、验证与清理。为改进项安排同条件复跑，对照发现耗时、恢复耗时和数据差异。

### 跨场景复用验收

- [ ] **交付**　Gitea 入口变更和 Keycloak 登录回调变更复用同一套版本、基线及回退检查。
- [ ] **观测**　Online Boutique 支付依赖异常与 Superset 看板查询变慢分别验证用户路径、对照请求和停止阈值。
- [ ] **容灾**　Nextcloud 恢复文件与共享关系，Superset 恢复看板元数据后重连同一数据快照，按固定筛选条件对账。
- [ ] **职责与证据**　调用方直接向 Infra 查询项目、中间件和机器登记。练兵场按[执行边界](proving-ground-v3-implementation.md#v3-infra-boundary)冻结计划、自主执行和回收，分别留存工具回执、业务断言和人工判断。独立验证复用已登记的通用能力，无需为 Harness 或 MCP 开发专用适配器。复盘保存在练兵场，可显式导出，不自动同步到 Ink。

<a id="harness-h03-faults"></a>

### Harness H03 · 故障注入与超时验证（待实施、未验收）

- [ ] **统一入口与分工**　[Harness H03](../../../yxqdlkaf-agent-harness/docs/second-upgrade/README.md#topics) 的故障注入全部走实验平台。平台冻结计划、校验隔离范围、注入故障、确认命中、撤销并核实恢复。Harness 负责任务执行、状态判定、重试保护及对账。复用通用能力，不在 Harness 另建注入模块或 fault-sdk。
- [ ] **首个场景建议**　在隔离的写入服务中，用唯一操作 ID 记录实际写入次数。先跑无故障对照，再复用[带压响应延迟](../../catalog/capabilities/network-latency-v1.yaml)，让已完成写入的响应晚于调用截止时间。预留取消和收尾时间，测试运行器的兜底超时单独记录。仅预览、规则受理但请求未命中、测试运行器先超时均不算通过。
- [ ] **独立核验**　关联实验 Run、Harness Run、尝试和操作 ID。分别保存注入窗口、调用侧耗时与错误、目标端请求次数和实际写入次数。写入结果未确认时，核对 Harness 进入 `needs_reconciliation`、禁止自动重放。按原操作 ID 查证，Worker 重启及恢复后仍只有一次写入。并发对照任务须不受影响。
- [ ] **中断与恢复**　取消、到期或平台重启后，依[原规则身份核实解除](proving-ground-v3-implementation.md#fault-removal-evidence)，验证对照请求恢复。无法确认时保留待核对，禁止继续在冲突资源上注入或清理其他实验的规则。
- [ ] **后续覆盖**　分别评估 HTTP/gRPC 断流、队列重复投递、数据库提交后回执丢失、Worker 异常退出及 MCP stdio 管道阻塞。未登记的故障类型先补通用能力和隔离约束。TCP 代理不能覆盖本地 stdio。详见 [Harness 场景要求](../../../yxqdlkaf-agent-harness/TODO.md#L100)。

<a id="harness-task-contract"></a>

### Harness · 通用异步任务接入（跨仓待对齐，未验收）

[H04](#harness-h04-load) 可以先测 HTTP 受理能力。要验证任务是否完成、是否重复执行以及停止后是否释放资源，先对齐[通用异步任务](proving-ground-v3-implementation.md#pg-09)的关联与查回方式。沿用[工具边界](proving-ground-v3-implementation.md#v3-provider-boundary)，不恢复[已退役的 Harness 专用入口](../../internal/contract/retired.go)，不在公共执行器中引入平台专用 SDK。

- [ ] **核对提交和查回。** [实验平台 HTTP 任务](../../internal/provider/http_task.go)要求请求体带操作标识，[传输层](../../internal/executor/proxy_http.go)也支持幂等请求头。无查回路由时，返回句柄须等于操作 ID。有查回路由时，回执需能核对原操作归属。[Harness API](../../../yxqdlkaf-agent-harness/src/agent_harness/tasks/api.py)使用 `Idempotency-Key`，[任务存储](../../../yxqdlkaf-agent-harness/src/agent_harness/tasks/store.py)独立生成 `run_id`，提交返回 `run_id/status/replayed`。用脱敏请求和回执核对差异，明确如何凭原调用身份和操作 ID 找到原任务。通用声明无法表达的部分由项目脚本处理，需服务端补齐的只读查询能力反馈给 Harness。
- [ ] **核对状态和释放。** 分开记录实验 Run、步骤尝试、操作 ID 和 Harness Run。映射受理、排队、执行、取消请求、终态和待对账，明确资源释放证据来源。停止等待、取消受理或查不到记录都不能直接判定资源已释放。归属不符、缺证或效果未知时保留待核对，禁止换键补发。
- [ ] **合同验收。** 先用合同服务验证正常完成、同键并发仅执行一次、同键不同输入被拒、回执丢失、错绑 ID、超时取消和实验平台重启查回。随后用真实隔离目标核对实际执行次数、终态与资源释放，分开记录两类结果。

<a id="harness-h04-load"></a>

### Harness H04 · 容量压测与长期稳定性（分工已确认，待实施、未验收）

- [ ] **实验平台负责组织容量、长稳和带压故障验证。** 复用 [k6 压测](../../catalog/capabilities/http-load-v1.yaml)、[负载窗口与恢复观察](proving-ground-v3-implementation.md#pg-08)和 [H03 故障注入](#harness-h03-faults)。Harness 保留生产队列、Worker 并发、限流、任务预算、终态及对账职责。[原有 PostgreSQL 测试](../../../yxqdlkaf-agent-harness/tests/manual/test_task_load_postgres.py)仅作为入队行为基线。
- [ ] **先定实验条件。** 选用获准的隔离目标、测试身份和可控任务样本，固定网关路径、Worker 数量、任务耗时分布与资源配额。开跑前确认输入速率、峰值、持续时间、成功和超时标准、资源上限、缺测和停止条件。不得将队列上限当成吞吐目标。
- [ ] **分层测量。** 首轮用固定到达率跑低负载基线、满队列拒绝、停压后排空与恢复。分别统计唯一任务受理率、同键复用、429 拒绝、实际完成吞吐、排队和执行耗时分位数、终态分布及积压。HTTP 202 只计受理，轮询请求不计新任务。后续按[负载模板进度](proving-ground-v3-phases-and-warmup.md#load-profiles)补阶梯升压和突发场景。
- [ ] **多 Worker 与长稳。** 相同样本对比不同 Worker 规模，核对重复执行、任务丢失、超时及积压恢复时间。持续负载下观察 CPU、内存、子进程、数据库连接和存储增长。结合 H03 验证中断与重启，停压后核实在途任务、残留资源和已撤销的规则。保留完整观测区间、缺测时段及停止原因，短测不代替长期结论。

<a id="harness-experiment-candidates"></a>

### Harness · 后续可复用场景（待评估，未决定迁移）

- [ ] **跨系统回归与报告。** 逐项对照 Harness 的 [acceptance](../../../yxqdlkaf-agent-harness/src/agent_harness/acceptance/README.md) 和 [automation](../../../yxqdlkaf-agent-harness/src/agent_harness/automation/README.md)。评估由平台统一组织样本生成、脱敏录放、用例依赖、批量执行、数据对比及[报告复盘](proving-ground-v3-implementation.md#pg-06)。保留失败、阻塞、未执行和缺证项。Harness 自身测试、执行协议断言和安全校验留在原仓，未完成等价验证前不删除原用例。
- [ ] **AI 对照与评估。** 复用 [PG-11](proving-ground-v3-implementation.md#pg-11) 的配对预算和独立评分。固定样本和授权范围，每轮只改变一个因素，候选包括模型、Prompt、Skill、Agent 版本和多 Agent 协作方式。对比质量、成功率、耗时、工具调用、Token 与成本。用量未知单列，评分结果不改写生产任务终态。
- [ ] **观测、隔离和故障切换验证。** 对照 [Harness H06～H08](../../../yxqdlkaf-agent-harness/docs/second-upgrade/README.md#topics)，按实验区间关联任务、Trace 与[观测证据](proving-ground-v3-implementation.md#observation-call-chain)。验证测试身份无法访问生产资源、模型故障切换不重置预算或重复工具写入。平台负责实验判定，生产授权、采集和切换策略由相应服务维护。

<a id="capability-inventory"></a>

## 上次 V3 升级留下了哪些工作

本次静态核对以后台 `a018ad1` 的[能力声明](../../catalog/capabilities)、[工具声明](../../catalog/providers)、[API 合同](../../contracts/openapi.yaml)和 Console 正式页面为依据。只列功能范围，实机验收另看[首版交付记录](proving-ground-v3-implementation.md#first-release-acceptance)。目录有声明还须通过部署绑定和预检才能执行。项目自行通过脚本或外部服务完成的工作，不能据此认定平台已有通用配置及报告。

### 升级前后的目录变化

早期 V3 提交 `8c6293d` 有 9 份能力声明。到 `952b075`，`infra-preflight-v1.yaml`、`infra-deploy-v1.yaml`、`harness-task-v1.yaml` 退出目录，增加 `http-task-v1.yaml`。本次工作树保留 7 份能力声明、7 份工具声明。可在后端仓库运行 `git diff --name-status 8c6293d 952b075 -- catalog/capabilities` 核对。

按[正式接入边界](proving-ground-v3-implementation.md#v3-provider-boundary)，调用方直接查 Infra 登记，练兵场不部署。符合通用 HTTP 合同的远程任务可接入现有任务服务。旧部署动作已排除，不能将删掉的三份声明重新列为待恢复功能。

### 通用基础能力

| 类别 | 已有实现 | 仍有差距或可扩展之处 |
|---|---|---|
| [流量管理](proving-ground-v3-implementation.md#http-recording-replay) | `traffic.http.record`、`traffic.http.replay`。mitmdump 受控录制、脱敏、串行回放，限制为获准的 GET/HEAD | [专题 4.1](proving-ground-v3-phases-and-warmup.md#traffic-filters) 已确认一次录制多个接口并按各自路径回放，未实施。须贯通录制、脱敏、导入、预览冻结、逐条回放和结果查回。直接选择目标，不引入环境概念。旧样本按原路径回放，失败保留结果，不做路径改写或换接口重试。可选留样筛选待确认。[专题 4.2](proving-ground-v3-phases-and-warmup.md#replay-response-check) 已确认按接口选填一个 JSON 字段及期望值，回放时检查本次响应，未配置时只比较 HTTP 状态码。尚未实施。[专题 4.3](proving-ground-v3-phases-and-warmup.md#replay-pacing) 已确认并发满时等空位并记录迟发，不因满载丢请求，取消、止损和截止优先。尚未实施。原速与倍速选项、响应字段复用另议。GoReplay 只列为候选。现有只读样本不能直接覆盖下单写入 |
| [性能压测](proving-ground-v3-implementation.md#performance-testing) | `load.http`。k6 恒定到达率、项目脚本、实时窗口、稳定判据和止损 | [专题 4.4](proving-ground-v3-phases-and-warmup.md#load-profiles) 已确认一张压测卡，保留固定到达率，增加固定用户数、阶梯升压与突发负载。新增模板和分档证据待实施核验。最大虚拟用户数是上限，不能当成固定并发模式。直测数据库的 pgbench、sysbench 和混合 HTTP/SQL 的 xk6-sql 仍属工具选型 |
| [故障注入](proving-ground-v3-implementation.md#fault-injection) | `fault.network.latency`。带压响应延迟、按原规则撤销及恢复观察 | 连接中断未见独立可执行声明。进程退出、Pod 重启需另行登记、约束目标并核对恢复。已有容器执行器不能证明具备这些故障能力 |
| [仿真造数](proving-ground-v3-implementation.md#test-data-generation) | `data.generate`。项目生成器、JSONL、条数和键、部分放行、带样本范围的下游交接 | 字段生成规则由[用户脚本](proving-ground-v3-implementation.md#script-reuse)维护。待核对生成器支持时的显式随机种子、业务写入后的逐项确认与原对象核对。具体库表和造数逻辑留给项目；Faker 可由脚本使用，目录没有独立 Faker 工具声明 |
| [监控观测](proving-ground-v3-implementation.md#observation-call-chain) | 有独立监控页、执行事件、负载窗口和独立计数源。目录没有可单独选择的 `observation` 能力 | [专题 3.1](proving-ground-v3-phases-and-warmup.md#monitor-data) 已确认参与判定的观测随 Run 保存，辅助排障曲线按原目标和实际区间跳转已有看板。本次不做外部曲线同屏查询。待补可选看板跳转、可组合的观测源配置、按步骤和时间段查询历史观测、专业指标声明及校验。当前事件接口用序号游标，监控页的最近 200 条不能代表长时段全量历史 |
| [数据对比](proving-ground-v3-implementation.md#data-comparison) | `data.compare`。DuckDB 对比两侧 JSONL、键与字段映射、重复和缺失识别、项目只读导出 | 批流输入、消费位置与窗口完整性核验随 PG-10 实施。大规模结果由项目已有计算工具提供，需登记输入范围与结果齐备证据 |

### 专业领域能力

| 类别 | 可以复用什么 | 还要补什么 |
|---|---|---|
| [业务系统](proving-ground-v3-implementation.md#business-drills) | 样本、项目脚本、通用 HTTP 任务、对比与断言 | 把超时查原对象、业务状态与副作用核对沉淀为可复制的场景材料。商城的会员、订单、库存和支付规则由项目提供，内核不增加下单分支 |
| [运维工程](proving-ground-v3-implementation.md#operations-drills) | `task.http.execute` 是当前归入运维的通用异步能力。已有原任务查回、补证和收尾，另有默认关闭的独立 HTTP 重置路径 | 复用上方 Gitea 等场景。环境只读核对、磁盘和网络容量、数据库恢复按需登记 Goss、fio、iperf3 或数据库原生工具。重置配置可查看和移除，Console 新增申请入口仍未提供 |
| [大数据工程](proving-ground-v3-implementation.md#data-engineering-drills) | 复用造数、样本、通用数据对比和证据 | PG-10 明确后置。固定事件写入 Kafka、产消吞吐、真实 CDC、Flink 作业和 Checkpoint/Savepoint、恢复前后缺失与重复、批流对齐。分别证明追平、窗口结束和结果可查 |
| [AI 工程](proving-ground-v3-implementation.md#ai-drills) | 复用通用 HTTP 任务。已有上下文 A/B、配对预算、外部评分步骤、轨迹和用量对照 | [现有外部评分](proving-ground-v3-implementation.md#scoring-execution-boundary)读取脱敏记录与指纹。文件或其他输出要另定受控交接。RAG、复杂 Agent 交互的专用指标和工具按需接入，Promptfoo、Ragas、Inspect AI 均为参考 |
| [软件工程](proving-ground-v3-implementation.md#能力地图与新增路径) | 仓库自身有架构规则和工程门禁，项目也可提供已有的检查服务 | 正式目录未独立登记架构依赖、代码质量和兼容性评测。要开放给任意项目演练，需固定代码版本、检查规则、检查范围与诊断产物 |

**页面与实际能力的区别。** [Console 分类说明](../../../yxqdlkaf-platform-console/frontend/src/features/experiment/CapabilitiesPage.vue)提到负载变化和连接中断。正式实现可核对 [k6 的执行方式](../../internal/provider/k6.go)和 [Toxiproxy 的规则类型](../../internal/provider/toxiproxy.go)。现有 11 个分类中，监控观测、业务系统、大数据工程、AI 工程、软件工程没有独立主分类声明。监控和 AI 已有跨模块实现。场景能否执行以正式目录返回的能力和所选工具为准。

<a id="deferred-work"></a>

## 上次明确留到后面做的事项

### 施工手册仍保留的方向

1. **大数据专项。** [PG-10 / T13](proving-ground-v3-implementation.md#pg-10) 单独实施。通用数据对比、造数和回放仍在首版内。
2. **完整数据血缘和独立评分框架。** 手册“⑨ 数据与评测”保留后续设计。当前可沿 Run、步骤和产物引用追查证据，已有[固定报告重评](proving-ground-v3-implementation.md#reassessment-evidence-snapshot)。跨运行追踪样本的全部消费者、评估规则变更影响和通用评分器插件仍需另定范围。
3. **专业页面和监控声明。** 手册“统一前端的页面分工与交互验收”列出负载曲线、故障范围与撤销条件、录制过滤与响应映射、运维环境核对、AI 评分器和数据质量配置。已有部分专用控件及[页面 YAML](../../../yxqdlkaf-platform-console/frontend/src/features/experiment/pages.yaml)。指标、采集、面板、验收规则及其引用的完整解析和验证仍有缺口。 [专题 3.2](proving-ground-v3-phases-and-warmup.md#monitor-metrics) 已确认页面 YAML 选择重点指标，其余本轮适用、已登记且允许展示的指标自动进入「更多指标」。通用展示尚未实施。
4. **配置变更影响检查。** [风险检查方案](proving-ground-v3-implementation.md#怎样判断一份变更的风险)要求核对 Git 声明、库内场景和在途运行，比较新旧有效计划并回放样本。已有架构门禁和场景版本对比只覆盖其中一部分。
5. **执行与存储扩展。** [固定并发名额](proving-ground-v3-implementation.md#execution-timeouts)继续沿用，动态伸缩留待后议。外部观测系统和对象存储按后续需求评估。现有 PostgreSQL 与本地产物目录继续使用。
6. **跨平台工作台与硬件。** [数据归属及职责](proving-ground-v3-implementation.md#proving-ground-data)附近明确延后跨平台工作台。现有演练工作台已交付页面。具身智能、硬件、仿真器、传感器轨迹和设备侧安全停机另行设计。

### 早期讨论中出现过，尚未列为交付要求

原始材料见手册链接的[本地讨论快照](../../../retrospectives/process-knowledge-center/chat-snapshots/agent-engineering/architecture-design_20261216050232_01/markdown/segment-000000.md)，阅读时需要同级复盘工作区。以下保留当时的建议和取舍，后续定稿以当前施工手册为准。

- 第 2024–2028 行曾暂缓复杂脚本编辑器、拖拽编排、分布式施压集群、自动瓶颈诊断和容量预测。可上传脚本、配置步骤依赖与提供图形化流程编辑是不同的工作。
- 第 5881–5899 行把多轮重复试验列为按需，暂缓 AI 自主演练、多模态证据、仿真时钟、真实设备和分布式执行集群。现有 Agent 入口经统一合同提交，未授予自主扩展目标或预算的权限。
- 第 26708–26731 行提到复杂 DAG、递归组合、完整血缘、统计分析和评分器插件。当前已有受限组合与模板导入。保留有限展开，不能据旧讨论把无限递归或自研通用工作流引擎列为必须补齐的功能。

<a id="proposals"></a>

## 本次新增建议（待讨论，未立项）

1. **执行前解释两轮是否可比。** 用户从历史报告选基线，在本轮预览中标出唯一想改变的变量。对照实际生效的目标、工具、样本摘要、预热方式、负载和计量窗口，逐项列出额外差异。已有[结果对比](proving-ground-v3-implementation.md#baseline-comparison)会在执行后核对口径，新增价值是发压或消耗模型额度之前就发现两轮条件不一致。
2. **有限参数组合与多轮复跑。** 复用同一场景，例如 2 档负载、3 种干预条件（不注入、延迟 100 毫秒、延迟 300 毫秒）、每组重复 3 次。先展示 18 轮的预计总时间和额度，用户确认后逐轮按现有规则提交。每轮独立保留计划和 Run，遇到前轮未确认释放就停止后续启动。按组展示成功次数、波动和缺测，不能把重试计成独立样本。 [专题 2.1](proving-ground-v3-phases-and-warmup.md#matrix-fields) 已确认通用可选步骤。场景作者标记可选项，同一场景可独立勾选预热和故障注入。关闭注入时省略本轮故障动作，开启响应延迟时取值必须大于零。保留步骤仍须通过依赖检查，已发出的操作仍须核对和清理。[专题 2.2](proving-ground-v3-phases-and-warmup.md#matrix-parameters) 已确认沿用 `allowOverride: true`，无需场景作者另设字段清单。只展开勾选的参数，其余保持固定，逐组预检。[专题 2.3](proving-ground-v3-phases-and-warmup.md#matrix-order) 已确认默认按固定顺序轮换，每次串行执行。[专题 2.4](proving-ground-v3-phases-and-warmup.md#matrix-readiness) 已确认先核对上轮收尾，再检查场景要求的起始条件。默认不自动重置环境。[专题 2.5](proving-ground-v3-phases-and-warmup.md#matrix-resume) 已改为必需检查失败或无法确认时结束本批，保留已执行结果和检查失败原因。提交前失败不创建 Run，后续未执行，原操作仍需核对清理。取消断点续跑，处理后重新发起。[专题 2.6](proving-ground-v3-phases-and-warmup.md#matrix-failure) 已确认执行失败或触发止损就停，仅验收未达标时保留结果，收尾和轮间检查通过后继续。[专题 2.7](proving-ground-v3-phases-and-warmup.md#matrix-submit) 已确认整批提交一次，后台逐次串行执行，关闭页面不取消，服务重启不续跑。[组间统计](proving-ground-v3-phases-and-warmup.md#matrix-statistics)建议复用既有报告规则，未规定四个必填展示字段。尚未实施。
3. **把复盘里的改进项变成回归用例。** 从指定版本复盘选择来源报告、可复用场景、样本及必须保持的断言，修复后复跑并关联新报告。原报告和原结论保持可读。样本过期、目标变化或断言缺失时先列出差异。可先用手动复跑验证价值，无需搭建定时调度服务。
