# 练兵场错误记录

下文保留原始命令和当时的结论。每条记录的编号固定，合并重复记录后不补号。排查建议用于下次定位，仅原文明确记录的输出属于历史证据。测试链接指向当前仓库中的同名用例，不能代替执行结果。历史接入方式以当时版本为限。

## 如何读日志

先记录环境、构建提交、时间和请求键。有 Run 后补充步骤、尝试、操作键与远端句柄。按时间列出最后一次已确认成功和第一处异常，分开记录请求发出、服务受理、任务完成和持久化确认。缺了哪一段就标为未知。只保留脱敏后的状态码、错误分类、序号和时间差。

以下按排查对象归类。点击案例中的排查链接可查看对应的判断方法。

<a id="diag-1"></a>

**时区**　把持久化前后的时间同时转成 UTC，再比较操作键和序号。瞬间相同而序列化文本不同指向编码边界；瞬间不同则继续查期限生成，不能放宽身份校验。

<a id="diag-2"></a>

**同键、幂等、重复发送**　按请求键串起首次受理、远端任务号与查回记录。两次 HTTP 请求只对应一个任务时查回包丢失；出现两个任务才沿第二次下发反查。结果未知先查原键。

<a id="diag-3"></a>

**重复字段、重复计、大小写**　保留脱敏后的原始字段顺序和出现次数，与解码结果逐项比。若解码后才只剩一个值，检查覆盖和别名；用缺失、显式零和重复值分别复验。

<a id="diag-4"></a>

**回放、录制、采样**　按样本逐条对齐进程启动、退出、产物发布和报告读取时间。工具仍在运行时先查调用方等待上限；已退出但无报告时查产物索引和评测输入。

<a id="diag-5"></a>

**挂载、重置、机器就绪**　将重置请求、受理句柄、挂载检查和机器实例按时间排开。两个动作都返回 ready 仍须核对各自操作键；实例变化后旧检查不能证明新实例就绪。

<a id="diag-6"></a>

**撤销、干预、注入**　先按原规则标识对照注入回执、撤销应答和撤销后的独立观测。应答成功只证明请求被处理；若后续仍看到规则，保留占用并核对观测时间。

<a id="diag-7"></a>

**负载、压测、窗口**　对齐工具存活区间、采样时间和评测窗口，分别标出没有采样与实测为零的区间。若原始样本完整而报告缺段，检查聚合边界和写入顺序。

<a id="diag-8"></a>

**费用、成本、计量**　按步骤尝试拆开预留、实际消耗和结算。先看原回执是否有数值与单位，再查汇总是否重复计入。费用未知不能据此推断没有发生调用。

<a id="diag-9"></a>

**评分、配对、轨迹**　固定任务与组别，从报告反查评分输入、具名输出和产生它的尝试。先排除旧尝试或跨组引用，再判断原始输出缺失还是评分器拒绝。

<a id="diag-10"></a>

**对账、造数、计数**　先列出预期键、实际键和每个键的出现次数，再核对总数。数量相等仍可能一行重复、一行遗漏。原始明细正确时再查采集和报告复算。

<a id="diag-11"></a>

**跨项目、归属**　在源项目和目标项目分别查文件归属、授权与冻结引用。对照首次读取和拒绝的先后顺序；最终拒绝并不能证明此前没有读取或写入。

<a id="diag-12"></a>

**停止、取消、超时**　对齐首次触发原因、截止时间、停止受理和最终回执。先分清本地等待结束与远端退出，再查后到的响应是否覆盖了首个原因。

<a id="diag-13"></a>

**并发、名额、排队**　逐步骤列出依赖满足、入队、获准、实际启动和归还时间。就绪前等待查依赖，就绪后等待查容量；同一资源的占用区间重叠才提示互斥失效。

<a id="diag-14"></a>

**重启、恢复、备份**　将中断前最后一次已提交记录与重启后首次读取并排核对。库中缺记录先查提交边界，库中存在而内存未恢复再查扫描条件；未确认前不要重新下发。

<a id="diag-15"></a>

**补证、释放、回收**　按 Run、步骤、尝试和操作键连接受理记录与最后回执。句柄或序号不一致时先查串单；只有受理记录时继续查原任务，不能据此认定资源已释放。

<a id="diag-16"></a>

**报告、证据、复盘**　按指定 Run 和版本分别读取摘要、索引和正文。摘要可读仅说明报告存在；索引缺失先查发布记录，索引存在再核对文件摘要和保留状态。

<a id="diag-17"></a>

**上传、产物、文件**　对照文件 ID、版本、字节数和摘要，分开核查正文写入与索引提交。仅有文件不能证明已经发布，索引存在也不能代替正文完整性检查。

<a id="diag-18"></a>

**模板、场景、参数**　对照保存的原始配置、展开后的步骤和冻结快照，找出字段首次变化的位置。快照正确而执行不同，再检查派发时所用的绑定和版本。

<a id="diag-19"></a>

**部署、制品、交付**　按提交、架构和制品摘要关联构建、交付与目标机记录。没有安装请求先查候选预检；已有安装回执才查服务启动与就绪，不能用另一批的成功记录替代。

<a id="diag-20"></a>

**接口、合同、OpenAPI**　按同一请求比较客户端出站参数、服务端响应与页面显示。服务端返回正确时先查客户端映射和缓存；请求已不同则回查编码与默认值。

<a id="diag-21"></a>

**收单、准入、暂停**　对照请求到达时的准入状态、占用记录与受理事件。先排除原请求已经落库但响应丢失，再区分暂停、恢复中和真实占槽。

<a id="diag-22"></a>

**事件、日志、进度**　以同一 Run 的事件序号为准比较持久化、接口分页和界面展示。库内连续而页面跳号时先查游标；库内已有缺口则查事件写入事务。

---

<a id="case-exp-0001"></a>

## CASE-EXP-0001 Infra 隔离构建未配置代理时，公开 Go 依赖可能下载超时

**现场和对照样本**　最初参考的是 Infra 的 CASE-INFRA-0201。IPv4、IPv6 均约 4 秒超时、镜像约 0.96 秒返回 200 和 Yi 返回 404 都来自 Ink。后续已取得实验平台自身的回执，见 Infra 的 CASE-INFRA-0204《实验平台预检候选制品构建失败（预检运行 33429b15793a83a873e286971ab981e8）》。

**实验平台日志怎么读**　预检用时 234.205 秒，候选准备占 205.559 秒。锁定源码、校验声明都已完成，失败行的多个 Go 文件实际对应四个公开模块。去重后用同版本 ZIP 对照，官方代理请求超时，镜像对 yaml、otel、pgx、parse 均返回 200。先查构建子进程采用的代理和项目覆盖项，此时还没有向 node3 发布，重启目标机无法验证选源。

**隔离测试能证明什么**　下面的 503 是测试主动构造的首源响应。备用源依次收到 info、mod 和 zip 请求，才说明下载走完。私有模块测试中 GOVCS 拒绝且代理没有收到请求，说明缺少冻结输入时没有把模块交给公开源。不能据此认定现场缺少 SDK。若日志已经出现 node8 的 /readyz 503 和 v3_not_initialized，应另查运行配置，见 CASE-INFRA-0226。

- **命令与结果**　隔离模块缓存下用 Go 1.26.11 执行 `go mod download golang.org/x/text@v0.41.0`。本机首源返回 503 后，备用源成功提供 info、mod 和 zip。缺失的私有 harness-sdk v0.1.0 被 GOVCS 拒绝，代理收到零次私有请求。
- **原因**　Infra 在新目录中调用打包脚本。原脚本仅继承环境，未指定 GOPROXY 时可能一直等待默认官方源，目标机此时尚未安装。
- **解决方案**　仅在 Infra 注入项目 ID 且 GOPROXY 为空时，按 goproxy.cn、proxy.golang.org、direct 顺序尝试。默认策略下组织内模块只使用已准备的输入，缺失时检查控制端冻结清单。指定 GOPROXY 时沿用站点策略，含内网源和 off。本地独立打包不改代理。

<a id="case-exp-0002"></a>

## CASE-EXP-0002 代理撤销证明因时区不同被拒绝

**排查思路**　先比较请求与证明的期限是否指向同一瞬间。仅把 UTC 换成 UTC+8 就触发 conflicting execution receipt，说明冲突出在 JSONB 比较，不能当作远端再次执行。再改操作键做反例，仍应拒绝。　[TestProxyRemovalRestart](../internal/persistence/proxy_restart_test.go) · [TestHTTPLoadPreview](../cmd/platform/load_integration_linux_test.go)

- **复现**　在隔离 PostgreSQL 上运行 `go test -race -count=1 ./internal/persistence -run '^TestProxyRemovalRestart$'`。将检查请求的期限换成同一时刻的 UTC+8 表示，修复前返回 `conflicting execution receipt`。
- **原因与修复**　请求和回执按 UTC 保存，撤销证明嵌入了本地时区的期限，导致 JSONB 中的完整调用不相等。现在写证明前也将期限转成 UTC，保留原操作、回执和先后顺序的全部校验。
- **复验**　重启读回和并发确认通过。Linux 上用 k6 1.0.0、隔离库和代理合同服务复跑 `go test -race -count=1 ./cmd/platform -run '^Test(HTTPLoadPreview|ProxyRuleContract|K6InterventionContract)$'` 通过。预检夹具先从原库完成准入恢复扫描，避免未初始化的门禁提前返回 503。

<a id="case-exp-0003"></a>

## CASE-EXP-0003 串行样本回放的报告等待时间不足

**排查思路**　先找最早的取消信号。连续启动多个回放进程的总等待超过 30 秒时，末次回放仍在运行。对照每个子进程的开始与退出时间，区分单步超时和测试端提前结束轮询，避免误改生产预算。　[TestProjectSampleChain](../cmd/platform/sample_chain_linux_test.go) · [TestSingleRunSampleChain](../cmd/platform/sample_chain_linux_test.go)

- **复现**　Linux 隔离库和真实 Python、mitmdump、DuckDB 下，`TestProjectSampleChain` 和 `TestSingleRunSampleChain/pending` 在连续启动多个回放进程时曾超过单次回放的 30 秒等待时间，测试提前取消了仍在运行的任务。
- **修复与复验**　仅将样本链测试等待报告的时间上限设为 90 秒，生产步骤与 Run 时限不变。两组测试用 `go test -race -count=1 ./cmd/platform -run '^Test(ProjectSampleChain|SingleRunSampleChain)$'` 复验通过。

<a id="case-exp-0004"></a>

## CASE-EXP-0004 造数与对账 · 重复计数被后一个值覆盖

[排查思路 · 重复字段、重复计、大小写](#diag-3)　[TestGeneratorManifestCount](../internal/provider/data_generator_test.go) · [TestComparisonCollectorPublishesOnlyConsistentOriginalOutput](../internal/provider/data_comparison_result_test.go)

- **复现命令**　`go test ./internal/provider -count=1 -run '^(TestGeneratorManifestCount|TestComparisonCollectorPublishesOnlyConsistentOriginalOutput)$/^(explicit_zero|duplicate.*|escaped_duplicate|missing|null|wrong_case|valid)$'`。
- **结果与原因**　修复前 6 个分支失败。结构体解码把重复的字段覆盖成最后一个值，也会将大写的 `REPORTED_ROWS` 视作清单要求的字段。无效清单仍触发数据集读取和发布，对账结果中的重复字段在原始采集和已发布文件读回时都被接受。
- **修复与复验**　清单按唯一且精确的 `reported_rows` 取值，显式零和实际行数分开保存。对账文件在解码前检查 UTF-8 和嵌套对象的字段唯一性。10 个定向分支通过，无效清单只读一次，未读取数据集。已发布文件的复验使用内存读取器。

<a id="case-exp-0005"></a>

## CASE-EXP-0005 对账采集 · 缺失明细计数或同一输入行被重复归属

[排查思路 · 对账、造数、计数](#diag-10)

- **复现命令**　`go test ./internal/provider -count=1 -run '^TestComparisonCollector(PublishesOnlyConsistentOriginalOutput|LineOwnership)$/(valid|missing_detail_count|null_detail_count|independent_sides|left_invalid|right_invalid|left_reused|right_reused)$'`。
- **结果与原因**　修复前 6 个异常用例均发布了结果。缺失和 null 的单侧行数被当作明确的零。左右差异行号只检查正数，未排除本侧无效键行和其他差异键已引用的行。
- **修复与复验**　两侧行数都须显式给出，允许一侧为零。按输入侧分别记录已占用的物理行号，保留空行造成的行号间隔。正常采集和重启查回共用此校验。8 个定向分支通过，异常输出均未进入产物发布。

<a id="case-exp-0006"></a>

## CASE-EXP-0006 对账重评 · 缺少步骤链时计数不完整仍显示通过

[排查思路 · 对账、造数、计数](#diag-10)　[TestSampleComparisonEvidence](../internal/evaluation/sample_chain_test.go)

- **复现命令**　`go test ./internal/evaluation -run '^TestSampleComparisonEvidence$/(standalone_short_coverage|legacy_incomplete_count|legacy_extra_duplicate_rows)$' -count=1`。
- **结果与原因**　修复前三例均误报 `compared_datasets_match`。独立对账和旧报告没有步骤链，代码在核对计数之前就返回了。两侧各 7 行只比较 6 行、缺失键数为负、没有重复键却有额外重复行，都能绕过校验。
- **修复与复验**　先校验冻结计数，再判断步骤和回放证据。三个反例均返回未核实，保留原始计数和 Run 状态。有效的独立对账和旧报告仍能通过。

<a id="case-exp-0007"></a>

## CASE-EXP-0007 跨项目复制 · 拒绝错误目标前已读取原项目文件

[排查思路 · 跨项目、归属](#diag-11)　[TestCopyChecksTargetBeforeOpeningFiles](../internal/bootstrap/project_copy_test.go)

- **背景与命令**　压测、造数场景切换项目，保留旧目标和旧脚本。执行 `go test ./internal/bootstrap -run '^TestCopyChecksTargetBeforeOpeningFiles$' -count=1`。
- **结果与原因**　两个分支均显示 `project reads=[shop]`。解析候选工具时直接按目标登记的项目读取文件，晚于读取才核对场景项目。收单时文件查询取消或超时也会被归为绑定变化。
- **修复与复验**　目标通过校验后，按场景项目读取并校验脚本和参数模板。目标不符时零读取，文件不符时定位到输入槽，取消和超时原样传递。上述用例与冻结、收单定向回归通过。

<a id="case-exp-0008"></a>

## CASE-EXP-0008 跨项目复制 · 执行登记缺少输入归属复核

[排查思路 · 跨项目、归属](#diag-11)　[TestProjectInputOwnership](../internal/persistence/project_input_test.go)

- **背景与命令**　在隔离 PostgreSQL 中直接测试执行登记，向不同项目的 Run 传入原文件及正确摘要。执行 `go test ./internal/persistence -run '^TestProjectInputOwnership$' -count=1`。
- **结果与原因**　上传文件与历史产物均出现 `foreign input at intent write: <nil>`。正常预检已有项目检查，执行登记只核对文件版本、正文和可用状态。
- **修复与复验**　登记、提交确认、执行读取共用项目归属条件。隔离库验证跨项目拒绝、整笔回滚、重连复核、取消、超时及恢复通过。两份报告并行查回和原有数据集消费者隔离用例通过。

<a id="case-exp-0009"></a>

## CASE-EXP-0009 PG-11.2 · 合同服务把模拟金额写进正式费用字段

[排查思路 · 费用、成本、计量](#diag-8)　[TestRegisteredSimulatedCost](../internal/provider/http_task_model_test.go) · [TestHTTPTaskBinding](../internal/bootstrap/http_task_test.go)

- **背景与命令**　让被测目标和评分目标返回同一个顶层金额及通用证据别名。执行 `go test ./internal/provider -run '^TestRegisteredSimulatedCost$' -count=1 -v`。
- **结果与原因**　两个模拟目标都触发 `simulated price retained in usage or mapped evidence`。此前仅靠替身不填真实费用字段，无法识别已填入的模拟金额。
- **修复与复验**　按目标登记 `model.simulated_cost`，在取证和计量前去除费用。普通任务、评分任务的四个并行分支及 `TestHTTPTaskBinding/cost-policy` 通过。省略和显式关闭的绑定一致，开启后请求正文和预算保持原值。

<a id="case-exp-0010"></a>

## CASE-EXP-0010 PG-11.3 · 评分可能引用旧尝试或不唯一的完成记录

[排查思路 · 评分、配对、轨迹](#diag-9)　[TestScoringSourceRequiresCommittedOriginal](../internal/persistence/task_receipt_test.go) · [TestScoreReceiptRequiresUniqueSource](../internal/persistence/score_receipt_test.go)

- **背景与命令**　在临时 PostgreSQL 中保留原外层步骤，替换内层执行编号或写入两份完成记录。执行 `go test ./internal/persistence -run '^(TestScoringSourceRequiresCommittedOriginal|TestScoreReceiptRequiresUniqueSource|TestScoreReceiptMatchesOriginal)$' -count=1 -v`。
- **结果与原因**　先后复现 `old observation authorized scoring`、`ambiguous step authorized scoring` 及 `ambiguous scoring input was bound`。查询取首行，随后用外层编号覆盖已写明的内层编号。报告绑定也会提前接受首个匹配项。
- **修复与复验**　校验执行归属后才能补齐缺省编号。评分只接受唯一来源，历史错配的用量保留原额度，评分请求单独复制记录指纹。隔离库定向用例、正反顺序绑定和 `TestScoreBindsOnlyCommittedOriginal` 通过。

<a id="case-exp-0011"></a>

## CASE-EXP-0011 PG-11.2 · 重复计量字段导致原任务释放证明丢失

[排查思路 · 重复字段、重复计、大小写](#diag-3)　[TestModelTaskUsageCoverage](../internal/provider/http_task_model_test.go) · [TestModelTaskTraceFromReleasedOriginal](../internal/provider/http_task_model_test.go)

- **背景与命令**　原任务已确认释放，费用或用量完整标记出现两次。执行 `go test ./internal/provider -run '^TestModelTaskUsageCoverage$/^duplicate_' -count=1 -v`。
- **结果与原因**　两例均返回 `unconfirmed HTTP task reply`。原任务查询按控制字段的规则解析可选计量值，导致整条观察失效。
- **修复与复验**　仅模型任务原句柄查询将重复的计量项记为缺测。完整标记重复时不采信用量。身份、状态、释放仍须唯一。`TestModelTaskUsageCoverage`、`TestModelTaskTraceFromReleasedOriginal`、`TestScoreRequestOriginal` 和 `TestModelInspectionAfterInterruption` 通过。

<a id="case-exp-0012"></a>

## CASE-EXP-0012 PG-11.3 · 未执行的评分步骤覆盖原输出缺口

[排查思路 · 评分、配对、轨迹](#diag-9)　[TestModelPairRegradePreservesSourceGap](../internal/evaluation/scoring_test.go) · [TestBoundScorerVerdicts](../internal/evaluation/scoring_test.go)

- **背景与命令**　原输出来源不符，评分未下发。执行 `go test ./internal/evaluation -run '^TestModelPairRegradePreservesSourceGap$/^source_mismatch$' -count=1 -v`。
- **结果与原因**　被测侧显示 `scoring_evidence_missing`。存在评分配置时，评测器覆盖了原输出的取证结果。
- **修复与复验**　仅对可评分的原输出应用外部评分。原输出与评分步骤分别显示原因。`TestModelPairRegradePreservesSourceGap`、`TestBoundScorerVerdicts` 和 `TestScoringPreservesOriginalFormatFailure` 通过。

<a id="case-exp-0013"></a>

## CASE-EXP-0013 PG-11.4 · 固定报告复算接纳无效轨迹与计量值

[排查思路 · 费用、成本、计量](#diag-8)　[TestScoringIdentityAndRequiredTrace](../internal/evaluation/scoring_test.go) · [TestModelPairRegradePreservesSourceGap](../internal/evaluation/scoring_test.go)

- **背景与命令**　执行 `go test ./internal/evaluation -run '^(TestScoringIdentityAndRequiredTrace|TestModelPairRegradePreservesSourceGap)$/^(trace_zero|trace_invalid|source_mismatch)$' -count=1 -v`。
- **结果与原因**　全零或过短的必需轨迹仍得到 `Comparable:1`，负费用得到 `Known:1 Sum:-1`。复算只检查字段是否存在。
- **修复与复验**　Provider 和分组统计共用轨迹、整数范围校验。无效耗时不能单独证明已执行。原始计费缺测与真实零费用分开计数。`TestScoringIdentityAndRequiredTrace`、`TestModelPairRegradePreservesSourceGap`、`TestHTTPComparisonRecomputesPinnedEvidence` 和 `TestComparisonMetricCoverageByAttempt` 通过。

<a id="case-exp-0014"></a>

## CASE-EXP-0014 PG-08.5 · 样本对账未覆盖全部键仍显示匹配

[排查思路 · 对账、造数、计数](#diag-10)　[TestSampleComparisonEvidence](../internal/evaluation/sample_chain_test.go)

- **背景与命令**　构造两侧各有 7 行、只比较 6 个键且没有单列差异的固定报告，另构造造数状态与实际条数相反、字段差异项与键数不符的记录。执行 `go test ./internal/evaluation -run '^TestSampleComparisonEvidence$' -count=1 -v`。
- **结果与原因**　修复前 4 组异常得到 `compared_datasets_match`。原判定核对了左右总行数，但没有核实无差异时的键覆盖范围，也没有比对部分造数标记与已核实条数。
- **反向复核**　执行 `go test ./internal/evaluation -run '^TestSampleComparisonEvidence$/^negative_' -count=1 -v`。固定摘要中缺失键数为负会绕过覆盖核对，匹配数为负且差异数为正还会误报 `replayed_http_status_changed`。
- **修复与复验**　混合样本链分别核对对账和回放计数，校验键覆盖、差异项和造数状态。6 组矛盾输入均返回未证实，已核实的重复、缺失和 HTTP 差异仍能判定失败。首评、重评、并行回放、超时及中断分支通过。

<a id="case-exp-0015"></a>

## CASE-EXP-0015 PG-09 · 补证确认写入前没有复核原 Run 的释放凭据

[排查思路 · 补证、释放、回收](#diag-15)　[TestReviewCommitChecksOriginalRelease](../internal/persistence/reconciliation_recovery_test.go) · [TestHTTPTaskReviewBudget](../internal/persistence/reconciliation_recovery_test.go)

- **背景与命令**　在隔离 PostgreSQL 中，分别在 Run 未结束、已结束但输入仍占用时请求确认。执行 `go test ./internal/persistence -run '^(TestReviewCommitChecksOriginalRelease|TestHTTPTaskReviewBudget|TestHTTPTaskCaseReviewIdentity)$' -count=1 -v`。
- **结果与原因**　修复前未结束的 Run 得到 `confirmed without release: <nil>`。普通补证依赖先前读取的快照，写入事务只复核了独立异常的关闭凭据。
- **修复与复验**　在原 Run 锁内重新检查终态、释放记录、租约与输入占用。证据不足时拒绝确认并保留原待处理记录。释放后确认及重复查回通过，独立异常继续按各自编号核对。

<a id="case-exp-0016"></a>

## CASE-EXP-0016 PG-08.3 · 代理回执缺少原调用或身份不一致时仍能参与撤销判定

[排查思路 · 撤销、干预、注入](#diag-6)　[TestProxyRemovalRequiresOrderedProof](../internal/runtime/latency_test.go) · [TestTerminalLoadCoverage](../internal/persistence/load_coverage_test.go)

- **背景与命令**　将创建请求改为另一操作，改动查询回执的绑定，或移除命中回执对应的停止调用。执行 `go test ./internal/runtime -run '^TestProxyRemovalRequiresOrderedProof$' -count=1 -v`。
- **结果与原因**　修复前 3 组异常均返回了创建证据编号。原判断主要比较内部请求编号和句柄，未逐条核实回执与先前登记的原调用。
- **修复与复验**　Runtime 核对操作、工具、绑定、调用身份和先后顺序，比较时间前统一使用 UTC。持久化复读同时核实创建与查无规则的工具归属。上述用例及隔离库 `go test ./internal/persistence -run '^(TestTerminalLoadCoverage|TestProxyRemovalRestart)$' -count=1 -v -timeout=45s` 通过，保留迟到回复、停止超时但规则已命中、双连接竞争及重启查回的原有语义。

<a id="case-exp-0017"></a>

## CASE-EXP-0017 PG-08 · 撤销确认提交后重启重复调用，规则再次出现后旧确认仍有效

[排查思路 · 撤销、干预、注入](#diag-6)　[TestInterventionRestartAtDispatchBoundary](../internal/runtime/load_intervention_test.go) · [TestProxyRemovalRestart](../internal/persistence/proxy_restart_test.go)

- **复现与结果**　执行 `go test ./internal/runtime -run '^TestInterventionRestartAtDispatchBoundary$/removed' -count=1 -v`。原确认已入账、步骤未完成时，预算内重启又尝试调用代理，预算过期后误转待核对。隔离 PostgreSQL 中执行 `go test ./internal/persistence -run '^TestProxyRemovalRestart$' -count=1 -v`，追加原规则仍存在的回执后得到 `later positive observation left old proof usable`。
- **原因**　恢复扫描没有带回原撤销确认时间，Runtime 对已解除的规则仍走清理分支。查回旧确认时未核对最近一次规则存在或命中的事件序号。
- **修复与复验**　重启复用已核实的原确认，只补记清理事实，带压恢复保持未证实。再次看到原规则时旧确认失效，须重新独立查询并提交新确认。上述定向测试、窗口冻结及共享查询的 HTTP 任务回归通过。独立进程只验证持久化查回，未重启整套服务。

<a id="case-exp-0018"></a>

## CASE-EXP-0018 PG-08 · 带压恢复窗口未核对原撤销确认

[排查思路 · 撤销、干预、注入](#diag-6)　[TestTerminalLoadCoverage](../internal/persistence/load_coverage_test.go) · [TestHTTPTaskEffectTime](../internal/persistence/task_receipt_test.go)

- **背景与命令**　在隔离 PostgreSQL 中保留负载样本和步骤声明，改变撤销事件、查询身份及窗口起点。执行 `go test ./internal/persistence -run '^TestTerminalLoadCoverage$/(removal|wrong_inspection|wrong_handle)' -count=1 -v`。
- **结果与原因**　修复前 8 组异常仍得到 `Status:verified` 和窗口比率。终态仅以启动序号划分样本，未复读原撤销决定。撤销重试只检查记录存在，重启和步骤收尾只核对了部分身份。
- **修复与复验**　统一核对原操作、绑定、规则、创建证据、后续独立查询及回执顺序。恢复窗口同时校验撤销提交后的事件序号和完整时间范围。运行 `go test ./internal/persistence -run '^(TestTerminalLoadCoverage|TestHTTPTaskEffectTime)$' -count=1 -v -timeout=45s` 通过。重复投递只保留一份确认，损坏的确认拒绝复用。单连接临时表不覆盖多连接锁竞争。

<a id="case-exp-0019"></a>

## CASE-EXP-0019 PG-09 · 重启恢复了状态矛盾的补证，旧异常也可能被改绑

[排查思路 · 重启、恢复、备份](#diag-14)　[TestHTTPTaskReviewRestartBinding](../internal/persistence/reconciliation_recovery_test.go) · [TestHTTPTaskCaseReviewIdentity](../internal/persistence/task_case_review_test.go)

- **背景与复现**　在隔离 PostgreSQL 中让同一核对编号的受理状态先关闭再待处理，另模拟状态缺失、非法终态、重复结束和异常编号显式为空值。为旧版异常 A 的补证增加指向异常 B 的请求键。运行 `go test ./internal/persistence -run '^(TestHTTPTaskReviewRestartBinding|TestHTTPTaskCaseReviewIdentity)$' -count=1 -v`。
- **结果与原因**　首轮扫描将 3 条状态异常记录与 1 条有效记录一起返回。旧记录缺少异常编号时，后来的请求键可以改变异常归属。另一次复现中，显式 JSON 空值被当成普通核对。旧查询按最后一条事件读取状态，统计异常编号时忽略了空值。
- **修复与复验**　查回、重启扫描及实际派发前共用历史校验。结束前的受理状态须一致，只允许一次合法结束。结束后的重复受理须沿用原结论和缺项。仅对未提供异常编号的历史记录按首次受理时间查找归属。复验中 12 组损坏记录均被隔离，正常待处理记录仅恢复一次，已关闭记录仍可查回。

<a id="case-exp-0020"></a>

## CASE-EXP-0020 PG-09 · 旧补证的截止时间损坏影响其他核对

[排查思路 · 停止、取消、超时](#diag-12)　[TestHTTPTaskReviewBudget](../internal/persistence/reconciliation_recovery_test.go) · [TestHTTPTaskCaseReviewIdentity](../internal/persistence/task_case_review_test.go)

- **背景与复现**　在一轮已过期、一轮仍有效时，损坏旧记录的截止时间。另在登记后、派发前损坏同一核对中一个请求键的截止时间。运行 `go test ./internal/persistence -run '^(TestHTTPTaskReviewBudget|TestHTTPTaskCaseReviewIdentity)$' -count=1 -v`。
- **结果与原因**　受理与派发检查均返回 PostgreSQL 错误 `22007`。原查询在选择核对轮次和验证预算时直接转换了历史时间文本。
- **修复与复验**　相同事实优先查原核对，其他在途轮次按首次受理事件序号排序，选定后核实原截止时间。派发检查先用 `pg_input_is_valid` 校验时间，再逐键比对。隔离 PostgreSQL 18 复验通过，损坏的旧轮次未阻断新证据合并，损坏的当前预算不能授权现场查询。

<a id="case-exp-0021"></a>

## CASE-EXP-0021 PG-09 · 原调用摘要缺失或回执正文发生变化时仍接受新补证键

[排查思路 · 补证、释放、回收](#diag-15)　[TestReviewChecksOriginalCallAndReceipt](../internal/persistence/reconciliation_recovery_test.go) · [TestHTTPTaskReviewBudget](../internal/persistence/reconciliation_recovery_test.go)

- **背景与复现**　在临时 PostgreSQL 18 中登记启动调用、失联回执和首次补证。分别移除原调用摘要、给已存回执增加未登记字段，再用新键引用该回执。执行 `go test ./internal/persistence -run '^TestReviewChecksOriginalCallAndReceipt$' -count=1 -v`。
- **结果与原因**　两个分支均返回 `damaged evidence accepted: <nil>`。原逻辑只重算已解码回执的摘要，解码会忽略未知字段，也未复核先前调用的摘要。
- **修复与复验**　新键受理前复用 `confirmReceiptIn` 核对完整 JSON、原调用及摘要。缺失或冲突按现有无效证据处理，存储故障独立返回。原键查回仍在此检查之前。上述两项、`TestHTTPTaskReviewBudget`、`TestHTTPTaskCaseReviewIdentity` 通过，临时库已清理。

<a id="case-exp-0022"></a>

## CASE-EXP-0022 PG-09 · 人工核对在查询期间到期却记录为普通缺证

[排查思路 · 补证、释放、回收](#diag-15)　[TestHTTPTaskManualReviewDeadline](../internal/runtime/manual_review_test.go) · [TestOrdinaryReviewCannotAdoptNewIncident](../internal/runtime/task_case_review_test.go)

- **背景与复现**　取消已受理，原任务释放未确认。用可控时钟令原任务查询耗尽核对预算。执行 `go test ./internal/runtime -run '^TestHTTPTaskManualReviewDeadline$' -count=1 -v`。
- **结果与原因**　查询中到期返回 `original_receipt_incomplete`，预期为 `review_deadline_elapsed`。原逻辑只在查询前检查是否到期。
- **修复与复验**　查询后复核原截止时间，独立存储复查仍可确认已提交的释放结果。运行中、重启时已到期、查询中到期及 `TestOrdinaryReviewCannotAdoptNewIncident` 均通过。未确认释放时不解除占用。

<a id="case-exp-0023"></a>

## CASE-EXP-0023 PG-08.5 · 数据一致掩盖回放差异

[排查思路 · 回放、录制、采样](#diag-4)　[TestSampleComparisonEvidence](../internal/evaluation/sample_chain_test.go)

- **复现**　在样本链的 Worker 测试中固定左右各 7 行且无差异，令 6 次 HTTP 响应匹配、1 次状态码变化。运行 `go test ./internal/evaluation -run '^TestSampleComparisonEvidence$/^(initial_http_mismatch|review_http_mismatch|http_mismatch_.*|short_comparison|export_count_drift|unknown_response|not_sent|no_responses)$' -count=1`。
- **结果与原因**　修复前首次新增的 12 个分支中 9 个失败。初评与重评均返回 `compared_datasets_match`。组合计划选择对账规则，该规则遗漏回放计数，也没有核对左右行数和各自来源的核实条数。
- **修复与复验**　回放状态码有差异且参与汇总的回执均能按原步骤核实时，效果判失败。另一路超时或导出过期时仍保留已证实的 HTTP 差异。回执归属不清时不据此判失败。对账行数分别核对造数和导出的实际条数，HTTP 请求数独立计算。使用存储及文件读取替身，22 个受影响的定向分支通过。未修改历史报告或执行状态。

<a id="case-exp-0024"></a>

## CASE-EXP-0024 PG-08.5 · 证据可读但与样本步骤不匹配

[排查思路 · 对账、造数、计数](#diag-10)　[TestSampleComparisonEvidence](../internal/evaluation/sample_chain_test.go)

- **背景与复现**　在 `Worker.Sweep` 使用隔离的存储替身，保留原对账计数，分别交换回放和对账证据的步骤、去掉导出证据、减少导出核实条数、将回放标为恢复后结果未确认。运行 `go test ./internal/evaluation -run '^TestSampleComparisonEvidence$' -count=1`。
- **结果与原因**　修复前四个分支都未按预期返回未证实。旧判定只检查已列出的文件可读且有对账计数，未逐项核对样本链的步骤、角色、执行结果和导出范围。这是异常快照复现，未观察到真实环境丢失或串用文件。
- **修复与复验**　有样本角色记录时，按步骤和证据编号一一核对，允许原计划已放行的部分造数，要求回放成功、导出齐备且对账成功。缺证时保留原统计，效果与证据均为 `unverified`。无角色的旧报告沿用原规则。定向测试 14 个分支通过，包含首次评测、重评、并列回放、超时、中断、相同总数下重复与缺失并存。

<a id="case-exp-0025"></a>

## CASE-EXP-0025 PG-08.5 · 对账步骤接受目录外输入

[排查思路 · 对账、造数、计数](#diag-10)　[TestSampleChainReplayDeclaration](../internal/bootstrap/extension_test.go)

- **背景与复现**　在已绑定左右数据集的对账步骤加一个目录未声明的 `extra`，运行 `go test ./internal/bootstrap -run '^TestSampleChainReplayDeclaration$//^diagnostics$/^contract'`。同时检查回放缺少样本、输入同时指定文件和输出等情况。
- **结果与原因**　对账出现 `invalid sample plan was frozen` 和 `invalid sample plan passed admission`。原校验只检查具名输出是否存在，各工具分别读取自己需要的输入，未统一检查消费方目录。回放漏绑时错误还可能落到 provider 或 binding。
- **修复与复验**　Planner 在选择工具前、收单在复查原绑定时按声明校验输入。缺少必填项、额外输入、来源不唯一、类型或版本不符均返回原步骤与输入字段。原声明和兼容声明定向通过，另用 `changed_input_version` 验证冻结后目录输入版本变化会阻止收单。

<a id="case-exp-0026"></a>

## CASE-EXP-0026 PG-08.5 · 冻结计划复查漏验消费条件

[排查思路 · 模板、场景、参数](#diag-18)　[TestSampleChainReplayDeclaration](../internal/bootstrap/extension_test.go) · [TestReplaySampleSourceDependsOnComposition](../internal/bootstrap/comparison_batch_test.go)

- **背景与复现**　用已通过预检的组合构造异常快照，分别改成成功依赖、重复必需键、给固定录制文件添加行数条件。运行 `go test ./internal/bootstrap -run '^TestSampleChainReplayDeclaration$//^diagnostics$/^coverage'`。
- **结果与原因**　两个回放声明各有三例报 `invalid sample plan passed admission`。Planner 检查了条件，但收单复查未复用该规则。另有独立录制输出可配置行数条件，实际没有行数证据。
- **修复与复验**　预检与收单共用条件及终结依赖检查，组合校验只允许对数据集输出设置门槛。上述六例通过，另用 `TestReplaySampleSourceDependsOnComposition`、`TestComparisonBatchConsumesBothOutputs`、`TestScriptDatasetFreezeAndAdmission` 核对录制、双来源和脚本输入。异常快照来自测试构造，未在真实环境提交。

<a id="case-exp-0027"></a>

## CASE-EXP-0027 PG-08.5 · 原文件补回后，恢复入口仍拒绝复读

[排查思路 · 重启、恢复、备份](#diag-14)　[TestDatasetSummaryProcessRestart](../internal/runtime/dataset_restart_process_test.go) · [TestDataRestartPreservesPublicationIdentity](../internal/persistence/data_publication_test.go)

- **背景与复现**　在隔离 PostgreSQL 运行 `go test ./internal/runtime -run '^TestDatasetSummaryProcessRestart$'`。独立进程确认压测汇总后退出。移走文件、放回损坏内容，再还原原始字节。
- **结果与原因**　首次读取记录了 `missing`。第二次应识别 `corrupt`，却返回 `conflicting execution receipt`。原操作查回沿用了终态提交的可用性限制，导致 `OpenPublished` 无法重验正文。造数和对账产物的恢复查询也有此限制。
- **修复与复验**　原操作可按固定身份重新核对缺失或损坏的正文。复读通过才恢复可用状态，普通消费和终态提交仍要求可用。跨进程用例与 `TestDataRestartPreservesPublicationIdentity`、`TestLoadSummaryRecoveryIdentity` 均通过。

<a id="case-exp-0028"></a>

## CASE-EXP-0028 PG-08.5 · 对账输出核验后取消仍释放原资源

[排查思路 · 对账、造数、计数](#diag-10)　[TestComparisonRestartCleansAfterCommit](../internal/runtime/data_comparison_test.go)

- **背景与复现**　运行 `go test ./internal/runtime -run '^TestComparisonRestartCleansAfterCommit$'`，在原对账输出解析完成时取消恢复。
- **结果与原因**　修复前返回 `release=true cleanup=false err=<nil>`。恢复逻辑关闭读句柄后直接释放，未检查刚收到的取消信号。
- **修复与复验**　释放前同时检查核验错误、关闭错误与上下文状态。取消后保留原资源，再次核对并完成提交后才清理。定向用例通过。

<a id="case-exp-0029"></a>

## CASE-EXP-0029 PG-08.5 · 多消费者准备文件及压测汇总查回

[排查思路 · 负载、压测、窗口](#diag-7)　[TestDatasetInputUsesCommittedProducer](../internal/persistence/dataset_input_test.go) · [TestDatasetConsumerIsolation](../internal/persistence/dataset_input_test.go)

- **现象**　共享同一文件时，传错输入槽或串用启动意图，读取仍返回版本 7。即使尝试过期、Run 已请求停止或转入待核对，查询仍可解析引用。压测汇总凭据已确认版本 7，替换索引后恢复查询却能返回版本 8。
- **复现**　在隔离 PostgreSQL 运行 `go test ./internal/persistence -run '^(TestDatasetInputUsesCommittedProducer|TestDatasetConsumerIsolation|TestLoadSummaryRecoveryIdentity)$'`。修复前两个新增用例分别复现五种文件准备误判和三种汇总查回误判。测试只验证持久化入口，没有启动真实压测。
- **原因**　准备文件时只核对使用记录和上游版本，没有复查当前消费者的启动状态及意图身份。恢复查回只判断是否写过确认事件，具体内容留到后续步骤核对。
- **处理**　准备时核对消费者、原操作、时限和运行状态。已确认的汇总在查回时复用终态提交的凭据校验，原事务内保留二次核对。三项定向测试通过。

<a id="case-exp-0030"></a>

## CASE-EXP-0030 PG-08.5 · 重启后造数清单仍在，文件索引缺失

[排查思路 · 对账、造数、计数](#diag-10)　[TestDataRestartPreservesPublicationIdentity](../internal/persistence/data_publication_test.go) · [TestComparisonRestartChecksResolvedSlots](../internal/persistence/data_publication_test.go)

- **现象**　隔离库模拟重新连接后，改变原启动参数或文件所属步骤仍能取回数据集。删除文件索引但保留发布清单，恢复路径还允许重新采集。
- **复现**　运行 `go test ./internal/persistence -run '^(TestDataRestartPreservesPublicationIdentity|TestComparisonRestartChecksResolvedSlots)$'`，使用隔离 PostgreSQL。修复前原文件核对及孤立清单断言失败。
- **原因**　已发布文件与首次补采的查询核对项不同。索引查不到时，补采路径未再确认是否有发布记录。
- **修复与验证**　两条路径共用原操作、冻结意图和绑定校验。对账输入按左右槽位核实引用。清单与索引不一致时保留待核对，首次正常退出且未发布时仍允许补采。上述两项定向测试通过。

<a id="case-exp-0031"></a>

## CASE-EXP-0031 PG-08.5 · 带范围回放的输入错误与未放行原因

[排查思路 · 回放、录制、采样](#diag-4)　[TestReplaySampleSourceDependsOnComposition](../internal/bootstrap/comparison_batch_test.go) · [TestBlockedDatasetExplainsOnlyVerifiedGaps](../internal/runtime/traffic_inputs_test.go)

- **现象**　将回放样本改成本轮录制输出，预检可能先报录制步骤不支持。最低 8 条只核实 7 条与必需键缺失时，报告都只能显示前置条件不满足。
- **原因与修复**　组合校验先定位消费者的 `inputs.sample`。Runtime 在核对消费者门槛时保留缺口计数，报告从原终态事件读取直接阻断原因，避免从总失败码或后来文件推断。
- **复验**　定向执行 `go test` 的 `TestReplaySampleSourceDependsOnComposition`、`TestBlockedDatasetExplainsOnlyVerifiedGaps`、`TestSampleReportUsesOriginalBlocker`、`TestSampleReportRetainsStepFacts` 与 `TestPublicEventShowsDatasetShortfall` 均通过。报告投影使用隔离 PostgreSQL，未向真实目标发请求。

<a id="case-exp-0032"></a>

## CASE-EXP-0032 PG-08.5 · 步骤已放行但工具没有读取本轮数据

[排查思路 · 模板、场景、参数](#diag-18)　[TestProjectScriptDataset](../internal/provider/script_dataset_test.go) · [TestK6DatasetArguments](../internal/provider/script_dataset_test.go)

- **原因**　原有回放范围只决定能否启动。Python 生成器此前只接收四个参数，k6 只读取登记样本。评测还假设只有一个生成步骤，且未区分造数文件和压测汇总。
- **修复**　按[步骤间数据传递](planning/proving-ground-v3-implementation.md#step-dataset-handoff)单独绑定可选数据集，冻结来源，准备文件时核对本次操作的使用记录。空版本、错源和已释放引用均拒绝。对多步造数逐项检查，压测另验汇总。
- **复验**　`TestProjectScriptDataset` 使用 `PG_V3_TEST_PYTHON` 指定本地 Python，`TestK6DatasetArguments` 使用 Node 替代 k6 内置模块。两项均验证未绑定与绑定两种调用。隔离 PostgreSQL 的 `TestDatasetInputUsesCommittedProducer`、`TestDatasetLoadRestart` 恢复夹具和 `TestDatasetChainEvaluation` 均通过。未向真实目标发压。

<a id="case-exp-0033"></a>

## CASE-EXP-0033 PG-08.5 · 组合全部漏绑范围时仍能冻结

[排查思路 · 模板、场景、参数](#diag-18)　[TestSampleChainReplayDeclaration](../internal/bootstrap/extension_test.go) · [TestComparisonBatchConsumesBothOutputs](../internal/bootstrap/comparison_batch_test.go)

- **背景与复现**　在含造数、回放、只读导出和对账的场景中，去掉回放的 `scope`，或改成导出只等待回放终结、对账允许部分导出。运行 `go test ./internal/bootstrap -count=1 -run '^TestSampleChainReplayDeclaration$/^traffic.*/^diagnostics$' -v`。
- **结果与原因**　首个反例返回 `invalid sample plan was frozen`，其余两个反例都指向 `play.inputs.scope`。旧预检只在已填写范围时校验组合，只记住最后一个带范围的回放。收单又把关系错误压缩成布尔值。
- **修复与复验**　根据实际步骤组合识别需要校验的样本链，预检与收单共用关系检查，保留步骤、字段和收单错误类别。`go test ./internal/bootstrap -count=1 -run '^(TestSampleChain.*|TestComparisonBatchConsumesBothOutputs)$'` 所列用例在定向回归中通过，含兼容声明、串并行、独立回放和重启查回。

<a id="case-exp-0034"></a>

## CASE-EXP-0034 阶段 07、08 · 能力可用性、事件字段和独立监控

[排查思路 · 模板、场景、参数](#diag-18)　[TestCatalogContract](../cmd/platform/catalog_contract_test.go) · [TestK6IndependentCollection](../cmd/platform/k6_linux_test.go)

- **背景和原因**　状态仅看登记，已登记的延迟注入会在正式提交时才被拒绝。OpenAPI 缺 11 个事件字段。独立采集未覆盖重启缺口及干预就绪前的核对。
- **处理**　补齐目录仅预览原因、事件字段及缺测窗口。先恢复原任务，再补中断回执。隔离干预先核实独立读数才允许推进。旧基线没有新增窗口类型，跨版本测试改为从响应字段反射取型。
- **执行和结果**　go test ./cmd/platform ./internal/transport -run "TestCatalogContract|TestOpenAPI" 通过。Linux 隔离 PostgreSQL 运行 TestK6IndependentCollection 和 TestK6Intervention 的三个 paired_counter 分支，六项通过。首次错归属测试误改了 HTTP 模拟服务捕获的模式导致提前退出，改用独立的检查模式后，已确认实际读取并拒绝异任务样本。Playwright experiment/ 两次各有一个不同页面定位超时，两个用例各复跑三次均通过，首次超时原因未确认。

<a id="case-exp-0035"></a>

## CASE-EXP-0035 阶段 08 · 独立采集与旧基线复验

[排查思路 · 报告、证据、复盘](#diag-16)　[TestK6IndependentCollection](../cmd/platform/k6_linux_test.go)

- **背景**　压测端发起次数不能证明项目收到几次请求。原监控缺少独立数据源的窗口归属和缺测回执。
- **处理**　按原 Attempt 和窗口单独登记只读操作。隔离 Linux、PostgreSQL、k6 运行 TestK6IndependentCollection，正常组实收 48 次，计数源刻意返回 0。错误身份和超时均在首窗记录缺测并停压。计数源是替身，未验证商城实收。
- **检查**　首次执行 uv run --no-project python scripts/check/project.py go 时，旧基线复制新包测试后出现 undefined: contract.CollectCall。将依赖新增合同的断言迁入 tests/integration，保留旧窗口测试调用方式。PG_ARCH_BASE=8c6293d、PG_ARCH_HEAD=WORKTREE 复跑两侧各 21 项合同一致，当前架构违规为零。旧版本没有架构检查器，不能断言旧规则回放通过。
- **前端**　独立计数拆分为 IndependentCounters.vue 后，类型检查、相关文件 ESLint 和构建通过。Playwright 初跑另外三页定位超时，未确认原因，双 worker 全量复跑 127 项通过、6 项跳过。另以真实 Run 复验 load-real-console.spec.mjs 通过。

<a id="case-exp-0036"></a>

## CASE-EXP-0036 阶段 08 · 已有窗口但无法核对止损依据

[排查思路 · 负载、压测、窗口](#diag-7)　[TestK6Admission](../cmd/platform/k6_linux_test.go)

- **背景与结果**　核对 Run 快照和 MonitorInsights 时，发现已能查看实测窗口，检测任务仍缺原阈值、缺测容忍和止损原因。原查询仅选取了步骤状态及执行位置。
- **修复**　持久化查询按原计划步骤投影四个控制字段，检测页按步骤错误码显示原因。历史判据不完整时保持缺失。时间筛选不推导新的止损结论。
- **复验**　Linux 执行 TestK6Admission 的正常、选版、错误率和取消分支均通过。Playwright 运行 experiment/ 通过 127 项，跳过 6 项。用原 Run 另跑 load-real-console.spec.mjs 通过，已验证下载摘要。

<a id="case-exp-0037"></a>

## CASE-EXP-0037 阶段 07 · 请求样例未覆盖完整写入合同

[排查思路 · 接口、合同、OpenAPI](#diag-20)

- **背景与结果**　复查 contracts/openapi.yaml，原快照只包含步骤导入样例，规范检查未发现其余请求缺少示例。
- **修复与验证**　补齐 10 类 JSON 写入样例和文件上传说明。执行 `go test ./tests/integration ./internal/transport -run TestOpenAPI -v` 通过，写入样例按字段严格解码。OpenAPI 规范校验通过。

<a id="case-exp-0038"></a>

## CASE-EXP-0038 阶段 07 · 接口测试与历史基线不兼容

[排查思路 · 报告、证据、复盘](#diag-16)　[TestOpenAPISnapshot](../internal/transport/openapi_test.go) · [TestOpenAPIImportStepsExample](../tests/integration/openapi_test.go)

- **背景和复现**　新增 OpenAPI 校验后，执行 `uv run --no-project python scripts/check/project.py go`（PG_ARCH_BASE=8c6293d，PG_ARCH_HEAD=WORKTREE），旧基线报 undefined: scenario.StepImport，三个 transport 历史用例未执行。
- **原因与处理**　故障对比会将 transport 测试放回旧基线编译，旧版没有模板导入类型。将新类型对应的示例解码放到 tests/integration，保留 transport 的路由和公共字段核对。未修改基线或减少原故障用例。
- **复验**　TestOpenAPISnapshot 核对 43 个操作，TestOpenAPIImportStepsExample 通过。重跑工程入口时当前工作树与基线各执行 21 个故障用例，旧检查器仍不可回放。

<a id="case-exp-0039"></a>

## CASE-EXP-0039 阶段 06 · 项目文件引用和上传重试

[排查思路 · 上传、产物、文件](#diag-17)　[TestLinuxGeneratorPartialScope](../cmd/platform/data_generator_integration_linux_test.go) · [TestHTTPLoadPreview](../cmd/platform/load_integration_linux_test.go)

- 场景原先只能使用部署脚本，上传的脚本和模板没有输入槽，且复用文件沿用临时样本期限。为造数和 HTTP 压测增加可选版本引用，预检核对目标登记摘要与有效参数，执行核对 Attempt。新上传的两种项目文件登记时保留，迁移 007 在隔离 PostgreSQL 18 验证五条旧记录，仅保留未过期且可用的脚本与模板，普通样本、超期和清理中记录均未改变。
- 运行 Console 的 Playwright experiment/ 套件发现录制样本重试后无法选中。显式传入 capture 后，原来用格式是否为空判断脱敏的逻辑错误要求上传前后字节数一致。改为按 http-capture 类型识别。重跑 126 通过、6 跳过，vue-tsc 和改动文件 ESLint 通过。
- 执行 `uv run --no-project python scripts/check/project.py go`（PG_ARCH_BASE=8c6293d，PG_ARCH_HEAD=WORKTREE）通过，当前架构违规 0，基线无旧检查器。Linux 隔离库运行 TestLinuxGeneratorPartialScope/project_files 与 TestHTTPLoadPreview/project_files 通过，前者实际执行 Python，后者只预检。后续 TestK6Admission/project_files 使用 k6 v1.0.0 回环实跑通过。

<a id="case-exp-0040"></a>

## CASE-EXP-0040 阶段 01 至 05 复查 · 基线、恢复身份与回执一致性

[排查思路 · 重启、恢复、备份](#diag-14)　[TestRecoveryValidatesEveryBindingBeforeReleasingFirstStep](../internal/runtime/step_policy_test.go) · [TestWorkloadEngines](../cmd/platform/workload_linux_test.go)

- **架构门禁**　检查 `scripts/check/architecture.py` 发现无 Runtime 的基线会返回成功。改为故障对比未验证并返回失败。`uv run --no-project python scripts/check/project.py go`（PG_ARCH_BASE=8c6293d，PG_ARCH_HEAD=WORKTREE）通过，门禁单测 5 项，两侧各 21 个故障用例。旧检查器不存在，旧规则回放未验证。
- **恢复前校验**　原校验只核对步骤键与绑定，未拒绝跨步骤重复的 Attempt 和操作身份。`TestRecoveryValidatesEveryBindingBeforeReleasingFirstStep` 增加空 Attempt 与两类重复身份反例，验证不提前释放或写完成状态。Go 全套测试通过。
- **场景回执**　原页面对普通步骤跳过冻结连线核对，导入与保存未对参数、显式 Provider 做等值检查。离线导入还会落入普通保存处理。修改后使用 `playwright test experiment/` 复验，125 项通过，6 项真实服务用例未运行。原型经 `node scripts/build-lab-ui.mjs` 重建，离线模板追加、保存、冻结、回读专项通过。
- **异步回收**　原循环每次检查均发送 DELETE。现将已受理状态按原任务 ID 保存在工作区，当前进程及重启后只查询直至确认释放。`TestWorkloadEngines` 在 Linux 委派 cgroup 和引擎接口替身下 4 项通过，等待期间模拟重启，断言删除次数为 1。真实集群和响应丢失且无受理记录的情况不能据此宣称只发一次。

<a id="case-exp-0041"></a>

## CASE-EXP-0041 切换容器引擎后，原进程句柄不足以证明任务退出

[排查思路 · 补证、释放、回收](#diag-15)　[TestTemplateExpansionAndFreeze](../cmd/platform/template_integration_test.go) · [TestIndependentTemplateInstances](../internal/scenario/import_test.go)

**背景与原因**　阶段 05 核对 k6 的执行与回收路径。原执行器只校验本机进程和 cgroup，外部引擎创建的工作负载有自己的身份与生命周期。若等进程结束才取日志，Runtime 还会错过运行中的指标窗口。

**修正与复验**　冻结环境摘要，持久保存容器 ID 或 Job UID，运行中跟随日志。清理前按原身份核实，未确认释放时拒绝回收。设置隔离库和委派 cgroup 后运行 `go test -count=1 ./cmd/platform -run '^Test(K6WorkloadDrift|WorkloadEngines)独立实例和可追溯映射

**阶段 04 复查**　原校验只按步骤键查旧节点，改键后会被视作新增。现在同时按实例与原节点反查，禁止改键绕过。原冻结回执缺少模板来源与连接，现已同步返回。隔离库执行 `TestTemplateExpansionAndFreeze` 通过，浏览器对错误连线回执拒绝确认。

**背景与复现**　检查场景服务、正式路由及 Console 历史对照区，原实现只有整份复制，无法在现有草稿中追加同一组步骤两次。直接重用原键会触发重复步骤错误，只改键又会保留原数据与控制连接。

**处理与验证**　导入时一次性分配整组新键并同时改写依赖、输入和正常停止引用。保存前检查来源与实例内的重复节点。执行 `go test ./internal/scenario ./internal/runtime -run 'TestIndependentTemplateInstances|TestOutputFanoutIsRunScoped' -count=1` 通过。隔离 Linux 下 `TestLinuxGeneratorPartialScope/both_generated_imported` 核实了两侧消费各自的真实生产记录。

<a id="case-exp-0042"></a>

## CASE-EXP-0042 未登记的能力版本进入预检，恢复前缺少整批绑定检查

[排查思路 · 重启、恢复、备份](#diag-14)　[TestFrozenPolicyAdmissionAndRecovery](../internal/runtime/step_policy_test.go) · [TestRecoveryValidatesEveryBindingBeforeReleasingFirstStep](../internal/runtime/step_policy_test.go)

**复现与结果**　在基线 8c6293d 的临时副本中使用本轮 Runtime 测试，运行 `go test ./internal/runtime -run 'TestFrozenPolicyAdmissionAndRecovery|TestRecoveryValidatesEveryBindingBeforeReleasingFirstStep' -count=1|。未知版本用例报 invalid plan reached preflight，恢复绑定反例也未通过。

**原因与修复**　收单、结果收集和重启恢复各自选择处理路径，部分分支只匹配 ID。现在按冻结版本选择同一套策略，先检查整批步骤与原操作绑定，再进入恢复。当前工作树上述两组测试通过，保留已受理请求按原键查回的顺序。

<a id="case-exp-0043"></a>

## CASE-EXP-0043 读取入口经辅助函数触发现场操作未被拦截

**排查思路**　从读取路由沿辅助函数逐层展开到最终调用。直接调用能被门禁拦下而包一层后放行，说明缺的是调用图遍历，不能靠增加入口黑名单解决。　[TestReadCannotReachExecution](../tests/architecture/paths_test.go)

**复现**　运行 `go test ./tests/architecture -run TestReadCannotReachExecution -count=1`。修复前，GET 处理器通过辅助函数触发核对、启动或取消时，三个反例均未被识别。

**原因与处理**　只看直接引用无法区分同包的读取与控制入口。现在按 HTTP 方法定位处理器，沿解析后的符号追踪辅助调用。隔离副本注入 GET → hidden → Reconcile 后，检查器输出 EXP-02、入口位置及调用路径，退出码为 1。

<a id="case-exp-0044"></a>

## CASE-EXP-0044 两个生成器分别供给对账左右输入时提交被拒绝

[排查思路 · 对账、造数、计数](#diag-10)　[TestLinuxGeneratorPartialScope](../cmd/platform/data_generator_integration_linux_test.go)

**背景和复现**　在配置隔离库与项目生成器的 Linux 环境执行 `go test ./cmd/platform -run '^TestLinuxGeneratorPartialScope$/both_generated' -count=1 -v`。

**原始结果**　场景保存和冻结成功，提交返回 422 execution_binding_not_supported，预期 202。

**原因与处理**　正式收单按总步骤数和生成器个数限制组合，未核对两侧输入各自的生产者。改为按具名输入检查来源，仍限制每份报告一个对账结果。双来源正例与右侧覆盖不足反例均在隔离库通过，原中断恢复组通过。

<a id="case-exp-0045"></a>

## CASE-EXP-0045 资产管理中的脚本和参数模板刷新后丢失

[排查思路 · 模板、场景、参数](#diag-18)

**背景与复现**　在资产管理打开项目，切换到脚本或参数模板，添加文件后刷新。

**修复前结果**　文件只保存在页面内存中，服务没有对应的上传和版本读取接口。

**处理**　区分本地暂存和项目上传。项目上传复用本地产物卷与版本索引，代理限制路径和大小，读取时核对项目、类型、文件版本和可用性。上传不触发执行。

**验证**　隔离环境中执行 Console 的 `comparison-real-console.spec.mjs`，脚本和模板均追加到第二版，刷新后可下载第一版原文，跨项目、跨类型请求均返回 404。

<a id="case-exp-0046"></a>

## CASE-EXP-0046 等待超时后重启覆盖了原步骤失败原因

[排查思路 · 停止、取消、超时](#diag-12)

**背景**　练兵场因等待 Harness 超时发起停止，清理确认前重启控制服务。

**复现命令**　在 Linux 配置隔离 PostgreSQL 测试库后运行 `go test -count=1 -v ./cmd/platform -run '^TestHarnessTimeoutRetainsIsolation$/restart'`。

**修复前结果**　重启恢复得到 harness_cancelled，预期 harness_wait_deadline_exceeded。

**原因**　原等待失败原因只在运行内存中保存，恢复时用远端任务状态重新生成本地结论。

**处理与复验**　原停止调用事件增加可选 wait_failure 字段。恢复与正常执行共用同一结论处理函数，独立保存远端状态。live、restart、late_success 三项及独立控制进程中断复验通过。没有原始记录的历史任务无法补推原因。

<a id="case-exp-0047"></a>

## CASE-EXP-0047 Harness 退出标记类型异常导致提前回收

[排查思路 · 补证、释放、回收](#diag-15)　[TestHarnessExitEvidenceRequiresBooleanWhenPresent](../internal/provider/harness_test.go)

**背景**　远端任务已经返回 cancelled，但子进程退出证据不可信。过早释放隔离可能让新演练和原任务并行。

**复现命令**　`go test ./internal/provider -run TestHarnessExitEvidenceRequiresBooleanWhenPresent`

**修复前结果**　字符串 `"false"`、数字 `1` 和显式 `null` 均出现 `Reclaimed:true`、`CleanupPending:false`。

**原因**　Provider 忽略布尔解码错误，无法区分旧版未提供退出字段和已提供但无效的退出证据。

**处理与复验**　单独计算清理是否待核对，不把异常值写成有效布尔事实。原任务仍由 Runtime 只读查询。上述单测及 Linux 隔离 PostgreSQL 测试 `TestHarnessTimeoutRetainsIsolation` 通过，核对期间不发布报告，确认后保留原步骤超时原因。

<a id="case-exp-0048"></a>

## CASE-EXP-0048 暂停受理被识别为占槽冲突

[排查思路 · 收单、准入、暂停](#diag-21)　[TestIntakeResponses](../cmd/platform/retry_review_test.go)

对照施工手册和提交处理器，恢复中和暂停受理误返回 409，Console 可能丢失原请求键。修复为 503，正常占槽仍返回 409。go test ./cmd/platform 中 TestIntakeResponses 覆盖三个分支并通过。

<a id="case-exp-0049"></a>

## CASE-EXP-0049 Agent 配对按步骤取结果时混入旧执行尝试

[排查思路 · 评分、配对、轨迹](#diag-9)　[TestEvaluationBindsAssertionAndComparisonToFrozenAttempt](../internal/evaluation/worker_test.go)

**背景**　报告已经保存冻结 Attempt。同一步骤混入旧 Attempt 的观测时，断言和配对可能取到最后出现的一条任务。

**复验命令**　`go test ./internal/evaluation -run TestEvaluationBindsAssertionAndComparisonToFrozenAttempt -count=1 -v`。

**原行为**　评分和用量按步骤键关联，旧 Attempt 如果排在后面会覆盖原任务。

**处理**　按步骤和 Attempt 核对，重复或错配的观测不参与计分和用量统计。旧数据缺 Attempt 字段且只有一条观测时仍可读取。重评从晚到回执取证时继续使用原 Attempt。

<a id="case-exp-0050"></a>

## CASE-EXP-0050 PG-04.2 Harness 提交在复用连接断开时重复发送

[排查思路 · 同键、幂等、重复发送](#diag-2)　[TestHarnessLostResponseDoesNotReplay](../internal/executor/harness_http_test.go)

**背景**　服务端完整接收启动请求后断开连接，Runtime 只授权了一次发送。

**复现命令**　`go test -count=1 ./internal/executor -run TestHarnessLostResponseDoesNotReplay`。测试先用成功请求建立可复用连接，随后由本机 HTTP 替身读完请求再断开，按操作统计收包。

**原行为**　`delivery=unknown`，服务端记录 `received=2`。同键出现两次不代表上游创建了两个任务。

**原因**　SDK 的 MaxAttempts 只限制应用层尝试。Go HTTP Transport 对复用连接上的部分读错误可能透明重发带 Idempotency-Key 且正文可重读的请求。

**处理与复验**　Executor 的提交和取消使用独立的 HTTP/1.1 短连接，保留原幂等键并将提交结果未知交给 Runtime。查询仍使用 SDK 默认连接池。`go test -count=20 ./internal/executor -run TestHarnessLostResponseDoesNotReplay` 通过，提交与取消在响应丢失时各收包一次。Linux 隔离 PostgreSQL 的 TestHarnessTimeoutRetainsIsolation 三个分支均通过。部署代理是否重放仍须现场验证。

<a id="case-exp-0051"></a>

## CASE-EXP-0051 PG-05 F07 已知 Harness 任务在人工核对时没有重新查询

[排查思路 · 补证、释放、回收](#diag-15)

**背景**　启动回执已确认，首次查原任务失败。Run 进入 needs_review，重启后提交已有回执引用，接口受理但未查询原任务。

**复现命令**　在 Linux 配置隔离 PostgreSQL 测试库 PG_V3_TEST_DATABASE_URL，运行 `go test -count=1 -v ./cmd/platform -run '^TestHarnessManualReviewAfterRestart$'`。

**原行为**　首次查询和人工核对合计只收到一次 GET。核对返回 original_release_unconfirmed，执行槽持续占用。

**原因**　人工核对要求 needs_review，却调用了仅允许 accepted 和 running 的自动恢复判断。

**处理与复验**　人工核对限定本次原操作和已记录的 Harness 句柄，由 Dispatcher 沿原绑定查询。其他未确认任务继续阻止终态释放。重启后第一次补证查询得到 running，新提交返回 503。以新回执再次核对得到 succeeded 后，新提交返回 202。同键查回复用原核对结果。测试使用本机 HTTP 替身，核对期间没有额外启动或停止。自动恢复的状态范围保持不变。

<a id="case-exp-0052"></a>

## CASE-EXP-0052 PG-05.3 F02 受理提交结果未知后临时执行槽无法归还

[排查思路 · 并发、名额、排队](#diag-13)　[TestIntakeResponses](../cmd/platform/retry_review_test.go) · [TestAdmissionResolution](../internal/runtime/admission_resolution_test.go)

**背景**　PostgreSQL 提交结果不明且立即查回失败时，客户端可能已断开。原进程继续持有候选槽，却没有后台接手路径。

**复现命令**　`go test -count=1 ./cmd/platform -run '^TestIntakeResponses$'`。另用 `go test -count=5 ./internal/runtime -run '^TestAdmissionResolution$'` 检查并发取消、截止、归还和退出。

**原行为**　提交未知同时携带 sql.ErrNoRows 时返回 404 plan_not_found。原候选没有后台执行者，同键查回也不能推进已提交的 Run。

**原因**　提交失败和随后的查询错误合并后，HTTP 先匹配了查询缺行。Runtime 保留了槽，但没有保留可核对的事务身份。

**处理与复验**　先返回 503 persistence_unavailable，保留原请求键。原进程按 PostgreSQL 事务 ID 查询提交状态，核对原请求、Run 和计划身份。明确回滚才按原槽令牌释放。已提交的原批次沿用原截止，补查期间的取消使旧查询结果失效。单次查询上限 3 秒，退避从 100 毫秒增加至 5 秒，无法判定时保持关闭并随服务退出停止补查。需要连接原可写数据库，恢复副本不能沿用原进程内的候选身份。

在 Linux 隔离 PostgreSQL 上执行 `go test -count=1 ./cmd/platform -run '^(TestReplaySampleAdmission|TestCommittedAdmissionAfterLostReply)$'`。实际事务的进行中、已回滚、已提交三种状态均符合预期。测试在真实提交后由存储替身隐藏回执，原请求只产生一条受理事件和一次 Harness 替身启动。没有实际切断 PostgreSQL 网络连接。

<a id="case-exp-0053"></a>

## CASE-EXP-0053 PG-05.4 步骤等候期间预算被重新起算

[排查思路 · 费用、成本、计量](#diag-8)　[TestStepWindow](../internal/runtime/step_window_test.go) · [TestCommittedAdmissionAfterLostReply](../cmd/platform/admission_resolution_linux_test.go)

**背景**　同批普通步骤可能同时满足依赖，但前一个工具会占用执行时间。首次调度资格写入的确认也可能晚于步骤截止。

**核对命令与结果**　`rg -n 'schedulable_at|step_deadline_at' migrations internal` 原先只找到 002 表定义。Runtime 到执行单步时才用当前时刻计算预算，时间线无法查回资格时刻。把过期步骤标记为跳过后，原汇总条件还会漏掉该失败。

**原因**　调度资格和启动时刻混用，汇总没有区分启动前超时和依赖跳过。

**处理与复验**　普通独立步骤在同轮判定时起算，模型步骤还需先通过预算预留。每步的首次时间、截止和事件同事务保存，确认前不下发。同一写入结果不明时按原时间核对一次，仍不明则隔离。启动前超时没有 Attempt，整轮记录失败。

`go test -count=5 ./internal/runtime -run '^TestStepWindow$'` 通过。Linux 隔离 PostgreSQL 18 下运行 `go test -count=1 ./cmd/platform -run '^TestCommittedAdmissionAfterLostReply$'`，confirmed 与 expired 均通过。存储替身隐藏真实提交回执，及时确认只启动一次，超过两秒步骤截止才确认时启动零次。没有模拟数据库物理断网或强制并行运行。

<a id="case-exp-0054"></a>

## CASE-EXP-0054 PG-05.4 预检没有核算同时占用的执行名额，远端提交与控制缺少并发限制

[排查思路 · 并发、名额、排队](#diag-13)

**背景**　持续依赖可能要求多步同时运行。远端任务仍运行时，发起请求的本地名额可以归还，停止请求还需要独立的名额。

**核对命令与结果**　`rg -n 'NewStartPool|NewLocalProcesses' cmd/platform` 显示本机各项上限均写死为 1。`rg -n 'Submit|Get|Cancel' internal/executor/harness_http.go` 显示远端请求直接调用 SDK。原预检只判断工具是否提供就绪证据。

**原因**　部署声明没有向预检和执行装配提供一致的池容量。单个 Run 的占用限制也没有约束每类 HTTP 请求的并发量。

**处理与复验**　按阶段先后关系核算每个启动点必须同时占用的名额，按实际池区分持续进程和短调用。部署配置分别控制本机和 Harness 的启动、查询、停止名额。执行 `go test -count=3 ./internal/planner ./internal/executor -run 'Test(Start|Harness)Capacity'` 及 `go test -count=1 ./internal/bootstrap` 通过。HTTP 替身阻塞提交和查询时，取消可达，排队超时无新增请求。预检容量充足时仍拒绝无就绪证据的持续依赖。未验证真实工具组合的原子预留与撤回。

<a id="case-exp-0055"></a>

## CASE-EXP-0055 PG-05.4 跨池组合不能逐个占用名额

[排查思路 · 并发、名额、排队](#diag-13)

**背景**　持续运行的前驱先占满本机名额，后继再等待另一个池时，组合可能无法在截止前同时启动。撤回还可能早于首个调用的回执。

**核对及原结果**　`rg -n 'NewStartPool|acquire' cmd/platform/recording_linux.go internal/executor` 原装配分别创建本机与 Harness 池，只能按次申请，没有同一阶段的容量判定与撤回入口。

**原因**　单个调用的许可和多个步骤共用的容量约束具有不同的有效期。回执晚到时，只靠已返回的引用无法撤回。

**修复与复验**　Executor 统一判定各池需求。执行意图保存阶段、首步和成员绑定，进程内引用仅随调用与回执传递。关闭原调用放行后按其身份沿 Dispatcher、原 Provider 撤回未兑现部分。已兑现部分等待实际调用回收。执行 `go test -count=5 ./internal/executor ./internal/runtime -run TestReservation` 和 `uv run --no-project python scripts/check/project.py go` 通过。覆盖跨池容量不足、准备失败、晚回执、重复兑现、旧引用和撤回竞争。跨模块测试使用替身 Provider 与真实 Dispatcher、名额池。现有生产 Runtime 仍按串行步骤推进，尚未从真实持续依赖生成阶段或验证商城带压组合。

<a id="case-exp-0056"></a>

## CASE-EXP-0056 PG-05.4 独立步骤相互阻塞，存储恢复后可能漏记并发停止回执

[排查思路 · 停止、取消、超时](#diag-12)　[TestIndependentStepsCommitBeforeDependents](../cmd/platform/parallel_steps_linux_test.go)

**背景**　一个分支正在等待结果提交时，其他已满足依赖的分支应当可以继续推进。存储中断可能使多个外部操作同时停止。

**原结果及原因**　`rg -n 'executeTrafficStep|CompleteTrafficStep|outage.reconciled' internal/runtime` 显示原推进循环同步等待单步执行及提交。存储恢复以 Run 为单位判断，首次恢复后会跳过另一操作携带的补写请求。

**修复与复验**　单个调度循环最多并行推进两个独立步骤，收到提交确认后才推进依赖和结算模型额度。共享录制端口或模型额度的步骤串行。异常关闭放行后等待在途步骤退出。已完成整轮存储恢复时，后到的每条停止回执仍按原调用单独补写。

`go test -count=10 ./internal/runtime -run 'Test(StepScheduler|SharedStep|ConcurrentOutage)'` 通过。在 Linux 隔离 PostgreSQL 18 下执行 `go test ./cmd/platform -run '^TestIndependentStepsCommitBeforeDependents$'` 通过，三个步骤各调用一次 Harness 替身。真实工具持续依赖未验收。

<a id="case-exp-0057"></a>

## CASE-EXP-0057 PG-05.4 就绪证据核对受时区影响，前驱直接成功时必需步骤可能未执行

[排查思路 · 时区](#diag-1)

**背景**　仅部署声明 harness_running_v1 的目标可用原任务运行观测放行一次性依赖。启动应答和直接成功均不能证明已观测到运行。

**复现与输出**　Linux 隔离 PostgreSQL 18 下执行 `go test -count=1 ./cmd/platform -run '^TestHarnessReadyGate$'`，首次出现 `conflicting execution receipt` 并触发保护性停止。另核查汇总条件发现跳过的 prerequisite_unavailable 没有进入失败判断。

**原因与处理**　回执写入使用 UTC，核对时的本地时区使同一时刻得到不同摘要。统一使用 canonicalReceipt 转换后，用原请求、Attempt、操作、句柄和回执摘要核对事实。首次就绪时间与事件一起提交，确认丢失按同一证据核对。未取得就绪证据即结束导致必需下游跳过时整轮失败。

**复验**　固定 UTC+8 的回执核对、提交确认丢失、排队后直接成功均通过。Harness HTTP 使用替身，未连接真实模型。运行 `uv run --no-project python scripts/check/project.py go` 通过。

<a id="case-exp-0058"></a>

## CASE-EXP-0058 PG-05.4 未决依赖遮蔽已知失败，事件无法追溯放行依据

[排查思路 · 并发、名额、排队](#diag-13)　[TestDependencyBlockerOverridesPending](../internal/runtime/traffic_inputs_test.go) · [TestPublicEventExposesOnlyDecisionReferences](../internal/transport/run_event_view_test.go)

**背景**　下游可能同时等待多个前驱和具名输入。任意必要条件确定无法满足时应传播未执行原因。已经放行的步骤也需能定位当时的前驱证据。

**核对与原结果**　`rg -n 'trafficInputs|step_schedulable' internal/runtime internal/persistence` 显示旧实现遇到首个未完成前驱就返回等待，输入映射遍历顺序也可能影响结果。资格事件仅记截止时间。

**处理**　按冻结依赖和排序后的输入槽判断，已确定的阻断优先于等待。登记资格或跳过步骤时，在原事务中关联同一 Run 的就绪或结束事件。校验具名输出、证据与文件版本。查询按字段白名单返回，不包含工具句柄。

**复验**　`go test -count=10 ./internal/runtime ./internal/transport -run 'Test(DependencyBlockerOverridesPending|PublicEventExposesOnlyDecisionReferences)'` 通过。Linux 隔离 PostgreSQL 18 下 `go test ./cmd/platform -run '^TestHarnessReadyGate$'` 通过。原任务未就绪直接结束时，子步骤及依赖其成功的步骤跳过，仅依赖其终结的步骤运行。两条分支均能按事件序号定位同一条跳过记录。HTTP 使用 Harness 替身。

<a id="case-exp-0059"></a>

### CASE-EXP-0059 PG-05.4 持续依赖在等待名额和启动时失效

[排查思路 · 并发、名额、排队](#diag-13)

**核对与原结果**　`rg -n 'WhileRunning|WhenReady' internal/bootstrap internal/runtime` 显示部署预检拒绝所有持续关系，已有就绪事件只记录首次运行，直接沿用会允许过期授权。

**处理**　为双 Harness 步骤显式登记持续观测合同。续期、失效和启动许可共用 StartGate 的锁。出现观测空档时关闭原许可，取消下游等待或沿原任务停止查回。保持原 Run 占用直到确认清理。

**复验**　`go test ./internal/runtime -run TestLive -count=3` 覆盖续期、迟到观测、许可领取后过期和等待唤醒。Linux 隔离 PostgreSQL 18 的 `TestHarnessReadyGate/live` 通过，HTTP 替身确认下游只停止一次。

<a id="case-exp-0060"></a>

### CASE-EXP-0060 PG-05.4 前驱回收后跨池预留仍可兑现

[排查思路 · 并发、名额、排队](#diag-13)　[TestReservationLeaderReaped](../internal/executor/reservations_test.go)

**背景与复现**　用本机与 HTTP 两个单名额池执行 `go test ./internal/executor -run TestReservationLeaderReaped`，前驱完成信号关闭后立即申请后继名额。修复前输出 `late follower redeemed after leader reaped`。

**原因**　进程回收只释放自身名额，预留组没有关联原进程的完成信号。后继可以在回收协程运行之前取得旧预留，未被使用的预留也可能持续占用其他池。

**处理**　返回预留引用前关联完成信号。兑现和回收都在同一池锁内核对原组，释放尚未兑现的名额。已兑现的占用继续交由实际调用回收。缺失完成信号时保留下发事实并撤回预留。

**复验**　`go test ./internal/executor -run TestReservation -count=20` 通过。覆盖迟到兑现、无人兑现、已兑现、显式撤回和无完成信号。测试使用可控进程完成通道。

<a id="case-exp-0061"></a>

### CASE-EXP-0061 PG-05.4 跨池预留缺少 Runtime 调用入口

[排查思路 · 并发、名额、排队](#diag-13)

**背景与核对**　`rg -n 'SlotGroup|AuthorizeReserved' internal/runtime` 显示启动许可及意图交接支持预留，生产步骤构造意图时没有创建组，录制执行也没有就绪来源。

**处理**　按冻结的录制与 Harness 持续关系创建组。检查原进程声明的输出文件，等待就绪回执入账。首次有效观测之后才允许后继兑现预留。观察中断或取消时撤回旧预留。录制文件存在不代表样本有效。

**复验**　`go test ./internal/runtime ./internal/bootstrap -run TestCapture` 通过。调度测试使用工具和存储替身，不作为实际商城或模型验收。

<a id="case-exp-0062"></a>

### CASE-EXP-0062 PG-05.4 录制正常停止缺少工具完成证据

[排查思路 · 回放、录制、采样](#diag-4)

**背景与核对**　`rg -n 'stop_after|duration_limit|size_limit' internal/bootstrap/recording.go internal/provider/recording.go integrations/python/mitmdump/record.py` 显示原绑定统一拒绝计划停止，插件只为自然上限写清单。直接强制结束进程可能丢失尚未写完的样本。

**处理**　按冻结的两步依赖在后继结束入账后发起协作停止，独立记录受理，确认回收并检查匹配的完成原因。不复用普通录制的自然结束原因。旧录制计划需重新预览。

**复验**　`go test ./internal/runtime ./internal/provider ./internal/bootstrap -run 'Test(Capture|StopAfter|RecorderCooperative)'` 相关用例通过。Windows 上 `uv run --no-project --python 3.12 --with mitmproxy==12.3.2 python -B integrations/python/mitmdump/check_finish.py` 实测得到 `reason=stop_after`、一条可读流量记录。完整部署联调待验。

<a id="case-exp-0063"></a>

### CASE-EXP-0063 PG-05.4 持续观测中断后误用远端成功判定步骤成功

**排查思路**　分别画出观测存活和远程任务运行区间。观测先中断时，末尾的远程成功只说明任务完成，不能补齐中间缺失的观测。

**复现**　在隔离 PostgreSQL 18 环境运行 `go test ./cmd/platform -run '^TestHarnessReadyGate$/^restart$'`。下游句柄已保存，前驱已结束，下游结束记录尚未提交。重启后 HTTP 替身对原任务返回成功。修复前输出 `recovered status=completed parent=succeeded child=succeeded reason= starts=2 stops=0`。

**原因**　恢复流程读取冻结计划，但原任务查询成功后只看远端终态和原停止原因，遗漏 `while_running` 的持续观测要求。

**修复**　仅对仍待收尾、原任务返回成功且未记录其他失败的持续依赖步骤，保存本地失败原因 `dependency_unconfirmed`。保留原任务身份与终态，已经提交的其他步骤不改写。

**复验**　`TestHarnessReadyGate/restart` 与 `restart_once` 通过。同一中断位置下，持续依赖失败，一次性就绪依赖成功。每次运行仅有两次原启动，无额外停止。

<a id="case-exp-0064"></a>

### CASE-EXP-0064 PG-05.5 缺少释放证据时启动恢复提前放行

[排查思路 · 重启、恢复、备份](#diag-14)　[TestCommittedAdmissionAfterLostReply](../cmd/platform/admission_resolution_linux_test.go) · [TestRecoveryRequiresNativeRelease](../internal/runtime/traffic_recovery_test.go)

**复现**　在隔离 PostgreSQL 18 设置 `PG_V3_TEST_DATABASE_URL`，运行 `go test ./cmd/platform -run '^TestCommittedAdmissionAfterLostReply$'`。清空清理确认或将终态序号指向受理事件，修复前出现 `expected isolation: <nil> 0` 和 `incomplete terminal proof acknowledged`。仅移除释放时间时，重复收尾也误报成功。运行 `go test ./internal/runtime -run TestRecoveryRequiresNativeRelease`，缺少本机释放回调时出现 `finished:true`。

**原因**　启动恢复与重复收尾分别信任时间戳和事件序号。停止回执落库后，本机释放回调缺失会被跳过，委派目录缺失也可能被当作原组已删除。

**修复**　恢复、重复收尾、失败重发和评测共用终态及释放条件。本机恢复必须核对原执行器、句柄和释放结果，原组不存在时先核实委派目录可访问。

**复验**　成功与过期失败两条路径均覆盖清理确认缺失、事件错指和释放时间缺失。恢复原记录后允许收单，失败 Run 可重新取得原计划。`TestReplaySampleAdmission` 验证补证只按原身份释放一次。Linux 下 `go test -race ./internal/executor ./internal/runtime` 通过，`TestReleaseRecoveredRequiresVisibleCgroupRoot` 使用临时目录模拟挂载状态。

<a id="case-exp-0065"></a>

### CASE-EXP-0065 PG-05.5 进度与补证在释放证据不完整时误报已关闭

[排查思路 · 补证、释放、回收](#diag-15)　[TestCommittedAdmissionAfterLostReply](../cmd/platform/admission_resolution_linux_test.go) · [TestReplaySampleAdmission](../cmd/platform/replay_integration_test.go)

**背景与复现**　在 Linux 隔离 PostgreSQL 18 设置 `PG_V3_TEST_DATABASE_URL`，执行 `go test ./cmd/platform -run '^Test(CommittedAdmissionAfterLostReply|ReplaySampleAdmission)$'`。清空清理确认或错指终态事件后，进度查询出现 `timeline reported release without proof`。向清理未确认的终态 Run 提交未关联过的回执，得到 `runs/first/reconcile: got 200, want 503`。

**原因**　进度查询直接返回释放时间。补证仅凭结束和释放时间判断原操作已关闭，两处均可能与启动恢复的判断冲突。

**修复**　进度和补证复用释放条件，证据缺失时不展示已释放。保留原键和已关联回执的查回顺序。新事实遇到终态释放未确认且没有未决异常时返回 `503 original_release_unconfirmed`，不消耗请求键。Console 展示缺项并保留原请求。

**复验**　上述两个测试通过。补齐清理记录后新回执可返回 200，无待执行核对。Console 执行 `corepack yarn test:browser browser-tests/experiment --workers=3`，48 条通过，包括刷新后提交同一请求键及正文。浏览器使用模拟响应。

<a id="case-exp-0066"></a>

### CASE-EXP-0066 PG-05.5 人工补证误释放同一 Run 内的其他本机操作

[排查思路 · 补证、释放、回收](#diag-15)　[TestManualReviewReleasesOnlySelectedOperation](../internal/runtime/manual_review_test.go)

**背景与复现**　录制和回放都有回收回执，原 cgroup 释放尚未确认。运行 `go test ./internal/runtime -run TestManualReviewReleasesOnlySelectedOperation`，只核对回放却得到 `review op-play released [op-record op-play], steps=2 finished=true`。

**原因**　原操作过滤仅覆盖 Harness 查询。Runtime 把已有回收回执的本机尝试当成纯记账，后续仍会调用释放回调。启动恢复也未统一核对句柄与启动记录。

**修复**　按原操作限定现场查询和本机释放。只有确认未下发的尝试可跨操作记账。句柄与启动事实矛盾时保持隔离。

**复验**　`go test ./internal/runtime -run 'TestManualReview|TestRecovery|TestTrafficRecovery'` 覆盖双操作、重复核对及四种异常身份。释放替身只收到回放、录制各一次。`uv run --no-project python scripts/check/project.py go`、Linux 竞态检查和 PostgreSQL 18 隔离联测通过。

<a id="case-exp-0067"></a>

### CASE-EXP-0067 PG-05.5 恢复和补证采信身份错配的执行回执

[排查思路 · 重启、恢复、备份](#diag-14)　[TestReplaySampleAdmission](../cmd/platform/replay_integration_test.go)

**复现**　在 Linux 隔离 PostgreSQL 18 设置 `PG_V3_TEST_DATABASE_URL`，执行 `go test ./cmd/platform -run '^TestReplaySampleAdmission$'`。通过 RecordCall、RecordReceipt 登记原启动及停止后，分别错置停止回执内的操作 ID、绑定摘要、句柄和内部请求 ID。修复前四项均输出 `runs/first/reconcile: got 202, want 422`。

**原因**　恢复仅按 Run、步骤与尝试聚合，补证只核对事件列与尝试的归属，未复核回执内容与原调用的一致性。错误的回收标记可能被用于释放原组或提交步骤终态。

**修复及复验**　恢复、补证和首次步骤收尾共用原调用及回执身份核验，保留冲突标记。增加启动操作、启动句柄、结果 ID 三种反例。七项均验证隔离快照标记冲突、新键补证返回 422、步骤终态写入受阻。正常恢复和重发通过。

<a id="case-exp-0068"></a>

### CASE-EXP-0068 PG-05.5 部署暂停未接入正式收单，重启可能提前受理

[排查思路 · 重启、恢复、备份](#diag-14)　[TestShutdownDuringAdmission](../cmd/platform/admission_resolution_linux_test.go) · [TestCommittedAdmissionAfterLostReply](../cmd/platform/admission_resolution_linux_test.go)

**背景与定位**　执行 `rg 'SetPaused|IntakePaused' cmd internal`。原有 SetPaused 仅测试调用，正式装配无法从部署目录恢复暂停决定，预检后也没有核对部署状态。进程的就绪响应固定为 503，部署方无法确认暂停是否已经生效。

**修复**　增加部署目录下的暂停记录和显式初始化、查询、暂停、开放命令。在查回原请求后检查暂停，预检后与占槽在同一临界区再次核对。暂停确认等待受理结果查清。服务退出期间才确认提交的 Run 留待重启按未下发收尾。切换操作见 V3 手册的部署状态章节。

**复验**　在隔离 PostgreSQL 18 下用 Linux 运行 `go test -race -count=2 ./cmd/platform -run '^Test(HarnessProcessTakeover|ShutdownDuringAdmission|CommittedAdmissionAfterLostReply)$'`，两轮通过。暂停后强制重启，原键仍可查回，释放后新键仍返回 503。移除或损坏临时状态文件时就绪和新单均返回 503。恢复暂停记录并显式开放后返回 202。另用 `go test ./internal/instance ./internal/runtime -run 'TestPause|TestIntake|TestAdmission'` 核实预检后暂停、未决受理与世代不符。远端采用 Harness HTTP 替身，尚未在正式 Infra 切换。

<a id="case-exp-0069"></a>

### CASE-EXP-0069 PG-05.5 正式恢复未保存核对进度，旧请求被暂停状态掩盖

[排查思路 · 重启、恢复、备份](#diag-14)　[TestDeploymentRestore](../cmd/platform/restore_linux_test.go)

**背景与定位**　用 `rg 'restoring|ErrSubmissionGeneration|ErrIntakePaused' cmd/platform internal/instance internal/runtime` 核对恢复入口与受理顺序。旧逻辑只识别恢复标志，没有按恢复标识记录时段、外部操作及完成依据。原键查不到时暂停判断排在世代判断前，且旧键和旧计划使用同一诊断。

**修复**　部署目录保存恢复范围及核对进度，开始和完成时独占控制端，完成前核验库内未决 Run 及已保存的外部证据。完成仍暂停。先查原键，再区分旧键与旧计划，保留已有键诊断，旧计划用 `plan_generation_changed`。正式启动遇到旧配置世代只提供探活和未就绪响应。

**复验**　执行 `uv run --no-project python scripts/check/project.py go` 通过。Linux 隔离 PostgreSQL 18 下对 `./cmd/platform` 编译竞态测试并执行 `-test.run '^TestDeploymentRestore$' -test.count=2`，两轮通过。另用实际 Linux 制品及手册中的核对文件执行初始化、`pg_dump -Fc`、异库 `pg_restore -e` 与三步恢复，证据不全和提前开放均被拒绝，重复开始与完成不重置记录。现场证据由测试提供，未核实真实 Infra 任务。

<a id="case-exp-0070"></a>

### CASE-EXP-0070 PG-07.2 维护备份缺少共同快照，显式导出 public 模式导致空库还原冲突

[排查思路 · 重启、恢复、备份](#diag-14)　[TestMaintenanceBackup](../cmd/platform/backup_linux_test.go) · [TestBackupSnapshotExcludesLaterVersion](../cmd/platform/backup_linux_test.go)

**背景与定位**　执行 `rg -i 'backup|restorepoint|ReadOnlyArtifactRoot' cmd internal`，只有恢复状态管理与文件读取，缺少能同时导出数据库与文件清单的维护入口。首次用 Linux 制品在 PostgreSQL 18 测试库执行备份和异库 `pg_restore -e`，还原报 `schema "public" already exists`。显式选取默认模式会生成重复建模式的语句。

**修复**　默认模式按独立数据库整库导出，命名模式按应用模式导出。由同一只读事务生成文件清单并持有 `pg_dump --snapshot` 使用的快照。Artifact 按原键复制并检验版本，发布前读回校验。备份早退不覆盖已发布目录。隔离查询启动核对清单摘要和还原库历史索引，独立生成查询游标，不装配现场恢复或执行器。

**复验**　实际运行 `platform --backup`、`platform --verify-backup` 和异库还原，默认模式恢复成功。Linux 下对 `TestMaintenanceBackup`、`TestBackupSnapshotExcludesLaterVersion`、`TestDeploymentRestore` 运行 `-race -count=2`，命名模式、只读验收账号、快照后新增版本、原文件缺失、同名文件被替换、导出内容损坏、清单摘要及恢复点 ID 错误均按预期处理。用 `--backup-timeout 1ns` 验证超时失败。未运行正式部署任务。

<a id="case-exp-0071"></a>

### CASE-EXP-0071 PG-07.2 在线备份与到期清理缺少同一进程的保护交接

[排查思路 · 重启、恢复、备份](#diag-14)

**背景与定位**　执行 `rg 'BeginCleanup|\.Cleanup\(|ExportBackup' cmd internal`，发现已有下载保护和停写备份，正式服务没有到期清理的调用入口。若由独立脚本按索引删除，快照建立到文件复制之间到期的版本可能提前消失。独立进程也无法看到正式服务中正在读取的文件。

**修复**　正式实例通过私有 Unix 套接字接收部署侧命令。获取快照前暂停新的删除，按快照一次登记所需文件的读取保护后即恢复其他版本的清理。复制结束、导出失败或取消均释放保护。清理按文件和版本翻页，逐项交由同一 Artifact 生命周期管理器检查，沿用未完成的清理意图。

**复验**　执行 `uv run --no-project python scripts/check/project.py go` 通过。隔离 PostgreSQL 18 上用 Linux 测试二进制运行 `-test.run '^Test(Online.*|MaintenanceBackup|BackupSnapshotExcludesLaterVersion|DeploymentRestore)$' -test.count=2`，启用竞态检测，7 项各通过两轮。阻塞实际导出后并行清理，清单内旧版本被推迟，清单外过期版本完成清理。另核对中断恢复、跨页、取消和退出。实测 Linux 制品的 `--online-backup`、`--verify-backup` 与 `--cleanup-expired`，正常收单未关闭。未在正式机器运行清理。

<a id="case-exp-0072"></a>

### CASE-EXP-0072 PG-07.2 隔离副本缺少配置写入边界，就绪响应会被正式部署探针接受

[排查思路 · 补证、释放、回收](#diag-15)　[TestMaintenanceBackup](../cmd/platform/backup_linux_test.go)

**背景与定位**　执行 `rg -n 'ReadOnly|restoredReadiness|RegisterScenarios' cmd/platform config` 和 `rg 'binary_ready' ../yxqdlkaf-platform-infra/ansible/roles/systemd_binary/tasks/check.yml`。原服务只能选择只读或完整运行，无法独立验证场景复制。只读副本同时返回 HTTP 200 和 `status=ready`，满足 Infra 的正式探针条件。探针未读取隔离模式字段。

**修复**　在正式装配入口区分隔离模式，仅放行受限账号对场景复制和修订的追加写入。保存时记录验收来源，正式启动、备份和恢复完成核对检查该标记。隔离副本返回 `isolated_ready`，按模式隔离事件游标。正式实例继续返回原就绪字段。

**复验**　`uv run --no-project python scripts/check/project.py go`、`go test -v ./config` 通过。三个隔离 PostgreSQL 18 库下执行带竞态检测的 Linux 测试二进制，`TestMaintenanceBackup/scenario_copy` 两轮通过。私有挂载空间的只读路径拒绝写入，副本内复制、修订成功，过期基准、无来源新建、正式接管及演练操作均被拒绝。使用 `unshare -Urm` 时在测试连接中显式指定库账号，避免映射后的系统用户名改变默认登录角色。本地回环请求关闭客户端环境代理后，实际 Linux 程序的隔离就绪、收单拒绝、停写备份和正常恢复命令通过。未发布至 Infra。

<a id="case-exp-0073"></a>

### CASE-EXP-0073 PG-07.3 初始化未核对持久暂停，升级前备份依赖新列

[排查思路 · 并发、名额、排队](#diag-13)　[TestMigrationProtectsPreviousBatch](../cmd/platform/migration_linux_test.go) · [TestRollbackBeforeBusiness](../cmd/platform/rollback_linux_test.go)

**背景与定位**　在 Linux 临时库使用同一状态目录执行 `platform --initialize-db`，未初始化部署记录时即建表到 006。执行 `--intake init` 和 `--intake open` 后再次初始化也成功。核对 `cmd/platform/main.go` 发现原入口只持实例锁，未锁定部署决定。另用 `rg 'upload_project_id|artifactSelect|CheckDeployment' internal/persistence cmd/platform` 核对，普通备份要求完整候选结构，产物查询引用 006 的新列。旧库不能直接用该路径生成 005 升级前的恢复点。

**修复**　初始化与停写备份按相同顺序持实例锁和部署写锁，确认原世代正常且暂停。迁移前检查场景验收标记和未决 Run。已核实的旧批次复用原连接池生成快照和清单，清单仅读取前后版本共有的正文列。升级须先发布并输出备份回执，普通在线和停写备份仍校验完整部署结构。施工手册同步补入 006 和初始化顺序。

**复验**　`uv run --no-project python scripts/check/project.py go` 通过。Linux PostgreSQL 18 上执行 `go test -race -count=2 ./cmd/platform -run '^Test(MigrationProtectsPreviousBatch|RollbackBeforeBusiness|HarnessProcessTakeover|CommittedAdmissionAfterLostReply|ShutdownDuringAdmission)$'` 对应的测试二进制，两个回退分支、暂停竞争、旧版结构及备份中断通过。实际制品拒绝缺记录和已开放时初始化，暂停后通过。未接管正式环境。

<a id="case-exp-0074"></a>

### CASE-EXP-0074 PG-07.4 CLI 写回执不完整时误报成功，再次复制场景沿用旧 Run

[排查思路 · 补证、释放、回收](#diag-15)

**背景与定位**　用 `rg -n 'copyDraft|io.Copy|Idempotency-Key' cmd/cli` 和 `rg -n 'from_run_id|RunMatchesScenario' internal/scenario` 核对。原客户端把 2xx JSON 正文直接写入标准输出。代理正常结束传输但正文残缺时，命令仍可能成功退出。场景复制只替换来源版本，上一轮的 `from_run_id` 会使服务端按新来源核对旧 Run。另在 PostgreSQL 18 隔离联调中，首次补证和查回的截止时间分别以 UTC 和本地偏移表示，同一时刻的回执不能逐字段比较。

**修复**　CLI 在输出前读取完整 JSON 并核对关键标识，区分连接未建立与写入结果未知，原键查回和带 `retry_of` 的新提交共用冻结计划合同。复制指定场景版本时清除祖先 Run。补证按原操作与事件序号提交、按核对 ID 查询，存储层查回和恢复待处理任务时统一使用 UTC。

**复验**　`go test -count=1 ./cmd/cli` 覆盖响应丢失、残缺正文、错配身份、原键查回、补证和复制。`uv run --no-project python scripts/check/project.py go` 通过。Linux 在 `TZ=Asia/Shanghai` 下用隔离 PostgreSQL 18 运行 CLI、存储和平台的竞态测试。四入口联调核对一次启动、一次停止、同一 Run、原核对回执和同版报告，详见[施工手册 PG-07.4](planning/proving-ground-v3-implementation.md#pg-07-4)。远端 Harness 为测试替身。

<a id="case-exp-0075"></a>

### CASE-EXP-0075 PG-07.4 新制品已安装，旧进程仍可能通过就绪检查

[排查思路 · 部署、制品、交付](#diag-19)

**背景与定位**　对照 `scripts/package_release.py`、`cmd/platform/main.go` 和 `deploymentReadiness`。原缓存复用只比较项目、提交与二进制摘要。原开放命令核对部署状态，未核对已验收制品及当前监听者。在临时 Git 仓库对同一提交分别执行 `python3 scripts/package_release.py --arch amd64` 和带 `GOFLAGS=-tags=netgo` 的独立构建，保留各自清单。启动旧版后原子替换安装文件，`GET /readyz` 仍返回 200。新文件和旧进程可以同时满足原有检查。

**修复**　缓存增加清单格式、部署类型、架构与运行约定核对。发布脚本标记正式包，开放收单必须提供原验收记录。部署入口核对清单、Go 构建身份、实际进程文件和内嵌声明。运行进程在指定回环端口回答带随机值的就绪查询。核验和显式开放共用部署决定锁，校验失败不写入开放状态。普通健康检查不触发文件读取。

**复验**　运行 `go test ./cmd/platform ./internal/instance -run 'Test(VerifyPaused|Release)' -count=1`、项目 Go 统一检查与 Linux 竞态测试。隔离 PostgreSQL 18 上运行真实打包程序。错误缓存被拒绝，旧进程监听、新旧二进制混用、目录变更及缺少验收记录均未开放收单。正确进程接管后核验及显式开放成功，同一制品四入口联调通过。命令及验证边界见[施工手册](planning/proving-ground-v3-implementation.md#release-listener-check)。

<a id="case-exp-0076"></a>

### CASE-EXP-0076 PG-08.1 新增能力时，录制单测因重复维护全量注册表失败

[排查思路 · 回放、录制、采样](#diag-4)　[TestPreviewServiceFreezesEffectiveParameterAndRejectsLimit](../internal/planner/preview_test.go) · [TestLoadCatalogAndFreeze](../internal/bootstrap/load_test.go)

**背景与定位**　在当前工作树加入 `load.http@v1`，执行 `go test ./internal/bootstrap ./internal/planner ./internal/transport ./cmd/platform ./config`。正式装配测试通过，`TestPreviewServiceFreezesEffectiveParameterAndRejectsLimit` 报 `capabilities/http-load-v1.yaml: spec.adapter: adapter is not registered`。录制单测读取全部 YAML，却只在测试里注册了原有的适配器和工具。

**修复**　单测从内嵌声明读取本用例所需的录制能力与 mitmdump 合同。完整目录由 `bootstrap.LoadCatalog` 装配，`TestLoadCatalogAndFreeze` 核对真实目录的分类、标签、工具绑定和计划摘要。

**复验**　执行 `uv run --no-project python scripts/check/project.py go` 通过。Linux 下 `go test -race -count=1 ./internal/bootstrap ./internal/planner ./internal/catalog` 通过。

<a id="case-exp-0077"></a>

### CASE-EXP-0077 PG-08.1 预检把样本和目标错误归到工具选择字段

[排查思路 · 上传、产物、文件](#diag-17)　[TestHTTPLoadPreview](../cmd/platform/load_integration_linux_test.go)

**背景与定位**　用 `rg -n 'resolveExact|assess binding' internal/planner` 追踪预检错误。原 `resolveExact` 将指定或默认 Provider 的所有候选检查错误写作 `provider`。首次执行 `TestHTTPLoadPreview` 时错误请求均返回 422，但只检查状态码会漏掉字段错位。

**修复**　对确定的 Provider 保留 `scenario.FieldError` 的字段路径和说明，其他工具选择错误仍指向 `provider`。目标、样本和上限校验分别返回对应字段。

**复验**　Linux 临时 PostgreSQL 18 上执行 `go test -race -count=1 -v ./cmd/platform -run '^TestHTTPLoadPreview$'`。14 个无效请求均指向原步骤及预期字段，唯一合法计划可查，尝试提交后零 Run、零目标请求。运行入口尚未安装 k6。

<a id="case-exp-0078"></a>

### CASE-EXP-0078 PG-08.2 辅助调用跨过采样边界导致真实负载被误记为缺测

[排查思路 · 回放、录制、采样](#diag-4)　[TestK6LiveProcess](../cmd/platform/k6_linux_test.go) · [TestK6RequestBeforeNextTick](../internal/provider/k6_stream_test.go)

**背景与定位**　Linux 隔离执行 `TestK6LiveProcess`，目标实际收到 48 次计量请求，两次运行的 7 个闭合窗口分别计入 42 和 30 次。窗口与终态汇总本就可能有差额，单靠数量无法判断原因。构造迭代标记在 990 ms、目标请求在 1000 ms、丢弃迭代在 1001 ms、下一标记在 1200 ms 的固定输入。运行 `go test ./internal/provider -run '^TestK6RequestBeforeNextTick$' -count=1` 复现 `sealed a window without the covering tick`。原处理把越过边界的第一条记录当成封口依据，辅助调用结束后目标请求可能早于下一条迭代标记。

**修复**　Provider 在等待覆盖标记时只暂存相邻下一个窗口的发起和丢弃计数。标记确认连续覆盖后，计数归属各自的左闭右开区间。超出覆盖范围仍记缺测。已封口后到达的迟到点不能回填窗口。

**复验**　`TestK6RequestBeforeNextTick` 检查两个相邻窗口各有一次计量发起，只有后一个窗口有一次丢弃。以 `TestK6PointCoverage` 和 `TestK6SlowConsumerDisablesLiveStream` 同时验证已确认零值、缺测、迟到点和队列溢出。在施工手册 PG-08.2 的隔离环境运行 `go test -race -count=3 -v ./cmd/platform -run "^TestK6LiveProcess$"`，三次均通过。每次 8 个闭合窗口，未报缺测，48 次发起与目标实收一致。

<a id="case-exp-0079"></a>

### CASE-EXP-0079 PG-08.2 隔离 k6 能运行，正式提交仍拒绝压测

[排查思路 · 负载、压测、窗口](#diag-7)　[TestK6Admission](../cmd/platform/k6_linux_test.go) · [TestK6LiveProcess](../cmd/platform/k6_linux_test.go)

**背景与定位**　用 `rg -n 'HTTPLoadRef|ValidateTrafficPlan' internal/bootstrap/recording.go` 和 `rg -n 'ledger.Accept|NewK6Strategy' cmd/platform/k6_linux_test.go` 核对收单路径。修改前预检能冻结压测计划，但运行校验对所有压测步骤直接返回 `execution_binding_not_supported`。原测试绕过提交接口写入测试 Run，手动装配单次策略，无法证明正式服务能接收、停止或回收。原 `/samples` 上传只生成录制包，无法提供压测需要的 `load-dataset@v1`。

**修复**　Linux 部署经 `load.execution` 显式装配。首轮可以空目标启动，先用独立数据集接口上传并查回版本，再登记目标重启。收单重建冻结绑定并检查原样本，执行前再次核对内容。每次启动独享窗口流，回执存储重试保留原流，不重复发压。Runtime 写入窗口并按错误率止损，沿原句柄确认回收，报告使用单独的压测规则。未启用或含其他步骤的压测计划仍禁止执行。

**复验**　在 PG-08.2 的 Linux 隔离环境运行 `go test -race -count=1 -v ./cmd/platform -run '^(TestK6Admission|TestK6LiveProcess|TestHTTPLoadPreview)$'`。正式入口正常组实收 48 次，报告证据正文可按原 Run 读回。持续 503 和人工取消各实收 8 次，均已结束且释放占用。样本摘要不符或冻结后更改目标地址、脚本版本、重置范围修订并重启，原计划均返回 422，Run 和目标请求均为零。用 `go test ./internal/runtime -run 'TestStandaloneLoadEvidence|TestRecordedDispatchNeverRepeatsAStartToRetryReceiptStorage'` 覆盖缺测、丢失观测流、临界错误率和回执重试。真实商城与故障注入未在此测试中执行。

<a id="case-exp-0080"></a>

### CASE-EXP-0080 PG-08.2 压测单步能执行，带压响应延迟却无法预检

[排查思路 · 负载、压测、窗口](#diag-7)　[TestHTTPLoadPreview](../cmd/platform/load_integration_linux_test.go) · [TestK6Admission](../cmd/platform/k6_linux_test.go)

**背景与定位**　运行 `rg -n '仅支持计划预检|HTTPLoadRef|liveSources' catalog/capabilities/http-load-v1.yaml internal/bootstrap/recording.go`。旧目录仍称压测只能预检，持续依赖只覆盖录制或 Harness 接 Harness。目录也没有响应延迟声明，无法冻结受控代理路径。多窗口稳定要求还有一项必要条件。上一窗口有效期小于或等于窗口宽度时，下一窗口闭合时已经无法沿用此前的连续覆盖。

**修复**　更新单步说明，登记响应延迟能力和 Toxiproxy 声明。在现有 Planner 预检中按 `while_running` 的真实依赖检查负载源、目标、重置范围、方向、时限和窗口。冻结干预路径及清理引用。运行入口对该组合保持整单拒绝，防止先发压再发现不能安全撤销规则。

**复验**　Linux 隔离 PostgreSQL 上运行 `go test -race -count=1 -v ./cmd/platform -run '^(TestHTTPLoadPreview|TestK6Admission)$'`。两处 `latency_pair` 用例通过，步骤正反顺序均能查回原代理实例。仅有就绪依赖、覆盖到其他服务、延迟超限、预算不足或多窗口有效期过短均拒绝生成计划。启用 k6 后提交组合返回 422，Run 数和目标请求数均为零。代理执行仍待联调。

<a id="case-exp-0081"></a>

### CASE-EXP-0081 PG-08.2 不达标窗口等待入库时，已领取的干预许可仍可启动

[排查思路 · 撤销、干预、注入](#diag-6)　[TestLoadLossRevokesBeforeWriteReturns](../internal/runtime/load_gate_test.go) · [TestLoadEvidenceAtPoolBoundary](../internal/runtime/load_gate_test.go)

**背景与定位**　运行 `go test -count=1 ./internal/runtime -run '^TestLoadLossRevokesBeforeWriteReturns$'`。阻塞窗口写入后，错误率恰好达到止损线、低速、缺测、丢弃超限、失败数大于返回数五组均复现 `launches=1 error=<nil>`。原逻辑等待写入完成才判断窗口是否达标，且干预许可未复用单步的错误率判据。

**修复**　Runtime 在进入窗口存储前持锁撤销已失效的许可，释放锁后写入。只有持久化确认后仍满足新鲜度、连续覆盖和原操作身份的窗口才可放行。错误率触线或计数异常时关闭本次干预步骤，正常窗口不能将其重新打开。错误率按实际返回数计算，分母为零时保留未知。

**复验**　运行 `go test -count=5 ./internal/runtime -run '^(TestLoadLossRevokesBeforeWriteReturns|TestLoadEvidenceAtPoolBoundary)$'` 和 Linux `go test -race -count=1 ./internal/runtime`，全部通过。五种异常在写入尚未返回时实际启动次数均为零。临时低速后重新达标须用新请求，触线停止不能重开。测试使用真实许可和受控启动回调，没有向代理发送请求。

<a id="case-exp-0082"></a>

### CASE-EXP-0082 PG-08.2 创建回执丢失后，原规则缺少可核对的地址

[排查思路 · 撤销、干预、注入](#diag-6)　[TestProxyOriginalRule](../cmd/platform/proxy_linux_test.go)

**背景与定位**　核对 `internal/persistence/execution_records.go` 的原操作校验和 `ValidateControlDispatch`，两处控制请求均依赖 `external_handle`。代理已创建规则但响应丢失时，句柄尚未入账。先查到空列表也无法排除原创建随后落地。

**修复**　只允许已登记的 `toxiproxy / proxy-http / proxy-rule` 绑定在缺失句柄时按已持久化的原规则名止损。对同一 Attempt 串行检查创建次数。单独记录原规则命中时点，删除受理不能当作解除。Runtime 在 Run 锁内核对事件先后，确认原创建落地后发起的新查询查无规则，才记录解除事实。

**复验**　在专用 PostgreSQL 和真实回环代理上运行 `go test -race -count=1 -v ./cmd/platform -run '^TestProxyOriginalRule$'`。首次合成负载窗口时出现 `runtime launch deadline or evidence expired`，原因是把五个历史窗口同时送入时效检查。改为按窗口结束时间逐个推进测试时钟，正式门禁不变。正常与迟到丢回执两组均通过，创建未决时查空没有提前放行。另以 `go test -count=1 ./internal/runtime ./internal/provider ./internal/executor -run '^TestProxy'` 核对删除受理、乱序查询、错误路由和建连期间撤权。

<a id="case-exp-0083"></a>

### CASE-EXP-0083 PG-08.3 带压干预未接入 Runtime 的持续观测和原规则收尾

[排查思路 · 撤销、干预、注入](#diag-6)　[TestK6Intervention](../cmd/platform/load_intervention_linux_test.go) · [TestProxyOriginalRule](../cmd/platform/proxy_linux_test.go)

**背景与定位**　用 `rg -n 'BindLoad|CommitLoad|RemoveLatency|waitLoad|bindLive' internal/runtime -g '!*test.go'` 核对。调度器原先将所有持续依赖交给通用就绪检查，压测窗口没有发布就绪证据，延迟步骤还会进入本地进程收集路径。启动恢复遇到延迟步骤时也会直接跳过。正式组合收单已关闭，问题在施工链路中发现。

**修复**　负载窗口持久化后发布一次可追溯的就绪记录，干预只使用当次连续负载区间。原规则控制与进程回收分别处理。撤销核对、提交不明查回和恢复窗口计时保持先后顺序。重启时使用原计划及原 Attempt 核对规则，恢复不了的观测仍记未证实。

**复验**　Linux 隔离环境执行 `go test -race -count=1 -v ./cmd/platform -run '^(TestK6Intervention|TestProxyOriginalRule)$'`。正常到期、提前退出、干预中退出、观测中断、取消及模拟停止登记断连分别验证。正常组得到一个新的 500 ms 带压区间，注入前退出组未创建规则，干预受阻的各组均确认解除且无恢复区间。创建回执丢失后重新从库读取现场身份完成撤销，未再次发送创建。观测截断、断连和提交丢回执由测试注入。

<a id="case-exp-0084"></a>

### CASE-EXP-0084 PG-08.4 带压组合报告遗漏恢复窗口，重评读取一直返回首版

[排查思路 · 负载、压测、窗口](#diag-7)　[TestK6Intervention](../cmd/platform/load_intervention_linux_test.go)

**背景与定位**　用 `rg -n 'LoadRule|recovery' internal/evaluation/worker.go` 和 `rg -n 'LatencyEvidence|trafficEvaluationInputs' internal/persistence/recording_completion.go` 核对。原报告沿用单步压测维度，业务和恢复均为 `not_applicable`，无法区分无干预、负载中断与解除后仍有负载。首次隔离复验正常路径记录 3025 ms 重叠和 500 ms 恢复负载，随后报 `context deadline exceeded`。检查 `FindReport` 发现未指定版本固定读取首版，测试一直在首版入口等待 v2。

**修复**　按原连续负载区间保留时间边界，终态事务从同一次执行的回执提取代理与负载证据。规则核对和恢复窗口分别计算，不推断调用侧命中或业务自行恢复。两个 Console 页面共用报告展示。重评测试明确指定 v2，再读 v1 比较原结果，没有改动默认查询语义。

**复验**　执行 `go test -count=3 ./internal/evaluation ./internal/runtime -run '^(TestIntervention.*|TestLoadRecovery.*)$'` 通过。在 PG-08.3 的隔离依赖下执行 `go test -race -count=1 -v ./cmd/platform -run '^TestK6Intervention$'`，六组均通过，正常组记录 3019 ms 重叠、500 ms 恢复负载，业务仍为 `unverified`。整包复跑观察到 3008 ms 重叠。两个数值分别属于不同批次。

<a id="case-exp-0085"></a>

### CASE-EXP-0085 PG-08.4 汇总转存后缺少正文复读，步骤时间边界未与原观测逐窗核对

[排查思路 · 补证、释放、回收](#diag-15)　[TestInterventionEvidence](../internal/evaluation/intervention_test.go) · [TestStoredLoadSample](../internal/persistence/load_evidence_test.go)

**背景与定位**　运行 `rg -n 'LoadCollector.Collect|ReleaseOutputs|checkLoadWindows' internal/runtime/recording_run.go internal/persistence/intervention.go`。原收尾在 k6 汇总发布后直接清理原目录，收集失败也会走到同一个清理入口。组合报告取步骤声明的起止时间，未核对原始样本计数是否仍完整，导致回收前证据不可读和窗口缺段两类情况可能被忽略。

**修复**　正常回收写入进程后，从目标存储重新核对原版本、发布身份与正文，持有读保护直到原目录释放。转存或复读失败时保留原工作目录，进入异常核对。组合收尾事务复读同一操作的数据库观测，复用运行时的计数、门槛及止损逻辑。核对失败保留已确认的停止和撤销记录，禁止按步骤摘要推断负载恢复。该处理不申请 Infra 重置。

**复验**　执行 `go test -count=3 ./internal/evaluation ./internal/persistence ./internal/runtime -run '^(TestInterventionEvidence|TestStoredLoadSample|TestLoadSummaryPreservation|TestLoadRecovery.*)$'` 通过。Linux 隔离测试 `TestK6Intervention/paired_missing_window` 首次模拟缺失计数时用字符串匹配时间，返回 `sql: no rows in result set`。测试改按同一时刻匹配后可定位原样本。运行 `go test -race -count=1 -v ./cmd/platform`，七组带压路径均通过。步骤成功后丢失最后一窗计数时，收尾事件与报告都保留未证实结果，原规则只创建和撤销一次。正常组重叠 3015 ms、解除后负载 500 ms，业务恢复仍未证实。

<a id="case-exp-0086"></a>

### CASE-EXP-0086 PG-08.4 已发布的压测汇总在步骤结果提交前中断，恢复时丢失原证据关联

[排查思路 · 负载、压测、窗口](#diag-7)　[TestK6SummaryRestart](../cmd/platform/load_publication_linux_test.go) · [TestK6LiveProcess](../cmd/platform/k6_linux_test.go)

**背景与定位**　用 `rg -n 'finishLoadSummary|ReleaseOutputs|releaseOriginal|recovery_result_unconfirmed' internal/runtime` 核对。原路径复读正文后清理本机工作目录，步骤事务稍后才关联汇总。在两者之间中断时，恢复逻辑只核对已回收的进程，未重新读取已发布的原汇总。原清理写入只检查消费方使用，缺少对未结束生产 Run 的直接保护。

**修复**　在移除原目录前登记 `load_summary_verified`，按原操作确认提交，步骤结果事务核对同一版本。清理写入同时核对未结束的生产 Run 和仍在使用中的消费方。恢复时沿原 Attempt、输出槽和已冻结的操作查回，按同一 Provider 合同复读。缺少正文、内容损坏、核验版本不符时保持隔离。确认后只恢复证据关联，执行结论仍保留中断状态。

**复验**　在独立 PostgreSQL、回环目标和真实 k6 下执行 `go test -race -count=1 -v ./cmd/platform -run '^TestK6SummaryRestart$'`。提交回执丢失后按原操作确认，重建服务没有重复发压、登记或关联。首次整包回归中 `TestK6LiveProcess` 在只发布文件后直接提交步骤，得到 `conflicting execution receipt`。将其保留为反例，并按正式入口增加复读与持久核验。随后执行 `go test -race -count=1 -v ./cmd/platform`，整包通过，包含版本冲突、原证据补回和重复重启场景。

<a id="case-exp-0087"></a>

### CASE-EXP-0087 PG-08.4 重置范围和本轮申请未分开，计划无法表达重置前置条件

[排查思路 · 挂载、重置、机器就绪](#diag-5)　[TestResetPreview](../cmd/platform/reset_preview_linux_test.go) · [TestK6Admission](../cmd/platform/k6_linux_test.go)

**背景与定位**　用 `rg -n 'ResetScope|ValidateTrafficPlan' internal/bootstrap internal/planner` 追踪负载目标到收单校验。原有登记包含机器和重置范围，场景与计划没有独立的重置请求、批准版本和保全义务。只看目标登记无法判断本轮是否要求重置，也无法阻止把必须重置的演练当作普通压测受理。

**修复**　场景显式请求，部署侧提供批准引用。Planner 核验有效绑定及目录输出合同，将公开要求和私有机器指纹一同计入执行摘要。跨项目复制禁止沿用原批准。尚未接通重置交接时，正式收单在创建 Run 前拒绝含申请的计划。

**复验**　执行 `go test -count=3 ./internal/planner ./internal/scenario ./internal/bootstrap -run Reset`，三个包均通过。在隔离 PostgreSQL 和本机回环环境执行 `go test -race -count=1 -v ./cmd/platform -run '^TestResetPreview$|^TestK6Admission$/^reset_required$'`，两组通过。预览和历史查询均未返回指纹，变更指纹会改变摘要。启用 k6 后提交重置计划返回 422，Run 和目标请求计数均为零。没有向 Infra 发起重置，远端受理、重新核对与释放仍待验证。

<a id="case-exp-0088"></a>

### CASE-EXP-0088 PG-08.4 k6 退出后、首次发布前中断，启动恢复提前移除了进程组

[排查思路 · 负载、压测、窗口](#diag-7)　[TestK6SummaryRestart](../cmd/platform/load_publication_linux_test.go) · [TestK6UnpublishedRestart](../cmd/platform/load_publication_linux_test.go)

**背景与定位**　执行 `rg -n 'releaseOriginal|recoverLoadSummary|OriginalLoadSummary' internal/runtime internal/persistence`。原恢复路径先释放空进程组，随后只查已发布索引。若正常退出回执已提交但首次发布中断，汇总文件仍在工作目录，索引却不存在，后续也无法再核实原进程组身份。

**修复**　有正常退出依据时先按原操作核对计划并查发布记录。仅当从未核验且索引明确不存在时，利用启动前保存的目录身份、文件声明及原空进程组读取原输出。沿用原 Provider 和产物槽发布、复读、登记，再释放空进程组。对丢失的已核验版本、旧标记或身份冲突保留隔离。另在终态事务拦截重置和新就绪尚未核实的计划。

**复验**　执行 `go test -race -count=1 ./internal/executor` 和隔离环境下的 `go test -race -count=1 -v ./cmd/platform -run '^TestK6SummaryRestart$|^TestK6UnpublishedRestart$|^TestResetPreview$|^TestK6Admission$'`，均通过。发布前中断后，缺失文件及不完整正文阻止释放。恢复原文件并两次装配服务，目标请求数不增加，启动、汇总、核验与证据关联各一份，原步骤仍为结果未证实。另行构造已受理的重置计划，重复恢复未释放原槽位。以上为进程上下文取消与服务重建，未重启虚拟机或下发重置。

<a id="case-exp-0089"></a>

### CASE-EXP-0089 PG-08.4 独立重置与原压测共用步骤键，恢复时容易误判为重复启动

[排查思路 · 挂载、重置、机器就绪](#diag-5)　[TestK6ResetReservation](../cmd/platform/reset_linux_test.go)

**背景与定位**　执行 `rg -n 'operation_type|one original attempt per step|MarkReview' internal/persistence internal/runtime`，发现原恢复逻辑只按步骤键识别操作，同时原输入使用会在步骤完成时解除，无法覆盖独立重置。首次隔离测试把事务故障安排在 Run 进入 `needs_review` 后，得到 `run has unfinished work or a reset reservation`。这是新申请被正确拒绝，需要在运行中核验并保存意图，进入待核对后只查回原记录。

**修复**　冻结独立收尾实现版本，在生产步骤结束时固定观测范围与摘要。Runtime 保护原文件并要求实际现场依据。锁定 Run 后，校验原操作回收、在途启动、证据关联和时限，将重置 Attempt、独立使用与事件同事务提交。原步骤和重置通过操作类型区分。重置登记后，普通启动意图和更换请求 ID 的启动调用都不得越过该边界。提交结果未知时只查回原操作，发现保护丢失时继续隔离。

**复验**　在本机回环、独立 PostgreSQL 和受委派进程组中执行 `go test -race -count=1 -v ./cmd/platform -run '^TestK6ResetReservation$'`。通过真实 k6 生产汇总，现场核验由测试替身提供。指纹不符、窗口记录被改或最后一条事件插入失败时三项均为零。提交后回执丢失时三项各一份，不重复发压或发起 Infra 请求。核对启动恢复与使用登记异常，原 Run 保持隔离。未在真实机器验证独占、换绑防护、重置受理或重置后就绪。

<a id="case-exp-0090"></a>

### CASE-EXP-0090 PG-08.4 重置受理与完成混淆可能导致重复提交或提前释放

[排查思路 · 挂载、重置、机器就绪](#diag-5)　[TestK6ResetHandoff](../cmd/platform/reset_linux_test.go)

**背景与定位**　执行 `rg -n 'ResetStage|StoreReset|ResetUse|checkOrdinaryStart' internal cmd/platform`，确认已有独立重置意图和证据保护，普通启动会拒绝重置，当时没有实际受理通道。再核对 Infra 的 `deployment_console/machine_reset.py` 和路由，重置按受理时的机器登记执行，任务 ID 由 Infra 分配。断连时练兵场无法凭原请求键判断是否已经受理，重发可能创建第二个任务。单次现场核验也覆盖不了排队和建连期间的变化。

**修复**　冻结私有路由并使用独立名额。按原 Run 锁定登记唯一调用，Executor 领取许可与连接就绪时重新核对证据、现场和待执行状态。只把 202 和唯一合法任务 ID 作为受理回执，与独立 Attempt 同事务关联。失败只重存原回执，恢复时核对身份并保持隔离。真实环境还需要覆盖 Infra 受理窗口的绑定保障，正式收单继续拒绝重置计划。

**复验**　执行 `go test ./internal/provider ./internal/runtime -run 'TestInfraReset|TestResetPermit'`，核对重定向、重复字段、许可复用和关停撤销。按手册在隔离环境运行 `go test -race -count=1 -v ./cmd/platform -run '^TestK6ResetHandoff$'`。回环受理与断连分别收到一次请求，只有前者登记句柄。建连后换绑或转入待核对时均为零请求，篡改句柄后重复准备与恢复均报身份冲突。补充待核对检查后，项目门禁发现未使用的 `database/sql` 导入和文件格式问题，移除导入并执行 `gofmt` 后重跑 `uv run --no-project python scripts/check/project.py go` 通过。使用真实 k6 与独立数据库，现场核验与 Infra 由测试替身提供，未向实际机器发起重置。

<a id="case-exp-0091"></a>

### CASE-EXP-0091 PG-08.4 Infra 回执不含原动作，重置与挂载检查的 ready 容易串用

[排查思路 · 挂载、重置、机器就绪](#diag-5)　[TestK6ResetHandoff](../cmd/platform/reset_linux_test.go) · [TestFreshMount](../internal/runtime/reset_delivery_test.go)

**背景与定位**　执行 `rg -n 'ResetHandoff|validateOriginal|ResetUse' internal`，原执行链只有重置受理和证据保护，恢复时没有读取原任务结果。对照 Infra 的 `deployment_console/machine_reset.py`，结果按机器和任务 ID 查询，没有回传原动作。重置成功、挂载探测完成都可返回 `ready`。再查 `orchestration/mount_probe_host.py`，挂载分类依据部署目录的设备属性，不能替代根目录自己的 LVM 标志。

**修复**　从冻结计划、独立意图、启动调用和持久化受理回执恢复查询身份。查询前登记原句柄，查询后核对回执与调用的归属和摘要。只有原重置成功回执已入账的执行路径能登记独立挂载检查。分开处理两个动作的响应，拒绝重复句柄和歧义字段，保留原检查的观测时间、健康和根卷事实。恢复只查询未决的原任务。新观测不满足时间要求或尚未核对基线时不得释放。

**复验**　在独立 PostgreSQL、真实 k6 和回环 Infra 替身上运行 `go test -race -count=1 -v ./cmd/platform -run '^TestK6ResetHandoff$'`。11 组场景覆盖正常等待、换绑、转待核对、断连、失败、串用、重复 ID 和数据库拒写。受理回执拒写时查询为零，重置完成回执拒写时检查任务为零。运行 `go test -count=1 -v ./internal/provider ./internal/runtime -run 'TestInfraReset|TestMountResult|TestFreshMount|TestResetPermit'`，7 项通过。未向真实机器发送操作，尚缺实际环境的机器绑定、冻结基线和释放验收。

<a id="case-exp-0092"></a>

### CASE-EXP-0092 PG-08.4 重置后缺少可比对的基线，无法确认何时能解除隔离

[排查思路 · 挂载、重置、机器就绪](#diag-5)　[TestK6ResetRelease](../cmd/platform/reset_release_linux_test.go) · [TestResetPreview](../cmd/platform/reset_preview_linux_test.go)

**背景与定位**　执行 `rg -n 'ResetView|ResetPlan|ErrResetPending|CompleteTrafficRun' internal/planner internal/runtime internal/persistence`。计划已有基线引用，缺少可与挂载回执比对的冻结值。普通终态事务会拦住重置计划，按原任务查回两条成功回执后也没有独立证明机器就绪并释放槽位的路径。直接取消拦截会把任务成功误判为原机器和服务都已恢复。

**修复**　部署登记提供私有根卷 UUID 和挂载分类，Planner 计入计划摘要。Runtime 在原检查时限内取得独立就绪证明，复读已保护的汇总。终态事务重新检查原步骤绑定、两次回执、基线与使用记录，将就绪事件、两个操作回收、证据解除、初评、终态和槽位释放一并提交。恢复时校验解除记录指向的事件序号和证明摘要。旧计划缺少依据、核对超时或已转人工核对时继续隔离。

**复验**　在隔离 PostgreSQL、真实 k6 和回环 Infra 替身上执行 `go test -race -count=1 -v ./cmd/platform -run '^TestK6ResetRelease$|^TestResetPreview$'`。首次整包检查中，`changed_receipt` 报 `mount attempts=1 results=0 requests=1 reads=1`，原因是测试修改根卷后仍按原值统计。改为核对实际改动值并要求返回 `ErrReceiptConflict`，重跑预检和 11 个释放场景通过。拒写最后一条终态事件时，无就绪事件、无初评，汇总使用仍受保护。接管时重新取得证明，未重发原任务。运行 `go test -count=1 ./internal/planner ./internal/persistence -run '^TestResetPlanValidation$|^TestResetReadinessIdentityAndExpiry$'` 通过。最终用 `uv run --no-project python scripts/check/project.py go` 和 Linux 下的 `go test -race -count=1 ./cmd/platform` 复验通过，后者使用预编译的测试二进制执行。单独运行时跳过仅供接管子进程使用的 `TestTakeoverChild`。破坏解除记录中的证明摘要或删除就绪事件后，恢复扫描均能发现异常。未在真实机器执行重置，正式入口仍拒绝此类计划。

<a id="case-exp-0093"></a>

### CASE-EXP-0093 PG-08.4 缺失重置操作时终态可能跳过释放校验

[排查思路 · 挂载、重置、机器就绪](#diag-5)

用 `rg -n 'terminalProofSQL|releasedRunSQL' internal/persistence` 核对正式恢复和初评路径。原条件只检查表中已有的重置操作。冻结计划要求重置但该操作缺失时，已有终态和释放时间可能通过校验。共享释放条件现在要求这类计划至少保有原重置操作，并继续核对其挂载回执、就绪事件和证据解除记录。

在隔离 PostgreSQL 中将已完成 Run 的重置操作改为无法识别的类型，确认恢复扫描将其列为终态证据不全。通过 Linux 竞态测试的正常释放、中断接管子例及计划预检，也通过 `uv run --no-project python scripts/check/project.py go`。

<a id="case-exp-0094"></a>

### CASE-EXP-0094 PG-08.5 回放输入校验遗漏能力版本和产物身份

[排查思路 · 回放、录制、采样](#diag-4)　[TestReplaySampleAdmission](../cmd/platform/replay_integration_test.go)

核对 checkReplaySample 与 HasReplaySample 时发现，前置录制只比较能力 ID，录制产物的归属查询只比较存储键。若存储键被多条登记共用，归属可能取到另一份登记。现按完整能力引用及文件 ID 和版本校验。Go 工程检查及 go test -count=1 ./internal/bootstrap ./internal/persistence 通过，回归用例验证录制 v2 被拒绝、v1 可用。

复核迁移 003 后确认当前表对 body_key 有唯一约束，共用存储键不是当前数据库允许的状态。按文件 ID 和版本查归属是为了直接对应指定产物。已在隔离 PostgreSQL 18 上执行 go test -count=1 -v ./cmd/platform -run '^TestReplaySampleAdmission$'，验证原项目成功、跨项目和不存在的版本拒绝。

<a id="case-exp-0095"></a>

### CASE-EXP-0095 PG-08.5 回放报告未标识目标侧业务证据缺口

[排查思路 · 回放、录制、采样](#diag-4)

用 rg 核对 evaluation/worker.go 的 TrafficRule。既有规则可判定 HTTP 响应状态匹配，但把业务维度标为不适用，遗漏商城目标写入尚未核实的状态。沿用现有业务维度标记未验证，保留 HTTP 判定及原执行状态。运行 go test -count=1 ./internal/evaluation ./internal/runtime ./internal/persistence 通过。新增用例确认 HTTP 匹配时业务仍为未验证。

<a id="case-exp-0096"></a>

### CASE-EXP-0096 PG-08.5 多步回放可因部分匹配误判完整效果

[排查思路 · 回放、录制、采样](#diag-4)

以 rg 核对 trafficEvaluationInputs 和 TrafficRule。旧聚合仅累加已返回的计数，计划中的回放步骤未留下结果时，其他步骤的匹配记录仍可能满足 HTTP 通过条件。现在从冻结计划统计未取得可核对结果的回放步骤，映射为 missing_steps。运行 go test -count=1 ./internal/evaluation ./internal/persistence ./internal/runtime，回归检查确认有 HTTP 匹配且缺少一步时，效果为未验证。

<a id="case-exp-0097"></a>

### CASE-EXP-0097 PG-08.5 复制 Python 解释器后标准库定位失效

**排查思路**　在原路径和复制路径分别检查 sys.prefix 与标准库搜索路径。解释器可启动但 import 失败时，先查相对目录结构，再考虑缺包。

在隔离 Linux 目录复现 Executor 的工具复制行为。用 env -i 启动复制后的 Python 并仅指定 PYTHONPATH 时，启动报 ModuleNotFoundError: No module named encodings。解释器位置移出原安装后，编译时前缀无法定位标准库。Provider 进程策略同时接受部署侧的 PythonHome 与 PackageDirectory，以 PYTHONHOME 和 PYTHONPATH 传给新进程。使用真实 DuckDB 1.4.4 重跑，生成的 comparison.json 核对出一个缺失键与一个重复键。Provider 测试同时验证左右输入分别绑定原操作和版本，脚本摘要不符时拒绝。

<a id="case-exp-0098"></a>

### CASE-EXP-0098 PG-08.5 对账结果缺少计数字段时会被解释为零

[排查思路 · 对账、造数、计数](#diag-10)

检查 ComparisonCollector 的结果解码时发现，普通 JSON 数值字段在缺失或为 null 时可能被处理成零，无法区分完整的零差异和部分结果。采集器改为要求完整计数并按明细复算，同时核对冻结键映射和原操作身份。执行 go test -count=1 -v ./internal/provider -run ^TestComparison，缺字段、空计数、计数矛盾、错操作、换映射、非法键、截断输出均被拒绝，合法样本以原 Attempt 的 result 槽发布。测试使用受控输出和发布替身，未通过正式 Run 执行。

<a id="case-exp-0099"></a>

### CASE-EXP-0099 PG-08.5 非法对账键类型被归为 Provider 错误

[排查思路 · 对账、造数、计数](#diag-10)　[TestComparisonPreviewPinsProjectArtifactVersions](../cmd/platform/data_comparison_preview_test.go)

隔离 PostgreSQL 执行 go test -count=1 -v ./cmd/platform -run ^TestComparisonPreviewPinsProjectArtifactVersions 时，非法键类型返回 field=provider。确切 Provider 的检查包装只会为 scenario.FieldError 保留字段位置。将映射与工作区错误改用该合同后，非法键类型返回 parameters.mapping，左右产物错误仍定位到各自槽位。重跑对账预检和回放准入均通过。

<a id="case-exp-0100"></a>

### CASE-EXP-0100 PG-08.5 DuckDB 正常退出但 Executor 未找到结果文件

[排查思路 · 上传、产物、文件](#diag-17)　[TestLinuxComparisonRun](../cmd/platform/data_comparison_integration_linux_test.go)

在隔离 Linux 委派 cgroup 和 PostgreSQL 运行 TestLinuxComparisonRun 时，初评报 comparison_output_invalid。Executor 从 outputs 目录读取声明的结果，策略原先让 Python 写在工作目录根部。改为明确写入 outputs/comparison.json，正式 API 复验能采集并登记差异文件，报告识别一个缺失键和一个重复键，原提交键复用同一个 Run，两份输入使用均释放。

<a id="case-exp-0101"></a>

### CASE-EXP-0101 PG-08.5 对账输入只能通过测试夹具登记

[排查思路 · 对账、造数、计数](#diag-10)　[TestLinuxComparisonRun](../cmd/platform/data_comparison_integration_linux_test.go)

检查 transport/samples.go 的 RegisterSamples 和 TestLinuxComparisonRun，发现正式服务缺少 comparison-jsonl@v1 的上传和查询入口，隔离验收直接调用 Publisher。复用已有版本化样本路由，增加 comparison-datasets、原字节校验和较小的上传上限。执行 go test -count=1 -v ./internal/transport -run ^TestComparisonDataset，8 项格式与边界校验通过。Linux 正式 API 测试验证相同上传键复用版本、不同内容冲突、跨项目追加失败、重复属性拒绝，以及实际上传后执行对账和出报告。

<a id="case-exp-0102"></a>

### CASE-EXP-0102 PG-08.5 发布版 Console 的代理未放行 JSONL 数据集

[排查思路 · 重复字段、重复计、大小写](#diag-3)

用 rg -n comparison-datasets 对照 Vite 配置和 Go 二进制内置的 console-local.nginx.conf。开发代理有 JSONL 路由，Nginx 的原始 URI 匹配与二进制上传段仍只有 samples。补齐 JSONL 的精确 GET 和 POST 路由，同源与内容类型检查，限制 16 MiB 并流式转发。nginx -t 通过。真实 Chromium 测试先核对 403、415、413，再走上传、选择版本、冻结、执行和初评。首次浏览器测试定位到两个同名导航链接，将定位收紧后通过。

<a id="case-exp-0103"></a>

### CASE-EXP-0103 PG-08.5 上游发布部分样本时缺少显式放行合同

[排查思路 · 上传、产物、文件](#diag-17)　[TestLinuxGeneratorPartialScope](../cmd/platform/data_generator_integration_linux_test.go)

用 rg 核对 decideDependencies、ValidateRelationships 和 CompleteTrafficStep。旧逻辑只看上游成功或失败，无法同时表达原批未达标与已发布子集可用。增加命名输出范围条件，按原 Attempt 的已入账产物、业务键、条数及 after_terminal 放行，保留 after_success 语义。隔离 PostgreSQL、委派 cgroup 和真实 DuckDB 运行 TestLinuxGeneratorPartialScope，五组启动数量符合预期并验证了原终态到下游启动序号以及报告覆盖面。商城写入和实地只读查询未在该用例中执行。

<a id="case-exp-0104"></a>

### CASE-EXP-0104 PG-08.5 产物已发布但步骤写入失败后查不到报告

[排查思路 · 报告、证据、复盘](#diag-16)　[TestLinuxGeneratorPartialScope](../cmd/platform/data_generator_integration_linux_test.go)

Linux 隔离库运行 `TestLinuxGeneratorPartialScope/restart_generate`，触发器拒绝步骤终态后出现 `report_pending`，下一单返回 `503 run_recovery_in_progress`。写失败把任务标为待复核，原启动逻辑跳过该状态，且工作目录回收后无法还原自报条数。将生成清单与文件索引同事务保存，按原正常退出回执、文件及冻结意图重验。复跑造数与对比两个断点，原执行和对应证据各一条，均能查到报告。

<a id="case-exp-0105"></a>

### CASE-EXP-0105 PG-08.5 同版本 Python 包内容变更未被识别

**排查思路**　记录解释器实际加载的包路径，对照版本号和文件摘要。相同版本不同摘要说明安装内容漂移，重查版本号无法排除。

核对 ComparisonStrategy 和 GeneratorStrategy 时发现原绑定只固定解释器与脚本。把标准库及包目录摘要纳入冻结计划并在启动前复算。`go test ./integrations/... ./internal/provider` 覆盖同大小文件替换与旧绑定拒绝，隔离 Linux 运行实际 DuckDB 通过。执行期间仍须由部署保证只读。

<a id="case-exp-0106"></a>

### CASE-EXP-0106 PG-08.5 发布前中断及执行记录滞留

**排查思路**　以发布为界检查中断前是否写出正文、提交索引、关闭执行记录。没有可见产物时也要查临时文件与占用。　[TestLinuxGeneratorPartialScope](../cmd/platform/data_generator_integration_linux_test.go) · [TestRetireCompletedAttempts](../internal/executor/retire_linux_test.go)

原恢复路径依赖已登记产物，完成执行后也可能保留内存条目或原目录。隔离 Linux 库运行 `TestLinuxGeneratorPartialScope`，在造数和对比的产物登记与终态提交处分别强制失败。改为先查原正常退出回执，未登记时核验原工作目录补采，提交后按归属回收。四个断点复跑均无重复执行、重复证据或遗留工作目录。`TestRetireCompletedAttempts` 验证一万条模拟执行回收及读者保护。

<a id="case-exp-0107"></a>

### CASE-EXP-0107 Python 依赖故障影响服务及重复读取

[排查思路 · 并发、名额、排队](#diag-13)　[TestLinuxComparisonRun](../cmd/platform/data_comparison_integration_linux_test.go)

初始化把可选工具缺失作为服务错误，且每次执行重复读取整棵依赖树。改为仅关闭相关新启动，保留控制和历史查询，Linux 按文件身份复用未变化的内容摘要。`go test ./integrations/...` 与 Linux `TestLinuxComparisonRun` 通过，覆盖错误目录类型、等长替换及缺包重启。

<a id="case-exp-0108"></a>

### CASE-EXP-0108 PG-09 异步受理和现场完成容易混淆

[排查思路 · 收单、准入、暂停](#diag-21)　[TestMiddlewareAssessment](../internal/provider/infra_middleware_test.go)

预检与部署各有独立 ID，预检成功可能没有可执行计划，部署响应丢失仍可能已执行。通过独立操作键、发送前复核及原句柄只读查询隔离这些状态。`go test ./internal/provider -run 'TestInfraMiddleware|TestMiddlewareAssessment'` 回环测试通过，覆盖建连后撤销、过期、断连、错绑和未知结果。尚未用真实 Infra 验收。

<a id="case-exp-0109"></a>

### CASE-EXP-0109 PG-08 压测数据集在控制台无法访问

[排查思路 · 负载、压测、窗口](#diag-7)

核对 `internal/transport/samples.go`、`config/console-local.nginx.conf` 与 Console 发现服务已支持 load-datasets，但代理未登记该路由，场景也无法选择压测样本。新增精确读写路径、原始文本大小与请求头限制，和录制、对账样本分开。同步造数和对比声明的主分类。运行 `uv run --no-project python scripts/check/project.py go` 和隔离 `comparison-real-console.spec.mjs` 通过，验证文本上传、追加版本和对账列表隔离。

<a id="case-exp-0110"></a>

### CASE-EXP-0110 T09 重评提交结果未知时误清请求键

[排查思路 · 报告、证据、复盘](#diag-16)　[TestReassessmentCommitUncertainty](../internal/transport/reassessment_status_test.go)

`POST /api/v3/runs/{id}/reevaluate` 的提交失败后回查路径可能同时返回写入未知和查询错误。运行 `go test -count=1 -v ./internal/transport -run TestReassessmentCommitUncertainty`，修复前两例分别返回 404 和 409，Console 会清除原键。修复后 `internal/transport/run_reports.go` 优先识别写入未知，保留 503 和原键查回语义。四个分支通过，单独的不存在与冲突仍返回 404 和 409。路由测试注入组合错误，未实际中断数据库提交。

<a id="case-exp-0111"></a>

### CASE-EXP-0111 T09 部分录制证据不可用仍判汇总通过

[排查思路 · 回放、录制、采样](#diag-4)　[TestRecordingRequiresCompleteEvidence](../internal/evaluation/worker_test.go)

`internal/persistence/recording_completion.go` 累加全部录制条数，`internal/evaluation/worker.go` 过去按任一文件可读判断整体通过。运行 `go test -count=1 -v ./internal/evaluation -run TestRecordingRequiresCompleteEvidence`，修复前过期、缺失、损坏三例均被判通过。统一按全部证据核验后，三例均保留执行成功，效果及证据为未验证，全可读的对照例通过。原报告不回写。

当前工作树运行 `uv run --no-project python scripts/check/project.py go` 和 `uv run --no-project python scripts/check/doc_anchors.py` 通过。隔离 Console 真实代理用例通过，覆盖正常重评与报告版本查回。未执行真实商城带压、Infra 部署和模型对照验收。

<a id="case-exp-0112"></a>

## CASE-EXP-0112 报告版本、证据范围和翻页游标因查询参数解析不完整而改变

[排查思路 · 重复字段、重复计、大小写](#diag-3)　[TestVersionQueryScope](../internal/transport/version_query_test.go) · [TestDeleteReviewRejectsPartialVersionBeforeWrite](../internal/transport/version_query_test.go)

- 背景　回看历史报告、关联证据和复盘时需要保持指定版本，日志续读需要保持同一事件流。
- 命令　`go test ./internal/transport -run 'TestVersionQueryScope|TestDeleteReviewRejectsPartialVersionBeforeWrite'`。
- 输出　修复前分两批复现 11 和 5 个无效请求仍进入存储，空版本传入默认查询，重复版本取第一个，错误编码可能丢失报告限制。修复后上述请求均返回 400，复盘删除也在写入前拒绝损坏的版本参数。
- 原因　Go 的 URL.Query 会忽略解码失败的参数，Values.Get 只返回首值。存储层用空版本表示首版，用空报告引用表示整批查询。
- 解决方案　入口先检查完整解析结果、允许的参数和唯一性，再区分省略与显式指定。项目 Go 检查和隔离 Console 真实比较流程通过。

<a id="case-exp-0113"></a>

## CASE-EXP-0113 补证提交后漏掉唤醒导致后台停等

[排查思路 · 补证、释放、回收](#diag-15)　[TestReplaySampleAdmission](../cmd/platform/replay_integration_test.go)

- 背景　核对请求已经提交，启动扫描未看到新记录，提交方未发出唤醒。
- 命令　隔离 PostgreSQL 18 下执行 `go test ./cmd/platform -run '^TestReplaySampleAdmission$' -count=1`（本次在 Windows 交叉编译 Linux 测试二进制后于 WSL 执行）。
- 输出　首次扫描模拟漏读后，原实现等待 6 秒仍为 `unexpected releases: []`。修复后 3.29 秒通过，原截止时间不变，释放回调一次。
- 原因　成功读取空集合后工作协程仅等待通知或进程退出。
- 解决方案　保留即时通知，空闲 3 秒复查未完成核对，从 PostgreSQL 原记录接手，沿用受理预算。

<a id="case-exp-0114"></a>

## CASE-EXP-0114 写操作在重复请求头下错误选取幂等键

[排查思路 · 同键、幂等、重复发送](#diag-2)　[TestAmbiguousWriteKey](../internal/transport/write_identity_test.go)

- 背景　同一请求可能携带多个键，代理也可能合并为逗号分隔值。
- 命令　`go test ./internal/transport -run TestAmbiguousWriteKey`。
- 输出　修复前四个入口共 12 个异常样例均调用服务并得到 202。修复后均为 400 且服务调用为零。单键正常。
- 原因　Header.Get 仅读取首值，合并值则被当作新键。
- 解决方案　新建、取消、补证和重评统一校验键的唯一性、长度及编码。

<a id="case-exp-0115"></a>

## CASE-EXP-0115 取消结果未知被查回冲突覆盖

[排查思路 · 停止、取消、超时](#diag-12)　[TestCancelUnconfirmedPrecedesConflict](../internal/transport/write_identity_test.go)

- 背景　取消尚未确认持久化，复查错误同时携带冲突信息。
- 命令　`go test ./internal/transport -run TestCancelUnconfirmedPrecedesConflict`。
- 输出　两种复合错误曾返回 409，修复后返回 503 和原 Run 标识，单独冲突仍为 409。
- 原因　取消路由先匹配幂等冲突。
- 解决方案　优先处理停止未确认和执行写入未知，保留待核对状态。

<a id="case-exp-0116"></a>

## CASE-EXP-0116 预览与提交可能混淆普通新建和原样重发

[排查思路 · 同键、幂等、重复发送](#diag-2)　[TestPlanSourceBoundary](../internal/transport/plan_source_test.go) · [TestSubmissionExplicitRetry](../internal/transport/plan_source_test.go)

- 背景　刷新原计划时附带空覆盖，或提交时显式传空 `retry_of`，可能意外进入其他分支。
- 命令　`go test ./internal/transport -run 'TestPlanSourceBoundary|TestSubmissionExplicitRetry'`。
- 输出　修复前 9 个异常预览进入服务并返回 201，5 个异常提交进入服务并返回 202。修复后均在入口返回 400，服务调用为零。
- 原因　结构体解析将空值视作未提供，允许大小写别名和后值覆盖，丢失来源字段是否出现的信息。
- 解决方案　逐项解析顶层字段，核对确切名称、唯一性、非空值及来源互斥，普通提交省略重发来源。

<a id="case-exp-0117"></a>

## CASE-EXP-0117 计划保存无法确认时误报来源不存在

[排查思路 · 模板、场景、参数](#diag-18)　[TestPlanSourceBoundary](../internal/transport/plan_source_test.go)

- 背景　计划提交结果未知后按计划 ID 查回，底层未查到行。
- 命令　`go test ./internal/transport -run TestPlanSourceBoundary`。
- 输出　普通预览和重发刷新均曾返回 404，修复后均返回 503 且无 Location。确实缺失来源时仍返回 404。
- 原因　存储异常同时包装计划不可用和查无记录，路由按底层错误判断。
- 解决方案　优先识别计划持久化无法确认，保留原有来源缺失和世代变更分支。

<a id="case-exp-0118"></a>

## CASE-EXP-0118 重发来源与计划不匹配时缺少字段定位

[排查思路 · 同键、幂等、重复发送](#diag-2)　[TestRetrySubmissionDiagnostics](../internal/transport/plan_source_test.go) · [TestReplaySampleAdmission](../cmd/platform/replay_integration_test.go)

- 背景　正式提交时找不到来源 Run 会被标为计划不存在，来源或执行条件冲突只返回通用错误。
- 命令　`go test ./internal/transport -run TestRetrySubmissionDiagnostics`，隔离 PostgreSQL 18 运行 `TestReplaySampleAdmission`。
- 输出　修复后能区分两类 404。错误原计划引用返回 422 与 `source_plan_id`，场景、版本或执行摘要不同各自返回对应字段。隔离库流程通过。
- 原因　来源查询和计划查询共用底层查无记录错误，比较时丢失差异位置。
- 解决方案　来源查询与事务复核使用相同错误分类，按原计划、场景及执行条件返回字段名，不回显冻结值。

<a id="case-exp-0119"></a>

## CASE-EXP-0119 复盘引用在保存后重新排序

[排查思路 · 报告、证据、复盘](#diag-16)　[TestConsoleHistory](../cmd/platform/history_test.go)

- 背景　同一 Run 先关联 v2 后关联 v1，按固定复盘版本查回和导出，软删除后重复验证。
- 命令　Windows 下用 `GOOS=linux CGO_ENABLED=0 go test -c ./cmd/platform` 的等效 PowerShell 命令交叉编译，在 WSL 隔离 PostgreSQL 18 中运行 `./test -test.run '^TestConsoleHistory$' -test.v`。
- 输出　修复前回执为 v2、v1，查回和导出为 v1、v2。修复后保存、回看与导出顺序一致，软删除后仍可查看。重复引用清单或全部关联丢失返回 503，不存在的版本返回 404。
- 原因　原关系表不存位置，读取固定按标识排序，内连接还可能隐去缺失关联。
- 解决方案　在每版已有来源元数据保存顺序，与报告关系逐项核验。未保存顺序的旧版沿用原排序，不猜测提交顺序。

<a id="case-exp-0120"></a>

## CASE-EXP-0120 历史筛选条件解析失败后范围扩大

[排查思路 · 重复字段、重复计、大小写](#diag-3)　[TestConsoleHistory](../cmd/platform/history_test.go)

- 背景　复盘按 Run 筛选，演练历史按关键词和偏移量翻页。
- 命令　同一隔离库运行 `./test -test.run '^TestConsoleHistory$/history_filters' -test.v` 所覆盖的子测试。
- 输出　修复前 8 种无效查询有 7 种返回 200，一种返回 503。修复后全部返回 400，空关键词和有效 Run 筛选正常。项目 Go 检查和 Console 真实比较流程通过。
- 原因　URL.Query 丢弃解码错误，Get 默认只取首值，导致筛选缺失或偏移量变化。
- 解决方案　完整解析后校验允许的字段、唯一性和编码，复盘专用的 Run 标识不得为空。

<a id="case-exp-0121"></a>

## CASE-EXP-0121 上传原键查回时正文丢失或损坏被误报为导入服务不可用

[排查思路 · 上传、产物、文件](#diag-17)　[TestUploadRetryAvailability](../cmd/platform/replay_integration_test.go)

- 背景　独立上传已经登记，磁盘正文在原键重试前被删除或等长改写，索引仍显示可用。
- 命令　Windows 交叉编译 Linux 版 `go test -c ./cmd/platform`，在 WSL 隔离 PostgreSQL 18 运行 `./test -test.run '^TestUploadRetryAvailability$' -test.v`，另运行 `go test -count=1 ./internal/artifact ./internal/transport`。
- 输出　修复前 missing、corrupt 两项均返回 503 `sample_import_unavailable`。修复后这两项以及保留期届满和确认删除四项通过，重复查回保持单一版本，同键异内容仍返回 409。
- 原因　快速查回在发布与清理锁外读取原索引，校验错误直接上抛，已确认的正文异常未更新到可用状态。
- 解决方案　查回与清理串行。只对直接上传在确认异常后更新对应版本状态，更新成功再返回原引用。未知存储错误和状态更新未确认保留错误。运行产物仍需原始正文通过核验。

<a id="case-exp-0122"></a>

## CASE-EXP-0122 CLI 计划文件存在重复身份字段时仍可提交

[排查思路 · 上传、产物、文件](#diag-17)　[TestAmbiguousPlanNeverSent](../cmd/cli/response_test.go)

- 背景　预览回执或本地文件中同时出现多个计划 ID、世代或摘要，直接解码可能覆盖先前值。
- 命令　`go test ./cmd/cli -run TestAmbiguousPlanNeverSent`。
- 输出　修复前请求抵达测试服务，修复后 5 种歧义输入均在发送前被拒绝。
- 原因　结构体反序列化接受大小写别名和重复键。
- 解决方案　预览、计划读取与提交共用精确身份解析，额外的计划说明字段仍可保留。

<a id="case-exp-0123"></a>

## CASE-EXP-0123 CLI 重发回执和查询结果未完整核对来源

[排查思路 · 同键、幂等、重复发送](#diag-2)　[TestAmbiguousWritesNeverReplayOrPublishPartialReceipts](../cmd/cli/response_test.go) · [TestRejectCrossedReadResponses](../cmd/cli/response_test.go)

- 背景　原样重发返回旧批次，或查询命中错误报告版本、能力版本、场景对比侧、证据或评测批次。
- 命令　`go test ./cmd/cli -run 'TestAmbiguousWritesNeverReplayOrPublishPartialReceipts|TestRejectCrossedReadResponses'`。
- 输出　修复前错误回执进入标准输出。修复后读请求拒绝错配，重发收到旧 Run 时提示结果待确认且只发送一次。
- 原因　部分命令只校验 JSON 和 HTTP 状态，默认报告也未限定首版。
- 解决方案　逐项核对原请求身份。隔离联调对照了 Console 批次的 v1、v2 报告及证据，另验证同键提交查回。

<a id="case-exp-0124"></a>

## CASE-EXP-0124 CLI 事件续读未核对返回游标

[排查思路 · 补证、释放、回收](#diag-15)　[TestEventPageCursor](../cmd/cli/response_test.go)

- 背景　流版本正确但事件页乱序或游标与末条不符时，下一页可能漏读或重复。
- 命令　`go test ./cmd/cli -run TestEventPageCursor`。
- 输出　修复前错误页通过，修复后 10 个正反用例通过。真实服务按每页 3 条读取 9 条事件，末页游标与快照一致。
- 原因　原先只核对流版本和事件数组存在性。
- 解决方案　检查严格递增、页大小、空页和下一游标，错误响应不写入标准输出。

<a id="case-exp-0125"></a>

## CASE-EXP-0125 能力筛选异常时扩大结果且目录未说明停用原因

[排查思路 · 模板、场景、参数](#diag-18)

- 背景　能力目录、历史步骤和预览对同一版本的可用性提示不一致。
- 命令　`go test ./cmd/platform -run '^TestCatalog'`，Console 运行 `corepack yarn test:browser browser-tests/experiment/routes.spec.mjs`。
- 输出　修复前 `q=%zz` 丢掉筛选条件后返回 200，重复分类只取第一项。修复后异常查询返回 400，列表与单版本测试通过。
- 原因　宽松查询解析吞掉解码错误，目录只读布尔值，遗漏 Provider 声明及脚本不可用原因。
- 解决方案　校验参数并保留多标签交集，目录共用同一版本视图，Console 按实际绑定展示停用原因，Planner 继续检查具体目标。

<a id="case-exp-0126"></a>

## CASE-EXP-0126 再次复制配置误带上游 Run 身份

**排查思路**　沿原 Run、首次副本、二次副本依次看来源字段。首次复制正确而二次仍指向最初 Run，说明复制了来源元数据。　[TestDefinitionCopyProject](../internal/scenario/definition_test.go) · [TestConsoleHistory](../cmd/platform/history_test.go)

- 背景　从 Run 创建副本后，再复制该场景版本时只应记录直接来源。
- 命令　`go test ./internal/scenario -run TestDefinitionCopyProject`，隔离 PostgreSQL 执行 `TestConsoleHistory`。
- 输出　修复前同项目和跨项目复制都保留了上游 Run ID。修复后两种复制均通过，数据库回读和双版本对比通过，旧基线再次修订返回 409。
- 原因　Go 复制方法深拷贝完整定义后只更新了场景引用，遗留上游 Run ID。
- 解决方案　配置复制清除间接 Run 来源。显式从 Run 复制继续校验归属，同一场景追加修订继续沿用原来源。

<a id="case-exp-0127"></a>

## CASE-EXP-0127 场景保存与计划预览接受有歧义的 JSON

[排查思路 · 重复字段、重复计、大小写](#diag-3)　[TestScenarioWireLineage](../internal/transport/scenario_request_test.go) · [TestPlanSourceBoundary](../internal/transport/plan_source_test.go)

- 背景　同一请求中重复指定基线、目标或参数会改变实际生效的配置。
- 命令　`go test ./internal/transport -run 'TestScenarioWireLineage|TestPlanSourceBoundary|TestVersionQueryScope'`。
- 输出　修复前重复覆盖进入预览并返回 201，重复基线读取了最后一个版本。修复后非法请求返回 400，未调用存储或预览服务。
- 原因　普通结构体和映射解码会接受重复键，显式空来源也可能退化成普通新建。
- 解决方案　解码前核对各层键的唯一性、编码和来源字段，按精确版本读取。正例覆盖区分大小写的变量、零、false、合法空值和大整数。

<a id="case-exp-0128"></a>

## CASE-EXP-0128 冻结计划与收单对总时限的范围判断不一致

[排查思路 · 模板、场景、参数](#diag-18)　[TestStepDurationBoundary](../internal/planner/preview_test.go) · [TestPlanSourceBoundary](../internal/transport/plan_source_test.go)

- 背景　冻结成功后收单才发现总时限无法转换成 Go 时长，步骤时限也可能在计算截止时间时溢出。
- 命令　`go test ./internal/planner ./internal/transport -run 'TestStepDurationBoundary|TestPreviewServiceFreezes|TestPlanSourceBoundary|TestScenarioWireLineage'`。
- 输出　修复前 9223372036855 毫秒可冻结。修复后上界 9223372036854 可用，超出 1 毫秒的请求在入库或冻结前被拒绝。
- 原因　收单校验了毫秒转换上界，保存和预览只检查正数。Console 还遗漏了预览回执与用户所选时限及来源的核对。
- 解决方案　共用毫秒范围检查。Console 按本次覆盖、场景配置和服务默认的优先级核对时限和来源，回执不一致时阻止发起。

<a id="case-exp-0129"></a>

## CASE-EXP-0129 缺失模型预算上限被当成显式零值

[排查思路 · 费用、成本、计量](#diag-8)　[TestPlanSourceBoundary](../internal/transport/plan_source_test.go) · [TestScenarioWireLineage](../internal/transport/scenario_request_test.go)

- 背景　漏填模型上限可能意外暂停模型任务，空的步骤覆盖也可能被静默忽略。
- 命令　`go test ./internal/transport -run 'TestPlanSourceBoundary|TestScenarioWireLineage'`。
- 输出　修复前空模型预算对象和空上限可通过预览。修复后返回 400，合法的零次调用仍能保存和冻结。
- 原因　Go 数值字段的零值不能区分未提供与明确填写 0。
- 解决方案　解码前核对预算对象的 limit 和可选 pairs，并要求每个步骤的参数覆盖为对象。Console 保存和预览入口共享校验，留空时省略预算。

<a id="case-exp-0130"></a>

## CASE-EXP-0130 冻结后停用工具或收紧参数约束，旧计划仍通过启动复核

[排查思路 · 模板、场景、参数](#diag-18)

- 背景　普通预览检查能力声明，旧计划受理和重发刷新还需要按原版本核对当前约束。
- 命令　`go test ./internal/bootstrap ./internal/transport -run TestFrozen`。
- 输出　修复前工具停用、录制上限降至 20 秒、单位改为毫秒三个反例均返回成功。修复后拒绝三个反例，单独改变默认值仍可通过。两个 HTTP 入口均保留 422 的步骤和字段诊断。
- 原因　复核重建了工具执行参数并比对绑定，但缺少对 Provider 停用状态和原能力参数声明的检查，错误映射还丢失了字段。
- 解决方案　按原版本复查能力、工具和冻结参数，不引入新默认值。新启动与历史控制分开校验，保留查回和收尾路径。

<a id="case-exp-0131"></a>

## CASE-EXP-0131 非法取消请求关闭普通启动许可

[排查思路 · 停止、取消、超时](#diag-12)

- 背景　取消请求持久化前要先阻止新的启动，输入错误必须更早识别。
- 命令　`go test ./internal/runtime ./internal/transport -run 'TestInvalidCancellation|TestCancelInput'`。
- 输出　修复前非法理由可进入存储路径，修复后拒绝请求且原许可仍可领取。
- 原因　仅校验理由长度和空白，未拦截空字符及无效 UTF-8，结构体解码还会覆盖同名字段。
- 解决方案　入口精确校验字段和事件流版本，Runtime 在改变运行状态前再次校验文本。

<a id="case-exp-0132"></a>

## CASE-EXP-0132 Harness 退出与记录证据重复字段覆盖

[排查思路 · 重复字段、重复计、大小写](#diag-3)

- 背景　任务进入终态时，退出证据影响隔离释放，业务记录影响断言。
- 命令　`go test ./internal/provider -run 'TestHarnessExitEvidence|TestRecordEvidence'`。隔离 PostgreSQL 环境另跑 `TestHarnessTimeoutRetainsIsolation/duplicate_exit`。
- 输出　修复前后一个 true 覆盖前一个 false。修复后重启仍保留隔离，明确确认后才出报告，全程一次提交、一次取消。
- 原因　直接解码为 map 会覆盖同名键，大小写变体还可能被当成旧协议缺省字段。
- 解决方案　逐层核对字段名，退出证据有歧义时继续查原任务，业务记录歧义单独标记格式错误。

<a id="case-exp-0133"></a>

## CASE-EXP-0133 同一请求里的重复字段改变复盘引用和重评判据

[排查思路 · 重复字段、重复计、大小写](#diag-3)　[TestAmbiguousReassessment](../internal/transport/write_identity_test.go) · [TestConsoleHistory](../cmd/platform/history_test.go)

- 背景　报告版本和重评规则必须能唯一确定。
- 命令　`go test ./internal/transport -run TestAmbiguousReassessment`，隔离 PostgreSQL 下运行 `TestConsoleHistory/ambiguous_review`。
- 输出　修复前重复规则进入受理流程，重复引用返回 201，含空字符的事实说明返回 503。修复后这些请求返回 400。
- 原因　直接解码为结构体会按出现顺序覆盖同名值，也会匹配字段的大小写别名。
- 解决方案　在结构体解码之前逐层检查字段名、重复键和文本，保留 Go 客户端未提供必需清单时的兼容行为。

<a id="case-exp-0134"></a>

## CASE-EXP-0134 JSON null 被当成已发布的完整报告

[排查思路 · 重复字段、重复计、大小写](#diag-3)　[TestConsoleHistory](../cmd/platform/history_test.go)

- 背景　报告查询和复盘导出必须读取原版结构化结果。
- 命令　在隔离 PostgreSQL 下运行 `TestConsoleHistory/report_order/invalid_report_body`。
- 输出　修复前正文为 JSON null 时报告查询、复盘读取和导出均返回 200。修复后返回 503，多报告保存失败后复盘总数不变。
- 原因　jsonb 列的非空约束允许 JSON null，Go 解码到结构体时仍可得到零值。
- 解决方案　报告读取、复盘关联和导出前均检查正文的顶层类型，发现非对象时停止并回滚未完成的修订。

<a id="case-exp-0135"></a>

## CASE-EXP-0135 补证请求中的操作与回执序号有歧义

[排查思路 · 补证、释放、回收](#diag-15)　[TestReviewBeforeAdmission](../internal/transport/write_identity_test.go)

- 背景　补证只允许指向同一 Run 的一条明确回执。
- 命令　`go test ./internal/transport -run TestReviewBeforeAdmission`。
- 输出　修复前 6 个非法请求都到达受理服务，修复后均返回 400，服务调用次数为零。
- 原因　默认结构体解码允许同名键覆盖和大小写别名，未完整校验路径与说明。
- 解决方案　复用固定字段解码器，按原文校验操作标识和说明。

<a id="case-exp-0136"></a>

## CASE-EXP-0136 新键补证未核实原回执摘要与观测时间

[排查思路 · 补证、释放、回收](#diag-15)　[TestReplaySampleAdmission](../cmd/platform/replay_integration_test.go)

- 背景　新核对依据必须能回溯到同一条已入账观测。
- 命令　隔离 PostgreSQL 执行 `go test ./cmd/platform -run TestReplaySampleAdmission`。
- 输出　分别修改摘要、正文和事件时间时，修复前均返回 202，修复后均返回 422。
- 原因　原查询只检查摘要存在和时间范围。
- 解决方案　核验原回执结构，重算摘要并核对微秒级观测时间。原键同内容仍优先查回已受理记录。

<a id="case-exp-0137"></a>

## CASE-EXP-0137 核对结果可偏离原操作或截止时间

[排查思路 · 停止、取消、超时](#diag-12)　[TestReplaySampleAdmission](../cmd/platform/replay_integration_test.go)

- 背景　重启接手必须沿用原操作、预算和核对 ID。
- 命令　隔离 PostgreSQL 执行 `go test ./cmd/platform -run 'TestReplaySampleAdmission|TestHarnessManualReviewAfterRestart'`。
- 输出　修复前可写入不同操作的结论，受理事件失联时重试误报 Run 不存在。修复后拒绝错配结果，原键和原 ID 查回失联事件均返回 503。
- 原因　结束写入只检查待核对状态，查询未区分无受理记录和已受理但事件缺失。
- 解决方案　查回时核对请求与事件归属，结束前校验操作、截止时间和结果。相同结论可重复确认，冲突结论拒绝写入。

<a id="case-exp-0138"></a>

## CASE-EXP-0138 CLI 将不完整或错误的证据保存为成功下载

[排查思路 · 报告、证据、复盘](#diag-16)　[TestEvidenceTransfer](../cmd/cli/download_test.go)

- 背景　证据下载须与指定 Run、证据和报告版本对应。
- 命令　`go test ./cmd/cli -run TestEvidenceTransfer`。
- 输出　修复前 206、截断、超长、同长度不同内容及其他 Run 的元数据均未阻止保存。修复后拒绝以上响应，分块传输仍校验实际大小，已有文件保持原样。
- 原因　仅检查响应类型和复制错误，没有对照原索引。
- 解决方案　按相同查询参数读元数据和正文，校验状态、大小和 SHA-256，保留 409 与 410 诊断。

<a id="case-exp-0139"></a>

## CASE-EXP-0139 追加上传未核对返回文件身份

[排查思路 · 补证、释放、回收](#diag-15)　[TestUploadChecksRequestedFile](../cmd/cli/download_test.go)

- 背景　向原文件追加版本时，用户提供了文件 ID。
- 命令　`go test ./cmd/cli -run TestUploadChecksRequestedFile`。
- 输出　修复前返回另一文件 ID 时仍成功，修复后提示结果未确认且不输出错误回执。
- 原因　只检查 ID 和版本是否非空。
- 解决方案　比对指定文件 ID，检查版本为规范正整数。

<a id="case-exp-0140"></a>

## CASE-EXP-0140 上传请求包含冲突的文件头

[排查思路 · 上传、产物、文件](#diag-17)　[TestUploadRejectsAmbiguousHeaders](../internal/transport/run_evidence_test.go)

- 背景　三类上传共用二进制入口校验。
- 命令　`go test ./internal/transport -run TestUploadRejectsAmbiguousHeaders`。
- 输出　修复前重复头进入存储可用性检查并返回 503。修复后文件名重复返回 400，类型或编码不合规返回 415。
- 原因　读取首个头值会忽略后续值。
- 解决方案　导入前检查头数量，拒绝重复文件名、重复内容类型以及携带内容编码的请求。

<a id="case-exp-0141"></a>

## CASE-EXP-0141 CLI 跨项目复制继承原重置批准

[排查思路 · 挂载、重置、机器就绪](#diag-5)

- 背景　重置批准只适用于已登记的项目和机器。
- 命令　`go test ./cmd/cli -run TestCopy`。
- 输出　修复前跨项目副本保留原批准，重复来源字段也可进入复制。修复后同项目保留重置配置，跨项目清除，错误回执不输出。
- 原因　CLI 直接改写原始配置，未应用场景复制的重置规则，且普通 map 解码会覆盖重复键。
- 解决方案　核对原始对象与引用，按目标项目清除重置配置，校验新场景 ID、版本、项目与来源。

<a id="case-exp-0142"></a>

## CASE-EXP-0142 嵌套场景字段可通过大小写别名覆盖

[排查思路 · 重复字段、重复计、大小写](#diag-3)　[TestScenarioWireLineage](../internal/transport/scenario_request_test.go) · [TestPlanSourceBoundary](../internal/transport/plan_source_test.go)

- 背景　步骤、输入文件引用和模型配对都直接影响后续冻结结果。
- 命令　`go test ./internal/transport -run 'TestScenarioWireLineage|TestPlanSourceBoundary'`。
- 输出　修复前混用 id 和 ID、version 和 Version 或配对 a 和 A 均进入保存或预览。修复后返回 400，自定义参数大小写、零值和大整数仍能保留。
- 原因　原校验只约束顶层和少数特定字段，Go 结构体解码默认接受大小写别名。
- 解决方案　区分固定合同字段、输入槽名和自由配置，逐层校验，拒绝 null 目标覆盖。

<a id="case-exp-0143"></a>

## CASE-EXP-0143 事件页跳号导致续读遗漏

[排查思路 · 事件、日志、进度](#diag-22)　[TestEventPageCursor](../cmd/cli/response_test.go) · [TestContinuousEventPage](../internal/transport/version_query_test.go)

- 背景　同一事件流分页必须覆盖游标以后的连续事件。
- 命令　`go test ./cmd/cli ./internal/transport -run 'TestEventPageCursor|TestContinuousEventPage'`。
- 输出　修复前游标 4 后收到 5、7 仍能推进至 7，事件 6 无法从下一页补回。
- 原因　只核对递增关系和页尾游标，没有核对首条与相邻序号。
- 解决方案　服务端对照流末序号检查连续性与翻页标记，异常返回 503。CLI 独立拒绝跳号响应，保留原游标。

<a id="case-exp-0144"></a>

## CASE-EXP-0144 复盘导出无法区分清理与恢复点排除

[排查思路 · 重启、恢复、备份](#diag-14)　[TestReviewDownloadChecksCurrentFileAndKeepsPublishedResult](../internal/transport/retrospectives_test.go)

- 背景　导出需要保留历史报告结论，并说明引用正文当前是否可用。
- 命令　`go test ./internal/transport -run TestReviewDownloadChecksCurrentFileAndKeepsPublishedResult`。
- 输出　原先等待清理和恢复点排除均显示暂不可核验，超过保留期和确认删除均显示已到期。
- 原因　导出端没有区分文件索引中的清理、恢复和删除确认状态。
- 解决方案　按精确文件版本分别显示已知状态，测试同时断言原判定和引用仍保留。

<a id="case-exp-0145"></a>

## CASE-EXP-0145 复盘和重评入口漏检路径标识

[排查思路 · 报告、证据、复盘](#diag-16)　[TestVersionQueryScope](../internal/transport/version_query_test.go) · [TestDeleteReviewRejectsPartialVersionBeforeWrite](../internal/transport/version_query_test.go)

- 背景　路径标识和查询条件决定读取或修改的对象。
- 命令　`go test ./internal/transport -run 'TestVersionQueryScope|TestDeleteReviewRejectsPartialVersionBeforeWrite|TestReassessmentRunSelector'`。
- 输出　无效复盘编号可进入存储查询，评测列表会忽略多余的版本参数。
- 原因　只核验了版本查询或重评正文，遗漏路径和不支持的筛选条件。
- 解决方案　复用 validSelector 检查路径，重评与列表拒绝额外查询参数。

<a id="case-exp-0146"></a>

## CASE-EXP-0146 场景写入忽略 URL 中的来源和基线

[排查思路 · 报告、证据、复盘](#diag-16)　[TestScenarioWireLineage](../internal/transport/scenario_request_test.go)

- 背景　调用方将复制来源放入 URL，或同时提供相互矛盾的修订基线。
- 命令　`go test ./internal/transport -run TestScenarioWireLineage`。
- 输出　修复前新建返回 201 并丢失来源，修订仍按正文访问存储。
- 原因　场景写入只解码正文，没有检查额外查询条件。
- 解决方案　可写入口先检查查询串，再读取正文。复验返回 400，无存储调用。

<a id="case-exp-0147"></a>

## CASE-EXP-0147 场景历史跨筛选续读跳过结果

[排查思路 · 模板、场景、参数](#diag-18)　[TestConsoleHistory](../cmd/platform/history_test.go)

- 背景　切换项目或名称后带入旧边界。
- 命令　在隔离 PostgreSQL 运行 `go test ./cmd/platform -run TestConsoleHistory/scenario_cursor_scope`。
- 输出　修复前使用其他项目的版本作边界时返回 200 和空列表。
- 原因　查询边界时间时未应用列表筛选。
- 解决方案　两次查询共用项目和名称条件。复验不匹配时返回 409，合法分页覆盖相同时间戳及名称中的百分号。

<a id="case-exp-0148"></a>

## CASE-EXP-0148 CLI 接受不匹配的场景保存回执

[排查思路 · 对账、造数、计数](#diag-10)　[TestScenarioWriteReceipts](../cmd/cli/response_test.go) · [TestAmbiguousWritesNeverReplayOrPublishPartialReceipts](../cmd/cli/response_test.go)

- 背景　请求可能已经入库，客户端需要核对实际保存的场景和版本。
- 命令　`go test ./cmd/cli -run 'TestScenarioWriteReceipts|TestAmbiguousWritesNeverReplayOrPublishPartialReceipts'`。
- 输出　修复前错误首版、不同项目、缺失来源 Run、错误修订基线均返回成功。
- 原因　新建和修订未保留请求中的项目、来源与基线供响应核对。
- 解决方案　按写入类型核对回执。复验异常只请求一次，退出非零且不输出回执，正常新建和继承来源的修订通过。

<a id="case-exp-0149"></a>

## CASE-EXP-0149 提交不明时补写回执覆盖了工具原始错误

[排查思路 · 补证、释放、回收](#diag-15)　[TestReceiptRecoverySeparatesToolFailureFromCommit](../internal/runtime/recorded_dispatch_test.go) · [TestCaptureOverlapScheduler](../internal/runtime/capture_overlap_test.go)

- 背景　执行超时和回执提交不明可能发生在同一次调用中。
- 命令　`go test ./internal/runtime -run 'TestReceiptRecoverySeparatesToolFailureFromCommit|TestCaptureOverlapScheduler'`。
- 输出　复验已提交、确认缺失、冲突、查回不可用四种情况均只启动一次，只有确认缺失补写。录制与并行步骤测试通过。
- 原因　存储重试丢弃了工具错误，重置路径又保留了已经消除的写入错误。强制并行的预留检查早于回执查回。
- 解决方案　保留本次工具错误和原会话。提交不明先查原事实，冲突或查回失败时暂停。查回后再次核对并行预留。

<a id="case-exp-0150"></a>

## CASE-EXP-0150 进程重启后的回收绕过原工具绑定

[排查思路 · 重启、恢复、备份](#diag-14)　[TestRecoverOnlyThroughRetainedBinding](../internal/dispatch/recovered_test.go) · [TestRecoveryRequiresNativeRelease](../internal/runtime/traffic_recovery_test.go)

- 背景　恢复进程没有原启动会话，仍要核对原执行绑定后才能释放资源。
- 命令　`go test ./internal/dispatch ./internal/runtime -run 'TestRecoverOnlyThroughRetainedBinding|TestRecoveryRequiresNativeRelease|TestManualReview'`。隔离 Linux 环境复验 `TestLinuxGeneratorPartialScope`。
- 输出　失配和未确认回收的请求均未进入释放逻辑。造数与对比在发布前后四处中断的恢复用例通过。
- 原因　正式装配把本地执行器的释放和清理函数直接交给了恢复模块。
- 解决方案　恢复模块经 Dispatcher 按原 Provider、Executor 和绑定摘要找到保留的控制实现，再由 Provider 转换进程身份。步骤提交后才清理已发布的工作目录。

<a id="case-exp-0151"></a>

## CASE-EXP-0151 调用摘要一致时没有复核调用正文

**排查思路**　固定摘要字段，只改变调用正文。若仍通过，检查校验方是否重新计算摘要，还是只比较了两个外部声明值。　[TestHTTPLoadPreview](../cmd/platform/load_integration_linux_test.go)

- 背景　登记事件的动作被改动，原摘要仍与请求一致时，不应继续转发或确认关联回执。
- 命令　使用隔离 PostgreSQL 运行 `go test ./cmd/platform -run TestHTTPLoadPreview`。
- 输出　错置已登记的动作后，转发前检查和回执确认均返回冲突。还原原动作后查回成功。
- 原因　转发前只对比了登记摘要，查回时也没有核对原调用和回执的先后关系。
- 解决方案　按 UTC 统一时间，校验完整调用及事件归属。查回时在同一数据库快照中验证原调用先于回执，核对两份正文、摘要和观测时间。重置与挂载检查在转发前也核对原登记。

<a id="case-exp-0152"></a>

## CASE-EXP-0152 Harness 重评误收操作身份不匹配的迟到回执

[排查思路 · 对账、造数、计数](#diag-10)

- 背景　同一任务结束后可补齐原先缺失的输出，已受理的评测必须保持原快照。
- 命令　隔离 Linux 和 PostgreSQL 下运行 `go test ./cmd/platform -run TestHarnessTimeoutRetainsIsolation/late_success`。
- 输出　修复前将迟到查询回执的操作编号错置，仍读到了 invalid_format。复验错配输出未进入重评，修正后仅新键采纳，原键仍返回原评测。
- 原因　查询允许空尝试编号匹配其他尝试，且只提取了记录字段，未与原调用逐项核对。
- 解决方案　核对原尝试、任务、现场终态、登记调用和回执顺序。复用补证的时间和摘要校验，按受理时的序号限定范围。

<a id="case-exp-0153"></a>

## CASE-EXP-0153 评测和报告发布状态在不同读端判断不一致

[排查思路 · 报告、证据、复盘](#diag-16)　[TestConsoleHistory](../cmd/platform/history_test.go)

- 背景　报告版本有对应的正式评测，复盘固定引用该版本。
- 命令　隔离 PostgreSQL 运行 `go test ./cmd/platform -run TestConsoleHistory/report_order`。
- 输出　把第二版评测改为失败后，报告、评测列表、复盘保存与读取、导出均拒绝不一致记录。首版仍可读取。
- 原因　部分读取路径只验证了正文或版本，未核对评测是否完成。
- 解决方案　统一核对发布状态、首版标识、Run 与评测关联和正文类型。同键查回与报告范围内的证据查询使用相同条件。

<a id="case-exp-0154"></a>

## CASE-EXP-0154 证据查询没有核对产物的生成步骤

[排查思路 · 补证、释放、回收](#diag-15)　[TestLinuxComparisonRun](../cmd/platform/data_comparison_integration_linux_test.go)

- 背景　证据可从运行详情或固定报告版本访问，正文必须属于登记的产物来源。
- 命令　隔离 Linux、PostgreSQL、Python 和 DuckDB 环境运行 `go test ./cmd/platform -run TestLinuxComparisonRun/evidence_owner`。
- 输出　将输出引用改为上传的输入文件后，两种入口的元数据和正文请求都返回 404。原报告仍可读取。
- 原因　原查询只通过产物编号关联文件，缺少生成步骤、尝试和输出槽的校验。
- 解决方案　首版评测、重评和证据读取复用生成来源校验。单独保留没有生成尝试的 Run 级上传样本引用。

<a id="case-exp-0155"></a>

## CASE-EXP-0155 预览、提交和核对忽略额外来源，场景可保存无效版本引用

[排查思路 · 补证、释放、回收](#diag-15)　[TestExactPlanAndSubmissionSelectors](../internal/transport/plan_source_test.go) · [TestPlanSourceBoundary](../internal/transport/plan_source_test.go)

- 背景　原样重发需要保留原 Run 关联。查询参数与路径或请求正文表达不同身份时，不能静默采用其中一份。
- 命令　运行 `go test ./internal/transport -run 'TestExactPlanAndSubmissionSelectors|TestPlanSourceBoundary|TestScenarioWireLineage|TestReconciliationRejectsConflictingQuery'` 和 `uv run --no-project python scripts/check/project.py go`。
- 输出　修复前，测试中仅在 URL 指定 retry_of 仍返回 202 并调用一次提交服务，四个含无效引用或目标的场景均写入成功。修复后，来源冲突返回 400，非法场景引用返回 422，未触发提交或保存。
- 原因　部分路由直接取路径或请求正文，未检查额外查询参数。嵌套版本引用只检查非空，覆盖映射只检查值的类型。
- 解决方案　预览、提交和补证只接收约定的正文与路径。能力版本、计划、Run 快照和核对结果仅按路径读取。复用精确标识校验，并保留用户参数的原始大小写与内容。

<a id="case-exp-0156"></a>

## CASE-EXP-0156 远端超时收尾期间的用户停止覆盖原主因

[排查思路 · 停止、取消、超时](#diag-12)

- 背景　Harness 等待超时，原任务接受停止后仍显示运行中。此时用户再次请求停止。
- 命令　在隔离 Linux 和 PostgreSQL 18 下执行 `go test -count=1 ./cmd/platform -run '^TestHarness(EndDecisionBeforeCleanup|TimeoutRetainsIsolation)$'`。Windows 执行 `uv run --no-project python scripts/check/project.py go`。
- 输出　修复前清理中的快照主因为空，迟到的停止使最终主因变成 `run_cancelled`。修复后超时优先和用户取消优先两组用例通过。重启后原超时主因可查，清理未确认时报告返回 409。远端仅收到一次启动和一次停止。
- 原因　取消受理只检查退出和回收回执，未识别先前因等待失败已发起的停止。整轮主因到发布终态时才写入。
- 解决方案　在原 Run 锁内核对是否仍有可中断步骤。最后一个可中断步骤因等待失败发起停止时，同事务记录调用和整轮主因。显式取消先发生时与停止意图一起保存取消主因。保留原清理和释放条件。联调用 HTTP 替身模拟远端，不代表真实模型验收。

<a id="case-exp-0157"></a>

## CASE-EXP-0157 并发已满时后继步骤漏计就绪后的等待时间

[排查思路 · 并发、名额、排队](#diag-13)　[TestReadyWhileWorkersBusy](../cmd/platform/readiness_linux_test.go)

- 背景　两个前驱都在运行，后继只依赖两者就绪。后继的 1 秒预算应从首次具备调度资格开始。
- 命令　在隔离 Linux、PostgreSQL 18 和 Harness HTTP 替身环境运行 `go test -count=1 ./cmd/platform -run '^TestReadyWhileWorkersBusy$'`，再执行 `uv run --no-project python scripts/check/project.py go`。
- 输出　修复前出现 `expired while queued=false starts=3 status=completed`。修复后只有两次启动，后继只写一次资格事件，无执行尝试，以 `deadline_exceeded` 跳过，整轮报告保留超时原因。
- 原因　调度循环收到就绪消息后只记录前驱标识。工作协程占满时，下一轮在判断调度资格前就退出了派发扫描。
- 解决方案　确认就绪后立即复用首次资格检查，按原预算记录截止，保留模型额度预留条件。工作协程空闲后按原截止判断能否下发。

<a id="case-exp-0158"></a>

## CASE-EXP-0158 历史报告的证据链接随产物索引变化

[排查思路 · 报告、证据、复盘](#diag-16)　[TestLinuxComparisonRun](../cmd/platform/data_comparison_integration_linux_test.go)

- 背景　运行产物的输出槽缺失，或文件版本与已发布报告不一致时，旧链接仍能读取正文，重评可能将错配文件作为有效证据。
- 命令　在隔离 Linux、PostgreSQL 18 和 DuckDB 环境执行 `go test -count=1 ./cmd/platform -run '^TestLinuxComparisonRun$'`，并执行 `uv run --no-project python scripts/check/project.py go`。
- 输出　修复前缺输出槽的元数据和错配版本的报告正文返回 200，重评快照标为 available。修复后不匹配的关联返回 404。还原原文件版本后，v1 与重新受理的 v3 均可下载，v2 保留 missing，正文仍返回 404。
- 原因　输出槽缺省时跳过了匹配。历史查询只查评测引用的证据 ID，重评直接采用当前产物版本。
- 解决方案　步骤输入依据、评测与证据读取核对完整生成来源。历史报告按指定版本的唯一文件引用读取，重评按原首版文件引用核对并固定缺项。

<a id="case-exp-0159"></a>

## CASE-EXP-0159 复盘接受了无法回读的报告，修订参数可能被忽略

[排查思路 · 报告、证据、复盘](#diag-16)　[TestConsoleHistory](../cmd/platform/history_test.go)

- 背景　Console 按验收维度展示和比较报告，复盘按原版报告生成 Markdown。保存成功后必须可以回读同一版内容。
- 命令　Linux 隔离 PostgreSQL 18 运行 `go test ./cmd/platform -run '^TestConsoleHistory$'`。Windows 运行 `uv run --no-project python scripts/check/project.py go`。
- 输出　修复前，引用错误维度的报告返回 201，仅在 URL 指定修订基线也返回 201。修复后前者返回 503 并回滚，后者返回 400。首版正文损坏时重评未受理，正常版本的顺序、软删除后回查和导出测试通过。
- 原因　保存时只核对报告是 JSON 对象，导出时才按结构读取。复盘写接口忽略查询参数。重评查询把异常发布记录过滤成尚未发布。
- 解决方案　发布、报告回读、重评和复盘共用结果解析与维度检查。复盘仅从正文接收业务字段。重评按原键优先查回，再区分尚未发布和已完成但报告损坏。

<a id="case-exp-0160"></a>

## CASE-EXP-0160 同键查回未核对原受理事件和计划关联

[排查思路 · 同键、幂等、重复发送](#diag-2)　[TestCommittedAdmissionAfterLostReply](../cmd/platform/admission_resolution_linux_test.go)

- 背景　受理已提交但响应丢失后，调用方只能用原键核对首次受理身份。
- 命令　在隔离 Linux、PostgreSQL 18 运行 `go test -count=1 ./cmd/platform -run '^TestCommittedAdmissionAfterLostReply$'`。
- 输出　修复前替换首条事件的请求 ID、改变请求受理时间或计划摘要均返回 202。修复后均返回 503，恢复记录后同键异内容返回 409，同内容返回原 Run，外部启动仍为一次。
- 原因　查回只比较提交内容与请求表摘要，没有验证请求与 Run、首条事件和计划的关联。
- 解决方案　以原请求为查询起点，核对受理信息并重算原始请求摘要。已有记录不一致时阻止新下发。

<a id="case-exp-0161"></a>

## CASE-EXP-0161 终态时间和主因错配仍允许释放与重发

[排查思路 · 同键、幂等、重复发送](#diag-2)　[TestCommittedAdmissionAfterLostReply](../cmd/platform/admission_resolution_linux_test.go) · [TestDeploymentRestore](../cmd/platform/restore_linux_test.go)

- 背景　进度、重发、恢复和评测共用运行释放证明。
- 命令　在隔离 Linux、PostgreSQL 18 运行 `go test -count=1 ./cmd/platform -run '^Test(CommittedAdmissionAfterLostReply|DeploymentRestore|ShutdownDuringAdmission)$'`。
- 输出　修复前释放早于结束、主因冲突、结束时间不一致都允许失败批次重发。修复后隐藏释放时间、拒绝重发并保持恢复隔离，原键仍可查回。恢复一致记录后通过。
- 原因　终态事件只核对类型和状态，释放时间只检查是否存在。
- 解决方案　共用条件增加终态主因、发生时间及释放先后检查。保留旧记录中双方均未填写主因的兼容行为。

<a id="case-exp-0162"></a>

## CASE-EXP-0162 重置前汇总输出错配与重启后挂载查询错配

[排查思路 · 挂载、重置、机器就绪](#diag-5)　[TestK6ResetReservation](../cmd/platform/reset_linux_test.go) · [TestK6ResetRelease](../cmd/platform/reset_release_linux_test.go)

- 背景　V3 重置须保护原压测汇总，机器就绪事件须能追溯两次独立的现场查询。
- 命令　在 Windows 运行 `go test -c -o platform.test ./cmd/platform`（GOOS=linux、CGO_ENABLED=0），在隔离 PostgreSQL 18、k6 v1.0.0 和委派 cgroup 中分别运行 `platform.test -test.run '^TestK6ResetReservation$'` 和 `platform.test -test.run '^TestK6ResetRelease$'`。
- 输出　修复前把挂载查询替换成重置查询，出现 `accepted reset query as mount confirmation`。修复后汇总输出错配时无重置意图、占用或下发，查询错配时恢复扫描保持隔离。预留测试和放行的 11 个子用例通过。
- 原因　重置前只关联产物版本和生产操作，漏核证据的输出槽。恢复扫描比对解除记录与就绪事件的摘要，未追溯两次查询。
- 解决方案　校验证据输出与产物生产槽一致。恢复时按原操作、句柄、请求和回执核对重置完成、挂载查询、就绪事件的先后，并校验挂载意图指向原重置。只读本地记录，不重发远端命令。

<a id="case-exp-0163"></a>

## CASE-EXP-0163 机器就绪后恢复扫描漏查启动回执与挂载观测

[排查思路 · 挂载、重置、机器就绪](#diag-5)　[TestK6ResetRelease](../cmd/platform/reset_release_linux_test.go)

- 背景　重置和挂载检查分别启动、分别查询。恢复时如原启动记录与外部任务不符，或现场观测偏离冻结预期，必须继续隔离。
- 命令　在隔离 PostgreSQL 18、k6 和委派 cgroup 中运行 Linux 测试二进制 `platform.test -test.run '^TestK6ResetRelease$/^ok$'`，再运行 `platform.test -test.run '^TestK6Reset(Reservation|Handoff|Release)$'`。
- 输出　修复前分别替换两条启动句柄、根卷 UUID 或健康状态，均出现 `released after changing`。修复后四种错配均保持隔离，另覆盖根卷 LVM 标记和挂载分类。恢复原记录后重新放行。
- 原因　恢复只追溯查询与就绪回执，遗漏启动意图、启动受理与原冻结挂载要求。
- 解决方案　复用启动事件匹配条件，核对两个任务各自的受理句柄、重置完成与挂载意图的顺序，按原计划复核根卷与挂载观测。一次读取当前重置步骤的记录供两次核对使用。回归期间并行测试曾耗尽 WSL 临时文件系统，换用磁盘临时目录重跑。Harness 重启补证曾超出测试等待时间，未放宽时限，调整查询后单项连续三次通过。

<a id="case-exp-0164"></a>

## CASE-EXP-0164 普通步骤回收证明缺失时仍显示已释放

[排查思路 · 补证、释放、回收](#diag-15)　[TestCommittedAdmissionAfterLostReply](../cmd/platform/admission_resolution_linux_test.go) · [TestReplaySampleAdmission](../cmd/platform/replay_integration_test.go)

- 背景　V3 要求失败重发、初评领取和恢复收单都先确认原操作已经回收或确实没有下发。已有收单键仍须能查回原 Run。
- 命令　在隔离 Linux 和 PostgreSQL 18 上执行 `platform.test -test.run '^Test(CommittedAdmissionAfterLostReply|ReplaySampleAdmission|DeploymentRestore)$'`，并运行 `uv run --no-project python scripts/check/project.py go`。
- 输出　修复前将已完成操作改回仅登记意图，或撤掉回执的回收确认，时间线仍显示释放且下一单占槽成功。修复后两项均保持隔离，同键仍可查回。失败 Run 缺少对应步骤结束事件时，原样重发预览返回 409，恢复事件后返回 201。隔离回归与 Go 检查通过。
- 原因　普通步骤完成时核对过回执，后续 Run 终态和恢复检查仅依赖步骤结束时间与整轮清理标志，未复核逐次操作的持久证据。
- 解决方案　首次终态事务与释放判断复用原操作事实，逐项核对步骤结束事件、操作身份、回收或明确未下发证明。保留未产生操作的到期路径，机器重置及挂载检查仍单独核对。

<a id="case-exp-0165"></a>

## CASE-EXP-0165 评测任务与终态事件或原重评请求脱节时仍能发布报告

[排查思路 · 报告、证据、复盘](#diag-16)　[TestEvaluationHandoff](../cmd/platform/evaluation_handoff_linux_test.go)

- 背景　V3 PG-06 要求首版评测身份来自终态事件，重评对应原受理请求，计算和发布使用同一份冻结输入。
- 命令　在隔离 Linux、PostgreSQL 18 上执行 `platform.test -test.run '^TestEvaluationHandoff$'`，并运行 `uv run --no-project python scripts/check/project.py go`。
- 输出　修复前不匹配的首版评测和无请求的重评都进入队列，改动规则仍能发布。修复后无来源任务不能领取，替换规则、输入、证据引用或撤掉释放证明均不能发布。重复发布首版后合法重评得到 v2，默认读取仍为 v1。15 项隔离集成测试与 Go 检查通过。
- 原因　恢复判断未关联终态事件中的评测 ID，后台只检查运行释放和任务状态，发布时未复核领取后的输入与来源。
- 解决方案　恢复核对同一 Run 的初评身份，扫描和领取重评时核对受理记录与首版报告。在发布事务内锁定运行和评测，复核冻结字段、来源及释放证明，再分配版本。历史缺少初评身份的终态记录保持隔离，不自动推断。

<a id="case-exp-0166"></a>

## CASE-EXP-0166 复盘原报告的评测身份漂移

[排查思路 · 报告、证据、复盘](#diag-16)　[TestConsoleHistory](../cmd/platform/history_test.go)

- 背景　固定版本的复盘和 Markdown 导出需保持原报告的评测来源，软删除后也应如此。
- 命令　在隔离 PostgreSQL 18 中运行 Linux 测试二进制 `platform.test -test.v -test.run '^TestConsoleHistory$'`。
- 输出　修复前替换同一报告的评测 ID 或规则版本，读取和导出均返回 200。修复后四个异常场景均返回 503，恢复原关联后再次导出返回 200。
- 原因　复盘只保存 Run、报告 ID 和版本，读取时直接使用报告当前关联的评测及规则。
- 解决方案　保存事务内锁定报告及评测，把服务端查得的评测 ID 和规则版本一并写入有序引用。回看和导出逐项核对。旧记录未保存这两项时仍按原引用读取，无法追溯保存当时的评测身份。

<a id="case-exp-0167"></a>

## CASE-EXP-0167 场景副本的配置正文与直接来源关联不一致

[排查思路 · 模板、场景、参数](#diag-18)　[TestConsoleHistory](../cmd/platform/history_test.go)

- 背景　PG-02 要求从历史 Run 创建副本、追加版本或再次复制时，保留正确的直接来源场景及版本。
- 命令　在隔离 PostgreSQL 18 上执行 Linux 测试二进制 `platform.test -test.v -test.run '^TestConsoleHistory$'`。
- 输出　删除来源关联后，修复前单版本读取仍返回 200。修复后读取、对比、再次复制均返回 503，改指其他有效版本同样拒绝读取。恢复原关联后对比返回 200。
- 原因　正文摘要未覆盖单独保存的来源列，历史版本读取只复核了自身标识和项目。
- 解决方案　在读取同一条版本记录时核对正文的 from 与两个来源列。无来源的普通场景允许两侧均为空，副本两侧必须一致。沿用原存储错误响应，不自动改写历史记录。

<a id="case-exp-0168"></a>

## CASE-EXP-0168 重评受理未核对首版报告的证据清单

[排查思路 · 补证、释放、回收](#diag-15)　[TestLinuxComparisonRun](../cmd/platform/data_comparison_integration_linux_test.go) · [TestEvaluationHandoff](../cmd/platform/evaluation_handoff_linux_test.go)

- 背景　PG-06 要求报告与评测使用同一批固定证据，正文缺失时保留原引用，已受理的重评按原键查回。
- 命令　在隔离 PostgreSQL 18、委派 cgroup 和 DuckDB 1.4.4 上执行 Linux 测试二进制 `platform.test -test.v -test.run '^TestLinuxComparisonRun$'`，并执行 `TestEvaluationHandoff`。
- 输出　修复前清空原评测的证据清单后新重评返回 202。修复后清空或替换清单均返回 503，不新增受理记录，原键仍返回 200。索引版本变化时原有缺口处理和历史报告读取按原合同通过。
- 原因　发布时检查了任务和数据库输入，却未对照结果中的证据 ID。重评直接使用评测表中的引用，未与首版报告相互核对。
- 解决方案　发布时逐项核对任务与结果的证据 ID 和顺序。新重评在幂等查回之后、固定证据之前核对已发布首版与原评测引用，区分清单不一致与正文缺失。

<a id="case-exp-0169"></a>

## CASE-EXP-0169 已保存压测窗口但监控页无法查看计数

[排查思路 · 负载、压测、窗口](#diag-7)

**背景与原因**　Run 已记录负载窗口，事件公开视图遗漏窗口与就绪引用，监控指标只消费离线注入。

**排查与修复**　用 `rg load_observation internal/persistence internal/transport` 对照写入与读取，发现公开事件缺少对应分支。增加按字段投影和按步骤、尝试关联的只读窗口表。缺测、零流量和无响应分别显示。

**复验**　`go test ./internal/transport` 与 Console 的 `yarn test:browser browser-tests/experiment/closure.spec.mjs -g monitor`，覆盖计数、缺测、私有字段隔离与步骤切换。商城实测另验。

<a id="case-exp-0170"></a>

## CASE-EXP-0170 PG-09 远程部署仍在执行时查询回执无法入账

[排查思路 · 补证、释放、回收](#diag-15)

**现象与原因**　查询返回 running，Provider 同时标记清理待办。未退出的执行与清理待办互相冲突，导致回执无法通过持久化校验。

**修复与复验**　仅在确认退出且仍需清理时标记 CleanupPending。使用临时 PostgreSQL 设置 PG_V3_TEST_DATABASE_URL，运行 `go test ./cmd/platform -run '^TestMiddlewareLedger$' -count=1 -v`。normal 分支验证一次部署、重新装配后两次查询，先运行中再退出，均不自动释放占用。disconnect 分支验证响应丢失后不猜 ID、不重复部署。

<a id="case-exp-0171"></a>

## CASE-EXP-0171 PG-09 单独登记 Infra 后未接管原任务

[排查思路 · 补证、释放、回收](#diag-15)

**背景与定位**　用 `rg 'preview.Harness|dispatch.New' cmd/platform/recording_linux.go` 检查执行装配，发现仅有中间件登记时会提前返回。启动扫描也没有处理中间件操作，无法查回已入账部署。

**修复与复验**　将中间件接入公共 Dispatcher，控制查询独立于启动开关。临时 PostgreSQL 下运行 `go test ./cmd/platform -run '^TestMiddlewareLedger$' -count=1 -v`。automatic_timeout 输出步骤超时，重启后识别一个待核对 Run，按原 ID 收到完成回执，部署写入次数保持一次。startup_disconnect 和 startup_drift 验证无句柄或绑定变化时不会补发或查错现场。

<a id="case-exp-0172"></a>

## CASE-EXP-0172 Infra 预检实例名相同但角色目标发生变化

[排查思路 · 模板、场景、参数](#diag-18)

**背景和定位**　通过 `rg 'middlewareAssessment|middlewareMatch' internal/provider/infra_middleware.go` 定位到预检只检查实例集合、执行顺序与到期时间。相同实例名下若角色或执行单元换机，原逻辑仍可给出可执行结论。远端成功也未区分必需检查证据是否完整。

**修复和复验**　比对原始角色、机器登记摘要和冻结单元，保留预检计划摘要供部署回查。使用隔离 PostgreSQL 执行 `go test ./cmd/platform -run '^TestMiddlewareLedger$/^automatic_(wrong_machine|changed_hash)$' -count=1`。预检错机时部署写入为零，部署记录摘要变化时结果为 binding_changed，不释放占用。

<a id="case-exp-0173"></a>

## CASE-EXP-0173 依赖条目齐全但顺序错误仍通过

[排查思路 · 并发、名额、排队](#diag-13)　[TestOrderContextPair](../cmd/platform/order_context_linux_test.go)

**定位**　PG-11 的普通下单任务要求按顺序提交源码依据。原包含判据只检查各标识是否出现，交换锁库存与地址查询也能通过。

**修复和复验**　有顺序要求的目标显式登记 `exact-sequence-v1`，保留旧规则的包含语义。执行 `go test ./internal/evaluation -run 'TestSequence' -count=1` 核对乱序、增减、重复和重评失败不修改原规则。按施工手册 PG-11.1 运行 TestOrderContextPair，检查两次远端成功仍得到不同的独立评分。

<a id="case-exp-0174"></a>

## CASE-EXP-0174 Harness 原任务有轨迹，练兵场报告没有追踪入口

[排查思路 · 评分、配对、轨迹](#diag-9)　[TestOrderContextPair](../cmd/platform/order_context_linux_test.go)

**背景和定位**　Harness 客户端在任务顶层返回 trace。原 Provider 只从 result 提取消耗与判据，导致报告无法按该版轨迹追踪。任务 ID 和 Trace ID 的用途不同，不能互换。

**修复和复验**　终态查回且原句柄相符时单独提取 trace_id，不保存完整 trace。用 `go test ./internal/provider -run TestHarnessTrace -count=1` 核对无效、重复、缺结果的响应，用 TestOrderContextPair 核对 A/B 配对。Console 用 `corepack yarn test:browser experiment/progress.spec.mjs agent/workspace.spec.mjs` 验证进度、固定报告版本、旧版无轨迹和刷新后按原标识查询。实际 span 留存与费用不在该测试范围。

<a id="case-exp-0175"></a>

## CASE-EXP-0175 报告可读但保存与查回指标基线返回 403

[排查思路 · 报告、证据、复盘](#diag-16)　[TestConsoleBaselineRoutes](../config/console_baseline_test.go)

**背景与原因**　Go 已注册三条基线路由，Console 本机 Nginx 与 Vite 代理缺少对应方法、路径和查询参数。直接测 Go 或拦截请求不能验证代理。

**修复和复验**　按指标类型限定 window，保留来源和内容类型检查。执行 `go test ./config -run TestConsoleBaselineRoutes -count=1` 和 Console 的 `node --test tests/experiment-proxy.test.mjs`。在隔离 PostgreSQL 与 Nginx 使用浏览器分别对 v1、v2 保存和查回，三个请求均为 200。跨源保存与附加参数查回均为 403。

<a id="case-exp-0176"></a>

## CASE-EXP-0176 Console V3 正式代理、运行准入与样本对账联调

[排查思路 · 对账、造数、计数](#diag-10)

**背景**

Console 的实验平台页面按相对路径请求 `/console/experiment-v3/`。开发环境 Vite 转发到本机 API，发布静态文件不会带上 Vite。Infra 普通静态站点也不会自动生成实验平台专用代理。仅部署二进制、检查首页或者只查运行列表均不足以验收。

**命令与现场**

以下由实验平台主机上的普通用户执行。先通过发布流程提供数据库、制品目录、恢复代次和预览绑定，并配置 `PROVING_GROUND_CONSOLE_ORIGIN=http://127.0.0.1:4287`。新环境需在服务停止、准入暂停时初始化数据库。发布构建必须按发布清单和独立验收身份开放准入，不得用开发命令跳过。不要把数据库连接串写入工单。

```bash
curl -sS -i http://127.0.0.1:8095/readyz
curl -sS -i 'http://127.0.0.1:4287/console/experiment-v3/runs?q=&offset=0'
```

隔离环境已初始化数据库、未配置预览时，历史列表 HTTP 200，就绪接口 HTTP 503，错误码 `v3_not_initialized`。补齐预览后就绪接口返回以下内容。

```json
{"status":"ready","intake":{"paused":false,"pause_confirmed":false,"admission_pending":false,"recovery_pending":false,"busy":false}}
```

第一次浏览器提交到达执行阶段，报告显示 `step_not_dispatched` 和 `comparison_evidence_unavailable`。WSL 进程位于 `/non-systemd`，不在委派的用户资源组内。将隔离进程放入用户 scope，在专用空子组启用 cpu、memory、pids 控制器后，DuckDB 对账完成。不得关闭执行隔离。复跑须用新的隔离库和制品目录，测试断言初始样本为空，不能清空生产历史。

**解决与复验**

使用同一次构建的服务端和代理配置。将 PLATFORM 设置为已验收的二进制绝对路径，CONSOLE_DIST 指向 Console 构建产物的绝对目录。以下在本机尚未启动专用代理时执行，保留打印的 prefix 供后续停止该代理。已有代理由运维配置管理更新。

```bash
set -eu
test -x "${PLATFORM:?}" && test -r "${CONSOLE_DIST:?}/index.html"
prefix=$(mktemp -d)
printf 'prefix=%s\n' "$prefix"
mkdir "$prefix/logs"
ln -s "$CONSOLE_DIST" "$prefix/console"
"$PLATFORM" --print-console-nginx > "$prefix/console.conf"
nginx -p "$prefix/" -c console.conf -e stderr -t
nginx -p "$prefix/" -c console.conf -e stderr
```

在浏览器所在工作站通过已授权的 SSH 连接访问同一回环入口。使用 `ssh -N -o ExitOnForwardFailure=yes -L 127.0.0.1:4287:127.0.0.1:4287 "$EXPERIMENT_HOST"` 后打开 `http://127.0.0.1:4287/console/`。本机联调不需要隧道。该代理仅覆盖实验平台，不承接其他控制台菜单。不要将它直接公开或伪造 Origin。

正式代理普通 API 原先只等 30 秒，开发代理和上传允许 180 秒。统一上游读取等待为 180 秒，保留 Origin、Idempotency-Key 和禁止自动重发。重新构建后导出配置，nginx -t 通过。在空隔离环境中从 Console frontend 目录运行以下用例。

```bash
node --test tests/experiment-proxy.test.mjs
testdir="$PWD/browser-tests/experiment"
cfg=$(mktemp -d)
export CONSOLE_EXPERIMENT_TEST_DIR="$testdir"
cat > "$cfg/playwright.config.cjs" <<'JS'
module.exports = {
  testDir: process.env.CONSOLE_EXPERIMENT_TEST_DIR,
  use: { baseURL: "http://127.0.0.1:4287" },
  timeout: 90000,
  expect: { timeout: 10000 }
}
JS
PG_V3_REAL_COMPARISON=1 node node_modules/@playwright/test/cli.js test \
  --config "$cfg/playwright.config.cjs" comparison-real-console.spec.mjs --workers=1
```

本次使用独立 Playwright 配置将 baseURL 指向上述 4287 入口，真实浏览器结果为 `1 passed (9.5s)`。已覆盖跨域拒绝、上传、保存、预览、运行、报告、复盘、删除和归档下载。未开启真实机器写入。上线前还要在部署现场执行 Infra 的 TestExperimentConsole，核对后端准入与正式代理返回的页面字段。

<a id="case-exp-0177"></a>

## CASE-EXP-0177 练兵场可预览但 Infra 拒绝中间件预检或机器重置

[排查思路 · 挂载、重置、机器就绪](#diag-5)

**背景**　V3 代理的浏览器请求与实验后端向 Infra 发出的请求是两个独立的 HTTP 调用。浏览器可以读到能力目录和冻结计划，不能据此判断控制器会接受后续 POST。

**排查命令**　在 Infra 仓库执行 `rg -n "HTTP_ORIGIN|8192" deployment_console/api/routes.py`，核对 `deployment_console/middleware/deployment/planning.py` 的 REQUIRED 和注册目录。实验平台执行 `go test ./internal/provider ./internal/executor ./internal/bootstrap ./cmd/platform`。准备隔离 PostgreSQL 后，再设置 PG_V3_TEST_DATABASE_URL 并运行 `go test -v ./cmd/platform -run '^TestMiddlewareLedger$' -count=1`，检查确实运行且没有跳过。

**输出**　调用 Infra 的 Application.route，使用测试存储和真实 normalize，省略 Origin 返回 403，设置与配置一致的来源并提供完整 Redis 实例后返回 202。旧模拟端点没有校验请求头，旧样例也缺少 version、mode、distribution。

**原因与修复**　Infra 专用 HTTP 通道在 POST 时使用部署登记的控制端 origin，去除尾斜杠。控制端地址须与 Infra 的 origin 一致，不能照搬练兵场浏览器地址。不要关闭 TLS 或来源校验。中间件请求按编码后字节数限制在 8192 以内，实例登记需提供 type、version、mode、distribution、role_bindings，不能直接传 credential_bindings。版本和角色以实际 Infra 目录为准。

**复验边界**　配置的 preflight_step 和 deployment_step 必须与页面输入一致，两步同目标且部署依赖预检成功。正式控制台本地验证通过，使用 pre 和 deploy 能保存并冻结计划。测试替代了远端机器和真实部署写入，现场还需确认 TLS 信任、控制器配置、机器登记与目标可用性。

<a id="case-exp-0178"></a>

## CASE-EXP-0178 部分绑定时能力目录仍允许选择未登记的目标

[排查思路 · 模板、场景、参数](#diag-18)　[TestCatalogContract](../cmd/platform/catalog_contract_test.go)

**背景**　仅登记 Infra 中间件的实验环境可以读取完整目录。原有页面仍提供 Harness、压测等场景入口，冻结计划才发现没有目标可解析。

**排查命令**　在实验仓库执行 `go test ./cmd/platform -run TestCatalogContract -count=1`。控制台 frontend 执行 `corepack yarn test:browser browser-tests/experiment/bindings.spec.mjs`。本地代理使用 `curl 'http://127.0.0.1:4287/console/experiment-v3/capabilities?offset=0&limit=100'`。省略分页参数会被 Nginx 白名单拒绝，返回 403，不能据此判断服务离线。

**结果**　在隔离 PostgreSQL 和本地 Nginx 下仅配置中间件，八个页面首个业务查询均返回 200。九项能力中两项中间件保留入口，另外七项显示未登记，直接打开 Harness 场景链接也提示重新选择。

**原因与修复**　目录只检查了部分工具的运行状态，缺少部署目标登记检查。列表和详情共用 unavailable_reason，页面保留参数与历史查询，阻止选择未登记能力。登记仅证明存在目标，具体项目、请求字段及运行环境仍须在预览与执行时校验。

<a id="case-exp-0179"></a>

### CASE-EXP-0179 实验平台中间件预览与执行权限

**排查思路**　页面报 option being selected is not enabled，而直接保存和冻结都返回 201。沿下拉项的 disabled 条件查权限映射，再单独验证提交被拒，避免为修预览而放开执行。

隔离环境登记项目 `infra`、目标 `vm`、步骤 `pre` 和 `deploy`，关闭 `middleware_execution`。页面曾报 `locator.selectOption: option being selected is not enabled`，直接提交场景和计划均返回 HTTP 201。目录混用了未登记与仅预览两个原因，页面也把执行限制应用到了预览操作。

实验平台和控制台需同步更新。未登记返回 `middleware_not_registered`，已登记且仅预览返回 `middleware_preview_only`。仅预览允许保存场景、冻结和回读计划，禁止发起运行。使用隔离数据库、本地代理和上述登记，在 frontend 目录复验，端口按本地代理调整。

```sh
LAB_CHECK_ORIGIN=http://127.0.0.1:4287 PG_V3_REAL_INFRA_PREVIEW=1 corepack yarn test:browser --config playwright.lab.config.mjs -g "registered middleware"
```

本地联调通过。回读前后执行按钮均禁用，未发出 POST /runs。

实验平台此前统一按 8192 字节限制 Infra 请求体，合法的大预检请求会在发送前被拦截。按 Infra 路由分别限制预检 65536 字节、部署确认 8192 字节。运行 `go test -count=1 ./internal/transport ./internal/provider ./cmd/platform`，三个包均通过，覆盖两个上限及各超出一字节的拒绝用例。
`。两项通过，覆盖两种引擎的切换拒绝、持续输出及停止等待。引擎使用接口替身。

<a id="case-exp-0180"></a>

## CASE-EXP-0180 模板步骤缺少独立实例和可追溯映射

[排查思路 · 模板、场景、参数](#diag-18)　[TestTemplateExpansionAndFreeze](../cmd/platform/template_integration_test.go) · [TestIndependentTemplateInstances](../internal/scenario/import_test.go)

**阶段 04 复查**　原校验只按步骤键查旧节点，改键后会被视作新增。现在同时按实例与原节点反查，禁止改键绕过。原冻结回执缺少模板来源与连接，现已同步返回。隔离库执行 `TestTemplateExpansionAndFreeze` 通过，浏览器对错误连线回执拒绝确认。

**背景与复现**　检查场景服务、正式路由及 Console 历史对照区，原实现只有整份复制，无法在现有草稿中追加同一组步骤两次。直接重用原键会触发重复步骤错误，只改键又会保留原数据与控制连接。

**处理与验证**　导入时一次性分配整组新键并同时改写依赖、输入和正常停止引用。保存前检查来源与实例内的重复节点。执行 `go test ./internal/scenario ./internal/runtime -run 'TestIndependentTemplateInstances|TestOutputFanoutIsRunScoped' -count=1` 通过。隔离 Linux 下 `TestLinuxGeneratorPartialScope/both_generated_imported` 核实了两侧消费各自的真实生产记录。

<a id="case-exp-0318"></a>

### CASE-EXP-0318 实验平台中间件预览与执行权限

**排查思路**　分开核对未登记和仅预览两种返回原因。保存、预览成功后再查实际运行入口，不能由计划可读反推目标有执行权限。

隔离环境登记项目 `infra`、目标 `vm`、步骤 `pre` 和 `deploy`，关闭 `middleware_execution`。页面曾报 `locator.selectOption: option being selected is not enabled`，直接提交场景和计划均返回 HTTP 201。目录混用了未登记与仅预览两个原因，页面也把执行限制应用到了预览操作。

实验平台和控制台需同步更新。未登记返回 `middleware_not_registered`，已登记且仅预览返回 `middleware_preview_only`。仅预览允许保存场景、冻结和回读计划，禁止发起运行。使用隔离数据库、本地代理和上述登记，在 frontend 目录复验，端口按本地代理调整。

```sh
LAB_CHECK_ORIGIN=http://127.0.0.1:4287 PG_V3_REAL_INFRA_PREVIEW=1 corepack yarn test:browser --config playwright.lab.config.mjs -g "registered middleware"
```

本地联调通过。回读前后执行按钮均禁用，未发出 POST /runs。

实验平台此前统一按 8192 字节限制 Infra 请求体，合法的大预检请求会在发送前被拦截。按 Infra 路由分别限制预检 65536 字节、部署确认 8192 字节。运行 `go test -count=1 ./internal/transport ./internal/provider ./cmd/platform`，三个包均通过，覆盖两个上限及各超出一字节的拒绝用例。

<a id="case-exp-0319"></a>

## CASE-EXP-0319 V3 第一批装配和恢复复查

[排查思路 · 重启、恢复、备份](#diag-14)　[TestHTTPLoadPreview](../cmd/platform/load_integration_linux_test.go) · [TestReplaySampleAdmission](../cmd/platform/replay_integration_test.go)

- 目录能检索工具，但部分执行装配只登记默认声明，错误工具也可能通过预检。按实现键枚举所有声明并检查执行器，分别冻结摘要。用 go test -count=1 ./internal/bootstrap ./internal/runtime 核对双声明、错误配对、输入变化与缺失的 Adapter 身份，修复后通过。
- 隔离库中移除旧专用服务夹具后，压测预览上传返回 503。将可写资产与执行启用分开，检查无执行服务与不支持计划均不能产生 Run。回放补证测试连续三次未释放，原因是夹具写死了工具身份和摘要，无法匹配冻结计划。改用该计划的原绑定生成正常回执，保留篡改拒绝断言。设置临时 PG_V3_TEST_DATABASE_URL，在 Linux 执行 go test -race -count=2 ./cmd/platform -run 'TestHTTPLoadPreview|TestReplaySampleAdmission'，两轮均通过。

<a id="case-exp-0320"></a>

## CASE-EXP-0320 录制 Adapter 重算时放过更高的字节阈值

[排查思路 · 回放、录制、采样](#diag-4)　[TestFrozenStartRecheck](../internal/bootstrap/frozen_start_test.go)

背景与复现：冻结 5000 字节后模拟 Adapter 返回 5001。运行 go test ./internal/bootstrap -run TestFrozenStartRecheck -count=1，修复前出现 accepted adapter drift :5001。

原因与修复：原逻辑用小于等于同时处理部署上限和意图一致性。现在先在部署副本中按原上限重算，再严格核对意图及限制字段。更宽的部署上限不改变本轮值，更窄则拒绝。复跑同一用例，目标变化、阈值偏移、超时与取消均按预期拒绝。

<a id="case-exp-0321"></a>

## CASE-EXP-0321 异步 HTTP 目标预检错误地要求本机工具

[排查思路 · 模板、场景、参数](#diag-18)　[TestHTTPTaskContract](../cmd/platform/http_task_linux_test.go)

在 Linux 临时库执行 go test -race ./cmd/platform -run TestHTTPTaskContract，计划预检曾返回 503。绑定缺少 RemoteIdentity，触发本机工具摘要校验。现由 TaskBinding 固定远端身份并对整份声明计算摘要。复验预检零网络请求，未登记目标在目录明确标记不可用。

<a id="case-exp-0322"></a>

## CASE-EXP-0322 远端任务误用录制评测与专用任务字段

[排查思路 · 回放、录制、采样](#diag-4)

运行 go test ./internal/contract ./internal/evaluation 及上述合同测试。直接加入 map 破坏了事实结构的可比较性，通用任务报告还曾沿用录制结论及专用身份。将可选证据映射通过指针保存，按通用任务规则生成报告，复验只保留已映射证据，任务身份与原操作匹配。

<a id="case-exp-0323"></a>

## CASE-EXP-0323 已退出的任务等待释放时仍可能收到停止

[排查思路 · 停止、取消、超时](#diag-12)　[TestHTTPTaskContract](../cmd/platform/http_task_linux_test.go)

执行 go test -race ./cmd/platform -run TestHTTPTaskContract/expired-cleanup 并配置隔离库。此前运行中与终态未释放返回相同值，等待超时会进入停止分支。现在区分两者，终态只查释放，复验启动一次、停止零次，保留本地超时。

<a id="case-exp-0324"></a>

## CASE-EXP-0324 远端分配任务 ID 后丢失启动应答

**排查思路**　先按提交键查服务端任务，再对照本地有无句柄。远端已有 ID 而本地无响应说明应答可能丢失，不能重新启动。　[TestHTTPTaskContract](../cmd/platform/http_task_linux_test.go)

在 Linux 临时 PostgreSQL 上设置 PG_V3_TEST_DATABASE_URL，运行 go test -race -count=2 ./cmd/platform -run 'TestHTTPTaskContract/server'。原逻辑仅接受远端句柄等于本地操作 ID，无法用原操作找回另一编号的任务。新增只读定位绑定和独立定位回执，核验归属后原子保存句柄。进程中断用例验证重启后只启动一次，查回错误归属不写入外部句柄。

<a id="case-exp-0325"></a>

## CASE-EXP-0325 未能定位远端任务时本地超时缺少持久化依据

[排查思路 · 停止、取消、超时](#diag-12)　[TestHTTPTaskContract](../cmd/platform/http_task_linux_test.go)

原恢复查询只读取停止调用上的失败原因。查不到任务时不能发停止，导致补证时可能遗漏本地超时。现将清理期查询的失败原因一起记录并在恢复时提取。隔离库执行 go test -race ./cmd/platform -run 'TestHTTPTaskContract/server-review'，验证先隔离再补证，远端释放后仍保留 task_wait_timeout。

<a id="case-exp-0326"></a>

## CASE-EXP-0326 跨版本复验将新版专属夹具复制给旧基线

[排查思路 · 报告、证据、复盘](#diag-16)

设置 PG_ARCH_BASE=8c6293d 和 PG_ARCH_HEAD=WORKTREE 后执行 uv run --no-project python scripts/check/project.py go。原脚本替换全部测试文件，造成旧生产代码与新版测试替身重复声明，旧版也没有新版复盘冲突和目录枚举接口。将新版专属测试拆到独立文件，只覆盖含必跑合同的源文件，保留旧版辅助函数。新增反例验证即使旧版存在同名测试，当前源文件缺失也必须失败。复验两端均运行 21 项合同，回执丢失事实一致。基线没有旧规则检查器，旧规则重放仍不可验证。

<a id="case-exp-0327"></a>

## CASE-EXP-0327 共用实现的工具在执行事件中无法区分

[排查思路 · 模板、场景、参数](#diag-18)　[TestHTTPTaskContract](../cmd/platform/http_task_linux_test.go)

背景与复现　两份 HTTP 任务声明共用同一实现。执行 go test -race ./cmd/platform -run 'TestHTTPTaskContract/tools' 并读取 runs 的 events，历史调用只有实现键和摘要，无法直接辨认工具声明。现从冻结绑定提取 tool 并核对原 Attempt，公开调用和回执均返回该声明。复验显式 v2 和继承 v1 的调用、回执及冻结计划一致，错误的 v99 在写入前被拒绝。

<a id="case-exp-0328"></a>

## CASE-EXP-0328 原工具已移除时重启后的 Run 停在已受理

[排查思路 · 重启、恢复、备份](#diag-14)　[TestHTTPTaskContract](../cmd/platform/http_task_linux_test.go)

在隔离 Linux PostgreSQL 执行 go test -race -count=2 ./cmd/platform -run 'TestHTTPTaskContract/tools-missing'。两次均出现 status=accepted released=nil。Dispatcher 拒绝替代控制路径后，恢复器仅记录错误，未更新可见状态。现在按原控制绑定缺失错误标记待核对，保留原占用。原工具恢复后通过显式补证只查询一次，未向替代工具发送请求。

<a id="case-exp-0329"></a>

## CASE-EXP-0329 目录读取耗时占用启动核对预算

[排查思路 · 费用、成本、计量](#diag-8)　[TestHTTPTaskContract](../cmd/platform/http_task_linux_test.go)

并发执行跨版本检查和隔离库回归时，tools-missing 一轮仍为 accepted，另一轮正常。代码复核发现 schema 检查、目录加载与恢复查询共用五秒截止时间。改为在 gate.Refresh 前单独建立五秒查询预算，查询失败记录错误且不开放收单。执行 go test -race -count=2 ./cmd/platform -run 'TestHTTPTaskContract/tools-missing'，通过临时 Go overlay 在移除旧声明后延迟目录加载 5.5 秒，两轮均进入待核对并完成显式补证。原偶发失败未保留独立的查询错误日志，不能单凭复验认定其唯一原因。

<a id="case-exp-0330"></a>

## CASE-EXP-0330 冻结回执的工具选择依据缺少接口约束

[排查思路 · 补证、释放、回收](#diag-15)

- 背景与复现。对照 internal/transport/preview.go 的 displayedBinding 和 contracts/openapi.yaml 的 Plan.bindings，执行 go test ./internal/transport -run 'Test(OpenAPI|PreviewBinding)'。
- 结果与原因。原快照只声明数组元素为对象，客户端无法从快照确定步骤、工具与选择依据三个必填字段。普通冻结与原样重发共用 Plan 响应，后者返回 steps。
- 解决与复验。仅在 bindings 元素上约束三个字段，保留历史查询和重发响应形态。测试核对 Go 返回字段、工具引用和 Planner 三种选择依据，已通过。

<a id="case-exp-0331"></a>

## CASE-EXP-0331 启用执行绑定后旧预览计划被受理

[排查思路 · 模板、场景、参数](#diag-18)　[TestK6Admission](../cmd/platform/k6_linux_test.go) · [TestReplaySampleAdmission](../cmd/platform/replay_integration_test.go)

- 背景与复现。在隔离库运行 `go test -race ./cmd/platform -run 'TestK6Admission/preview_only'`，只登记负载目标并冻结，再启用本地 k6、重启，提交原 ID 与摘要。
- 结果与原因。修复前原请求返回 202。提交只复核当前绑定，原计划未记录冻结时是否仅预览。
- 解决与复验。冻结资格进入摘要，提交和刷新原样重发均检查。旧预览返回 422，Run 数与目标请求数均为零，新冻结计划可正常运行。TestReplaySampleAdmission 同时验证撤下绑定后不允许刷新重发。

<a id="case-exp-0332"></a>

## CASE-EXP-0332 仅预览的造数、对比、录制和回放被当成可执行能力

[排查思路 · 回放、录制、采样](#diag-4)　[TestCatalogContract](../cmd/platform/catalog_contract_test.go) · [TestComparisonPreviewPinsProjectArtifactVersions](../cmd/platform/data_comparison_preview_test.go)

- 背景与复现。只登记目标，运行 `go test ./cmd/platform -run TestCatalogContract`，再通过隔离库核对 TestComparisonPreviewPinsProjectArtifactVersions 和 TestReplaySampleAdmission。
- 结果与原因。原目录缺少统一仅预览标记，造数、对比未配置执行器时原因留空，流量能力只检查了目标。用户提交后才遇到服务未配置。
- 解决与复验。列表、详情与 Planner 共用可用性判断，保留禁用和缺少登记的区别。仅预览仍可核对，整份计划不得启动。三项通过。

<a id="case-exp-0333"></a>

## CASE-EXP-0333 未启动的具体原因在回执和恢复过程中丢失

[排查思路 · 重启、恢复、备份](#diag-14)　[TestHTTPTaskContract](../cmd/platform/http_task_linux_test.go) · [TestK6Admission](../cmd/platform/k6_linux_test.go)

- 背景与复现。运行 `go test -race ./cmd/platform -run 'TestHTTPTaskContract/missing-token|TestK6Admission/(missing_tool|changed_tool)'` 和 `go test -race ./internal/executor ./internal/runtime -run 'Test(ProxyFailureBoundary|ConfirmedStartFailureRecovery)'`。
- 结果与原因。缺凭据时远端请求为零，步骤却只显示 step_not_dispatched。连接失败经过脱敏后只剩 management request failed，无法区分发送前后。重启恢复也未读取原启动回执的原因。
- 解决与复验。用固定错误码保留诊断，分别判断连接、发送和原回执。隔离工具副本被删除和被替换产生不同错误码。HTTP 连接前失败、连接后撤销和发送后断连三种路径分别通过，未把未知结果降为未启动。

<a id="case-exp-0334"></a>

## CASE-EXP-0334 预置镜像或命名空间缺失时无法区分未创建和已受理

[排查思路 · 部署、制品、交付](#diag-19)　[TestEngineConnectionBoundary](../internal/executor/engine_rejection_linux_test.go) · [TestEngineRejectionRequiresExactCreate](../internal/executor/engine_rejection_linux_test.go)

- 背景与命令。隔离 PostgreSQL 与 Unix 套接字引擎替身下执行 `go test -race ./cmd/platform -run 'Test(UnavailableWorkloadImage|WorkloadEngines)'`。
- 结果与原因。Docker 明确拒绝镜像时原先记为结果未知。K8s 只禁重启，未禁镜像拉取，Pod 等待镜像时错误被归为观测失败。
- 解决与复验。Job 显式禁止拉取，检查 Pod 归属、节点和镜像。只有连接前失败或确定拒绝创建才可报告未派发。已受理的 Job 按原 UID 删除，确认子 Pod 消失后入账。缺镜像和命名空间的三组场景各复跑两轮。`TestEngineConnectionBoundary`、`TestEngineRejectionRequiresExactCreate`、`TestWorkloadRejectsChangedPod` 和 `TestRecoveredMissingImageNeedsOriginalHandle` 分别覆盖断连、错误响应、实际 Pod 漂移和恢复归属。

<a id="case-exp-0335"></a>

## CASE-EXP-0335 k6 依赖检查遗漏且单个登记文件失效会阻断服务

[排查思路 · 负载、压测、窗口](#diag-7)　[TestK6Admission](../cmd/platform/k6_linux_test.go) · [TestK6ModulesLocal](../internal/provider/k6_modules_test.go)

- 背景与命令。运行 `go test -race ./cmd/platform -run 'TestK6Admission/(startup_no_.*|restart_no_script|remote_import|missing_module)'` 和 `go test ./internal/provider -run TestK6ModulesLocal`。
- 结果与原因。装配遇到文件错误直接返回，其他能力和原控制通道受影响。摘要校验只能确认文件内容，无法识别模块依赖。
- 解决与复验。登记时解析单文件脚本，拒绝远程导入和缺失的相对模块，关闭扩展自动解析。按摘要禁用对应启动，保留查停，预检显示具体字段。重启后丢失脚本，原计划返回 422，零 Run。上述隔离用例连续两轮通过。

<a id="case-exp-0336"></a>

## CASE-EXP-0336 共享任务服务在超时后仍可能收到针对其他操作的停止请求

[排查思路 · 停止、取消、超时](#diag-12)　[TestHTTPTaskContract](../cmd/platform/http_task_linux_test.go)

- 背景与命令。运行 `go test -race ./cmd/platform -run 'TestHTTPTaskContract/server-(foreign|slow|timeout|review)'`。
- 结果与原因。替身持续返回另一操作的归属时仍收到一次停止。慢响应后已完成的任务也收到一次停止。执行中持有句柄时收尾跳过了归属复查。
- 解决与复验。停止前沿原句柄重新读取服务端分配的任务，归属冲突时保留隔离，确认已结束时保留原超时事实并等待释放。两轮 HTTP 任务与共享代理合同均通过，冲突期间停止为零，原操作恢复后补证成功。

<a id="case-exp-0337"></a>

## CASE-EXP-0337 代理 404 和不完整的 Pod 列表不能证明执行实例已回收

[排查思路 · 补证、释放、回收](#diag-15)　[TestEngineReleaseProof](../internal/executor/engine_release_linux_test.go) · [TestWorkloadRejectsChangedPod](../internal/executor/engine_rejection_linux_test.go)

- **背景**　原引擎接收删除后，Executor 重启查回同一临时任务。运行中也需要根据 Pod 列表定位唯一实例。
- **命令**　在 Linux 执行 `go test -race -count=2 ./internal/executor -run 'TestEngineReleaseProof|TestWorkloadRejectsChangedPod'`。
- **结果**　修复前代理错误页、错误对象或不完整列表可能放行。追加 HTTP 206、空值分页标记、运行中部分列表和错误类型用例均复现误判。修复后两轮通过，已受理的删除只发送一次。
- **原因**　只看 HTTP 状态码或本页元素数量，无法证明响应对应原对象及完整集合。
- **解决**　按原资源及方法核对不存在响应，拒绝重复字段、尾随内容及截断。查状态与回收共用 Pod 列表完整性检查。回收还须确认原 Job 消失且原 UID 的 Pod 集合为空。

<a id="case-exp-0338"></a>

## CASE-EXP-0338 缺镜像原因在回收后写入回执前重启时丢失

[排查思路 · 重启、恢复、备份](#diag-14)　[TestRecoveredWorkloadProof](../internal/executor/engine_release_linux_test.go) · [TestRecoveredMissingImageNeedsOriginalHandle](../internal/runtime/start_reason_test.go)

- **背景**　K8s 已受理 Job，Pod 报缺镜像，删除后控制端中断。
- **命令**　Linux 下执行 `go test -race -count=2 ./internal/executor ./internal/runtime -run 'TestRecoveredWorkloadProof|TestRecoveredMissingImageNeedsOriginalHandle|TestRecoveredToolFailureNeedsConfirmedReceipt'`，隔离 PostgreSQL 和引擎合同服务执行 `TestUnavailableWorkloadImage`。
- **结果**　原逻辑查回时缺少镜像原因。修复后，合同服务受理删除并在首次查回时返回 503。重新打开工作区后查回原任务、确认回收。关闭合同服务再查一次仍保留缺镜像原因。两轮各只删除一次，身份冲突保持待核对。
- **原因**　缺镜像事实只在内存中，删掉 Pod 后无法再次获取。
- **解决**　删除前持久化缺镜像标记，绑定原 UID。核对工作区、删除受理、回收证明和绑定摘要后再发布已回收事实。恢复读取旧版及新版回执，原因码不能替代回收证明。

<a id="case-exp-0339"></a>

## CASE-EXP-0339 k6 扩展缺失和普通脚本异常都显示观测失败

[排查思路 · 负载、压测、窗口](#diag-7)　[TestK6Admission](../cmd/platform/k6_linux_test.go) · [TestWorkloadMissingExtension](../cmd/platform/missing_image_linux_test.go)

- **背景**　通过静态检查的脚本仍可能引用当前二进制未编入的扩展，或在初始化时抛错。
- **命令**　在隔离 PostgreSQL、委派 cgroup 和原生 k6 1.0.0 下执行 `go test -race ./cmd/platform -run 'TestK6Admission/(missing_extension|script_error)|TestWorkloadMissingExtension'`。
- **结果**　修复前两种原生失败都返回 `load_observation_failed`。修复后分别返回 `tool_dependency_unavailable` 和 `script_exception`，初始化失败不产生目标请求。Docker、K8s 日志合同复验通过。
- **原因**　没有把进程退出事实和工具错误一起交给 Provider，容器路径也未保留所需诊断。
- **解决**　Docker 分离标准输出和错误流，K8s 为混合日志保留受限副本。Provider 核对退出、回收、退出码和未截断的结构化诊断，Runtime 仅发布允许的原因码。

<a id="case-exp-0340"></a>

## CASE-EXP-0340 历史配置中的退役步骤仍可导入和复制

**排查思路**　对同一历史版本分别尝试只读、复制与导入。历史可见符合追溯要求，写入新配置时才检查退役项是否仍可选。　[TestRetiredHistoryBoundary](../cmd/platform/retired_history_linux_test.go)

- **背景**　旧场景含普通步骤和已经退役的部署步骤。原配置须保持可读，新请求不得产生任何外部调用。
- **命令**　在 Linux 隔离 PostgreSQL 下执行 `go test -race ./cmd/platform -run '^TestRetiredHistoryBoundary$'`。
- **结果**　导入原来返回 200，复制保存返回 201。修复后含退役项的新请求返回 422，单独导入有效步骤成功。冻结计划、历史受理及未决回执可查，恢复和按原操作补证后仍保留待核对与占用，合同服务请求为零。
- **原因**　运行时拒绝旧计划，保存和模板展开仅检查本地结构。旧调用入口还保留了判断是否首次部署的逻辑。
- **解决**　共用退役身份判断，按实际导入项和拟保存步骤检查。正式装配、计划执行、调用入账阻止退役身份，历史读取不套用新建校验。移除新结算中的专用任务分支，历史评测规则仍可读。

<a id="case-exp-0341"></a>

## CASE-EXP-0341 HTTP 部分响应和错误归属可能导致误判或误停

[排查思路 · 跨项目、归属](#diag-11)　[TestHTTPTaskContract](../cmd/platform/http_task_linux_test.go)

- **背景**　任务服务可沿用操作键或分配独立句柄。代理可能返回部分数据，任务服务也可能返回其他对象的状态。
- **命令**　隔离库执行 `go test -race ./cmd/platform -run '^TestHTTPTaskContract$/^(partial|server-partial-start|foreign|server-foreign|missing-release)$'`。
- **结果**　HTTP 206 的成功正文曾被采信，错误归属和已退出但缺释放字段的任务各出现一次不应发送的停止请求。修复后不采信部分响应，不停止错配或已退出的任务。未确认时保持隔离。
- **原因**　原逻辑接受所有 2xx，停止前只对服务分配的句柄复查归属，且释放字段缺失时会连同退出事实一起丢弃。
- **解决**　拒绝部分响应，两种句柄都重新查原任务。退出与释放分开判断，仅明确的布尔真值可证明回收。

<a id="case-exp-0342"></a>

## CASE-EXP-0342 不支持停止的 HTTP 任务无法登记，重启时可能漏停或重复停止

[排查思路 · 停止、取消、超时](#diag-12)　[TestHTTPTaskContract](../cmd/platform/http_task_linux_test.go)

- **背景**　目标可能只有查询接口，或在查到超时后、停止前发生中断。
- **命令**　隔离库执行 `go test -race ./cmd/platform -run '^TestHTTPTaskContract$/^(observe|server-observe|observe-restart|timeout-restart|pending-restart|stop-restart)$'`。
- **结果**　原配置拒绝无停止接口。重启前只有超时查询时，未按原任务完成止损。有退出证据又收到运行中响应时可能再次停止。未确认的历史 Run 可能停留在 accepted。
- **原因**　等待失败、是否发起停止和现场退出是不同事实，旧恢复判断把它们混用了。
- **解决**　成对省略停止方法和路径表示启动后只读查询。分别恢复原退出事实、停止登记和等待原因，未确认的任务转入待核对并保留占用。手动补证仅查询原任务。

<a id="case-exp-0343"></a>

## CASE-EXP-0343 首次收尾查询未保留本地超时判定

[排查思路 · 停止、取消、超时](#diag-12)　[TestHTTPTaskContract](../cmd/platform/http_task_linux_test.go) · [TestTaskWaitDecisionIsIndependentAndRedacted](../internal/transport/run_event_view_test.go)

- **背景**　等待超时后，先按原句柄查询。此次查询可能无法核实归属或已确认任务成功。
- **命令**　隔离库执行 `go test -race ./cmd/platform -run '^TestHTTPTaskContract$/^(foreign|server-review|server-observe)$'`，并执行 `go test ./internal/transport -run TestTaskWaitDecisionIsIndependentAndRedacted`。
- **结果**　补证前曾出现 `public=false reason=""`。修复后查回和报告可分别核对本地失败与远端状态。
- **原因**　只有停止调用会参与 Run 等待判定，公开事件未投影原查询的等待原因。
- **解决**　首次带失败原因的任务查询也参加原判定。运行事件独立返回允许的 `wait_failure`，不改变控制请求自身的错误码。拒绝透传路径、句柄及任意原始原因。

<a id="case-exp-0344"></a>

## CASE-EXP-0344 补证测试早于原核对期限退出

[排查思路 · 停止、取消、超时](#diag-12)　[TestHTTPTaskContract](../cmd/platform/http_task_linux_test.go) · [TestReplaySampleAdmission](../cmd/platform/replay_integration_test.go)

- **背景**　远端归属冲突补证和漏过首次扫描的重启核对，在并行回归时先后出现 pending。
- **命令**　隔离 PostgreSQL 下执行 `go test -race -count=1 ./cmd/platform -run 'TestHTTPTaskContract|TestReplaySampleAdmission|TestRetiredHistoryBoundary'`。
- **结果**　server-foreign 和 TestReplaySampleAdmission 在原 12 秒期限内提前报 pending。修复后 13 组隔离回归通过，受影响用例再连续复跑两轮通过。
- **原因**　两个测试分别硬编码 5 秒和 6 秒等待，早于服务返回的截止时间。
- **解决**　按受理时的原 deadline 轮询，核对操作、核对 ID 和期限，超期仍失败，生产预算不变。

<a id="case-exp-0345"></a>

## CASE-EXP-0345 HTTP 任务在取消受理或原截止后中断，恢复误记步骤成功

[排查思路 · 停止、取消、超时](#diag-12)　[TestHTTPTaskContract](../cmd/platform/http_task_linux_test.go)

- **背景**　发生中断时尚未登记第一条收尾查询，重启后原任务已成功且释放。
- **命令**　Linux 临时 PostgreSQL 下执行 `go test -race -count=1 ./cmd/platform -run '^TestHTTPTaskContract$/^(cancel-restart|expired-restart|released-restart|server-swap-restart)$'`。
- **结果**　原实现取消后步骤原因为空，超时后 Run 错记 completed。修复后四项均通过，14 组隔离回归通过。换绑试验中服务拒绝停止与后续查询，原槽位保持隔离。
- **原因**　恢复仅依赖收尾调用上的等待失败原因。中断时这条调用可能还不存在。
- **解决**　保留已登记的原因，缺失时对照首次受理取消、原截止和原 Attempt 首次确认释放的时间。原截止前已取得的释放证据不会因复查时间而失效。

<a id="case-exp-0346"></a>

## CASE-EXP-0346 静态重置批准仍能产生新预览，生产服务保留旧重置客户端

[排查思路 · 挂载、重置、机器就绪](#diag-5)　[TestK6Admission](../cmd/platform/k6_linux_test.go) · [TestResetPreview](../cmd/platform/reset_preview_linux_test.go)

- **背景**　已经退役的重置绑定和独立重置工具的授权边界需要分开验证。
- **命令**　临时 PostgreSQL 下执行 `go test -race -count=1 ./cmd/platform -run '^Test(ResetPreview|RetiredResetPreview)$'`，在委派 cgroup 内补跑 `TestK6Admission/reset_required`。
- **结果**　修复前在缺少独立工具时返回 201 和 preview_only。修复后返回 422，指向原步骤的 reset，未写入新计划或 Run，目标调用为零。历史计划仍可读取。
- **原因**　预览装配把历史批准解析器当作可用工具，启动装配仍按旧绑定构造客户端，后面的退役门禁才会拒绝调用。
- **解决**　正式预检不装配旧解析器，移除旧重置客户端和执行路由。旧协议和挂载结果解析仅在测试文件中使用，禁止将测试目标指向外部服务。

<a id="case-exp-0347"></a>

## CASE-EXP-0347 旧重置交接测试无法走到现场核验

[排查思路 · 挂载、重置、机器就绪](#diag-5)

- **背景**　正式计划资格和退役入口检查生效后，原隔离用例提前失败。
- **命令**　使用 k6 v1.0.0、临时 PostgreSQL 和委派 cgroup 执行 `go test -race -count=1 ./cmd/platform -run '^TestK6Reset(Reservation|Handoff|Release)$'`。
- **结果**　先报 execution eligibility not frozen，修正资格后又因复用已退役执行器而报 conflicting execution receipt。隔离修复后，预留、11 项交接及 11 项释放场景通过。
- **原因**　旧测试依赖正式预检生成重置计划，使用旧执行标识，并未独立提供回环测试绑定。
- **解决**　先验证正式预检和旧计划提交均拒绝。隔离测试在专用路由上重建历史计划，只对本地副本验证发压资格，保留正式存储和回执校验。现场核验和就绪条件由测试替身提供。

<a id="case-exp-0348"></a>

## CASE-EXP-0348 独立重置缺少正式 HTTP 核验链路

[排查思路 · 挂载、重置、机器就绪](#diag-5)　[TestIndependentReset](../cmd/platform/independent_reset_linux_test.go) · [TestIndependentResetRegistration](../internal/bootstrap/independent_reset_test.go)

- **背景**　旧调用退役后，独立的重置意图、查询及释放事务只能在测试装配中串联。旧批准不能作为新工具的登记依据。
- **命令**　检查 `cmd/platform/database.go` 和 `cmd/platform/recording_linux.go` 的正式装配。在临时 PostgreSQL、委派 cgroup 及回环测试服务下执行 `go test -race -count=1 -v ./cmd/platform -run '^TestIndependentReset$'`，另执行 `go test ./internal/bootstrap -run '^TestIndependentResetRegistration$'`。
- **结果**　26 个隔离用例通过。成功时只启动一次重置和一次挂载检查，只产生一条 machine_ready。关闭或凭据缺失时请求未出站。换绑、超时、失去受理回执及现场核验失败时保留隔离。
- **原因**　新计划缺少与旧协议分离的正式工具登记和核验入口。普通成功状态不能证明机器归属、原挂载恢复或服务就绪。
- **解决**　独立登记默认关闭，预检和收单分别核对绑定。两次操作使用原操作键和各自的任务句柄。现场核验服务独立提供许可和新就绪证明。丢失受理回执且无法证明原句柄时保持隔离。真实服务仍需现场验证。

<a id="case-exp-0349"></a>

## CASE-EXP-0349 重置结果与挂载检查回执混用

[排查思路 · 挂载、重置、机器就绪](#diag-5)

- **背景**　复核独立合同的异常路径时发现，重置查询只检查状态可能忽略夹带的挂载结果。
- **命令**　执行上节正式装配用例，重点核对 `mixed`、`reused`、`mismatch` 和 `post_swap`。
- **结果**　混入挂载字段和执行后实例变化时均只有一次重置启动，无检查下发。句柄复用及卷身份不符均未产生就绪事件。
- **原因**　两种操作都可能返回 ready，单看状态无法确认本次回执属于哪次操作。
- **解决**　按原动作、操作键、句柄、实例和本次请求标识校验回执。拒绝重置结果中的挂载字段，挂载观测须经独立检查及原冻结基线比对。

<a id="case-exp-0350"></a>

## CASE-EXP-0350 挂载检查受理回执丢失后无法单独记录机器就绪

[排查思路 · 挂载、重置、机器就绪](#diag-5)　[TestIndependentReset](../cmd/platform/independent_reset_linux_test.go)

- **背景**　T12 允许独立判断目标状态，但禁止据此认领未确认的检查任务。
- **命令**　按隔离环境执行 `go test -race -count=1 ./cmd/platform -run '^TestIndependentReset$/^mount_'`。
- **结果**　四项通过。有效证明只生成一条目标观测，重启仍未补发，原操作没有句柄且运行槽未释放。过期、错卷和夹带句柄时目标观测均为零。
- **原因**　原释放事务必须具备两次任务的有效句柄，无法表示只确认了目标健康的情况。
- **解决**　单独核验目标并在原 Run 锁内核对原意图和未知回执。独立观测与释放事务分离，不改动后者的前置条件。

<a id="case-exp-0351"></a>

## CASE-EXP-0351 未按消费步骤的输出要求筛选候选工具

[排查思路 · 模板、场景、参数](#diag-18)　[TestPreviewCandidateOutput](../internal/planner/provider_output_test.go)

- **背景**　同一能力没有默认工具，两个候选中只有一个可在运行期间交付所需输出。
- **命令**　`go test ./internal/planner -run TestPreviewCandidateOutput`。
- **结果**　修复前误报多个候选，指定结束后才交付的工具时误报等待环。修复后九个分支通过，两步分别冻结原显式工具与唯一可用工具。
- **原因**　先选定工具，再在全局等待图中发现缺少输出或交付时间不符合要求。
- **解决**　从展开后的所有步骤提取直接输出依赖，在比较候选时检查。整套计划检查失败仍保留原诊断。

<a id="case-exp-0352"></a>

## CASE-EXP-0352 取消或超时被当作工具不合格

[排查思路 · 停止、取消、超时](#diag-12)　[TestPreviewCandidateOutput](../internal/planner/provider_output_test.go)

- **背景**　预览期间依赖调用中断，不能据此选中剩余工具。
- **命令**　`go test ./internal/planner -run 'TestPreviewCandidateOutput/(cancel|timeout)'`。
- **结果**　修复前继续核对下一候选。修复后取消、截止时间耗尽、检查中取消均只检查一次生产步骤候选且没有写入计划。
- **原因**　候选校验把中断错误与普通拒绝归入同一分支。
- **解决**　核对前后检查上下文，并在显式、默认和逐项筛选路径保留原中断错误。

<a id="case-exp-0353"></a>

## CASE-EXP-0353 断库紧急停止未核对启动回执中的工具引用

[排查思路 · 停止、取消、超时](#diag-12)

- **背景**　共用实现的两个工具可能具有不同声明身份。
- **命令**　`go test ./internal/dispatch -run TestOutageStop`。
- **结果**　修复前替换回执工具仍能转发。修复后换 ID、换版本或去掉原有工具引用均未转发，原请求只转发一次。
- **原因**　断库路径无法读取台账，只比对了原绑定、操作、实现和句柄等信息，遗漏回执工具。
- **解决**　从已提交的启动意图读取工具引用并与原回执比对，不访问当前默认项。

<a id="case-exp-0354"></a>

## CASE-EXP-0354 跨版本故障回放引用了旧版没有的工具字段

[排查思路 · 回放、录制、采样](#diag-4)

- **背景**　架构检查将含共用合同用例的测试文件复制到基线再编译。
- **命令**　设置 `PG_ARCH_BASE=8c6293d` 和 `PG_ARCH_HEAD=WORKTREE` 后执行 `uv run --no-project python scripts/check/project.py go`。
- **结果**　旧版编译报 `forged.Call.Tool undefined`。拆分后基线和工作树各 21 项故障合同通过。旧基线没有当时的架构检查器，旧规则回放未验证。
- **原因**　新增字段断言与跨版本测试放在同一文件，基线合同没有对应字段。
- **解决**　共用测试仅依赖两版均有的字段，工具身份断言保留在当前版本独立测试中。

<a id="case-exp-0355"></a>

## CASE-EXP-0355 录制与回放可以登记缺少查询操作的工具

[排查思路 · 回放、录制、采样](#diag-4)　[TestToolLifecycle](../internal/bootstrap/tool_lifecycle_test.go) · [TestUploadedFlowReplay](../cmd/platform/replay_integration_linux_test.go)

- **背景**　Runtime 正常收尾及恢复需要查询原进程，取消还需停止。
- **命令**　`go test ./internal/bootstrap -run TestToolLifecycle`。
- **结果**　修复前两个能力都接受缺失 inspect 的声明。修复后仅删工具动作时加载失败，同时删除两处要求时装配失败。隔离库下 `TestUploadedFlowReplay` 通过。
- **原因**　能力只要求 start、stop，工具声明仅与能力比对，缺少针对运行时实际调用的校验。
- **解决**　补录两份能力的 inspect 要求，并在装配当前可执行策略时核对启动、查询和停止。

<a id="case-exp-0356"></a>

## CASE-EXP-0356 目录对象默认值泄漏到其他预览

[排查思路 · 模板、场景、参数](#diag-18)　[TestCatalogObjectDefaults](../internal/catalog/defaults_test.go)

- **背景**　能力搜索及精确读取对外提供同一目录快照的副本。
- **命令**　Linux 下执行 `go test -race -count=2 ./internal/catalog -run TestCatalogObjectDefaults`。
- **结果**　修复前修改返回对象会改变后续读取，嵌套非有限数字和非字符串键也能进入目录。修复后两个非法样本均在加载时拒绝，八个并发读取者互不影响。
- **原因**　原校验仅判断外层类型，复制默认值时只处理顶层数组。
- **解决**　加载时验证对象可编码为 JSON，读取时递归复制可变集合，保留原数值类型。

<a id="case-exp-0357"></a>

## CASE-EXP-0357 工具筛选完成后取消仍可能返回计划引用

[排查思路 · 停止、取消、超时](#diag-12)　[TestFreezeCancellation](../internal/planner/freeze_cancel_test.go)

- **背景**　依赖调用可能在请求取消时仍返回成功。
- **命令**　`go test ./internal/planner -run TestFreezeCancellation`。
- **结果**　修复前四个边界均未中止。修复后构建前、构建中、写入前取消均零写入。写入后取消只写一次，均未返回计划引用。
- **原因**　候选校验后的冻结过程只依赖存储层响应取消。
- **解决**　读取代次前后与构建完成后检查上下文，保留已提交快照与原提交不明核实路径。

<a id="case-exp-0358"></a>

## CASE-EXP-0358 没有登记工具的能力版本显示为可用

[排查思路 · 模板、场景、参数](#diag-18)　[TestCatalogNoProvider](../cmd/platform/catalog_contract_test.go)

- **背景**　目录允许某个能力版本没有默认工具，也没有任何声明指向它。
- **命令**　`go test ./cmd/platform -run TestCatalogNoProvider`。
- **结果**　修复前空列表返回 unavailable=false。修复后列表与精确版本均返回 providers_missing，Planner 报告未登记并且不会调用候选校验。
- **原因**　仅处理候选非空且全部停用的情形。
- **解决**　用已有 unavailable_reason 区分未登记与全部停用，保留历史读取。测试按名称搜索并对照同一版本详情。

<a id="case-exp-0359"></a>

## CASE-EXP-0359 计划查回丢失工具选择依据

[排查思路 · 模板、场景、参数](#diag-18)　[TestIndependentStepsCommitBeforeDependents](../cmd/platform/parallel_steps_linux_test.go) · [TestHTTPTaskContract](../cmd/platform/http_task_linux_test.go)

- **背景**　预览显示了按步骤选定工具的原因，查回计划时只能看到工具引用。
- **命令**　`go test -count=1 ./internal/planner ./internal/transport`，另在隔离 PostgreSQL 下运行 `go test -race -count=2 ./cmd/platform -run '^TestIndependentStepsCommitBeforeDependents$|^TestHTTPTaskContract$/^tools-.*$'`。
- **结果**　修复前查回的依据为空。修复后重启并更换目录仍保留原选择，历史无依据的记录保持缺省。
- **原因**　Planner 的候选选择结果只进了预览回执，没有进入执行步骤快照。
- **解决**　将选择依据随步骤冻结并在查询时返回。计算执行摘要只排除选择来源等展示信息，实际工具引用和合同仍参与摘要。

<a id="case-exp-0360"></a>

## CASE-EXP-0360 并行步骤回归未进入提交顺序断言

[排查思路 · 收单、准入、暂停](#diag-21)　[TestIndependentStepsCommitBeforeDependents](../cmd/platform/parallel_steps_linux_test.go)

- **背景**　启用隔离数据库后，并行步骤测试在装配时中断。
- **命令**　配置隔离测试库后运行 `go test -race -count=2 ./cmd/platform -run '^TestIndependentStepsCommitBeforeDependents$'`。
- **结果**　原用例取到空运行服务。更新后两轮均核对了前驱提交顺序、相同请求键并发收单和重启后的历史事件。
- **原因**　原测试夹具引用了已退役的专用接入。没有配置测试库时该用例会跳过。
- **解决**　使用本机 HTTP 合同服务、测试凭据和两份工具声明，确认服务已装配再阻塞步骤提交。保留原有的顺序和资源释放检查。

<a id="case-exp-0361"></a>

## CASE-EXP-0361 受理回执丢失和关停回归仍依赖退役接入

[排查思路 · 并发、名额、排队](#diag-13)　[TestCommittedAdmissionAfterLostReply](../cmd/platform/admission_resolution_linux_test.go) · [TestShutdownDuringAdmission](../cmd/platform/admission_resolution_linux_test.go)

- **背景**　核对 01 至 05 时检查受理后断连、未派发关停和原键查回。
- **命令**　配置 Linux 隔离 PostgreSQL 后运行 `go test -race -count=2 ./cmd/platform -run '^Test(CommittedAdmissionAfterLostReply|ShutdownDuringAdmission|IndependentStepsCommitBeforeDependents)$'`。
- **结果**　修复前已提交但丢失应答用例在类型断言处崩溃。修复后两轮通过，包括等待窗口已过期、未派发重启、同键查回和多工具并行。
- **原因**　两条测试用旧专用任务声明装配服务，正式入口已经不再接入该声明，返回空的提交服务。
- **解决**　用共用的回环 HTTP 任务服务和测试凭据走正式装配。分别记录总调用和启动次数，窗口过期及未派发关停必须保持零调用。保留原事务、步骤窗口、释放证据和重启后唯一 Run 断言。

<a id="case-exp-0362"></a>

## CASE-EXP-0362 独立重置接受与原目标冲突的回执

[排查思路 · 挂载、重置、机器就绪](#diag-5)　[TestIndependentReset](../cmd/platform/independent_reset_linux_test.go)

- **背景**　核对 01、03 要求在独立许可、任务受理、结果查询和现场核验期间保持原目标绑定。
- **命令**　按 PG-08.2 配置隔离库、委派 cgroup、原生 k6 和两个回环服务，运行 `go test -race -count=1 ./cmd/platform -run '^TestIndependentReset$'`。另跑 `go test ./internal/provider -run '^TestReset'`。
- **结果**　新增的 6 个反例在修复前全部失败。其中 5 个出现 `released=true`，另一个在前序证明冲突时保存了不可信观测。修复后 32 个场景通过，6 个反例均保留占用。
- **原因**　通用回执检查只比对字符串字段，忽略附带的授权及证明对象。重置动作只在查询时排除挂载事实。
- **解决**　回显授权、范围、租约、存储、基线、前序证明或许可时逐一比对，拒绝空值、重复键和不一致的值。最小回执仍可省略这些对象。受理时同样拒绝混入挂载事实。拒绝以不完整的检查身份请求许可或就绪证明。

<a id="case-exp-0363"></a>

## CASE-EXP-0363 HTTP 任务可以登记无效端口

[排查思路 · 模板、场景、参数](#diag-18)　[TestHTTPTaskBinding](../internal/bootstrap/http_task_test.go)

- **背景**　核对 02 要求在执行前就能判明的配置错误不得流入工具。
- **命令**　`go test -count=1 ./internal/bootstrap ./internal/provider ./internal/executor -run 'Endpoints|HTTPTaskBinding|IndependentResetRegistration'`，再运行 `uv run --no-project python scripts/check/project.py go`。
- **结果**　修复前 `TestHTTPTaskBinding` 接受带空端口的源。第一次将解析放在 Executor，架构门禁 EXP-02 检出 3 条准备阶段越层调用。调整后 Windows 和 Linux 候选调用图均为 0 项违规。
- **原因**　URL 语法解析不核对显式端口的完整范围。工具准备阶段也不能依赖执行层来校验合同。
- **解决**　登记和 Provider 共同使用 `contract.ParseHTTPEndpoint`，管理源另限路径。端口省略时使用协议默认值。空端口、零和越界端口均拒绝。保留 IPv6 和业务接口路径。

<a id="case-exp-0364"></a>

## CASE-EXP-0364 复验命令被重复的手册尾部截断

**排查思路**　核对文档实际结束位置、命令块边界和提取到的用例数。命令退出成功但缺尾部用例，先排除提取截断。

- **背景**　独立重置的复验命令断在测试名处，后续正文与讨论原文重复，原检查仅检查到首次归档标题。
- **命令**　`uv run --no-project python scripts/check/doc_anchors.py` 和 `uv run --no-project python -m unittest discover -s tests -p test_v3_checks.py`。
- **结果**　补充检测后定位到两处归档标题。核对两段各 1,038 行的内容后保留一份完整文本，恢复测试名末尾的匹配符和引号。552 个页内引用和 5 项手册、打包测试通过。
- **原因**　原检查按首次归档标题切分，未确认归档边界唯一。
- **解决**　先排除围栏内的示例，再检查归档标题只出现一次。仍只对维护区检查页内链接。

<a id="case-exp-0365"></a>

## CASE-EXP-0365 回放补证回归在提交前取消核对线程

[排查思路 · 回放、录制、采样](#diag-4)　[TestReplaySampleAdmission](../cmd/platform/replay_integration_test.go)

- **背景**　回放样本的重启核对测试模拟首次扫描错过受理事务。
- **命令**　使用临时 PostgreSQL 运行 `go test -race -count=3 ./cmd/platform -run '^TestReplaySampleAdmission$'`。
- **结果**　曾在释放已完成时仍断言旧值 `pending`。调整后独立连续 3 次通过。
- **原因**　测试在恢复截止时间到达时取消工作线程并使用上次查询结果，忽略了 Runtime 后续独立的 5 秒核验与写入窗口。
- **解决**　测试等待真实 `FinishReview` 提交成功或核验窗口到期，停止线程后再读库。保持原截止时间、原操作唯一释放和重复请求一致性的断言。生产预算不变。

<a id="case-exp-0366"></a>

## CASE-EXP-0366 同号合同的变更与工具发行版缺少独立核对

[排查思路 · 补证、释放、回收](#diag-15)　[TestLoadVersionConflict](../cmd/platform/k6_linux_test.go) · [TestK6Admission](../cmd/platform/k6_linux_test.go)

- **背景**　同一工具合同可能对应不同的可执行文件。
- **命令**　带基线运行 python scripts/check/project.py go，在隔离 Linux 运行 go test -race ./cmd/platform -run 'TestLoadVersionConflict|TestK6Admission'。
- **结果**　兼容变更通过，单位变化被拦截。真实 k6 版本冲突时目标请求为零，正常执行可从原启动事件回读版本和摘要。
- **原因**　单份声明校验无法发现跨修订的不兼容变更，工具合同号也无法证明实际发行版。
- **解决方案**　按相同合同身份比较新旧声明，启动前核对原制品与登记版本，执行回执记录证据来源。

<a id="case-exp-0367"></a>

## CASE-EXP-0367 扩展启动事件后 OpenAPI 快照解析失败

[排查思路 · 重复字段、重复计、大小写](#diag-3)

- **背景**　在运行事件上增加软件版本证据。
- **命令**　go test ./internal/transport ./tests/integration
- **结果**　首次报 StepBasis 重复定义，修正后快照和请求样例通过。
- **原因**　编辑时正则末尾的美元符号和引号触发了替换串展开，重复写入了一段 schema。
- **解决方案**　恢复唯一的事件字段、摘要格式约束和后续引用定义，复跑两端 Go 门禁。

<a id="case-exp-0368"></a>

## CASE-EXP-0368 第四批 · 重排操作声明导致原任务无法恢复

[排查思路 · 重启、恢复、备份](#diag-14)　[TestHTTPTaskContract](../cmd/platform/http_task_linux_test.go) · [TestHTTPTaskBinding](../internal/bootstrap/http_task_test.go)

- **背景**　旧工具只允许查停，默认工具已切换。原工具支持的操作和远端路由均未改变。
- **命令**　在隔离 PostgreSQL 与回环 HTTP 服务执行 `go test -race -count=2 ./cmd/platform -run '^TestHTTPTaskContract$/^tools-(restart|missing|stop-drift-restart|version-restart)$'`。另运行 `go test ./internal/bootstrap -run TestHTTPTaskBinding`。
- **结果**　只调整声明顺序就使 `tools-restart` 停在 `needs_review`，`tools-missing` 恢复旧声明后也无法补证。修复后四组测试连续两轮通过，原操作能查停，不兼容的替代绑定收到零次请求。
- **原因**　声明校验按操作集合比较，执行摘要却直接编码 YAML 数组。等价声明产生不同摘要，Dispatcher 无法命中原控制绑定。
- **解决方案**　计算摘要前复制操作列表并按正式声明顺序排列。保留原身份、操作集和路由校验。门禁在基线与当前代码上分别校验旧合同的固定摘要。

<a id="case-exp-0369"></a>

## CASE-EXP-0369 第四批 · 旧版非标准顺序摘要在升级后无法查停

**排查思路**　先用原顺序重算旧摘要，再用当前顺序比较。只有原顺序匹配时查兼容逻辑，两个都不匹配时按身份冲突处理。　[TestPriorOrderRecovery](../cmd/platform/http_task_linux_test.go) · [TestProxyRuleContract](../cmd/platform/proxy_contract_linux_test.go)

- **背景**　旧服务按 YAML 顺序计算绑定摘要。新服务统一操作顺序之后，旧版自定义顺序下启动的任务仍可能需要查停、撤销或回收。
- **命令**　在隔离 PostgreSQL 18、Linux 及回环合同服务运行 `go test -race -count=1 ./cmd/platform -run '^(TestPriorOrderRecovery|TestProxyRuleContract)$'`。另运行 `go test -count=1 ./internal/bootstrap -run '^TestRetainedProcessControls$'`。
- **结果**　旧任务按原身份查停，故障规则创建与撤销各一次。缺失原声明、停止方式变化、工具换版及制品变化均未将控制请求交给替代实现。真实 k6 隔离测试通过临时 overlay 复现旧摘要，摘要发布前后中断均未重复发压。
- **原因**　重排声明的修复只统一了新生成的摘要，历史启动记录仍引用旧编码，按新键找不到原控制器。
- **解决方案**　启动扫描成功后，仅对已记账、身份一致的待恢复操作匹配同一操作集合的历史顺序。按原摘要注册控制器，保留原操作、句柄和回执检查。未命中继续隔离，不补发启动、不改历史计划。

<a id="case-exp-0370"></a>

## CASE-EXP-0370 第五批 · 调用入账后截止仍可能转发

[排查思路 · 停止、取消、超时](#diag-12)　[TestNoForwardAfterCallCommit](../internal/runtime/dispatch_deadline_test.go) · [TestStartDeadlineThroughValidation](../internal/runtime/dispatch_deadline_test.go)

- **背景**　调用意图落库时许可可能失效。
- **命令**　`go test ./internal/runtime -run "TestNoForwardAfterCallCommit|TestStartDeadlineThroughValidation"`。
- **结果**　模拟写入期间过期或取消，Dispatcher 未转发，原调用记录未发出。
- **原因**　只在写入前复核许可，校验与外部调用未共用更短的截止。
- **解决方案**　写后再核对，Dispatcher 向校验与转发传递同一绝对截止。

<a id="case-exp-0371"></a>

## CASE-EXP-0371 第五批 · 查询超时误停整轮

[排查思路 · 停止、取消、超时](#diag-12)　[TestHTTPTaskContract](../cmd/platform/http_task_linux_test.go)

- **背景**　通用 HTTP 任务仍在运行，单次查询超时后再次查询已成功。
- **命令**　`go test -race ./cmd/platform -run "^TestHTTPTaskContract$/^inspect-timeout$"`。
- **结果**　原先误报 storage_outage。修复后一次启动、两次查询、无停止，任务完成。
- **原因**　将已入账的工具超时交给存储异常分类。
- **解决方案**　先看回执是否入账，再区分工具缺测与持久化中断。

<a id="case-exp-0372"></a>

## CASE-EXP-0372 第五批 · 停止排队超时的送达标记失真

[排查思路 · 停止、取消、超时](#diag-12)　[TestStopQueueDeliveryBoundary](../internal/provider/http_control_budget_test.go)

- **背景**　停止请求尚在等待控制名额。
- **命令**　`go test -race ./internal/provider -run TestStopQueueDeliveryBoundary`。
- **结果**　排队过期无外部请求，发送后失联保留未知。
- **原因**　发送前失败与发出后失联共用错误路径。
- **解决方案**　Executor 标记能够确认的未发出，Provider 保留该边界，不能据此释放原任务。

<a id="case-exp-0373"></a>

## CASE-EXP-0373 第五批 · 自动恢复重复获得收尾时间

[排查思路 · 重启、恢复、备份](#diag-14)　[TestHTTPTaskContract](../cmd/platform/http_task_linux_test.go)

- **背景**　控制调用已落库，进程在收尾期间中断。
- **命令**　`go test -race ./cmd/platform -run "^TestHTTPTaskContract$/^cleanup-budget-restart$"`。
- **结果**　过期自动恢复未发送请求，保留执行槽。引用原启动回执显式补证仅查一次。
- **原因**　重启按当前时间重新计算完整预算。测试最初缺失补证必须引用的原回执，查询返回空行。
- **解决方案**　记录并恢复最早收尾截止。测试补入中断前已提交的原启动回执，保持补证校验。

<a id="case-exp-0374"></a>

## CASE-EXP-0374 第五批 · 更换请求号重复登记启动

[排查思路 · 模板、场景、参数](#diag-18)　[TestHTTPLoadPreview](../cmd/platform/load_integration_linux_test.go) · [TestHTTPTaskContract](../cmd/platform/http_task_linux_test.go)

- **背景**　原生执行与远程任务须遵循同一 Attempt 身份。
- **命令**　`go test -race ./cmd/platform -run "TestHTTPLoadPreview|TestHTTPTaskContract"`。
- **结果**　相同 Attempt 换请求号再次登记时遭拒。
- **原因**　按特定工具限制重复启动，未覆盖其他执行方式。
- **解决方案**　将启动唯一性检查应用于所有执行绑定。旧账有多次启动则按身份冲突隔离。

<a id="case-exp-0375"></a>

## CASE-EXP-0375 第五批 · 无法定位启动等待环节

**排查思路**　把入队、获得名额、领取许可和返回时间排在一起。前两者差值表示排队，取得名额后仍未领取则查启动准备。未记录的时间不能按零耗时处理。　[TestLaunchTimeline](../internal/runtime/dispatch_deadline_test.go) · [TestLaunchTimesOnProgress](../internal/transport/run_event_view_test.go)

- **背景**　演练进度只见返回时间，难以区分等待名额与准备执行。
- **命令**　`go test ./internal/runtime ./internal/transport -run "TestLaunchTimeline|TestLaunchTimesOnProgress"`。
- **结果**　可查询等待、取得名额和领取许可时间，未发生的阶段留空。
- **原因**　执行池时点没有随统一回执返回。
- **解决方案**　按实际进入的阶段记录可选时间，经运行事件投影到进度日志。

<a id="case-exp-0376"></a>

## CASE-EXP-0376 第五批 · 重启筛选重复计算释放条件

[排查思路 · 重复字段、重复计、大小写](#diag-3)　[TestHTTPTaskContract](../cmd/platform/http_task_linux_test.go) · [TestPriorOrderRecovery](../cmd/platform/http_task_linux_test.go)

- **背景**　隔离 PostgreSQL 18 扩大回归时，多个原绑定漂移用例查询超时。
- **命令**　`go test -race ./cmd/platform -run "TestHTTPTaskContract|TestPriorOrderRecovery"`。
- **结果**　修复前出现 query isolated runs 超时。修复后原截止下重跑通过。
- **原因**　同一组复杂释放条件在投影与筛选中重复求值。
- **解决方案**　用物化公共表表达式在同一快照内计算一次，沿用原筛选条件与超时。

<a id="case-exp-0377"></a>

## CASE-EXP-0377 第五批 · 就绪与持续依赖缺少正式 HTTP 路径

[排查思路 · 并发、名额、排队](#diag-13)　[TestHTTPTaskReadyGate](../cmd/platform/readiness_linux_test.go) · [TestReadyWhileWorkersBusy](../cmd/platform/readiness_linux_test.go)

- **背景**　PG-05.4 要求核对并发占满、就绪确认和观测中断。
- **命令**　`go test -race -count=2 ./cmd/platform -run "TestHTTPTaskReadyGate|TestReadyWhileWorkersBusy"`。
- **结果**　旧测试启动被拒。迁移后就绪回执丢失、无就绪、前驱退出、观测缺口、两种重启与名额占满均连续通过两轮。
- **原因**　历史专用绑定已退出服务，正式装配缺少通用任务就绪声明和可停止后继校验。
- **解决方案**　按冻结的通用 HTTP 声明启用一次或持续就绪。仅凭原任务查询的已提交事实放行，持续证据失效即关闭后继。

<a id="case-exp-0378"></a>

## CASE-EXP-0378 第五批 · WSL 启动竞态回归前连接超时

[排查思路 · 停止、取消、超时](#diag-12)　[TestHTTPTaskContract](../cmd/platform/http_task_linux_test.go)

- **背景**　Linux 项目门禁通过后单独执行竞态回归。
- **命令**　在 WSL 工作目录运行 `go test -race -count=2 -p=1 ./internal/runtime ./internal/dispatch ./internal/executor ./internal/provider ./cmd/platform` 等包。
- **结果**　首次 WSL 服务连接返回 `WSAETIMEDOUT`，未产生 Go 测试结果。重试后退出码为零。并发取消专项复验时再次出现相同连接超时，重试 `go test -race -count=2 ./cmd/platform -run '^TestHTTPTaskContract$/^(cancel|cancel-post)
- **原因**　故障发生在 WSL 会话建立阶段，底层超时原因未确定。
- **解决方案**　使用受限的 Go 并发和内存配置重新执行原测试集，核对各包结果，不重置共享虚拟机。

<a id="case-exp-0379"></a>

## CASE-EXP-0379 第五批 · 普通查询占满时原任务无法及时收尾

[排查思路 · 补证、释放、回收](#diag-15)　[TestOriginalTaskConfirmationCapacity](../internal/provider/http_reserved_control_test.go)

- **背景**　停止前要确认原任务归属，停止受理后要查回释放证明。
- **命令**　`go test -race ./internal/provider -run TestOriginalTaskConfirmationCapacity`。
- **结果**　修复前 GET 和 POST 的必要查回均排队超时，未能发出。修复后普通查询保持限流，必要查回成功，停止仅发一次。
- **原因**　执行器按动作分配名额，未区分普通查询和 Runtime 登记的必要收尾查询。
- **解决方案**　沿原控制记录传递收尾截止，Dispatcher 拒绝越界请求，进程、HTTP 任务与代理的必要查回共享已有停止名额，保留只读语义。

<a id="case-exp-0380"></a>

## CASE-EXP-0380 第五批 · 录制正常停止缺少正式装配验证

[排查思路 · 回放、录制、采样](#diag-4)　[TestCaptureTaskLifecycle](../cmd/platform/capture_task_linux_test.go)

- **背景**　原有调度替身和独立工具检查未串起后继终态、退出、回收和样本发布。
- **命令**　`go test -race ./cmd/platform -run TestCaptureTaskLifecycle`。
- **结果**　初次读取 Run 级事件时无法将空步骤键读入字符串。限定步骤事件后，成功和两类后继失败均通过。
- **原因**　Run 级事件没有 step_key，录制证据也需要从步骤结束事件读取。
- **解决方案**　按序读取带步骤键的事件，并核对停止回执、进程回收、样本标识、流量条数和停止原因。

<a id="case-exp-0381"></a>

## CASE-EXP-0381 第五批 · 独立代理缺失时带压撤销测试会跳过

[排查思路 · 撤销、干预、注入](#diag-6)　[TestK6InterventionContract](../cmd/platform/load_intervention_linux_test.go)

- **背景**　本机有真实 k6 和隔离 PostgreSQL，缺少独立 Toxiproxy。
- **命令**　`go test -race ./cmd/platform -run TestK6InterventionContract`。
- **结果**　十组合同路径通过，正式预览组合仍按约定拒绝收单。
- **原因**　既有测试依赖独立代理进程，缺少该进程时无法覆盖带压撤销。
- **解决方案**　复用相同场景，以回环控制服务和反向代理模拟规则。单独保留真实代理测试，避免混用验收结果。

<a id="case-exp-0382"></a>

## CASE-EXP-0382 第五批 · 跨版本合同用例引用新字段

[排查思路 · 接口、合同、OpenAPI](#diag-20)　[TestControlCannotExtendCleanup](../internal/dispatch/cleanup_deadline_test.go)

- **背景**　验证 Dispatcher 拒绝延长收尾时间。
- **命令**　`uv run --no-project python scripts/check/project.py go`。
- **结果**　基线编译失败，拆分后基线及当前版本各 22 组合同用例通过。
- **原因**　共享用例引用只有当前版本才具备的 CleanupDeadline。
- **解决方案**　保留跨版本合同，新增字段的边界由当前版本 TestControlCannotExtendCleanup 专项验证。

<a id="case-exp-0383"></a>

## CASE-EXP-0383 第五批 · 进程名额测试缺失准备对象

[排查思路 · 并发、名额、排队](#diag-13)　[TestInspectionCapacity](../internal/executor/control_capacity_linux_test.go)

- **背景**　在 Linux 下验证普通查询和收尾查询的名额隔离。
- **命令**　`go test -race -count=2 ./internal/executor -run TestInspectionCapacity`。
- **结果**　首次测试触发空指针，补全替身后进程和代理路径通过。
- **原因**　进程替身未初始化检查路径所需的 preparedProcess。
- **解决方案**　在测试中构造必要的准备对象，保留生产路径的原有约束。

<a id="case-exp-0384"></a>

## CASE-EXP-0384 第五批 · 取消和硬截止中断在途 HTTP 查询后缺回执

[排查思路 · 停止、取消、超时](#diag-12)　[TestHTTPTaskContract](../cmd/platform/http_task_linux_test.go)

- **背景**　用合同服务阻塞首个 GET 或 POST，随后提交取消或等待运行截止。
- **命令**　`go test -race -count=1 ./cmd/platform -run '^TestHTTPTaskContract$/^(cancel|cancel-post|server-slow)$'`。
- **结果**　三条路径修复前各缺一份查询回执。修复后能按原请求匹配中断回执，未重复发送工具请求。
- **原因**　原调用因取消或截止结束后，回执补写也沿用了失效的上下文。
- **解决方案**　查询和恢复停止取得回执后，仅对原结果使用独立的两秒存储预算核实及补写。工具调用不能使用这段时间。

<a id="case-exp-0385"></a>

## CASE-EXP-0385 第五批 · 控制端重启时过早放弃核对 HTTP 任务释放

[排查思路 · 重启、恢复、备份](#diag-14)　[TestHTTPTaskContract](../cmd/platform/http_task_linux_test.go)

- **背景**　远端可能先确认已退出，稍后才释放资源。停止受理也可能早于退出。
- **命令**　`go test -race -count=1 ./cmd/platform -run '^TestHTTPTaskContract$/^(release-restart|stop-release-restart|release-limit-restart|release-stale-restart)$'`。
- **结果**　原实现收到第一份未释放快照就转人工，剩余预算未用于查回。修复后两条延迟释放路径收尾，状态倒退和预算耗尽时保留隔离。
- **原因**　自动恢复只查询一次，没有区分已确认退出但清理尚未完成和原任务归属不明。
- **解决方案**　按原操作和最早截止间隔查询，不在两次查询之间占住名额。已退出后读到运行中时禁止再停。

<a id="case-exp-0386"></a>

## CASE-EXP-0386 第五批 · 重启丢失 HTTP 停止受理信息

[排查思路 · 停止、取消、超时](#diag-12)　[TestHTTPTaskContract](../cmd/platform/http_task_linux_test.go) · [TestAcceptedStopReadBudget](../internal/runtime/http_task_recovery_test.go)

- **背景**　原停止已收到受理回执，重启后第一次读取仍在运行，下一次才有释放证据。
- **命令**　`go test -race -count=1 ./cmd/platform -run '^TestHTTPTaskContract$/^accepted-stop-restart$'`。
- **结果**　修复前转入待核对，未能按原超时原因收尾。修复后只读两次，不重发停止，保留原超时原因。
- **原因**　恢复投影只记录停止调用是否登记，不能区分已受理和未确认。
- **解决方案**　从对应原操作的成功送达回执恢复 StopAccepted。另用 TestAcceptedStopReadBudget 核对预算、未确认和人工只读路径。
`，两轮均通过。
- **原因**　故障发生在 WSL 会话建立阶段，底层超时原因未确定。
- **解决方案**　使用受限的 Go 并发和内存配置重新执行原测试集，核对各包结果，不重置共享虚拟机。

<a id="case-exp-0394"></a>

## CASE-EXP-0394 第五批 · 重启丢失 HTTP 停止受理信息

[排查思路 · 停止、取消、超时](#diag-12)　[TestHTTPTaskContract](../cmd/platform/http_task_linux_test.go) · [TestAcceptedStopReadBudget](../internal/runtime/http_task_recovery_test.go)

- **背景**　原停止已收到受理回执，重启后第一次读取仍在运行，下一次才有释放证据。
- **命令**　`go test -race -count=1 ./cmd/platform -run '^TestHTTPTaskContract$/^accepted-stop-restart$'`。
- **结果**　修复前转入待核对，未能按原超时原因收尾。修复后只读两次，不重发停止，保留原超时原因。
- **原因**　恢复投影只记录停止调用是否登记，不能区分已受理和未确认。
- **解决方案**　从对应原操作的成功送达回执恢复 StopAccepted。另用 TestAcceptedStopReadBudget 核对预算、未确认和人工只读路径。

<a id="case-exp-0395"></a>

## CASE-EXP-0395 第六批 · 评测交接用例依赖退役装配

[排查思路 · 并发、名额、排队](#diag-13)　[TestEvaluationHandoff](../cmd/platform/evaluation_handoff_linux_test.go)

- **背景**　用隔离 PostgreSQL 核对终态事件、首版身份和释放证明。
- **命令**　`go test -race -count=1 ./cmd/platform -run '^TestEvaluationHandoff$'`。
- **结果**　原测试启动时报 retired execution bindings are not accepted。改用现行装配后通过，外部任务调用为零。
- **原因**　测试仍向正式入口注入已停用的 Harness 专用绑定。
- **解决方案**　通过通用 HTTP 合同服务冻结计划，保留错误终态、输入变化、释放证明和重复发布断言。

<a id="case-exp-0396"></a>

## CASE-EXP-0396 第六批 · 终态证据只有 ID，文件关联可能变化

[排查思路 · 报告、证据、复盘](#diag-16)　[TestLinuxComparisonRun](../cmd/platform/data_comparison_integration_linux_test.go) · [TestFrozenReportScope](../internal/persistence/evaluation_snapshot_test.go)

- **背景**　步骤完成和报告首次生成之间，产物关联可能已变化。
- **命令**　`go test -race -count=1 ./cmd/platform -run '^TestLinuxComparisonRun$'`。
- **结果**　修复前终态记录没有原文件版本。修复后首版固定输入可还原原步骤和版本，错配时只记录缺项。
- **原因**　首版在后台读取时才从证据 ID 解析文件，发布只比较 ID 列表。
- **解决方案**　步骤结束记录输出引用，终态事务按原生产身份保存快照，发布与接受重评时复核快照、证据列表和事件截止。用 TestFrozenReportScope 另验文件替换与缺项。

<a id="case-exp-0397"></a>

## CASE-EXP-0397 第六批 · 并发接手重复消耗评测次数

[排查思路 · 并发、名额、排队](#diag-13)　[TestConcurrentEvaluationHandoff](../internal/evaluation/handoff_test.go)

- **背景**　同一服务有两次扫描同时发现一个待发布评测。
- **命令**　`go test -race -count=2 ./internal/evaluation -run TestConcurrentEvaluationHandoff`。
- **结果**　修复前同一评测两次接手、两次尝试发布。修复后只有一次，独立评测仍可按实际发布顺序生成版本。
- **原因**　支持重启接手的 running 状态也能被尚未退出的同进程扫描领取。
- **解决方案**　在服务唯一 Worker 中按评测 ID 互斥接手，退出后解除占用。保留持久化次数、发布事务和数据库回查。

<a id="case-exp-0398"></a>

## CASE-EXP-0398 第六批 · 读取证据超时会取消诊断写入

[排查思路 · 停止、取消、超时](#diag-12)　[TestEvidenceTimeoutPreservesDiagnostic](../internal/evaluation/handoff_test.go)

- **背景**　评测读取超时后要保留剩余重试次数和失败原因。
- **命令**　`go test -race -count=2 ./internal/evaluation -run TestEvidenceTimeoutPreservesDiagnostic`。
- **结果**　超时测试确认只读一次，只写一次诊断，不继续领取下一项。
- **原因**　原实现复用已过期的计算上下文写入失败原因，扫描中断也可能无错误返回。
- **解决方案**　计算失败的诊断写入使用两秒独立时限，扫描传回取消原因。结果发布未知时沿用查回路径。

<a id="case-exp-0399"></a>

## CASE-EXP-0399 第六批 · 复盘导出遗漏通用任务身份

[排查思路 · 报告、证据、复盘](#diag-16)　[TestEvaluationRestartWithoutExecution](../cmd/platform/evaluation_recovery_linux_test.go)

- **背景**　重启后重复导出原版复盘并核对任务、来源和脱敏字段。
- **命令**　`go test -race -count=1 ./cmd/platform -run '^TestEvaluationRestartWithoutExecution$'`。
- **结果**　修复前导出成功但远端任务显示已省略。修复后可见原任务编号，模拟凭据不可见，未调用外部服务补数据。
- **原因**　导出模板只读取历史任务字段。
- **解决方案**　从已发布报告读取 task_id，历史数据回退到原任务字段。仍经标识白名单输出。

<a id="case-exp-0400"></a>

## CASE-EXP-0400 第六批 · 完整旧窗口重投打断实时采集

[排查思路 · 负载、压测、窗口](#diag-7)　[TestK6IndependentCollection](../cmd/platform/k6_linux_test.go)

- **背景**　采集恢复时收到原操作的旧窗口，或重复收到已入账窗口。
- **命令**　`go test -race -count=2 ./cmd/platform -run '^TestK6IndependentCollection$/^collect_ok$'`。
- **结果**　隔离测试并发补记同一缺口只生成一条历史事件，冲突值被拒绝，原报告与采集次数不变。
- **原因**　原消费逻辑把整窗重投和错位重叠一并当作异常。
- **解决方案**　先核对流身份和窗口边界，较旧的完整窗口经 Run 锁核对并按原时间留存，不重新授予执行许可。错位窗口在 Runtime 和入账时均拒绝。

<a id="case-exp-0401"></a>

## CASE-EXP-0401 第六批 · 首版规则选择晚于计划冻结

[排查思路 · 撤销、干预、注入](#diag-6)　[TestInitialRuleBoundBeforeDigest](../internal/evaluation/initial_rule_test.go) · [TestEvaluationRestartWithoutExecution](../cmd/platform/evaluation_recovery_linux_test.go)

- **背景**　PG-06.2 规定首版评测沿用原计划的规则版本。
- **命令**　`go test ./internal/evaluation -run TestInitialRuleBoundBeforeDigest`，另在隔离 PostgreSQL 运行 `TestEvaluationRestartWithoutExecution`。
- **结果**　原计划未单独保存首版规则。修复后可在收单前读到计划内的 http-task-v1，改变规则会改变摘要，重评不改写首版。
- **原因**　原实现直到终态事务才按能力选择规则，计划冻结与生成首版之间变更选择逻辑可能影响已有计划。
- **解决方案**　Evaluation 按已绑定的适配合同提供版本选择函数，正式预检在计划摘要生成前写入 evaluation_rule。终态使用原值，旧快照保留 V1 解析路径。

<a id="case-exp-0402"></a>

## CASE-EXP-0402 第六批 · 首版评测丢失已确认的文件状态

[排查思路 · 上传、产物、文件](#diag-17)　[TestLinuxComparisonRun](../cmd/platform/data_comparison_integration_linux_test.go)

- **背景**　PG-06.2 要求保留原证据引用及缺项原因。
- **命令**　`go test -race -count=1 ./cmd/platform -run "^TestLinuxComparisonRun$/^report_retention$"`
- **结果**　隔离 PostgreSQL 和 DuckDB 中，修复前缺失、损坏、清理待确认、恢复点未包含四例均为 unavailable。修复后六种读取顺序及状态通过。
- **原因**　产物层在拒绝读取时只返回通用错误，丢失了索引当时的状态。
- **解决方案**　保留 ErrUnavailable 的匹配语义，拒绝原因随错误返回，评测使用当次读取得到的事实。发布后继续清理不改写历史。

<a id="case-exp-0403"></a>

## CASE-EXP-0403 第六批 · 复盘导出遗漏查询与打开之间的状态变化

[排查思路 · 报告、证据、复盘](#diag-16)

- **背景**　复盘导出先查原引用，再尝试打开正文。
- **命令**　`go test -count=2 ./internal/transport -run "^TestReview(AvailabilityChangeBeforeOpen|DownloadChecksCurrentFileAndKeepsPublishedResult)$"`
- **结果**　修复前四种变化均为暂不可核验。修复后逐项给出导出时的具体原因，原判定保留。
- **原因**　查询结果尚可用，读取准入已拒绝时，只有通用失败分支。
- **解决方案**　查询和拒绝读取使用同一份状态文案。没有可靠状态时仍标明暂不可核验。

<a id="case-exp-0404"></a>

## CASE-EXP-0404 第二、五批 · 退出后迟到的运行中回执误放行后继

[排查思路 · 补证、释放、回收](#diag-15)　[TestHTTPTaskReadyGate](../cmd/platform/readiness_linux_test.go)

- **背景**　HTTP 前驱已确认退出，尚未确认资源释放。下一次查询返回旧的运行中状态。
- **命令**　在 Linux 隔离库执行 `go test -race -count=2 ./cmd/platform -run '^TestHTTPTaskReadyGate$'`。
- **结果**　修复前 `exit_then_running` 和 `exit_then_live` 均启动两次，后继成功。修复后均只启动前驱一次，未登记就绪，后继以 `prerequisite_unavailable` 跳过。第三次查询确认前驱释放。
- **原因**　Runtime 已用退出记录阻止重复停止，但就绪回调仍会接收过时的运行中响应。
- **解决方案**　确认退出后保留原句柄查询，停止发布或延长就绪许可。复查重启路径只按原任务核对。

<a id="case-exp-0405"></a>

## CASE-EXP-0405 第二、五批 · 同一回执同时报告运行中和已释放

[排查思路 · 补证、释放、回收](#diag-15)　[TestHTTPTaskReadyGate](../cmd/platform/readiness_linux_test.go)

- **背景**　通用 HTTP 任务在首次就绪前或持续运行中收到自相矛盾的状态。
- **命令**　在 Linux 隔离库执行 `go test -race -count=2 ./cmd/platform -run '^TestHTTPTaskReadyGate$'`。
- **结果**　修复前 `running_released` 的后继误启动。修复后首次放行前不启动后继，`live_released` 在后继已经运行时仅停止后继一次，等待清理确认。
- **原因**　Provider 仅在终态读取释放位，运行中回执即使标记已释放也会被当成有效观测。
- **解决方案**　Provider 拒绝该组合。Runtime 沿用观测缺口处理，按原任务查回，不能用矛盾回执证明释放。

<a id="case-exp-0406"></a>

## CASE-EXP-0406 第四批 · 兼容新增的带默认值必填项导致旧计划被拒

[排查思路 · 模板、场景、参数](#diag-18)　[TestFrozenStartRecheck](../internal/bootstrap/frozen_start_test.go)

- **背景**　目录允许在原合同增加兼容旧请求的带默认值参数，已冻结的计划没有该字段。
- **命令**　`go test ./internal/bootstrap -run TestFrozenStartRecheck -count=1`，随后运行 `go test ./internal/bootstrap ./internal/planner ./internal/catalog -count=1`。
- **结果**　修复前报 `parameters.clientHint: required value absent from frozen plan`。修复后新预览取默认值 0，旧计划原样通过。去掉默认值时仍定位到缺失参数并拒绝。
- **原因**　声明兼容检查和启动复核对必填参数缺失的处理不一致。
- **解决方案**　冻结参数复核仅对无默认值的必填项要求存在。已冻结的值继续核对类型、范围和单位，仍须通过原执行绑定复核。

<a id="case-exp-0407"></a>

## CASE-EXP-0407 第 1 至 6 批联合复核 · 退役接入导致隔离库回归未进入执行链

[排查思路 · 补证、释放、回收](#diag-15)

- **背景**　按手册复核收单、运行接管、补证、历史报告、在线清理和恢复。仅按上轮用例名单回归会漏掉需要 PostgreSQL 的集成用例。
- **命令**　在 Linux 隔离 PostgreSQL 18、第二个还原库及合同测试服务中运行 `go test -race -count=1 -v -timeout 28m ./cmd/platform ./internal/... -run '^Test'`。
- **结果**　修复前有 12 组在正式装配时返回 `retired execution bindings are not accepted`。修复后 12 组均通过。两项真实 Toxiproxy 集成依赖单独验收，合同替身通过。
- **原因**　测试共用的任务登记仍写入专用 Harness 配置。旧场景还把工具采集证据与历史评分混在同一条执行路径中。手册中对应的并发配置和接管命令也已过时。
- **解决方案**　保留生产装配的拒绝条件，集成用例使用已登记的通用 HTTP 目标。按原操作和句柄验证查询、停止、超时、进程中断、占用及重启补证。历史格式仅在测试库构造，复用正式评测和查询，核对晚到证据的归属与报告版本。回归既要运行定向用例，也要逐项核对整包回归的跳过原因。

<a id="case-exp-0408"></a>

## CASE-EXP-0408 第 2、5、6 批 · 已保存的异常任务回执误作释放证明

[排查思路 · 补证、释放、回收](#diag-15)　[TestTaskReceiptSeparatesExitFromRelease](../internal/persistence/task_receipt_test.go) · [TestTaskReleaseNeedsTerminalInspect](../cmd/platform/task_release_proof_linux_test.go)

- **背景**　手册要求进度、重启扫描、补证与报告发布使用相同的释放条件。远端任务退出后，清理仍可能尚未完成。
- **命令**　在隔离 PostgreSQL 18 和回环 HTTP 合同服务下执行 `go test -race -count=1 ./internal/persistence -run '^TestTaskReceiptSeparatesExitFromRelease$'`、`go test -race -count=3 ./cmd/platform -run '^TestTaskReleaseNeedsTerminalInspect$'`。
- **结果**　修复前，写入校验接受了 6 种矛盾快照。隔离库替换单个字段的 8 个反例均显示已释放，恢复扫描缺少该 Run。修复后，异常回执与正常退出待清理均不释放。补证在原证据恢复前返回 503，恢复后同键返回 200，外部调用数不变。
- **原因**　读回时把 JSON 转成文本，只看回收标记，字符串和布尔值无法区分。退出时间、停止决策和步骤完成另有各自的条件。
- **解决方案**　写入时区分任务查找、停止和原任务查询。读回时统一核验原操作的终态查询、投递、错误和布尔类型。单独保留已退出的事实，释放时间必须来自同时满足回收条件的同一回执。

<a id="case-exp-0409"></a>

## CASE-EXP-0409 第 4 批 · 声明对比漏检不可用的参数默认值

[排查思路 · 模板、场景、参数](#diag-18)　[TestCompatibilityRequiresUsableDefaults](../internal/catalog/compatibility_test.go)

- **背景**　新必填项只有在默认值合法并兼容旧输入时才允许沿用原合同。历史计划保留冻结参数。
- **命令**　执行 `go test -race -count=1 ./internal/catalog -run '^TestCompatibilityRequiresUsableDefaults$'`，再运行带基线的工程检查。
- **结果**　修复前，越界整数、字符串形式的布尔值和非整数默认值在原版本与新版本中均被放过。修复后 6 个反例均拒绝，合法的 `0` 与 `false` 在两种版本均通过。
- **原因**　对比仅判断必填参数有没有默认值，未执行目录加载时的类型和约束检查。新版本还会跳过同号比较。
- **解决方案**　对候选声明调用目录加载共用的参数校验，按文件和参数字段返回错误。旧声明只用于比较，原计划不重新填默认值。

<a id="case-exp-0410"></a>

## CASE-EXP-0410 第 7 批 · 在线维护命令误报成功

**排查思路**　退出码为零仍要检查套接字回执是否完整、属于本次操作。响应截断时先查维护结果，避免重复清理。　[TestMaintenanceReceipt](../cmd/platform/maintenance_receipt_linux_test.go)

- **背景**　部署调度器依据在线备份和到期清理命令的退出码及标准输出判断结果。维护请求可能已送达，但调用端没有完整证据。
- **命令**　Linux 执行 `go test -race -count=1 ./cmd/platform -run '^TestMaintenanceReceipt$'`。使用私有 Unix 套接字分别返回空回执、缺字段、错误操作、错误摘要、失败计数矛盾、重复键和尾随数据，再模拟读回超时。
- **结果**　修复前 8 个无效 HTTP 200 响应被当成成功。修复后均非零退出且不输出成功回执。合法回执可读，超时没有再次发请求。隔离候选另通过在线备份、独立摘要复验和清理。
- **原因**　命令在检查 HTTP 状态后直接复制正文。缺失计数又可能与合法零值混淆。
- **解决方案**　备份生产端和读回端共用回执类型，调用端限长读取完整对象并按操作核对必填项、恢复点目录、摘要和计数。异常先查部署日志与恢复点，禁止把客户端失败解释为服务端未执行。

<a id="case-exp-0411"></a>

## CASE-EXP-0411 第 7 批 · 放行核验接受相互矛盾的证明

**排查思路**　先核验磁盘制品，再单独核对监听进程、暂停状态与在途任务。磁盘摘要相同不能排除旧进程仍占端口。　[TestVerifyPausedListener](../cmd/platform/release_test.go) · [TestReleaseInterruptedProbe](../cmd/platform/release_test.go)

- **背景**　安装文件与原验收记录一致时，还需证明当前监听进程正确、已暂停且空闲。恢复证据也应只有一种解释。
- **命令**　执行 `go test -race -count=3 ./cmd/platform -run '^Test(VerifyPausedListener|ReleaseInterruptedProbe|RestoreRejectsAmbiguousEvidence|ReleaseManifestMatchesInstalledApp)$'`，另用同一临时源码的两种 Linux 二进制切换监听进程。
- **结果**　原实现接受重复证明头、冲突的忙碌及就绪字段、重复来源和恢复操作。大小写折叠还使转义长 s 与 ASCII s 指向同一字段。修复后反例均拒绝。暂停时中断核验并发起第二次开放，两个请求都未开放。下一次只核对保持暂停，显式开放重新取证。
- **原因**　单值读取忽略了额外响应头，普通 JSON 解码允许后值替代前值，禁止未知键仍不能排除这种情况。
- **解决方案**　限定证明头唯一，按长度和 UTF-8 校验完整单对象。合同字段名只允许 ASCII，逐层排除重复、空值和未知字段。非 ASCII 文本值仍可用。保留决定锁，成功核对后才允许提交开放决定。

<a id="case-exp-0412"></a>

## CASE-EXP-0412 第 7 批 · 只读恢复误认源库和可写账号

[排查思路 · 重启、恢复、备份](#diag-14)　[TestMaintenanceBackup](../cmd/platform/backup_linux_test.go) · [TestBackupSnapshotExcludesLaterVersion](../cmd/platform/backup_linux_test.go)

- **背景**　刚备份完成时，源库和隔离库可能具有相同的文件索引和历史摘要。恢复就绪还要求独立库、原模式和受限的有效权限。
- **命令**　配置临时 PostgreSQL 18、独立还原库及两个受限登录，用 `go test -race -c ./cmd/platform` 生成测试二进制，在私有挂载空间执行 `-test.run '^TestMaintenanceBackup$'`。另跑 `TestBackupSnapshotExcludesLaterVersion` 和 `TestMigrationProtectsPreviousBatch`。
- **结果**　修复前源库和所有者连接均可启动，换模式仍通过索引比较，单独授予 `UPDATE (status)` 后就绪仍为 200。修复后误连和越权启动均被拒绝。运行中授予该列权限再撤销，就绪依次为 200、503、200。场景副本仍可追加版本。
- **原因**　原先只对场景副本检查部分权限。只读连接设置了事务默认值，但账号仍可能有写权限。探测只验证连通性，索引比较也没有校验库和模式。
- **解决方案**　隔离启动和就绪复查实际库、模式、事务模式及应用表的有效权限。原模式和独立库名在比对索引的同一只读快照内再次核实。只有场景验证账号可向 `scenario_versions` 追加。重新验收必须从干净副本开始。

<a id="case-exp-0413"></a>

## CASE-EXP-0413 第 7 批 · 备份清单冲突或错误省略正文仍被接受

[排查思路 · 重启、恢复、备份](#diag-14)　[TestBackupManifestVerification](../cmd/platform/backup_manifest_test.go) · [TestMaintenanceReceipt](../cmd/platform/maintenance_receipt_linux_test.go)

- **背景**　独立验证须在接触恢复库之前检查清单。文件摘要只能表明读取的字节与记录一致。
- **命令**　执行 `go test -race -count=2 ./cmd/platform -run '^Test(BackupManifestVerification|MaintenanceReceipt)$'`，用每份变体自己的正确摘要复核。另用临时数据库跑在线和停写备份。
- **结果**　原实现把 9 个无效变体都判为成功，包括重复字段、空值、错误的历史摘要格式、重复文件引用、未知或矛盾的省略标记和临时点名称。修复后 9 项均被拒绝，正常过期省略、手动保留及并发清理的用例通过。
- **原因**　普通 JSON 解码允许后值覆盖前值。原读取路径对任意非空省略理由直接跳过，未按导出端的保留规则核实。
- **解决方案**　按同一文件描述符与独立摘要校验结构和内容。导出与读回复用省略规则。验证排序、文件版本、正文键、摘要及载荷大小，拒绝重复和冲突。独立校验通过后仍须与实际恢复库逐项比对。

<a id="case-exp-0414"></a>

## CASE-EXP-0414 第 7 批 · 恢复登记可指向未发布目录

[排查思路 · 重启、恢复、备份](#diag-14)　[TestRestoreResumesWithoutRotatingOrDroppingOperations](../internal/instance/restore_test.go) · [TestRestoreScenarioSettings](../config/deployment_test.go)

- **背景**　导出工作目录在通过读回校验后才改名。回执、恢复登记和隔离启动都要遵守同一发布边界。
- **命令**　执行 `go test -race -count=2 ./internal/instance -run '^TestRestoreResumesWithoutRotatingOrDroppingOperations$'` 和 `go test -race ./config -run '^TestRestoreScenarioSettings$'`。
- **结果**　修复前 `.partial-123` 进入恢复状态。修复后临时点、路径和空白别名均在更换世代之前被拒绝，合法恢复仍可中断后继续。
- **原因**　原登记只要求非空，未检查是否为单个正式恢复点 ID。
- **解决方案**　复用恢复点 ID 校验，并在解析隔离设置时排除临时目录。保留生产端在改名前校验临时目录内容的流程。

<a id="case-exp-0415"></a>

## CASE-EXP-0415 第 7 批 · 恢复证据指向管道时命令阻塞

[排查思路 · 重启、恢复、备份](#diag-14)　[TestDeploymentRecordRejectsPipe](../cmd/platform/restore_linux_test.go)

- **背景**　恢复文件和放行记录只应读取普通文件。读取证据前可能已经持有实例锁。
- **命令**　执行 `go test -race -count=2 ./cmd/platform -run '^TestDeploymentRecordRejectsPipe$'`。用临时目录内无人写入的 FIFO 作为恢复文件。
- **结果**　原实现在一秒后仍等待写端。修复后直接拒绝，正常记录、恢复接管与并发开放测试通过。
- **原因**　先阻塞打开文件，再检查文件类型，遇到管道时无法进入类型检查。
- **解决方案**　Linux 以非阻塞方式打开输入并核对实际文件类型。其他构建在打开前先检查类型，仍保留打开后的校验。

<a id="case-exp-0416"></a>

## CASE-EXP-0416 第 7 批 · 核验期间部署记录变化仍可放行

[排查思路 · 部署、制品、交付](#diag-19)

- **背景**　核对当前监听进程和完成正式恢复均需等待外部结果，期间底层状态卷可能发生变化。
- **命令**　执行 `go test -race -count=3 ./internal/instance -run 'Rechecks'`，另回归正式恢复、并发开放与监听中断。
- **结果**　修复前 5 个反例失败。丢失、损坏或替换决定后仍报告核验成功，同世代回退证据后仍可完成恢复。修复后反例全部拒绝，重启后重新核对可以正常完成并保持暂停。
- **原因**　决定锁只能协调使用同一把锁的命令，不能保证底层文件在等待期间一直不变。
- **解决方案**　在锁内完成外部核验后重新读取整条记录，核对世代、模式、暂停决定和历次证据，无法确认时停止写入。

<a id="case-exp-0417"></a>

## CASE-EXP-0417 第 7 批 · 制品缓存与安装验收的清单校验不一致

[排查思路 · 部署、制品、交付](#diag-19)

- **背景**　复用缓存时须保证服务与清单是同一候选，不能覆盖已验收制品。
- **命令**　运行 `python -m unittest discover -s tests -p test_v3_checks.py`。用隔离 Linux 候选分别执行打包脚本和 `app --release-manifest`。
- **结果**　修复前重复字段、缺时间、额外字段、缺二进制和并发构建等测试失败。修复后两系统的 11 个测试通过。真实打包脚本与 Go 消费端对 4 份异常清单均拒绝。
- **原因**　普通 JSON 解析合并重复键，缓存分支只比对部分字段，两个文件分别替换时未互斥。
- **解决方案**　同架构非阻塞互斥，复核完整清单和源码状态。清单、程序按顺序以硬链接发布，遇到已有文件禁止覆盖。可捕获的发布中断只回收本轮可确认归属的单独清单。残缺缓存拒绝复用。

<a id="case-exp-0418"></a>

## CASE-EXP-0418 第 8 批 · k6 观测字段冲突仍进入负载窗口

[排查思路 · 负载、压测、窗口](#diag-7)　[TestK6RejectsAmbiguousObservations](../internal/provider/k6_stream_test.go)

- **背景**　PG-08.2 要求负载窗口按原操作、场景和实测计数判定。
- **命令**　运行 `go test -count=1 ./internal/provider -run TestK6RejectsAmbiguousObservations`。
- **结果**　修复前 5 组冲突或错拼的观测均被采信。修复后全部拒绝，后续写入仍能排空，未生成稳定窗口。
- **原因**　直接解码到 Go 结构体时重复键可覆盖原值，大小写不同的标签也可绑定同一字段。
- **解决方案**　使用已有唯一字段解析器，逐层核对指标信封、计量值和原操作标签。保留其他自定义标签，异常沿原观测失败路径返回 Runtime。

<a id="case-exp-0419"></a>

## CASE-EXP-0419 第 8 批 · 回放结果缺少原操作身份或字段冲突仍可发布

[排查思路 · 回放、录制、采样](#diag-4)　[TestReplayResultScope](../internal/provider/replay_result_test.go) · [TestProjectSampleChain](../cmd/platform/sample_chain_linux_test.go)

- **背景**　PG-08.5 通过原操作的回放证据区分已响应、结果未知和未发送。各位置的事实必须唯一。
- **命令**　运行 `go test -count=3 ./internal/provider -run TestReplayResultScope`。在隔离 Linux 上用 `go test -race -count=2 ./cmd/platform -run TestProjectSampleChain` 复验真实工具产生的回执和版本化证据。
- **结果**　修复前 7 组异常 JSON 和 3 组双侧为空的身份均触发发布。修复后这些输入均被拒绝。正常响应、未知后跟未发送以及合法空样本错误仍可发布。7 个已确认回执和查询顺序在两轮串联中一致。
- **原因**　原检查只比对两侧身份值。结构体解码容许重复键覆盖、字段名大小写别名和缺失值与零值混淆。
- **解决方案**　读取前校验非空身份，逐层解码唯一字段并检查各状态要求的明细，再验证顺序、数量、返回码和结束原因。仅符合合同时才发布原始文件。旧证据保持原样。

<a id="case-exp-0420"></a>

## CASE-EXP-0420 第 9 批 · 远端任务冲突终态导致提前释放

[排查思路 · 补证、释放、回收](#diag-15)　[TestHTTPTaskContract](../cmd/platform/http_task_linux_test.go)

- **背景**　PG-09.3 要求原任务退出与现场回收分别核验。首次查询确认退出但未回收，下一次查询改报另一终态并携带释放标志。
- **命令**　在 Linux 隔离 PostgreSQL 上运行 `go test -race -count=2 ./cmd/platform -run '^TestHTTPTaskContract$/^terminal-'`。
- **结果**　修复前，执行中第二次查询即可错误收尾，重启后矛盾的终态也能释放占用。修复后，冲突只产生一条审计事件。执行中等到第三次一致观测才收尾，重启时保持隔离，按原操作补证一致后才放行。模拟的旧账本冲突在恢复与进度读取中均不会显示已回收。
- **原因**　先前只按单份回执判断退出和回收，未检查同一 Attempt 历次终态的一致性。
- **解决方案**　在 Run 锁内核对先前有效终态，冲突只保存诊断，不重复写入。恢复、进度和收单检查共用冲突判定，存在冲突时不采信释放时间。

<a id="case-exp-0421"></a>

## CASE-EXP-0421 第 9 批 · 丢失启动响应后已查回的任务仍停在已受理

[排查思路 · 收单、准入、暂停](#diag-21)　[TestRemoteTaskLostReplyThenTimeout](../cmd/platform/task_timeout_chain_linux_test.go) · [TestHTTPTaskReadyGate](../cmd/platform/readiness_linux_test.go)

- **背景**　PG-09.1 和 PG-09.2 要求按原操作恢复进度，同时保留独立的下游就绪条件。
- **命令**　在 Linux 隔离 PostgreSQL 上运行 `go test -race -count=2 ./cmd/platform -run '^Test(RemoteTaskLostReplyThenTimeout|HTTPTaskReadyGate)$/^lost_ready$'`。
- **结果**　修复前，服务端已受理且本地已找回句柄，进度仍为 `accepted`。另一种原操作键模式下，已查询八次仍未发布就绪。修复后两种模式均通过。六次同键并发提交只启动一次，后续本地超时、远端成功及跳过依赖步骤分别可查。
- **原因**　进度更新仅在直接收到启动句柄时触发。按原操作键核对时，即使已有运行中回执，就绪写入仍要求启动响应中的句柄。
- **解决方案**　Runtime 在原任务身份得到持久化证据后补记运行状态。按原操作键核对时，检查绑定、原操作及已入账的成功观测，按观测时间确认生效。定位回执不能充当运行中观测，恢复和补证不重新发布就绪。

<a id="case-exp-0422"></a>

## CASE-EXP-0422 第 9 批 · 只读查询路径展开后与停止接口重叠

[排查思路 · 停止、取消、超时](#diag-12)　[TestHTTPTaskBinding](../internal/bootstrap/http_task_test.go)

- **背景**　PG-09.1 要求冻结可核对的目标，PG-09.2 只能按原操作只读定位。若停止接口使用 POST，停止和查询的模板可能在替换任务 ID 后指向同一路径。
- **命令**　运行 `go test -race -count=2 ./internal/bootstrap -run '^TestHTTPTaskBinding$'`。
- **结果**　修复前，固定查询路径、占位符位置不同的查询模板、固定启动路径三类重叠均能通过装配。修复后拒绝上述登记。不同路径段、不同层级和 GET 查询配 DELETE 停止仍可使用。
- **原因**　原校验只比较 POST 查询和停止模板是否逐字相等，未检查实际路径重叠。
- **解决方案**　同一任务绑定内对 POST 停止与启动、只读 POST 查询逐段比对。路径段数相同且所有固定段均可匹配时拒绝登记，不向目标发起探测。

<a id="case-exp-0423"></a>

## CASE-EXP-0423 第 9 批 · 运行中回执携带错误类型的释放标志仍可授权操作

[排查思路 · 补证、释放、回收](#diag-15)　[TestHTTPTaskContract](../cmd/platform/http_task_linux_test.go) · [TestHTTPTaskReadyGate](../cmd/platform/readiness_linux_test.go)

- **背景**　PG-09.2 和 PG-09.3 在下游首次就绪、持续运行和重启后决定是否停止时，都需要可信的运行中观测。
- **命令**　使用隔离 PostgreSQL 和回环任务服务运行 `go test -race -count=2 ./cmd/platform -run '^Test(HTTPTaskContract|HTTPTaskReadyGate)$/^(bad-flag-restart|running_bad_flag|live_bad_flag)$'`。
- **结果**　修复前错误放行下游，持续依赖未及时失效，重启后还发出一次停止。修复后首次就绪被阻断，持续依赖按观测缺口收尾，重启时只查一次并保留隔离。补证取得原任务有效释放回执后才放行，两轮竞态检查通过。
- **原因**　Provider 只排除了布尔真值，字符串、数字等错误类型仍被解释为可信的运行中状态。
- **解决方案**　运行中允许缺省释放字段，显式字段只接受布尔假值。终态仍然分别记录退出与回收，回收必须有明确的布尔真值。

<a id="case-exp-0424"></a>

## CASE-EXP-0424 第 7、9 批 · CLI 将缺少停止决定或报告结果的回执当成成功

[排查思路 · 停止、取消、超时](#diag-12)　[TestRunHandoffReceipts](../cmd/cli/response_test.go)

- **背景**　PG-07.4 和 PG-09 由不同客户端接力操作同一 Run。停止请求登记、实际停止意图、远端回收和报告发布可以发生在不同时间。
- **命令**　使用回环 HTTP 服务运行 `go test -race -count=2 ./cmd/cli -run '^TestRunHandoffReceipts$'`。
- **结果**　修复前单轮有 9 种无效回执被接受。修复后 4 种有效和 9 种无效回执均符合预期，两轮竞态检查通过。四个入口轮流首发和 MCP 丢失响应后的查回均未重复创建任务。
- **原因**　停止响应只检查了运行状态和请求标识，报告只检查了标识和版本，缺失的决定与结果无法被识别。
- **解决方案**　停止回执必须显式提供停止决定和待核对标志，意图标识与停止决定一致，允许重试返回首次停止意图。报告需已发布、具有有效格式的事件流版本和终态结果。异常响应不写成功输出，停止结果未知时提示查回，不自动重发。

<a id="case-exp-0425"></a>

## CASE-EXP-0425 第 7、8 批 · 代理回执中的冲突字段可能导致误删或误判规则已解除

[排查思路 · 撤销、干预、注入](#diag-6)　[TestProxyStopRequiresOriginalRoute](../internal/provider/toxiproxy_test.go)

- **背景**　带压撤销和重启恢复均按原代理、原路由和本次规则核对。撤销前的观测决定是否发送 DELETE，撤销后的新观测决定能否记录解除。
- **命令**　运行 `go test -count=1 ./internal/provider -run '^TestProxyStopRequiresOriginalRoute$'`。在独立 cgroup、隔离 PostgreSQL 和本机 Toxiproxy 2.13.0 上执行 `go test -race -count=2 ./cmd/platform -run '^TestProxy(OriginalRule|RuleContract)$'`。
- **结果**　修复前 6 种冲突回执错误通过，包括重复路由、重复或大小写冲突的规则列表、重复规则字段、重复属性及空抖动值。修复后 6 项均未产生删除或有效快照。真实代理和合同服务两轮通过。创建回执冲突不重复创建，删除后首次冲突查询不记录解除，后续有效查询只确认一次。
- **原因**　Go 默认结构体解码允许同名或大小写别名覆盖旧值。空抖动值解码到整数映射时也可能被当成零。
- **解决方案**　Provider 对版本、路由和规则逐层检查字段唯一性，创建与查询共用规则核对，数字属性须有明确值。Runtime 保留原有的按原操作复查和解除入账顺序。

<a id="case-exp-0426"></a>

## CASE-EXP-0426 第 1、5 批 · 容器创建和状态回执有歧义时仍被采用

[排查思路 · 补证、释放、回收](#diag-15)　[TestDockerStatusEvidence](../internal/executor/engine_rejection_linux_test.go) · [TestEngineCreationIdentity](../internal/executor/engine_rejection_linux_test.go)

- **背景**　Docker 与 K8s 创建回执决定是否登记任务。观察回执决定是否读取日志及记录退出，回收还需独立确认原资源已消失。
- **命令**　`go test -race -count=2 ./internal/executor -run '^Test(DockerStatusEvidence|EngineCreationIdentity|WorkloadRejectsChangedPod|EngineReleaseProof|RecoveryRejectsDockerName|RecoveredWorkloadProof)$'`
- **结果**　修复前复现 9 种误收，包括 HTTP 206、重复身份、错误命名空间和 Pod 状态冲突。另有 3 种 Docker 运行标志矛盾或为空时仍允许读日志或确认退出。修复后连续两轮通过，另覆盖带 Content-Range 的成功响应和 404。
- **原因**　宽松解码会覆盖重复键，HTTP 部分响应可能恰好能解析。只按单个状态字段分支无法识别相互矛盾的证据。
- **解决方案**　Executor 先排除部分响应，逐层核对协议对象、原身份与状态后再采信。工具标签等业务字段不参与协议校验。保留原来的截止时间、停止与回收流程。

<a id="case-exp-0427"></a>

## CASE-EXP-0427 第 5 批 · 重启时 Docker 名称可能被用作删除目标

[排查思路 · 重启、恢复、备份](#diag-14)　[TestRecoveryRejectsDockerName](../internal/executor/engine_release_linux_test.go)

- **背景**　重启后按本地记录停止原任务，不能把损坏的容器 ID 当作名称发送给引擎。
- **命令**　`go test -race -count=2 ./internal/executor -run '^TestRecoveryRejectsDockerName$'`
- **结果**　写入 64 个非十六进制字符后，修复前本机合同服务收到 1 次删除请求。修复后两轮均为 0 次，返回身份未确认，不标记已回收。
- **原因**　字符长度和通用引擎标识校验无法区分合法 Docker 名称和完整 ID。
- **解决方案**　恢复控制使用与创建相同的 Docker ID 校验，校验通过前不发控制请求。

<a id="case-exp-0428"></a>

## CASE-EXP-0428 第 1、5 批 · 任务工作区中的链接被采信为引擎回执

[排查思路 · 补证、释放、回收](#diag-15)　[TestRecoveryRejectsDockerName](../internal/executor/engine_release_linux_test.go) · [TestRecoveryRejectsLinkedEngineRecords](../internal/executor/engine_release_linux_test.go)

- **背景**　恢复停止、打开已回收产物和清理工作区都要核对本次任务的原始记录。
- **命令**　`go test -race -count=3 ./internal/executor -run '^Test(RecoveryRejectsDockerName|RecoveryRejectsLinkedEngineRecords|EngineRecordBounds|RecoveredWorkloadProof)$'`。
- **结果**　修复前，指向工具输出的任务 ID 令本机合同服务收到一次 DELETE。任务 ID、删除受理、回收完成、缺镜像四类记录替换成符号链接或硬链接时，8 种情况均错误通过。修复后不发送删除，不能据此认定回收。正常回收及重启复查通过。
- **原因**　仅比较文件内容，无法证明读取的是独立的任务记录。
- **解决方案**　读取前复用工作区普通文件校验，核对文件身份、单一链接和私有权限，限制长度。读取失败保留待核对，缺失可选记录与异常记录分开处理。

<a id="case-exp-0429"></a>

## CASE-EXP-0429 第 5 批 · 并发停止在删除受理落盘前重复发送请求

[排查思路 · 同键、幂等、重复发送](#diag-2)　[TestEngineReleaseProof](../internal/executor/engine_release_linux_test.go)

- **背景**　同一任务的恢复停止可能在引擎处理首个请求时再次到达。两个调用都可能读到尚无删除受理标记。
- **命令**　`go test -race -count=3 ./internal/executor -run '^TestEngineReleaseProof$'`。在本机 Docker 和 K8s 合同服务返回第一个 DELETE 响应之前发起第二次回收。
- **结果**　修复前两种引擎各收到 2 次 DELETE，并出现受理文件已存在的冲突。修复后各收到 1 次，后续只核对原对象是否消失和原 Pod 是否已清空。
- **原因**　独占创建回执文件只保护文件写入，无法阻止之前的重复调用。
- **解决方案**　在原工作区目录上申请非阻塞独占锁，覆盖读取受理记录、调用引擎、保存记录和回查。竞争者保持待核对，其他工作区可独立回收。进程退出后由系统释放锁。若发送后回执丢失，仍须依据原任务身份恢复，不能据此承诺远端只收到一次请求。

<a id="case-exp-0430"></a>

## CASE-EXP-0430 PG-03.3 · 启动未对照产物卷，首次读取缺口与历史状态不一致

[排查思路 · 上传、产物、文件](#diag-17)　[TestStartupArtifactInventory](../cmd/platform/artifact_inventory_linux_test.go)

- **背景**　同一索引和目录重启，保留一个未登记正文和一个未完成的临时文件，另移走、截断两个已登记的脚本。
- **命令**　在隔离 PostgreSQL 18 运行 `go test -race -count=3 ./cmd/platform -run '^TestStartupArtifactInventory$'`，另运行 `go test -race -count=3 ./internal/artifact` 中的目录分页、并发登记和读取测试。
- **结果**　原服务未给出启动清单，首次下载缺失文件返回 503。修复后分别识别孤立、缺失和截断正文，保持索引不变。首次和再次读取缺口均返回 409，完整版本仍可下载。并发登记超时不返回半份清单。
- **原因**　孤立文件检查没有接到正式启动流程，保护读取与发布重试使用的缺口记录逻辑不一致。
- **解决方案**　正式服务在恢复后、开放收单前按全状态索引核对目录，读时校验摘要并更新确有缺口的版本。文件状态查询失败、取消和请求身份错误不标记损坏。读失败释放使用保护，保留原索引及期望摘要。

<a id="case-exp-0431"></a>

## CASE-EXP-0431 PG-08 · 补回原产物后仍无法核对中断的压测

[排查思路 · 负载、压测、窗口](#diag-7)　[TestOriginalProducerRecheck](../internal/artifact/inventory_test.go) · [TestLoadSummaryPreservation](../internal/runtime/load_preservation_test.go)

- **背景**　首次确认汇总后中断，再次接手时先移走汇总、放入损坏文件，最后补回原字节。需按原操作核对并释放占用，不得发起新负载。
- **命令**　在隔离库、原生 k6 和委派进程组运行 `go test -race -count=2 ./cmd/platform -run '^TestK6(Summary|Unpublished)Restart$'`，另运行 `go test -race -count=3 ./internal/artifact ./internal/runtime -run '^Test(OriginalProducerRecheck|LoadSummaryPreservation|MixedInputLaunchBarrier)$'`。
- **结果**　首次回归中两个 Runtime 替身未实现状态更新。补齐后，入口测试仍报告 `released=false proofs=1 refs=0 starts=1`。修复后两种重启各通过两轮，启动、核验和证据关联均只有一次，原失败结论保留。
- **原因**　记录缺口后，原生产者再次核对被普通读取规则挡住，无法确认恢复后的正文。
- **解决方案**　仅原生产者可重新核验缺失或损坏的输出。先核对生产身份及索引，验证原正文后按原状态条件写回。状态写入失败关闭读取并保留待核对。正文可读仍需独立核验回执，错版时不释放。测试替身显式检查写入的引用和状态。

<a id="case-exp-0432"></a>

## CASE-EXP-0432 第 1 至 9 批 · 隔离环境并行复跑时目录读取失败与样本报告超时

[排查思路 · 停止、取消、超时](#diag-12)　[TestProjectSampleChain](../cmd/platform/sample_chain_linux_test.go)

- **背景**　WSL 可用总内存约 1.9 GiB，同时跑 Go 竞态回归、多个 PostgreSQL 隔离场景和原生工具。
- **命令**　其他包使用 `go test -p=2 -race -count=1 -v`，服务入口使用 `go test -race -c` 构建后分组运行，包含 `TestProjectSampleChain`。
- **结果**　能力目录读取报 `cannot allocate memory`，样本链在 30 秒内未取得报告。串行运行原样本链两次通过，其他包改用 `-p=1` 后 308 项通过。
- **原因**　目录读取明确遭遇内存不足。样本报告超时出现在同一并行复跑期间，未能单独复现，尚不能确定两者同因。
- **解决方案**　在小内存环境依次运行重置、样本链和其他包。保留原报告等待时间、竞态检测及所有断言，不调整生产时限。

<a id="case-exp-0433"></a>

## CASE-EXP-0433 PG-08 · 带压响应延迟的隔离用例绕过正式收单

[排查思路 · 负载、压测、窗口](#diag-7)　[TestK6InterventionContract](../cmd/platform/load_intervention_linux_test.go) · [TestK6Admission](../cmd/platform/k6_linux_test.go)

- **背景**　单步压测和代理工具均能运行，启用两者后仍无法从场景提交组合。
- **命令**　在隔离 PostgreSQL、k6 和代理合同服务下运行 `go test -count=1 ./cmd/platform -run '^Test(K6InterventionContract|K6Admission|HTTPLoadPreview|CatalogContract)$/^(paired_.*|latency_pair|completed|preview_only)$'`。
- **结果**　原测试要求返回 422，随后替换计划校验。修复后正常组两次提交均返回 202，Run 相同，创建与确认撤销各一次，撤销后取得 500 ms 完整负载窗口。十组组合测试通过。
- **原因**　目录固定返回仅预览，压测仅允许单步，冻结材料复核遗漏依赖且拒绝清理意图。
- **解决方案**　按登记的负载和代理控制通道校验两步组合，复核原清理路径。正常组走正式入口，异常组保留正式校验。未登记控制通道时继续整单拒绝。

<a id="case-exp-0434"></a>

## CASE-EXP-0434 PG-08.5 · 样本链原先需要客户端跨 Run 交接

[排查思路 · 上传、产物、文件](#diag-17)　[TestSingleRunSampleChain](../cmd/platform/sample_chain_linux_test.go) · [TestProjectSampleChain](../cmd/platform/sample_chain_linux_test.go)

- **背景**　单独造数、回放和对账均可运行，原客户端需要下载输出、查询目标和重新上传文件。
- **命令**　在隔离 PostgreSQL、mitmdump 和 DuckDB 环境运行 `go test -count=1 ./cmd/platform -run '^Test(SingleRunSampleChain|ProjectSampleChain|LinuxGeneratorPartialScope)$'`。
- **结果**　原组合资格不允许回放步骤。新用例首次核对零次发送时，测试辅助函数把空审计结果解析为一条 JSON，修正空结果判断后，四个单轮场景、原跨轮场景和十三个造数范围及恢复用例通过。后续将单轮场景扩到七个并复跑以上三组测试，全部通过。直接核对目标请求，四组未放行时均无请求，三组放行时均为七次回放和一次只读查询。
- **原因**　回放缺少可引用的本轮造数范围，查询和回放之间也没有检查成功依赖。
- **解决方案**　将范围输入和录制文件分开绑定，按成功依赖检查只读查询顺序。查询输出不允许部分放行，项目独立提供兼容样本和结果导出脚本。

<a id="case-exp-0435"></a>

## CASE-EXP-0435 PG-11 · HTTP 任务缺少配对预算和独立评分

[排查思路 · 费用、成本、计量](#diag-8)　[TestHTTPTaskModelPair](../cmd/platform/http_task_model_linux_test.go)

- **背景**　页面可配置模型对照，普通异步 HTTP 目标没有登记每侧额度与断言的入口。
- **命令**　在 Linux 隔离 PostgreSQL 下运行 `go test -count=1 ./cmd/platform -run '^TestHTTPTaskModelPair$'`。
- **结果**　六组合同用例通过。两侧均自报成功时，乱序的 A 独立评分失败，B 通过。缺失计数保留上限，预算不足时没有创建远端任务。
- **原因**　目标装配没有提供额度，评分只认历史任务身份。
- **解决方案**　通用 HTTP 目标按需登记模型合同，冻结预算与判据，按原任务取证，评分时保留历史报告兼容。成本仅验证合同字段，真实费用待核实。

<a id="case-exp-0436"></a>

## CASE-EXP-0436 PG-03 · 手动保留缺少用户入口

**排查思路**　用同一产物对比接口可用性与详情页操作入口。接口可写但页面无按钮时先核对前端条件与权限。　[TestManualRetention](../cmd/platform/manual_retention_linux_test.go) · [TestUploadRetryAvailability](../cmd/platform/replay_integration_test.go)

- **背景**　临时样本与证据只能随原期限清理，用户不能主动保留某个版本。
- **命令**　隔离 PostgreSQL 执行 `go test -count=1 ./cmd/platform -run '^Test(ManualRetention|UploadRetryAvailability)$'`，另执行 `go test -count=1 ./internal/artifact ./internal/transport`。
- **结果**　同文件三版分别经项目、证据保留与自然到期，重启后仍可下载保留的版本。覆盖重复提交、错误归属、取消、正文丢失和清理竞争。
- **原因**　原索引支持保留，但正式路由、页面和保留前的正文核验缺失。
- **解决方案**　按项目或原证据定位版本，校验正文后只修改该版本。已到期但仍可保留的样本需先保留再选用，已进入清理的版本禁止恢复。

<a id="case-exp-0437"></a>

## CASE-EXP-0437 PG-08 · 负载带串行前置步骤时无法提交

[排查思路 · 负载、压测、窗口](#diag-7)　[TestK6InterventionContract](../cmd/platform/load_intervention_linux_test.go)

- **背景**　先执行普通准备任务，再发压并限时干预，只有发压和干预重叠。
- **命令**　隔离 PostgreSQL、真实 k6 和代理合同服务执行 `go test -count=1 ./cmd/platform -run '^TestK6InterventionContract$/^paired_prepare'`。
- **结果**　倒序登记后重启、同键重复提交，前置完成事件早于发压启动意图，注入和确认撤销各一次，撤销后观察到 500 ms 有效负载窗口。前置失败时后续调用为零。
- **原因**　预检与收单限制整轮只有两步，Runtime 依靠切片位置推断持续依赖的来源。
- **解决方案**　按依赖 ID 定位来源。带压组合共用图校验，前置仅允许成功后发压，普通任务和录制的重叠限制保持不变。

<a id="case-exp-0438"></a>

## CASE-EXP-0438 PG-08 · 跨项目误绑样本仍能冻结可执行计划

[排查思路 · 跨项目、归属](#diag-11)　[TestK6ProjectCopy](../cmd/platform/load_project_linux_test.go) · [TestFrozenLoadInputRecheck](../internal/bootstrap/load_input_test.go)

- **背景**　B 的目标登记和步骤引用同时指向 A 的压测数据集。登记与引用一致，但样本不属于 B。
- **命令**　隔离 PostgreSQL、真实 k6 及两个 HTTP 合同目标运行 `go test -count=1 ./cmd/platform -run '^TestK6ProjectCopy$'`，用 `TestFrozenLoadInputRecheck` 复验收单。
- **结果**　修复前预览返回 201 并标记可执行。修复后返回 422，定位到 `inputs.sample`，目标未被调用。重新选择 B 的目标和样本后，只有 B 收到请求，报告证据归属本轮。
- **原因**　原逻辑只在收单时核对产物索引，预览仅比对目标登记和场景引用。
- **解决方案**　预览和收单共用压测目标与样本检查。只有未启用执行的只读预览允许登记版本尚未入库。索引超时、取消、过期或归属不符都不能视为通过。

<a id="case-exp-0439"></a>

## CASE-EXP-0439 PG-03 · 保留文件的 OpenAPI 写入示例缺失

[排查思路 · 上传、产物、文件](#diag-17)　[TestManualRetention](../cmd/platform/manual_retention_linux_test.go)

- **背景**　文件保留请求使用内联合同，写入示例检查无法解析对应组件。
- **命令**　`python3 -B scripts/check/project.py go` 及隔离库 `TestManualRetention`。
- **结果**　首次检查报 `/artifacts/retain: missing example or decoder`。补齐后两项均通过，未指定架构差异基线。
- **原因**　新增接口时未提供具名请求示例与严格解码用例。
- **解决方案**　沿用原互斥字段约束，将请求移到 `RetainArtifact` 组件并补充示例和解码检查。现有调用方无需改动。

<a id="case-exp-0440"></a>

## CASE-EXP-0440 Executor · 恢复测试的 Unix 套接字路径过长

[排查思路 · 重启、恢复、备份](#diag-14)　[TestRecoveredWorkloadProof](../internal/executor/engine_release_linux_test.go)

- **背景**　Linux 隔离测试目录较长时，K8s 任务接管用例在建立合同服务前失败。
- **命令**　`python3 -B scripts/check/project.py go`，定位后在原临时目录执行 `go test -count=10 ./internal/executor -run '^TestRecoveredWorkloadProof$'`。
- **结果**　初次出现 `listen unix …/api: bind: invalid argument`。缩短目录后先复验五轮，修复后在原目录十轮及全仓门禁通过。
- **原因**　测试套接字路径同时包含临时根目录、测试名和完整操作句柄，可能超过系统路径长度限制。
- **解决方案**　沿用相邻 Docker 恢复用例的做法，将测试监听文件放在独立的 `t.TempDir()` 下。保留原工作目录、身份核验与删除次数断言，生产路径不变。

<a id="case-exp-0441"></a>

## CASE-EXP-0441 PG-09 · 重启测试清理与在途评测查询发生死锁

[排查思路 · 重启、恢复、备份](#diag-14)　[TestHTTPTaskContract](../cmd/platform/http_task_linux_test.go)

- **背景**　隔离 PostgreSQL 下并发执行多组竞态回归，远端停止后的释放核对用例在清理临时模式时失败。
- **命令**　`go test -race -count=8 ./cmd/platform -run '^TestHTTPTaskContract$/^stop-release-restart$'`，随后按 PG-09 和 PG-11 复跑远程任务及模型评测组。
- **结果**　初次出现 SQLSTATE 40P01。修复后单分支连续八轮通过。组合回归一度达到测试包总时限 300 秒，单独以 600 秒总时限复跑，22 个顶层测试均通过，耗时约 232 秒。业务等待和收尾时限未修改。
- **原因**　数据库日志显示 DROP SCHEMA 与 PendingEvaluations 读取交叉等待。旧测试让两套评测工作线程共用一个模式，部分重启后补证也走了旧服务。客户端取消查询到 PostgreSQL 完成连接清理之间还有时间差。
- **解决方案**　重启前关闭原服务，恢复后的查询与补证使用新实例。每个测试模式设置唯一连接标识，删除前限时等待该模式的连接退出。超时保留现场并报错，不杀其他会话，不吞掉清理错误。

<a id="case-exp-0442"></a>

## CASE-EXP-0442 PG-09、PG-11 · 模型用量标志可能被配置成资源释放信号

[排查思路 · 评分、配对、轨迹](#diag-9)　[TestHTTPTaskBinding](../internal/bootstrap/http_task_test.go) · [TestHTTPTaskModelPair](../cmd/platform/http_task_model_linux_test.go)

- **背景**　启用模型评测的 HTTP 任务在原任务释放后才允许启动对照组。用量完整只说明统计口径，不能证明资源已释放。
- **命令**　`go test -race -count=1 ./internal/bootstrap -run '^TestHTTPTaskBinding$'` 和 `go test -race -count=1 ./cmd/platform -run '^TestHTTPTaskModelPair$'`。
- **结果**　修复前装配接受了将 `usage_complete` 当作 `released` 等 36 种冲突映射。修复后全部拒绝。Linux 隔离 PostgreSQL 和 HTTP 合同服务下，七个模型配对子用例通过，包括先返回完整用量、稍后才确认释放的情况。
- **原因**　原有配置只核对控制字段之间的冲突，遗漏模型结果和用量字段。两类布尔信号可能读到同一个值。
- **解决方案**　装配和预览共用的模型校验拒绝固定评测字段兼作任务控制字段。普通 HTTP 任务保持原有映射。验收时核对 B 的启动时机、A 的原任务身份与最终计量。

<a id="case-exp-0443"></a>

## CASE-EXP-0443 PG-07 · 交付索引可误用自身作证据，单项可混入其他候选身份

[排查思路 · 报告、证据、复盘](#diag-16)

- **背景**　独立检查交付记录时，填写了文件路径也可能没有可供复核的验收正文。
- **命令**　`python -m pytest -q tests/test_v3_checks.py -k DeliveryTests`，再用隔离临时目录复核命令行退出码和 Linux 符号链接。
- **结果**　原检查接受候选身份与索引自身、两者的硬链接及六种单项身份冲突。修复后均被拒绝，普通共享证据可读。命令行对完整、缺证、解析失败分别返回 0、1、2，输入目录内容保持不变。
- **原因**　原检查只看顶层候选一致、路径范围和文件大小，没有核对文件身份与单项声明。
- **解决方案**　解析真实路径，按文件身份排除两份输入，检查可读性和非空白内容，核对重复声明的候选信息。发布人仍需人工复核正文，开单命令保持原样。

<a id="case-exp-0444"></a>

## CASE-EXP-0444 PG-08 · 模拟丢失恢复窗口时没有找到待修改的观测

[排查思路 · 负载、压测、窗口](#diag-7)　[TestK6Intervention](../cmd/platform/load_intervention_linux_test.go) · [TestK6InterventionContract](../cmd/platform/load_intervention_linux_test.go)

- **背景**　缺测用例先执行正常带压干预和撤销，再从对应的恢复窗口移除计数，验证报告不会将该窗口判为已覆盖。
- **命令**　隔离 PostgreSQL、k6 和独立进程组下执行 `go test -race -count=2 ./cmd/platform -run '^TestK6Intervention(Contract)?$/^paired_missing_window$'`，并复跑 `TestK6InterventionContract`。
- **结果**　首次合同代理组合回归出现 `sql: no rows in result set`。真实 Toxiproxy 同路径通过。调整后真实代理与合同代理各连续两轮通过，均确认一次注入、一次撤销和一个恢复窗口，缺证后报告判为未核实。
- **原因**　模拟缺证的 SQL 没有命中与恢复结束时间相同的观测。初次日志没有步骤状态，无法区分当时未形成恢复窗口还是观测不匹配，尚不能确定触发原因。
- **解决方案**　仅为该用例多留 2 秒负载时间。仍按精确恢复窗口移除计数，未命中时报告步骤状态、错误码、观测数量和结束时间，继续判失败。生产预算、干预时长和恢复证据要求保持原样。

<a id="case-exp-0445"></a>

## CASE-EXP-0445 PG-05 · HTTP 任务并发登记停止及退出后仍可转发

[排查思路 · 停止、取消、超时](#diag-12)　[TestHTTPTaskStopAuthorization](../cmd/platform/http_task_linux_test.go) · [TestHTTPTaskContract](../cmd/platform/http_task_linux_test.go)

- **背景**　两个调用方可能根据同一份恢复快照作出停止决定。另一个在途查询也可能在登记停止后、Dispatcher 复查前确认任务退出。
- **命令**　Linux 隔离 PostgreSQL 18 和本机 HTTP 合同服务，执行 `go test -race -count=5 ./cmd/platform -run '^TestHTTPTaskStopAuthorization$'`。复核 `TestHTTPTaskContract`、`TestHTTPTaskReadyGate` 和 `TestTaskReleaseNeedsTerminalInspect`。
- **结果**　修复前第二个停止登记返回空错误，已确认退出后合同服务收到意外 DELETE。修复后只有一个登记成功，退出后没有外部停止请求，一次原句柄查询取得释放证明。两组反例各连续通过 5 轮。PG-05 点名的 32 个顶层用例均匹配通过。
- **原因**　Run 锁内只拦截重复启动。控制转发校验核对本次请求和原绑定，却没有复查其他停止登记以及期间入账的退出证据。
- **解决方案**　正常 HTTP 停止按原 Attempt 在 Run 锁内去重。转发前拒绝已有退出证明或停止登记冲突的请求。保留原操作的只读查回，未证实释放时仍隔离。

<a id="case-exp-0446"></a>

## CASE-EXP-0446 PG-05 · 停止去重误拦存储中断后的事实补记

[排查思路 · 停止、取消、超时](#diag-12)　[TestHTTPTaskStopAuthorization](../cmd/platform/http_task_linux_test.go)

- **背景**　复核停止登记修复时，模拟先有一次离线停止尝试，存储恢复后发现同一 Attempt 已有另一条停止登记。
- **命令**　`go test -race -count=1 ./cmd/platform -run '^TestHTTPTaskStopAuthorization$/outage-backfill'`。
- **结果**　首次复验报 `execution call already recorded`。修复后能按原身份保存离线调用和未知送达回执，历史中的两条停止记录都不能再转发。
- **原因**　普通停止和原调用补记共用记账入口，先前的去重条件把历史事实当作一次新的执行请求。
- **解决方案**　只对新停止登记做动作去重。补记沿用原操作身份、实际尝试时间、原截止和请求摘要检查，保留不同请求的事实，不重发。

<a id="case-exp-0447"></a>

## CASE-EXP-0447 PG-05 · 通用 HTTP 任务的启动回执互相矛盾时仍能转发和释放

[排查思路 · 补证、释放、回收](#diag-15)　[TestArchivedLateRecords](../cmd/platform/late_records_linux_test.go)

- **背景**　启动已返回句柄，或响应丢失后按原操作查到任务。此时同一启动又收到不同结果 ID 的明确未下发回执。
- **命令**　隔离 PostgreSQL 与回环服务下执行 `go test -race -count=1 ./internal/runtime ./cmd/platform -run 'TestHTTPTaskContradictory|TestHTTPTaskConflicting|TestArchivedLateRecords'`。
- **结果**　修复前人工核对受理了矛盾证据，重启扫描仍认可释放，已登记的查询和停止均到达替身。重评暂停发布，但新快照已包含争议操作的晚到记录。修复后控制请求数为零，进度隐藏释放时间，恢复保留隔离，重评快照不采纳争议记录。正常查回及历史重评通过。
- **原因**　HTTP 任务允许丢失启动响应后按原操作查回。原恢复逻辑未区分响应缺失和明确未下发，持久层也未把相互矛盾的不同结果合并判定。
- **解决方案**　按原尝试汇总启动、已登记句柄和有效观测。自动恢复和人工核对共用启动条件。转发前、确认启动与就绪、收尾、进度和重评读取均复查同一尝试的证据。

<a id="case-exp-0448"></a>

## CASE-EXP-0448 PG-05 · 证据接口合同无法在旧基线上复验

[排查思路 · 报告、证据、复盘](#diag-16)

- **背景**　EXP-06 将同一份合同测试复制到 Git 基线，旧版证据路由注册函数还没有可写标志。
- **命令**　`PG_ARCH_BASE=HEAD PG_ARCH_HEAD=WORKTREE python3 scripts/check/project.py go`。
- **结果**　基线 `8c6293d` 首次报 `too many arguments in call to RegisterEvidenceQueries`，只完成 19 项。修复后基线和当前工作树各通过 22 项，故障事实一致。基线没有旧架构检查器，旧规则回放未验证。
- **原因**　共享测试直接调用新签名，导致旧版整个 transport 测试包不能编译。
- **解决方案**　仅在测试中适配两种已知注册签名，未知签名直接失败。两版均经过原有的 HTTP 路由和相同的非法标识断言。

<a id="case-exp-0449"></a>

## CASE-EXP-0449 PG-05 · 通用 HTTP 任务在终态后收到运行中回执却没有进入核对

[排查思路 · 补证、释放、回收](#diag-15)　[TestTaskAfterTerminal](../cmd/platform/post_terminal_linux_test.go) · [TestTaskCaseReviewAfterDeadline](../cmd/platform/post_terminal_linux_test.go)

- **背景**　F08 要求保留已发布报告与原释放记录，同时处理可能仍有影响的原操作。进度和取消接口已经能读取未关闭异常。
- **命令**　在隔离 PostgreSQL 和本地 HTTP 合同服务下执行 `go test -count=1 ./cmd/platform -run '^(TestTaskAfterTerminal|TestTaskCaseReviewAfterDeadline|TestTaskCaseStopRestart)$'`，并用 `go test -count=1 ./internal/runtime -run '^TestTaskCaseGate$'` 核对启动许可。
- **结果**　修复前无法排序的运行中回执写入后，异常记录为 `total=0 open=0`，预期为 `1/1`。修复后重复回执不新增异常或续期。停止已登记而远端仍在运行时，重启只查原任务。超时后独立目标可以提交，原目标经人工核对确认释放后恢复受理。
- **原因**　收据写入只追加了事件，未在原 Run 的事务内登记或关闭异常，运行时也没有按目标恢复隔离的路径。
- **解决方案**　能证明更早的观测只归档。先后不明时保留原结论，按原句柄重新查询。确认仍在运行才中断冲突启动并在合同允许时止损。独立核对窗口随异常持久化，停止应答不能解除隔离。按原任务确认退出和释放后关闭，保留既有报告。

<a id="case-exp-0450"></a>

## CASE-EXP-0450 PG-05 · 预检后原批次出现异常，重发返回了错误的状态码

[排查思路 · 同键、幂等、重复发送](#diag-2)　[TestRetryCaseDuringPreflight](../cmd/platform/task_case_admission_linux_test.go)

- **背景**　PG-05.6 要求原样重发直到占槽时都满足原批次已释放的条件。已经受理的请求仍可查回。
- **命令**　`go test -count=1 ./cmd/platform -run '^TestRetryCaseDuringPreflight$'`。
- **结果**　修复前返回 503。修复后新键返回 `409 retry_not_released`，旧键返回 202 和同一 Run，数据库及外部启动计数不增加。
- **原因**　预检结束后，目标隔离先于重发来源判断，提前返回了通用恢复错误。
- **解决方案**　Runtime 在最终占槽的临界区检查原 Run 的未决异常。保留同键优先查回和受理事务内的原批次行锁复查。

<a id="case-exp-0451"></a>

## CASE-EXP-0451 PG-05 · 并发恢复扫描把已关闭的异常重新带回

[排查思路 · 并发、名额、排队](#diag-13)　[TestTaskCaseScanIsolation](../internal/runtime/task_case_test.go) · [TestTaskCaseGate](../internal/runtime/task_case_test.go)

- **背景**　后台核对和新提交都读取隔离范围。旧查询可能在新提交确认关闭并占槽后才返回。
- **命令**　`go test -count=1 ./internal/runtime -run '^(TestTaskCaseScanIsolation|TestTaskCaseGate)$'`。
- **结果**　修复前旧查询中断了新持有者，后续回执也能改写工作线程正在使用的快照。修复后两个交错顺序均通过。
- **原因**　写入保护没有区分并发读取的先后，工作线程与准入检查还共享同一切片。
- **解决方案**　读取结果按发起次序应用，旧结果不能覆盖已经生效的新读取。工作线程和准入检查各自保留快照。

<a id="case-exp-0452"></a>

## CASE-EXP-0452 PG-05 · 终态后核对未采纳新证据，旧观测却能授权停止

[排查思路 · 停止、取消、超时](#diag-12)　[TestTaskCaseEscalation](../cmd/platform/task_case_admission_linux_test.go) · [TestTaskCaseActiveOwner](../cmd/platform/task_case_admission_linux_test.go)

- **背景**　同一操作已有待核对记录时，要确定新证据是否足以触发止损，原有预算和执行槽归属保持不变。
- **命令**　`go test -count=1 ./cmd/platform -run '^(TestTaskCaseEscalation|TestTaskCaseActiveOwner)$'`，使用隔离 PostgreSQL 和本地 HTTP 合同服务。
- **结果**　修复前独立查询确认仍在运行后，原记录仍显示未确认。早于本次查询的运行中观测也能登记停止。修复后新证据只确认一次，旧观测无法授权停止。同目标的两个任务各按原句柄停止一次，独立目标上的新任务正常完成。旧任务关闭期间新任务仍持槽。
- **原因**　已有记录时直接跳过了新确认，停止校验又只检查了异常编号和运行状态。
- **解决方案**　按原异常追加确认事件。根据本次查询的原始调用、回执归属和观测时间核验新鲜度，恢复扫描和停止授权使用同一判据。重复证据不重开异常，不延长截止时间。

<a id="case-exp-0453"></a>

## CASE-EXP-0453 PG-06 · 启动应答丢失后重评漏掉已入账的查询结果

[排查思路 · 报告、证据、复盘](#diag-16)　[TestLateRecordsAfterLostStartReply](../cmd/platform/late_records_linux_test.go) · [TestArchivedLateRecords](../cmd/platform/late_records_linux_test.go)

- **背景**　按操作 ID 寻址的 HTTP 任务已被接收，客户端中断后仍能查询原任务。后续同一任务的查询补回了记录状态。
- **命令**　`go test -count=1 ./cmd/platform -run '^(TestLateRecordsAfterLostStartReply|TestArchivedLateRecords)$'`
- **结果**　修复前新重评漏掉了晚到的记录格式错误。修复后新键能读取该状态，同键返回原快照。启动一次，重评期间没有调用外部工具。冲突身份仍不能补证。
- **原因**　重评只查启动回执写入的外部句柄。丢失应答时该列为空，收尾按原操作 ID 查回的证据因此被排除。
- **解决方案**　重评与收尾共用原任务句柄解析规则，继续核对启动、查询登记、回执摘要、尝试身份、终态与事件截止序号。

<a id="case-exp-0454"></a>

## CASE-EXP-0454 PG-06 · 重评丢失原文件引用并混淆上传样本状态

[排查思路 · 报告、证据、复盘](#diag-16)　[TestReassessmentUploadBinding](../cmd/platform/reassessment_evidence_linux_test.go) · [TestManualRetention](../cmd/platform/manual_retention_linux_test.go)

- **背景**　首版报告已引用一个上传样本。重评受理时分别模拟版本错配、已到期和手动保留，再从原库恢复。
- **命令**　`go test -count=1 ./cmd/platform -run '^(TestReassessmentUploadBinding|TestManualRetention)$'`，使用隔离 PostgreSQL 和本地样本。
- **结果**　修复前错配时文件引用为空，已到期样本记为缺失。修复后原引用保留，错配版仍拒绝下载，到期与已核验分开记录。同键并发只受理一次，复盘导出分别显示发布时判定与当前可用性。
- **原因**　重评从当前关联取文件标识，只按运行产物的生产关系核对。上传样本没有生产尝试，下载也未核对本次实际输入使用。
- **解决方案**　从首版取固定引用，另查当前关联。上传样本核对项目、本轮输入使用和证据关联，保留已释放的使用历史。关联错配固定为缺项，修复索引后另用新键核验。

<a id="case-exp-0455"></a>

## CASE-EXP-0455 PG-06 · 异常输入快照可以跳过正文核验

**排查思路**　检查快照解析失败后是否仍读取正文。用相同元数据替换正文，若结果不变则检查提前返回分支。　[TestFrozenInputCannotDeclareVerification](../internal/evaluation/handoff_test.go) · [TestFrozenReportScope](../internal/persistence/evaluation_snapshot_test.go)

- **背景**　评测从持久化快照接手时，只有实际读取并核验的文件才能得到已核验结论。
- **命令**　`go test -count=1 ./internal/evaluation ./internal/persistence -run '^(TestFrozenInputCannotDeclareVerification|TestFrozenReportScope)$'`
- **结果**　修复前快照自带 verified 或关联缺失却声称可用时仍可生成结论。修复后拒绝这两种输入，发布时也拒绝修改冻结的关联状态。
- **原因**　工作进程直接复用所有非 available 状态，未区分受理时的文件可用性和核验后的判定。
- **解决方案**　接手与发布共用快照校验。检查证据 ID、文件引用和缺项状态，禁止从输入直接取得核验通过结论。

<a id="case-exp-0456"></a>

## CASE-EXP-0456 PG-06 · 允许整窗缺测时误收错位样本

[排查思路 · 负载、压测、窗口](#diag-7)　[TestStandaloneLoadEvidence](../internal/runtime/load_run_test.go) · [TestTerminalLoadCoverage](../internal/persistence/load_coverage_test.go)

- **背景**　配置允许缺一个窗口，分别投递跳过完整窗口和只错开半个窗口的样本。
- **命令**　`go test -count=1 ./internal/runtime -run '^TestStandaloneLoadEvidence$/^(aligned_gap|shifted_gap|gap|overlap|late|duplicate)$'`，另用隔离 PostgreSQL 执行 `TestTerminalLoadCoverage/shifted_gap` 和 `duplicate_delivery`。
- **结果**　修复前只错开半窗也能通过。修复后整窗缺口仍按预算处理，半窗错位在 Runtime 和入库时均被拒绝。终态重复投递后原窗口和采集请求数不变，同窗改值被拒绝。
- **原因**　实时路径只累计缺测时长，向前跳过窗口时没有校验起点是否对齐。
- **解决方案**　从上个封闭窗口的结束时间计算偏移，按冻结的采样宽度检查整除。写入端在原 Run 锁内复核。

<a id="case-exp-0457"></a>

## CASE-EXP-0457 PG-06 · 独立计数缺失时仍确认恢复期负载

[排查思路 · 负载、压测、窗口](#diag-7)　[TestTerminalLoadCoverage](../internal/persistence/load_coverage_test.go)

- **背景**　带压干预使用独立计数源。收尾时需要按同一次尝试逐窗重读发压端和计数源的证据。
- **命令**　`go test -count=1 ./internal/persistence -run '^TestTerminalLoadCoverage$'`，使用隔离 PostgreSQL 临时表。
- **结果**　修复前独立计数为零、超时或串到其他尝试时仍返回 verified。修复后缺请求、漏下发、回执错配、零计数和中断均不确认覆盖，不生成对比数据。连续恢复两次只记录一次中断。未配置独立源的正常样本仍通过。
- **原因**　实时放行检查了独立回执，但首版评测只复读了发压端计数。
- **解决方案**　收尾事务按事件顺序逐窗匹配原请求、下发和回执。核对冻结绑定、采集身份、被观察操作及起止时刻。保留零计数与缺测的区别，缺少有效正计数时不推断有负载。

<a id="case-exp-0458"></a>

## CASE-EXP-0458 PG-06 · 干预边界取错时仍确认覆盖

[排查思路 · 撤销、干预、注入](#diag-6)　[TestTerminalLoadCoverage](../internal/persistence/load_coverage_test.go)

- **背景**　首版报告需要证明干预前已经具备稳定负载，恢复期样本产生于干预之后。
- **命令**　`go test -count=1 ./internal/persistence -run '^TestTerminalLoadCoverage$/^(no_start|wrong_start|wrong_operation|after_start|complete|original_stream_only|interrupted)$'`，另定向复验 `expired_request`、`early_recovery`。
- **结果**　修复前缺少启动记录、操作错配、放行证据晚到或恢复窗口早于启动均可得到 verified。修复后这些情形均为 unverified，正常双源和单源样本保留窗口及分段计数。
- **原因**　查询只取同一步骤的最早启动序号，未将该序号与本次尝试及两侧证据的入账顺序共同校验。
- **解决方案**　核对原启动请求的 Run、步骤、尝试、请求、操作和绑定摘要。稳定期放行证据必须先于启动请求，恢复窗口必须晚于该请求。

<a id="case-exp-0459"></a>

## CASE-EXP-0459 PG-06 · 实测零的基线缺少分子仍可查回

[排查思路 · 报告、证据、复盘](#diag-16)　[TestReportBaseline](../cmd/platform/baseline_test.go)

- **背景**　首版基线保存后发布新版本，另存一份匹配数为零的基线。分别删除分子、改为 null、恢复为显式零。
- **命令**　隔离 PostgreSQL 中执行 `go test -count=1 ./cmd/platform -run '^TestReportBaseline$/^(invalid_id|saved_zero|declared_units)$'`，另定向执行 `concurrent_save`。
- **结果**　修复前分子缺失和 null 均返回 200，格式错误的 64 位 ID 返回 404。修复后统计缺项返回 503，实测零返回 200，ID 格式错误返回 400。两个并发保存只写一条，读取超时后仍可查回原值。
- **原因**　JSON 未赋值的整数默认是零。路径只检查长度。原用例在新版本发布前修改 Run 时段，导致后面的统计篡改检查也可能因时间不符而通过。
- **解决方案**　读取时先将分子置于无效范围，要求明确的非负数。按原报告复核所有字段，仅允许比例指标在原计数不变时采用 ratio 或 percent。按小写十六进制校验 ID。测试固定 Run 的起止时间，再独立验证篡改。

<a id="case-exp-0460"></a>

## CASE-EXP-0460 PG-06 · OpenAPI 查回基线缺少统计字段

[排查思路 · 报告、证据、复盘](#diag-16)　[TestBaselineResponseSchema](../internal/transport/openapi_test.go)

- **背景**　保存和查回基线均由 Go 返回完整统计对象，客户端依赖其中的窗口、单位和计数。
- **命令**　`go test -count=1 ./internal/transport -run '^TestBaselineResponseSchema$'`
- **结果**　修复前查回接口引用请求模型，Measurement 缺少必填项。修复后三个入口的成功响应均匹配 Go 实际输出。
- **原因**　原快照检查覆盖了请求字段，未核对三个响应使用的结构。
- **解决方案**　将查回响应改为 Measurement，声明固定字段和单位，按 Go 序列化结果检查必填字段。分窗选择字段保留为可选项。

<a id="case-exp-0461"></a>

## CASE-EXP-0461 第 1、5 批 · 重启后已有回收标记时遗漏原引擎和任务身份校验

[排查思路 · 重启、恢复、备份](#diag-14)　[TestRecoveredReleaseBinding](../internal/executor/engine_release_linux_test.go) · [TestRecoveredWorkloadProof](../internal/executor/engine_release_linux_test.go)

- **背景**　重启后查停、取回产物和清理工作区都要识别原任务。
- **命令**　`go test -count=1 ./internal/executor -run '^Test(RecoveredReleaseBinding|RecoveredWorkloadProof|RecoveryRejectsDockerName|RecoveryRejectsLinkedEngineRecords|EngineReleaseProof)$'`
- **结果**　修复前，错误 Docker ID、已换引擎或缺失登记时均可能确认回收并移除工作区。修复后这三种情况拒绝读取和清理，原绑定仍能恢复。5 项定向测试通过。
- **原因**　已有回收标记的分支在校验当前登记和引擎专用 ID 格式前返回，其他读取路径也信任了该标记。
- **解决方案**　统一核对工作区摘要、当前登记、任务 ID 和回收记录。原身份不能确认时保留现场。

<a id="case-exp-0462"></a>

## CASE-EXP-0462 第 2 批 · 管理接口的部分响应被用于确认任务

[排查思路 · 接口、合同、OpenAPI](#diag-20)　[TestHTTPPartialStartRemainsUnknown](../internal/executor/http_task_test.go) · [TestHTTPTaskRejectsPartialProof](../internal/provider/http_control_budget_test.go)

- **背景**　启动、查回与停止共用受控 HTTP 请求。即使片段可以解析为 JSON，也不能作为完整回执。
- **命令**　`go test -count=1 ./internal/executor ./internal/provider -run '^Test(HTTPPartialStartRemainsUnknown|HTTPTaskRejectsPartialProof|ProxyFailureBoundary|ProxyWithdrawalDuringDial|HTTPTaskControlLanes|StopQueueDeliveryBoundary|OriginalTaskConfirmationCapacity|ProxyStopRequiresOriginalRoute)$'`
- **结果**　修复前带 Content-Range 的 202 启动响应会交给上层，定位、两种查询和停止均可被误认成功。修复后保留未知状态且不产生快照，完整查询仍可确认释放。8 项定向测试通过。
- **原因**　执行器仅向上层传递状态码和正文，丢失了表示部分内容的响应头。
- **解决方案**　在受控管理请求返回前拒绝 206 和带 Content-Range 的响应。已发送的操作保留原身份，不自动重发。

<a id="case-exp-0463"></a>

## CASE-EXP-0463 第 2 批 · 管理响应正文读取中断时丢失本地原因

**排查思路**　区分收到响应头和读完响应体两个时间点。中途断流时核对本地取消原因，不能凭 HTTP 状态认定成功。　[TestHTTPTaskBodyInterruption](../internal/provider/http_control_budget_test.go) · [TestHTTPTaskControlLanes](../internal/executor/http_task_test.go)

- **背景**　查询已收到响应头，服务只写入一部分正文后停止响应。
- **命令**　`go test -count=1 ./internal/provider ./internal/executor -run '^Test(HTTPTaskBodyInterruption|HTTPTaskControlLanes|StopQueueDeliveryBoundary|OriginalTaskConfirmationCapacity)$'`
- **结果**　修复前超时、主动取消均只返回正文无效。修复后能分别识别两种原因，未发布部分结果，原任务可以再次查回。4 项定向测试通过。
- **原因**　请求发送阶段保留了上下文错误，读取正文失败时只返回通用错误。
- **解决方案**　读取失败时将上下文原因与脱敏错误一起返回，保留已发送但结果未知的语义，退出时归还名额。

<a id="case-exp-0464"></a>

## CASE-EXP-0464 第 4 批 · 数值默认值在目录校验和预览中的比较结果不一致

[排查思路 · 模板、场景、参数](#diag-18)　[TestNumericDefaultBounds](../internal/catalog/defaults_test.go) · [TestCompatibilityRequiresUsableDefaults](../internal/catalog/compatibility_test.go)

- **背景**　同一声明的默认值需要通过版本兼容检查、目录加载和计划预览。
- **命令**　`go test -count=1 ./internal/catalog ./internal/planner -run '^Test(NumericDefaultBounds|CompatibilityRequiresUsableDefaults|ContractCompatibility|PreviewServiceFreezesEffectiveParameterAndRejectsLimit)$'`
- **结果**　修复前正数超上限、负数低于下限和无符号整数超上限均能通过前两处检查。修复后两处均拒绝，等于边界和合法小数仍通过。4 项定向测试通过。
- **原因**　默认整数先转为浮点数，可能与相邻上限或下限舍入到同一个值。预览按原始 JSON 数字比较。
- **解决方案**　校验声明时按预览可见的十进制表示精确比较默认值与已解析的界限，保留原字段类型与有限数限制。

<a id="case-exp-0465"></a>

## CASE-EXP-0465 第 6 批 · 组合压测连续缺测超限后仍发出就绪事件

[排查思路 · 负载、压测、窗口](#diag-7)　[TestPairedLoadGapBeforeCollection](../internal/runtime/load_run_test.go) · [TestStandaloneLoadEvidence](../internal/runtime/load_run_test.go)

- **背景**　500 毫秒的窗口无覆盖，随后又缺少一个整窗。下个完整窗口到达时，连续缺测已超过 500 毫秒的容忍时间。
- **命令**　`go test -count=1 ./internal/runtime -run '^Test(PairedLoadGapBeforeCollection|StandaloneLoadEvidence|LoadEvidenceAtPoolBoundary|LoadLossRevokesBeforeWriteReturns|LoadRecoveryWaitsForCompleteWindow|LoadRecoveryCoverage)$'`
- **结果**　修复前两条组合路径都发布了一次就绪事件，配置独立读端时还多发了一次采集。修复后原始窗口仍保存，超限时就绪和独立采集均为零，等于上限时正常采集并放行。6 项定向测试通过。
- **原因**　组合路径写入窗口时会同时触发采集和就绪判断，调用方在写入返回后才累计连续缺测时长。
- **解决方案**　先累计未覆盖窗口和缺失整窗。超限时先关闭后继放行，再经原存储写入证据并返回止损错误，绕过独立读端和就绪通知。

<a id="case-exp-0466"></a>

## CASE-EXP-0466 第 1、5 批 · 引擎确认回收后本机核验中断，停止回执误报未发送

[排查思路 · 停止、取消、超时](#diag-12)　[TestRecoveredWorkloadProof](../internal/executor/engine_release_linux_test.go) · [TestRecoveredReleaseBinding](../internal/executor/engine_release_linux_test.go)

- **背景**　重启后按原任务查停。引擎已确认删除，读取本机进程组状态却失败。
- **命令**　`go test -count=1 ./internal/executor -run '^Test(RecoveredWorkloadProof|RecoveredReleaseBinding)$'`
- **结果**　修复前查回成功后得到 `not_dispatched`。修复后引擎只收到一次删除，进程组证据缺失时不确认释放，重试只读本地标记，证据恢复后才返回回收完成。2 项通过。
- **原因**　打开进程组、读取状态或发送本机终止前中断时，固定返回未发送，覆盖了本次引擎操作的回执。
- **解决方案**　保留本次引擎调用的发送状态，单独判断本机进程组是否已空。后续调用不继承上次的发送状态。

<a id="case-exp-0467"></a>

## CASE-EXP-0467 第 2 批 · 启动恢复尚未完成时新请求先做了工具预检

[排查思路 · 重启、恢复、备份](#diag-14)　[TestAdmissionGateBeforePreflight](../internal/runtime/admission_resolution_test.go) · [TestPauseAfterPreflightBlocksFinalAdmission](../internal/runtime/admission_resolution_test.go)

- **背景**　查回旧请求与校验世代之后，新请求应先确认恢复门禁，再检查工具。
- **命令**　`go test -count=1 ./internal/runtime -run '^Test(AdmissionGateBeforePreflight|PauseAfterPreflightBlocksFinalAdmission|AdmissionResolution|FrozenPolicyAdmissionAndRecovery|RecoveryKeepsNewIntakeClosedUntilOriginalRecordsCleared|LateRecoverySnapshotCannotReopenIntake)$'`
- **结果**　修复前恢复期间调用了一次预检并返回工具错误。修复后预检次数为零，原键仍可查回，世代错误优先返回，预检期间重新关闭门禁也不会占槽或提交。6 项通过。
- **原因**　收单前段检查了在途受理和发布暂停，仅在最后占槽时才读取恢复扫描状态。
- **解决方案**　预检前与占槽锁内复用同一门禁判断。保留原请求查回与灾备世代检查的顺序，按手册恢复章节统一收单说明。

<a id="case-exp-0468"></a>

## CASE-EXP-0468 第 6 批 · 历史带压报告中矛盾的事件序号仍可生成基线

[排查思路 · 负载、压测、窗口](#diag-7)　[TestRateSpanRequiresMatchedWindows](../internal/evaluation/intervention_test.go) · [TestLoadBaselineEventBounds](../internal/persistence/baseline_test.go)

- **背景**　读取干预前与恢复期的错误率时，两段样本来自同一段连续负载，期间允许穿插其他日志。
- **命令**　`go test -count=1 ./internal/evaluation -run '^TestRateSpanRequiresMatchedWindows$'`、`go test -count=1 ./internal/persistence -run '^TestLoadBaselineEventBounds$'`
- **结果**　修复前三组矛盾序号在两侧均可计算。修复后单窗首尾不一致、阶段间或尾段序号不足、末窗错位均拒绝。穿插事件、实测零失败和短于恢复期的对比段正常。2 项通过。
- **原因**　原检查只核对各段内部计数和先后关系，未核对采样时间对应的窗口数量能否落在已保存的事件范围内。
- **解决方案**　用冻结的采样宽度、恢复起点和总窗口数核对阶段间和尾段的序号空间。保存、查回、只读测量共用该判断，不改写原报告。

<a id="case-exp-0469"></a>

## CASE-EXP-0469 第 1 批 · K8s 响应中的资源类型和失败状态与请求矛盾

**排查思路**　先对比请求资源与响应 kind，再读失败状态。HTTP 成功无法证明拿到了预期的资源对象。　[TestWorkloadRejectsChangedPod](../internal/executor/engine_rejection_linux_test.go) · [TestKubernetesResourceEvidence](../internal/executor/engine_rejection_linux_test.go)

- **背景**　Executor 按原 Job 观察工具退出，或按指定资源的 404 判断创建被拒绝、回收完成。
- **命令**　`go test -count=1 ./internal/executor -run '^Test(KubernetesResourceEvidence|EngineRejectionRequiresExactCreate|WorkloadRejectsChangedPod|EngineReleaseProof)$/^k8s$|^wrongList$|^owner$|^duplicate_owner$'`、`go test -count=1 ./internal/executor -run '^TestWorkloadRejectsChangedPod$/^(owner|duplicate_owner|wrongList)$'`
- **结果**　修复前，三种类型或归属版本冲突的对象可返回退出码 0，两种矛盾的 Job 404 可确认不存在。修复后这些响应均不采信，命名空间组别冲突及显式空状态也被拦截，合法的精简响应仍可用。去重后 4 项定向测试通过。
- **原因**　列表类型不能证明单个对象的类型。原校验没有核对单项及其所属 Job 的 API 版本，未排除正文自称成功或组别冲突的 404。
- **解决方案**　对显式返回的类型、版本、状态及资源组逐项核对，继续校验原 UID、资源名、容器和列表完整性。证据矛盾时保留待核对状态。

<a id="case-exp-0470"></a>

## CASE-EXP-0470 第 5 批 · 校验或参数转换超时的回执早于实际拒绝

[排查思路 · 停止、取消、超时](#diag-12)　[TestInvalidStartPreservesRequestIdentity](../internal/provider/process_linux_test.go) · [TestRejectedDispatchObservedAtDecision](../internal/runtime/dispatch_deadline_test.go)

- **背景**　Runtime 记录调用后，Dispatcher 校验原绑定，Provider 转换参数。进度日志使用回执时间表示这次调用的返回时刻。
- **命令**　`go test -count=1 ./internal/runtime ./internal/provider ./internal/dispatch -run '^Test(RejectedDispatchObservedAtDecision|StartDeadlineThroughValidation|TranslationFailureTimestamp|ControlCannotExtendCleanup|ArchitectureControlIdentity|OutageStopUsesOnlyOriginalCommittedOperation)$'`、`go test -count=1 ./internal/provider -run '^TestInvalidStartPreservesRequestIdentity$'`
- **结果**　修复前，可控时钟推进一秒后拒绝，回执仍是校验或转换开始时间。修复后启动、查询和停止均记录实际拒绝时刻，未发出的调用无工具快照或启动阶段耗时。7 项定向测试通过。
- **原因**　先构造回执，再执行可能阻塞的校验或转换，提前固定了观测时间。
- **解决方案**　在本地拒绝时按原身份生成回执。实际执行后仍沿用下层返回的时间，回执身份冲突仍按送达未知处理。

<a id="case-exp-0471"></a>

## CASE-EXP-0471 第 5 批 · 本地拒绝协作停止时缺少可入账的回执时间

[排查思路 · 停止、取消、超时](#diag-12)　[TestProcessControlRefusalTime](../internal/provider/process_linux_test.go)

- **背景**　录制结束时 Runtime 请求协作停止。进程执行器未提供该操作时，原进程仍可能存活。
- **命令**　`go test -count=1 ./internal/provider -run '^TestProcessControlRefusalTime$'`
- **结果**　修复前，协作停止不可用和控制动作不合法两条路径均返回零时间，无法通过存储层的回执校验。修复后 1 项定向测试通过，原身份和动作保留，无进程快照。
- **原因**　进程 Provider 只在执行器返回后写入时间，本地拒绝分支提前返回。
- **解决方案**　两条拒绝路径都记录本地判断时刻和未派发事实。Provider 不自行改发强制停止，不确认进程退出或资源释放。

<a id="case-exp-0472"></a>

## CASE-EXP-0472 PG-07 · CLI 可能发布身份和停止决定互相冲突的回执

[排查思路 · 停止、取消、超时](#diag-12)　[TestAmbiguousWritesNeverReplayOrPublishPartialReceipts](../cmd/cli/response_test.go) · [TestRunHandoffReceipts](../cmd/cli/response_test.go)

- **背景**　提交响应或停止响应被截断、字段重复时，调用方需要保留原请求，不能据此切换 Run。
- **命令**　`go test -timeout 90s -count=1 -v ./cmd/cli -run '^Test(AmbiguousWritesNeverReplayOrPublishPartialReceipts|RunHandoffReceipts|ScenarioWriteReceipts|ExplicitRetryAndRecoveryUseIdenticalSubmission|ReconciliationUsesOriginalRunAndReceipt|RejectCrossedReadResponses|EventPageCursor|SubmitPinsFrozenRequest|SnapshotControlAndConflict|CopyReceiptMatchesNewScenario)$'`
- **结果**　原实现接受重复的 Run ID、停止决定和事件序号。修复后 10 项通过。模拟断连时没有自动追加 POST，也没有向标准输出发布部分回执。
- **原因**　Go 默认解码允许后值覆盖前值，单看解码结果丢失歧义。
- **解决方案**　在解码前按回执层次核对字段唯一性，保留用户数据的原始键。只有提交接口匹配暂停或恢复的 503 明确表示拒收，其他未知写入提示按原身份核对。

<a id="case-exp-0473"></a>

## CASE-EXP-0473 PG-07 · 恢复点缺失保留标记或时间倒置仍可通过校验

[排查思路 · 重启、恢复、备份](#diag-14)　[TestBackupManifestVerification](../cmd/platform/backup_manifest_test.go) · [TestMaintenanceReceipt](../cmd/platform/maintenance_receipt_linux_test.go)

- **背景**　离线核验与重启后的隔离恢复共用清单，调度方另读取在线备份回执。
- **命令**　`go test -timeout 90s -count=1 -v ./cmd/platform -run '^Test(BackupManifestVerification|MaintenanceReceipt|ReleaseManifestMatchesInstalledApp|VerifyPausedListener|ReleaseInterruptedProbe|RestoreRejectsAmbiguousEvidence)$'`
- **结果**　重算清单摘要后可复现缺字段被接受，快照晚于完成时间的回执也能通过。修复后 6 项通过，包括监听变化、超时和中断。
- **原因**　缺字段与显式零值解码结果相同，原时间校验只检查非零。
- **解决方案**　在原字段扫描中逐条核对 size_bytes 和 retained，允许显式 0 和 false。清单与回执共用时间顺序校验。

<a id="case-exp-0474"></a>

## CASE-EXP-0474 PG-07 · 交付检查误认只有文件头或空白的证据

[排查思路 · 报告、证据、复盘](#diag-16)

- **背景**　T10 单独检查交付索引，验收正文必须包含非空白内容。
- **命令**　`uv run --offline --no-project python -B -m unittest discover -s tests -p test_v3_checks.py -k DeliveryTests -v`
- **结果**　新增反例先失败，修改后 8 项通过。跨块空白被拒绝，中文正文和二进制文件保留，退出码和只读性未变。
- **原因**　按字节去空白无法识别 UTF-8 签名和 Unicode 空白。
- **解决方案**　分块读取并忽略开头的 UTF-8 签名，保留不可解码的二进制字节。证据真实性仍由发布人核实，开单命令未修改。

<a id="case-exp-0475"></a>

## CASE-EXP-0475 PG-07 · 慢预检阻塞原键查回和等待取消

[排查思路 · 停止、取消、超时](#diag-12)　[TestAdmissionDuringSlowPreflight](../internal/runtime/admission_wait_test.go) · [TestAdmissionSameKeyWhilePreflightBlocked](../internal/runtime/admission_wait_test.go)

- **背景**　并发提交时，已受理的回执应可查回，未受理的等待应响应超时与退出。
- **命令**　`go test -count=1 -timeout=60s -v ./internal/runtime -run '^Test(AdmissionDuringSlowPreflight|AdmissionSameKeyWhilePreflightBlocked|AdmissionRechecksAfterCaseScan|AdmissionGateBeforePreflight|PauseAfterPreflightBlocksFinalAdmission|AdmissionResolution|FrozenPolicyAdmissionAndRecovery)$'`
- **结果**　修复前查回、超时和退出均被前一请求阻塞。修复后 7 项定向用例通过，模拟首次提交回执丢失和重启后，同键只受理一次。
- **原因**　整段查回与预检共用不可取消的互斥锁。
- **解决方案**　提交繁忙时先按原键和摘要只读查回，未命中再等待可取消的串行入口，进入后重新查回。

<a id="case-exp-0476"></a>

## CASE-EXP-0476 PG-07 · 同步待核对记录期间发生停收或取消仍尝试写入

[排查思路 · 停止、取消、超时](#diag-12)　[TestAdmissionRechecksAfterCaseScan](../internal/runtime/admission_wait_test.go)

- **背景**　待核对记录读取可能跨过服务状态变化。
- **命令**　`go test -count=1 -timeout=60s -v ./internal/runtime -run '^TestAdmissionRechecksAfterCaseScan$'`
- **结果**　上述 Runtime 定向组内，停收、请求取消、服务退出三种情形修复前各触发一次受理写入，修复后均未占槽或写入。
- **原因**　原有门禁检查早于可能阻塞的记录读取。
- **解决方案**　在与停收确认共用的临界区内，同步后再检查停收和两个上下文，确认有效才占槽。

<a id="case-exp-0477"></a>

## CASE-EXP-0477 PG-07 · 未发布备份通过路径别名被当作恢复点

[排查思路 · 重复字段、重复计、大小写](#diag-3)　[TestRestoreScenarioSettings](../config/deployment_test.go) · [TestPublishedBackupAliases](../cmd/platform/backup_publication_linux_test.go)

- **背景**　备份中断后，完整但未发布的暂存目录不得用于校验交付或恢复。
- **命令**　`go test -count=1 ./config -run '^TestRestoreScenarioSettings$/^unpublished_(dot|parent|point)$' 和 go test -count=1 ./cmd/platform -run '^TestPublishedBackupAliases$'`
- **结果**　修复前点路径通过配置检查，软链接误报完成并进入数据库配置。修复后 Windows 三个路径子项和 Linux 软链接用例通过，内部自检和已发布点改名挂载仍可用。
- **原因**　只校验输入目录的末段，未识别实际暂存目录。
- **解决方案**　配置先清理点路径，独立校验和两种隔离恢复均解析链接，检查并使用实际目录。

<a id="case-exp-0478"></a>

## CASE-EXP-0478 PG-07 · 附加交付记录混用其他候选身份

[排查思路 · 部署、制品、交付](#diag-19)

- **背景**　T10 的全部已填检查项应对应同一候选。
- **命令**　`uv run --offline --no-project python -B -m unittest discover -s tests -p test_v3_checks.py -k candidate_on_ -v`
- **结果**　后置项混入其他候选、二进制摘要或目录摘要原先均漏报。修复后两项定向测试通过。
- **原因**　只在遍历必填项时比对候选身份。
- **解决方案**　先逐项比对已声明的身份，再单独核对必填项。保留原有开单命令。

<a id="case-exp-0479"></a>

## CASE-EXP-0479 PG-07 · 隔离副本被当前执行目录故障阻断

[排查思路 · 补证、释放、回收](#diag-15)　[TestRestoreCatalogOutage](../cmd/platform/restore_catalog_test.go) · [TestRestoreScenarioWithoutCatalog](../cmd/platform/restore_scenario_linux_test.go)

- **背景**　历史查询及隔离场景复制应以恢复清单、索引和受限权限为准。
- **命令**　`go test -timeout 90s -count=1 -v ./cmd/platform -run '^TestRestoreCatalogOutage$'` 和 `go test -timeout 90s -count=1 -v ./cmd/platform -run '^TestRestoreScenarioWithoutCatalog$'`
- **结果**　注入目录错误后只读启动原先直接失败。修复后只读库可查历史，缺清单不报就绪。独立还原的场景副本能按原摘要读取及复制，不能新建计划或 Run。正式服务仍拒绝错误目录。
- **原因**　两种隔离入口和正式服务共用了执行策略编译及硬失败处理。
- **解决方案**　隔离模式只读声明。声明不可用时能力列表与详情明确返回 503，继续校验恢复点并挂载历史查询，禁止把故障视作空目录。

<a id="case-exp-0480"></a>

## CASE-EXP-0480 PG-07 · 目录加载与隔离启动取消重叠时仍返回处理器

[排查思路 · 停止、取消、超时](#diag-12)　[TestRestoreCatalogOutage](../cmd/platform/restore_catalog_test.go)

- **背景**　只读查询允许目录不可用，服务退出仍需优先响应。
- **命令**　`go test -timeout 90s -count=1 -v ./cmd/platform -run '^TestRestoreCatalogOutage$/^interrupted$'`
- **结果**　让加载函数取消启动并返回错误，修复前拿到处理器和空错误，修复后返回取消错误且无处理器。
- **原因**　目录异常处理没有复查服务上下文。
- **解决方案**　在加载返回后先核对调用方上下文，再处理目录异常。

<a id="case-exp-0481"></a>

## CASE-EXP-0481 PG-07 · 部署状态允许无法组成合法收单请求头的世代

[排查思路 · 重复字段、重复计、大小写](#diag-3)　[TestIntakeGenerationMustFitOneHeader](../internal/instance/generation_test.go) · [TestLegacyGenerationCanPauseButNotReopen](../internal/instance/generation_test.go)

- **背景**　原受理键使用单个请求头。世代发布后必须能组成合法的整键。
- **命令**　`go test -timeout 90s -count=1 -v ./internal/instance -run '^Test(IntakeGenerationMustFitOneHeader|LegacyGenerationCanPauseButNotReopen|IntakeRequiresExplicitDeploymentDecision|VerifyPausedHoldsDecisionThroughCheck|RestoreResumesWithoutRotatingOrDroppingOperations)$'`
- **结果**　修复前含逗号或禁用控制字符的世代可进入部署记录，错误编码还可能在写入后才失败。修复后 5 项通过。无效初始化不留文件，恢复失败保留原暂停记录。
- **原因**　部署只检查冒号、长度及少数控制字符，输入编码及请求头限制未对齐。
- **解决方案**　新增世代写入前校验，开放时复查。旧记录仍可查询与暂停，正式恢复重试沿用原标识。

<a id="case-exp-0482"></a>

## CASE-EXP-0482 PG-08 · k6 缺测后采样窗口偏移

[排查思路 · 回放、录制、采样](#diag-4)　[TestK6GapRejectsLateMarkerBeforeResume](../internal/provider/k6_stream_test.go)

- **背景**　PG-08.2 从首个迭代标记起算窗口，缺测容忍时间内后续完整窗口仍应对齐。
- **命令**　`go test -count=1 -timeout=60s -v ./internal/provider -run '^TestK6(ResumeOnOriginalGrid|PointCoverage|RequestBeforeNextTick|SlowConsumerDisablesLiveStream)$'`、`go test -count=1 -timeout=60s -v ./internal/provider -run '^TestK6GapRejectsLateMarkerBeforeResume$'`
- **结果**　修复前分别用标记和计数点触发中断，两组都只收到 2 个窗口，期望 3 个。修复后 5 项通过，前两个窗口缺测，第三个完整，重新等待标记时也拒绝已封口窗口的迟到点。
- **原因**　Provider 按恢复时刻重设起点，Runtime 按原时间线检查窗口。缺口后的局部时间段会被当成新窗口的起点。
- **解决方案**　保留原窗口边界，整段缺口按时间差计算。恢复标记落在窗口中途时舍弃该窗口的局部计数，下一完整窗口保留属于它的计数。

<a id="case-exp-0483"></a>

## CASE-EXP-0483 PG-08 · 负载中断后旧干预请求可能借用新达标区间

[排查思路 · 撤销、干预、注入](#diag-6)　[TestLoadRecoveryRejectsInterruptedWait](../internal/runtime/load_intervention_test.go) · [TestInterventionRestartAtDispatchBoundary](../internal/runtime/load_intervention_test.go)

- **背景**　PG-08.3 的原干预在持久化启动意图期间也必须持续满足负载条件。
- **命令**　`go test -count=1 -timeout=60s -v ./internal/runtime -run '^Test(InterventionKeepsOriginalIntervalDuringConfirmation|LoadEvidenceAtPoolBoundary|LoadLossRevokesBeforeWriteReturns|LoadRecoveryCoverage|LoadRecoveryWaitsForCompleteWindow|PairedLoadGapBeforeCollection|StartGateRevokesOnlyOriginalStep)$'`、`go test -count=1 -timeout=60s -v ./internal/runtime -run '^TestLoadRecoveryRejectsInterruptedWait$'`、`go test -count=1 -timeout=60s -v ./internal/runtime -run '^TestInterventionRestartAtDispatchBoundary$'`
- **结果**　修复前模拟确认意图期间中断再恢复，旧请求到达启动调用记录 1 次。修复后该路径为 0 次，连续达标对照为 1 次。9 项通过，覆盖排队撤销、取消、超时、重启及恢复。
- **原因**　原区间在确认意图前取得，旧许可的撤销逻辑只覆盖已经获发许可的请求。确认返回时只检查当前负载会错过中间的中断。
- **解决方案**　把原区间的失效信号带到授权处，在同一把锁内检查并发放许可。中断时按原尝试记录依赖丢失，重启只依据持久化的调用事实处理。

<a id="case-exp-0484"></a>

## CASE-EXP-0484 PG-08.5 · 兼容回放声明无法参与同一 Run 的样本对账

[排查思路 · 回放、录制、采样](#diag-4)　[TestSampleChainReplayDeclaration](../internal/bootstrap/extension_test.go) · [TestSampleChainRequiresCompleteQueryAfterEveryReplay](../internal/bootstrap/comparison_batch_test.go)

- **背景**　已登记的兼容声明与内置回放共用 v1 合同。带造数范围的组合必须保留原能力标识及样本版本。
- **命令**　`go test -count=1 -timeout=60s -v ./internal/bootstrap -run '^Test(SampleChainReplayDeclaration|SampleChainRequiresCompleteQueryAfterEveryReplay|ComparisonBatchConsumesBothOutputs|DeclarationExtension)$'`、`go test -count=1 -timeout=60s -v ./internal/bootstrap -run '^TestSampleChainReplayDeclaration$/^quality[.]play$/^restart$'`
- **结果**　修复前同一组步骤仅替换回放能力名，内置声明预览通过，兼容声明在 inputs.scope 失败。修复后 4 项定向测试和补充的重启子用例通过。未登记版本和参数单位变更均被拒绝，未确认的外发调用继续隔离。
- **原因**　目录能识别兼容的 HTTP 回放声明，但组合校验仅匹配内置能力 ID。
- **解决方案**　组合预检和执行准入使用本次目录及已有的回放合同等价检查。保留造数范围、回放成功依赖和完整查询的限制。

<a id="case-exp-0485"></a>

## CASE-EXP-0485 PG-08.3 · 代理规则强度舍入后误判为原规则

[排查思路 · 撤销、干预、注入](#diag-6)　[TestProxyRechecksRuleAfterInterruptedDelete](../internal/provider/toxiproxy_test.go)

- **背景**　创建确认、撤销和查询均须精确核对本次操作的代理规则。
- **命令**　`go test -count=1 -timeout=60s -v ./internal/provider -run '^TestProxy(StopRequiresOriginalRoute|RuleExactStrength)$'`、`go test -count=1 -timeout=60s -v ./internal/provider -run '^TestProxyRechecksRuleAfterInterruptedDelete$'`
- **结果**　修复前回环服务返回 0.99999999999999999，仍收到删除请求。修复后 3 项定向测试通过。中断后重新构造 Provider 核对同名但强度不同的规则，不再发送第二次删除。
- **原因**　直接用 float64 比较原始 JSON 数值，极接近 1 的其他强度可能同样舍入为 1。
- **解决方案**　保留常见原值的直接比较，其他数值先校验类型和范围，再精确比较十进制数值。删除中断保留命中时间和未知结果，独立查询查无规则才记录缺席。

<a id="case-exp-0486"></a>

## CASE-EXP-0486 PG-08.4 · 压测汇总的冲突字段覆盖了原值

[排查思路 · 负载、压测、窗口](#diag-7)　[TestK6SummaryExactFields](../internal/provider/k6_summary_test.go) · [TestLoadSummaryRestart](../internal/runtime/load_preservation_test.go)

- **背景**　首次采集与恢复复读都要核对原操作、超时计入方式和端点计数。
- **命令**　`go test -count=1 -timeout=60s -v ./internal/provider -run '^TestK6SummaryExactFields$'`、`go test -count=1 -timeout=60s -v ./internal/runtime -run '^TestLoadSummaryRestart$|^TestLoadSummaryPreservation$/^(ambiguous|verified|partial|unknown|unresolved)$'`
- **结果**　修复前 9 种冲突输入均被接收。初次发布、补采和已有索引复读均能误用错误操作的汇总。修复后定向测试通过，冲突输入无法新增核验记录，缺失的可选计数保持未知。
- **原因**　结构体解码允许后一个字段覆盖前一个字段，并接受合同字段的大小写别名。
- **解决方案**　在共用汇总解码入口复用实时流的字段唯一性与名称检查，按解码后的键拒绝冲突，再核对数值与原操作。

<a id="case-exp-0487"></a>

## CASE-EXP-0487 PG-08.4 · 压测重启核对误删原工作目录

[排查思路 · 负载、压测、窗口](#diag-7)　[TestLoadSummaryRestart](../internal/runtime/load_preservation_test.go) · [TestLoadSummaryPreservation](../internal/runtime/load_preservation_test.go)

- **背景**　补采后需要保留原压测文件供核查。对账结果提交后应继续清理原目录。
- **命令**　`go test -count=1 -timeout=60s -v ./internal/runtime -run '^TestLoadSummaryRestart$|^TestLoadSummaryPreservation$/^(ambiguous|verified|partial|unknown|unresolved)$'`、`go test -count=1 -timeout=60s -v ./internal/runtime -run '^TestLoadSummaryRestart$/^manual_review$|^TestComparisonRestartCleansAfterCommit$'`
- **结果**　修复前重启补采触发目录删除。修复后原操作补证、重启复读和补采均保留压测目录。对账仍在步骤提交后清理一次。Linux 原文件核对断言留到联合验收。
- **原因**　所有带输出的本机步骤共用提交后清理逻辑，遗漏压测恢复的留存要求。
- **解决方案**　冻结的压测适配器策略单独声明恢复时保留目录。进程组照常核实和释放，正常执行的清理流程保持原样。

<a id="case-exp-0488"></a>

## CASE-EXP-0488 PG-08.4 · 核验写入后取消仍触发进程组释放

[排查思路 · 停止、取消、超时](#diag-12)　[TestLoadSummaryRestart](../internal/runtime/load_preservation_test.go) · [TestLoadSummaryPreservation](../internal/runtime/load_preservation_test.go)

- **背景**　恢复任务可能在核验记录落库后、进程组释放前被取消。
- **命令**　`go test -count=1 -timeout=60s -v ./internal/runtime -run '^TestLoadSummaryRestart$|^TestLoadSummaryPreservation$/^(ambiguous|verified|partial|unknown|unresolved)$'`
- **结果**　修复前在写入回调中取消，上层仍调用释放并向测试存储提交步骤。修复后返回取消错误，未发起释放。下一次恢复按已发布版本完成核对，保留中断结论。
- **原因**　恢复分支在回执核对结束后直接释放原进程组，遗漏了对取消状态的复查。
- **解决方案**　在恢复分支释放前检查上下文。测试同时覆盖查询超时、读取保护下并发清理及原输出不可再用时的再次恢复。

<a id="case-exp-0489"></a>

## CASE-EXP-0489 PG-09 · 分块响应的尾部冲突未被识别

**排查思路**　等分块正文读完后再比较响应头与尾部字段。只在尾部出现冲突时，查客户端何时完成身份校验。　[TestHTTPTaskControlLanes](../internal/executor/http_task_test.go)

- **背景**　启动、只读定位、状态查询和停止均需完整响应。登记实例校验时还要核对实例与本次请求随机值。
- **命令**　`go test -count=1 -timeout=60s -v ./internal/executor -run '^TestHTTPPartialStart(RemainsUnknown|Trailer)$|^TestHTTPTaskControlLanes$'`、`go test -count=1 -timeout=60s -v ./internal/provider -run '^TestHTTPTask(RejectsPartialProof|BodyInterruption)$'`
- **结果**　修复前分段启动响应仍返回 202 正文，另外五组尾部冲突也被当作有效回执。修复后五项定向测试通过，普通尾部字段可用，读取中断后可再次查询。
- **原因**　HTTP 尾部字段在读完响应正文后才齐备，原流程只检查了响应头。
- **解决方案**　保留响应头的快速拒绝。读完正文后再检查尾部的 Content-Range 及启用实例校验时的 X-Task-Instance 和 X-Task-Nonce，冲突时不返回正文，不重发启动。

<a id="case-exp-0490"></a>

## CASE-EXP-0490 PG-09 · 首次启动响应丢失后收尾查回缺少生效时间

**排查思路**　按原操作键查首次生效记录。查回时间晚于实际生效时间时不能拿查询时间补写启动时间。　[TestHTTPTaskEffectTime](../internal/persistence/task_receipt_test.go)

- **背景**　启动结果未知，直至原操作查回时才有可验证的任务身份。超时、启动恢复和人工补证都可能发生在正常就绪回调结束之后。
- **命令**　`go test -count=1 -timeout=45s -v ./internal/persistence -run '^TestHTTPTaskEffectTime$/^interrupted_ack$'`、`go test -count=1 -timeout=45s -v ./internal/persistence -run '^TestHTTPTaskEffectTime$/^http-task(-lookup)?$'`
- **结果**　修复前原操作键和服务端句柄两种方式都能保存查回回执，但开始与生效时间为空。临时 PostgreSQL 18 上三组用例修复后通过，重复写入只留一份回执，未清理的终态未被记成已释放。
- **原因**　原时间写入依赖常规启动回调，收尾和恢复只核对回执。
- **解决方案**　在原 Run 锁和回执事务内校验原启动与归属，只填空缺时间。写入失败时句柄、回执和时间一起回滚。保留本地等待结果、待核对状态和独立的就绪、释放判断。

<a id="case-exp-0491"></a>

## CASE-EXP-0491 PG-09 · 旧核对过期未写回时，新证据可能沿用过期预算

[排查思路 · 费用、成本、计量](#diag-8)　[TestHTTPTaskReviewBudget](../internal/persistence/reconciliation_recovery_test.go)

- **背景**　通用 HTTP 任务等待超时，原核对已经过期，后台尚未提交核对结果。此时有新的退出证据或旧回执重复送达。
- **命令**　`go test -count=1 -timeout=45s -v ./internal/persistence -run '^TestHTTPTaskReviewBudget$'`
- **结果**　修复前新退出证据被合并到过期核对，旧回执重放可挤掉有效核对，仅更换传输结果 ID 也会重新计时。修复后临时 PostgreSQL 18 定向验证通过，包括受理写入中断、两条连接同时等待原 Run 行锁、旧结果迟到及原键查回。
- **原因**　未写结果等同于尚有预算，按最后一条受理事件选核对。回执审计摘要包含传输结果 ID。
- **解决方案**　保留完整回执和审计摘要。同一原调用的同一观测仅更换结果 ID 时复用原核对。新事实只能并入仍有剩余时间的核对，过期后按原受理条件判断是否新开。旧结果按原编号保存。

<a id="case-exp-0492"></a>

## CASE-EXP-0492 PG-09 · 补证恢复只读事件可能重复安排核对

[排查思路 · 重启、恢复、备份](#diag-14)　[TestHTTPTaskReviewRestartBinding](../internal/persistence/reconciliation_recovery_test.go)

- **背景**　重启时多个入口请求键指向同一个核对编号，部分受理事件与原请求、操作或截止时间不一致。
- **命令**　`go test -count=1 -timeout=45s -v ./internal/persistence -run '^TestHTTPTaskReviewRestartBinding$'`
- **结果**　修复前混入四种矛盾记录时，扫描返回七项，预期仅一项。时间字段格式损坏还会使整轮扫描返回 SQLSTATE 22007。修复后异常组均不进入待查列表，同一时刻使用不同时区表示的有效组恢复一次。
- **原因**　按事件里的操作和时间去重，未与原请求逐键核验，整批转换截止时间会让单条错误中断扫描。
- **解决方案**　查回、恢复和写结果共用核对记录校验。逐组解析截止时间，按同一时刻比较。原请求存在但记录不完整时返回存储异常，其他有效核对继续恢复。

<a id="case-exp-0493"></a>

## CASE-EXP-0493 PG-09 · 旧补证可能查询同一操作的新异常

[排查思路 · 补证、释放、回收](#diag-15)　[TestHTTPTaskCaseReviewIdentity](../internal/persistence/task_case_review_test.go) · [TestManualTaskCaseScope](../internal/runtime/task_case_review_test.go)

- **背景**　原操作的异常 A 已关闭，但后台尚未写完 A 的核对结果。此时异常 B 出现，或另一项异常仍未关闭。
- **命令**　`go test -count=1 -timeout=45s -v ./internal/persistence -run '^TestHTTPTaskCaseReviewIdentity$'`、`go test -count=1 -timeout=60s -v ./internal/runtime -run '^TestManualTaskCaseScope$'`
- **结果**　修复前 B 沿用 A 的核对编号，恢复 A 时向 B 多发一次查询，A 已关闭仍可能显示待核对。修复后旧键重放、旧记录恢复、不同异常独立受理、核对截止、关闭缺证和中断场景通过。
- **原因**　受理与恢复只匹配 Run 和原操作，完成判定依赖整个 Run 是否仍有未决异常。
- **解决方案**　按原异常编号关联受理事件和只读查询。历史数据依据首次受理时间找回原异常。关闭时间与对应关闭事件同在才可确认这项异常，写入结果时在原 Run 锁内复核。

<a id="case-exp-0494"></a>

## CASE-EXP-0494 PG-09 · 登记后补证预算冲突仍可能通过派发检查

[排查思路 · 费用、成本、计量](#diag-8)　[TestHTTPTaskCaseReviewIdentity](../internal/persistence/task_case_review_test.go)

- **背景**　同一核对有多个请求键，登记检查后、实际派发前其中一个受理事件的截止时间发生偏差。
- **命令**　`go test -count=1 -timeout=45s -v ./internal/persistence -run '^TestHTTPTaskCaseReviewIdentity$'`
- **结果**　修复前最新受理事件匹配就通过检查。修复后冲突时阻止派发，恢复相同截止后可继续原查询，核对结束后不再授权。
- **原因**　派发时仅检查单条受理事件，遗漏同一标识下其他请求的预算。
- **解决方案**　登记和派发共用请求、受理事件及异常归属校验，全部已记录的截止时间须与该次查询的核对预算一致。

<a id="case-exp-0495"></a>

## CASE-EXP-0495 PG-09 · 异常已确认退出后旧运行中回执仍能登记停止

[排查思路 · 停止、取消、超时](#diag-12)　[TestTaskCaseExitThenRunning](../internal/persistence/task_case_review_test.go) · [TestTaskCaseRestartStopGuard](../internal/runtime/task_case_review_test.go)

- **背景**　同一异常先收到已退出但未释放的回执，随后收到运行中观测。
- **命令**　`go test -count=1 -timeout=45s -v ./internal/persistence -run '^TestTaskCaseExitThenRunning$'`、`go test -count=1 -timeout=60s -v ./internal/runtime -run '^TestTaskCaseRestartStopGuard$'`
- **结果**　修复前迟到观测重新确认活动，账本出现多余停止意图，最终派发另有拦截。修复后重启只读查回，原终态和清理证明一致才关闭。新异常首次核实仍在运行且允许停止时保留一次停止能力。
- **原因**　异常恢复只检查是否登记过停止，忽略该异常已确认的退出事实。
- **解决方案**　只在本次异常范围内恢复退出事实。Runtime 决策、活动确认、停止登记和派发均遵循这一事实，其他异常独立处理。

<a id="case-exp-0496"></a>

## CASE-EXP-0496 PG-09 · 原 Run 收尾与新异常重叠时全局执行槽未交还

[排查思路 · 并发、名额、排队](#diag-13)　[TestOrdinaryReviewCannotAdoptNewIncident](../internal/runtime/task_case_review_test.go)

- **背景**　原 Run 刚完成收尾并留有待写回的普通核对，新异常已单独隔离一个目标。
- **命令**　`go test -count=1 -timeout=60s -v ./internal/runtime -run '^TestOrdinaryReviewCannotAdoptNewIncident$'`
- **结果**　修复前核对可写为已确认却仍占用全局执行槽。修复后同目标继续被拦截，无关目标可以受理。
- **原因**　扫描仍返回原 Run 时直接写结果，跳过了原槽释放与目标隔离刷新。
- **解决方案**　完整确认终态、资源与输入释放后沿用原槽持有者校验和隔离刷新，普通核对不查询其他异常。

<a id="case-exp-0497"></a>

## CASE-EXP-0497 PG-11 · 旧观测改变 A/B 分母

[排查思路 · 评分、配对、轨迹](#diag-9)　[TestEvaluationBindsAssertionAndComparisonToFrozenAttempt](../internal/evaluation/worker_test.go) · [TestComparisonRejectsReusedAttemptBetweenRepetitions](../internal/evaluation/comparison_test.go)

- **背景**　同一 Run 留有旧观测，或多轮重复使用同一执行身份。
- **命令**　`go test -count=1 -timeout=60s -v ./internal/evaluation -run '^(TestEvaluationBindsAssertionAndComparisonToFrozenAttempt|TestComparisonRejectsReusedAttemptBetweenRepetitions|TestComparisonUsesUniqueLegacyObservationOnly)$'`
- **结果**　修复前旧句柄使当前配对误报重复，跨轮复用 Attempt 又可能被计两次。历史唯一观测被误列为未完成。修复后定向复验通过。
- **原因**　去重和计分选取的观测范围不同，空 Attempt 也参与身份冲突判断。
- **解决方案**　先绑定有效观测，再按非空 Attempt 和句柄跨轮查重。历史输入只接受唯一观测，冲突判据不采用最后一条。

<a id="case-exp-0498"></a>

## CASE-EXP-0498 PG-11 · JSON 转义造成虚假上下文差异

[排查思路 · 重复字段、重复计、大小写](#diag-3)　[TestComparisonChecksSemanticInput](../internal/evaluation/comparison_test.go)

- **背景**　两侧输入仅在字符串编码上有区别。
- **命令**　`go test -count=1 -timeout=60s -v ./internal/evaluation -run '^(TestComparisonChecksSemanticInput)$'`
- **结果**　修复前等值上下文被当成有效对照，普通参数等值时也可能被排除。修复后定向复验通过。
- **原因**　直接比较原始 JSON 字节。
- **解决方案**　按工具接收的解码值比较，并要求上下文是有效非空白字符串。

<a id="case-exp-0499"></a>

## CASE-EXP-0499 PG-11 · 超限记录误判为评分失败

[排查思路 · 评分、配对、轨迹](#diag-9)　[TestTaskRecordsChecksLimitsBeforeGrading](../internal/provider/http_task_model_test.go)

- **背景**　模型输出包含 513 项且夹有非字符串。
- **命令**　`go test -count=1 -timeout=60s -v ./internal/provider -run '^(TestTaskRecordsChecksLimitsBeforeGrading)$'`
- **结果**　修复前取证超限被记成 invalid_format。修复后定向复验通过。
- **原因**　先将整组反序列化为字符串，提前返回格式错误。
- **解决方案**　先核对 8192 字节和 512 项限制，再检查每条格式并生成指纹。

<a id="case-exp-0500"></a>

## CASE-EXP-0500 PG-11 · 轨迹解析影响任务释放

[排查思路 · 重复字段、重复计、大小写](#diag-3)　[TestModelTaskTraceFromReleasedOriginal](../internal/provider/http_task_model_test.go)

- **背景**　通用模型任务返回嵌套轨迹或重复轨迹字段。
- **命令**　`go test -count=1 -timeout=60s -v ./internal/provider -run '^(TestModelTaskTraceFromReleasedOriginal)$'`
- **结果**　修复前有效嵌套标识丢失，重复轨迹使整份释放回执不可用。修复后定向复验通过。
- **原因**　只识别扁平字段，且可选轨迹和必需控制字段使用相同的重复键处理。
- **解决方案**　只在模型路径对重复轨迹置空。保留旧扁平格式，拒绝轨迹充当控制字段或原始证据。重复句柄和释放字段仍拒收。

<a id="case-exp-0501"></a>

## CASE-EXP-0501 PG-11 · 提交结果待确认时配对额度被外部引用改写

[排查思路 · 费用、成本、计量](#diag-8)　[TestIntentHandoffKeepsProtectionUntilOriginalUseConfirmed](../internal/runtime/intent_handoff_test.go)

- **背景**　原操作提交结果未知，Runtime 仍需按原输入版本和模型预留确认。
- **命令**　`go test -count=1 -timeout=60s -v ./internal/runtime -run '^TestIntentHandoffKeepsProtectionUntilOriginalUseConfirmed$'`
- **结果**　修复前测试修改调用方持有的预留后，待确认对象的 B 侧变为 other，额度从 2 变为 100。修复后定向测试通过。该测试模拟引用被修改，不代表真实任务发生过超额调用。
- **原因**　启动交接复制了输入和工具参数，但仍共享配对额度指针。
- **解决方案**　准备启动意图时一并复制模型额度。确认和重查沿用原快照，未确认前保护输入，确认后只交接一次。

<a id="case-exp-0502"></a>

## CASE-EXP-0502 PG-11 · 外部评分归属与跨轮条件

[排查思路 · 评分、配对、轨迹](#diag-9)　[TestBoundScorerVerdicts](../internal/evaluation/scoring_test.go) · [TestRepeatedScoringConditions](../internal/evaluation/scoring_test.go)

- **背景**　评分步骤独立执行，报告重评须按原任务和证据判定。
- **命令**　`go test ./internal/evaluation ./internal/runtime -run '^(TestBoundScorerVerdicts|TestRepeatedScoringConditions|TestModelRecoveryKeepsOriginalObservation)$/^(scoring_timeout|pass|reject|changed_output|unbound_rejection|tool_error|missing_score)$'`
- **结果**　定向测试通过。来源摘要不符的否定评分保持未验证，跨轮更换评分预算被排除，超时恢复仅查询原评分任务。
- **原因**　独立评分行直接参加汇总会绕过来源核对，单看被测步骤也无法识别评分条件变化。
- **解决方案**　冻结显式来源，按原任务提交记录绑定评分，按被测侧汇总。跨轮独立比较评分配置，忽略来源步骤编号差异。

<a id="case-exp-0503"></a>

## CASE-EXP-0503 PG-08 · 缺测后先到达的计数被丢弃

[排查思路 · 负载、压测、窗口](#diag-7)

- **背景**　k6 的请求或失败响应可能先于同窗口起点的恢复标记到达。
- **命令**　`go test -count=1 ./internal/provider -run '^TestK6(RecoveryKeepsEarlyCounters|ResumeOnOriginalGrid|GapRejectsLateMarkerBeforeResume|RequestBeforeNextTick|PointCoverage)$'`
- **结果**　修复前新增用例在完整窗口读到 Starts=0，修复后五个定向用例通过。
- **原因**　等待恢复标记时丢弃了早到的计数，恢复时又将窗口标记为完整。
- **解决方案**　沿原时间网格只保留当前待确认窗口的计数，跨窗清空，部分覆盖仍判缺测。已封口窗口不重开。

<a id="case-exp-0504"></a>

## CASE-EXP-0504 PG-11 · 目标关闭评分接收后旧请求仍可发出

[排查思路 · 评分、配对、轨迹](#diag-9)　[TestScoreRequestOriginal](../internal/provider/score_request_test.go)

- **背景**　定向构造冻结评分请求与当前目标配置不一致的情形。
- **命令**　`go test -count=1 ./internal/provider -run '^TestScoreRequestOriginal$'`
- **结果**　修复前本机 HTTP 替身收到已关闭评分接收的请求。修复后错误请求均未发送，正常评分发送一次。
- **原因**　Provider 只在当前目标启用评分时检查来源，未核对评分额度属于哪个评分步骤。
- **解决方案**　发送前交叉检查目标开关、额度归属和冻结来源。普通配对任务的共享额度仍可用于 B 侧。

<a id="case-exp-0505"></a>

## CASE-EXP-0505 第 1、5 批 · Pod 列表的非标准分页字段

**排查思路**　比较首屏条数与集合总数，检查响应 metadata 和分页标记。未知字段被解码器忽略会让部分结果看似完整。　[TestPodListRejectsAmbiguousPagination](../internal/executor/engine_release_linux_test.go) · [TestEngineReleaseProof](../internal/executor/engine_release_linux_test.go)

- **背景**　状态查询和恢复回收都需完整 Pod 列表，不能把部分空页当作释放证明。
- **命令**　WSL 私有缓存运行 `go test -count=1 -timeout=60s -run '^Test(PodListRejectsAmbiguousPagination|EngineReleaseProof)$/^k8s$' ./internal/executor`。
- **结果**　定向通过，大小写不符的元数据、分页和资源类型字段均无法确认释放，正常完整空页可用。
- **原因**　可选字段按精确键读取，代理返回 Continue 等异形键时被视作未提供。
- **解决方案**　共用解析入口拒绝协议字段的大小写别名，保留无关的扩展字段。

<a id="case-exp-0506"></a>

## CASE-EXP-0506 第 4 批 · 导入或替换模板步骤后评分来源仍指向旧步骤

[排查思路 · 评分、配对、轨迹](#diag-9)　[TestImportScoringReference](../internal/scenario/import_test.go) · [TestIndependentTemplateInstances](../internal/scenario/import_test.go)

- **背景**　模板展开生成新 ID，依赖和评分需要引用同一个新来源。
- **命令**　`go test -count=1 ./internal/scenario -run '^Test(ImportScoringReference|IndependentTemplateInstances)$'`。Console 对场景编辑、步骤替换和导入模块执行定向 vue-tsc、ESLint 和内存接口替身断言。
- **结果**　整组及显式外接导入、重复导入、旧来源拒绝、保留草稿选项通过。未运行联合验收。
- **原因**　图关系已重新编号，参数中的 scoreFrom.step 仍被当作普通值，前端还按原值核对导入回执。
- **解决方案**　后端按同一映射转换评分引用，缺来源拒绝导入。前端按映射核对回执，替换模板节点时同步更新评分参数与编辑中的值。

<a id="case-exp-0507"></a>

## CASE-EXP-0507 PG-11 · 评分启动和报告判定缺少来源约束

[排查思路 · 评分、配对、轨迹](#diag-9)　[TestScoringPreservesOriginalFormatFailure](../internal/evaluation/scoring_test.go) · [TestScoringIdentityAndRequiredTrace](../internal/evaluation/scoring_test.go)

- **背景**　外部评分作为独立步骤执行。原任务结果和评分任务身份均影响报告与重评。
- **命令**　定向运行 `TestScoringPreservesOriginalFormatFailure`、`TestScoringIdentityAndRequiredTrace`、`TestBoundScorerVerdicts`、`TestScoreReceiptMatchesOriginal`、`TestOpenAPISnapshot`、`TestPreviewBindingSchema`，在私有 PostgreSQL 运行 `TestScoringSourceRequiresCommittedOriginal`。Console 执行定向类型与 ESLint 检查。
- **结果**　定向回归通过。数据库替身验证来源缺失、摘要不符均拒绝，原回执匹配时通过。OpenAPI 快照用例曾把内部 `json:"-"` 字段算作响应字段，修正反射校验后通过。
- **原因**　原格式失败可能被评分缺口覆盖，评分任务复用和关键轨迹缺失也未完整进入可比性判定。评分启动门缺少按原回执核对，OpenAPI 缺少目标评分开关。
- **解决方案**　按冻结约束判定原结果和评分归属，关键轨迹按冻结配置核验。沿现有 Dispatcher 回调比对已提交源结果，补齐合同和报告证据展示。

<a id="case-exp-0508"></a>

## CASE-EXP-0508 场景模板导入 · 通用模块耦合 HTTP 评分参数

[排查思路 · 评分、配对、轨迹](#diag-9)　[TestImportScoringReference](../internal/scenario/import_test.go) · [TestIndependentTemplateInstances](../internal/scenario/import_test.go)

- **背景**　模板实例需要沿同一映射转换依赖和参数中的步骤引用。
- **命令**　定向执行 `TestImportScoringReference`、`TestIndependentTemplateInstances`、`TestHTTPTaskBinding/scoring-evidence` 和 `TestScenarioWireLineage`。
- **结果**　定向测试通过，重复导入保留原始模板，省略来源时要求明确连接，映射后的引用能够进入计划绑定。
- **原因**　此前由 Scenario 直接解析评分参数。
- **解决方案**　正式入口按能力合同装配映射函数。Scenario 处理副本与通用引用，HTTP 任务装配维护评分参数规则。

<a id="case-exp-0509"></a>

## CASE-EXP-0509 Console 模板导入 · 参数映射需按能力版本解析

[排查思路 · 重复字段、重复计、大小写](#diag-3)

- **背景**　服务端按能力合同映射评分来源。前端导入回执校验与模板步骤替换需要使用同一规则。
- **命令**　对模板导入、步骤依赖与参数引用模块执行定向 vue-tsc、ESLint 和内存接口替身断言。
- **结果**　正确回执、旧来源拒绝、替换后保留未保存评分选项及其他能力参数保持原值均已验证。
- **原因**　通用页面逻辑直接识别评分参数，名称相同的其他能力参数也会被重写。
- **解决方案**　按能力 ID 和合同版本登记映射。通用导入和步骤编辑只调用映射入口。

<a id="case-exp-0510"></a>

## CASE-EXP-0510 PG-08 · 报告按能力 ID 识别负载和干预

[排查思路 · 撤销、干预、注入](#diag-6)　[TestInterventionUsesFrozenAdapter](../internal/persistence/load_coverage_test.go) · [TestTerminalLoadCoverage](../internal/persistence/load_coverage_test.go)

- **背景**　不同能力可以复用同一已登记的负载或故障适配合同。
- **命令**　隔离 PostgreSQL 中运行 `go test -count=1 ./internal/persistence -run '^Test(InterventionUsesFrozenAdapter|TerminalLoadCoverage)$'`。
- **结果**　新能力复用旧适配器时可生成负载覆盖报告，历史空适配器回退仍可用，显式的其他适配器及版本无法冒用原能力身份。
- **原因**　终态汇总按能力 ID 识别负载和干预，即使实际适配合同相同也无法复用。
- **解决方案**　汇总按已冻结的适配器合同识别，只有缺少适配器合同的历史计划才沿用原能力 ID。

<a id="case-exp-0511"></a>

## CASE-EXP-0511 V3 · 评分字段、启动额度与报告角色

[排查思路 · 费用、成本、计量](#diag-8)　[TestScoringSourceRequiresCommittedOriginal](../internal/persistence/task_receipt_test.go) · [TestBoundScorerVerdicts](../internal/evaluation/scoring_test.go)

- **背景**　同名参数可由不同能力独立声明。评分启动使用已入账的指令和额度。报告应保留原结果、评分器状态和分别统计的消耗。
- **命令**　定向运行 Console 评分用例、`TestScoringSourceRequiresCommittedOriginal/recorded_allowance`、`TestBoundScorerVerdicts` 的受影响子用例、`TestModelUsageSeparatesTaskRoles` 和 `TestDataReportsUseFrozenAdapter`。
- **结果**　定向验证通过。普通参数可编辑，修改已入账额度会在派发前被拒绝，错误来源仍判证据不足，已确认的零调用与缺测占用分别显示。
- **原因**　编辑器按字段名过滤，启动数据库检查漏掉模型额度。报告汇总未区分模型角色，造数和对比按能力 ID 识别，评分异常可能越过来源检查。
- **解决方案**　按能力合同渲染评分专用控件，派发前核对原额度，按冻结 Adapter 汇总产物。模型消耗分角色保存，评分调用错误和原证据归属分别判定。

<a id="case-exp-0512"></a>

## CASE-EXP-0512 PG-11 · 恢复确认评分未下发却显示调用失败

[排查思路 · 评分、配对、轨迹](#diag-9)　[TestScoringCompletionDistinguishesNonDelivery](../internal/persistence/score_receipt_test.go) · [TestScoringSourceRequiresCommittedOriginal](../internal/persistence/task_receipt_test.go)

- **背景**　控制端可在评分意图写入之前中断，或恢复确认原请求未下发。报告仍需保留独立的评分状态。
- **命令**　定向运行 `TestScoringCompletionDistinguishesNonDelivery`，在私有 PostgreSQL 单独运行 `TestScoringSourceRequiresCommittedOriginal/report_refused_scoring`。
- **结果**　未下发、取消前拒绝、依赖与额度跳过、已调用后异常可区分。正式报告汇总读取原尝试状态，可选评分未发送时不改变 Run 的完成状态。
- **原因**　原汇总只用远端结果缺失判断评分器调用失败，遗漏原尝试未下发证明。
- **解决方案**　汇总按持久化的尝试身份及状态分类，Console 显示评分未下发，保留原跳过原因。

<a id="case-exp-0513"></a>

## CASE-EXP-0513 PG-05 · 已超时读取改变收单隔离或取消状态

[排查思路 · 停止、取消、超时](#diag-12)　[TestTaskCaseScanIsolation](../internal/runtime/task_case_test.go) · [TestTaskCaseGate](../internal/runtime/task_case_test.go)

- **背景**　收单和恢复共享隔离记录，停止请求写入前先查回旧回执。客户端超时可以与读库返回重叠。
- **命令**　定向运行 `TestTaskCaseScanIsolation`、`TestTaskCaseGate`、`TestCancellationLookupTimeoutPreservesActiveRun`、`TestCancellationWithdrawsPermitBeforeCommitAndStopsAfterCommit` 和 `TestOutageCancellationKeepsOriginalKeyAndDeadline`。
- **结果**　修复前，已中断的空读取能清除隔离，取消查回超时能中断原 Run。修复后定向用例均通过，正常提交、真实存储故障和关闭放行的顺序保持原验证结果。
- **原因**　隔离同步将返回值直接写入门闩。取消查回在判断请求已超时前把截止错误归类为存储中断。
- **解决方案**　读取提交给隔离状态前核对上下文。取消查回未取得已提交回执且客户端已结束时停止处理，后续写入及原键查回仍保留既有边界。

<a id="case-exp-0514"></a>

## CASE-EXP-0514 PG-06 · 评测时限互相影响及发布诊断丢失

**排查思路**　分开计时每个待评测任务。首项超时后检查第二项剩余预算；发布超时另按原报告查回，排除已提交但确认丢失。　[TestEvaluationHandoffSeparatesDeadlinesAndLostPublish](../internal/evaluation/handoff_test.go) · [TestConcurrentEvaluationHandoff](../internal/evaluation/handoff_test.go)

- **背景**　后台串行接手同一轮待评测记录。数据库提交可能成功但未返回确认。
- **命令**　定向运行 `TestEvaluationHandoffSeparatesDeadlinesAndLostPublish`、`TestConcurrentEvaluationHandoff`、`TestEvidenceTimeoutPreservesDiagnostic`，在私有 PostgreSQL 运行 `TestPublicationDiagnosticPreservesCompletedEvaluation`。
- **结果**　评测分别使用独立时限，慢任务后的评测仍能完成。模拟发布回执丢失后重新接手没有产生新评测。数据库验证诊断写入不影响已完成记录，仍运行的记录根据剩余次数转入待处理或失败。
- **原因**　列表与后续任务共享单次截止时间。发布出错直接返回且下次接手清空已有诊断。
- **解决方案**　独立限制每个任务的时长，只有仍在运行的原评测才更新诊断。接手保留最近失败原因，成功原子发布时清除。

<a id="case-exp-0515"></a>

## CASE-EXP-0515 V3 · 评分引用、证据可用性与旧执行身份

[排查思路 · 评分、配对、轨迹](#diag-9)　[TestImportScoringReference](../internal/scenario/import_test.go) · [TestHTTPTaskBinding](../internal/bootstrap/http_task_test.go)

- **背景**　模板导入后允许修改草稿，文件状态可能在索引读取与打开之间变化，报告重评可能遇到旧 Attempt 观测。
- **命令**　定向运行 `TestImportScoringReference`、`TestHTTPTaskBinding`、`TestEvidenceDownloadUsesStateObservedAtOpen`、`TestScoringIdentityAndRequiredTrace` 和受影响的 A/B 配对用例。
- **结果**　定向回归通过。删除来源依赖或改成仅等终结无法保存，打开阶段确认的清理与恢复排除原因能传给下载端。旧评分观测曾让本应有效的配对被排除，修复后当前轮正常评分，真实跨步骤身份复用仍排除。
- **原因**　依赖校验未应用已登记的参数引用；下载回退依赖第二次索引读取；评分及对照的身份统计采用了未经 Attempt 筛选的观测。
- **解决方案**　保存复用已登记的引用规则，证据下载优先使用打开阶段明确的状态。按原 Attempt 筛选后再统计重复身份。

<a id="case-exp-0516"></a>

## CASE-EXP-0516 PG-11 · 原评分记录缺失时旧观测仍占用身份

[排查思路 · 评分、配对、轨迹](#diag-9)　[TestScoringIdentityAndRequiredTrace](../internal/evaluation/scoring_test.go) · [TestComparisonNeverJoinsDifferentRepetitions](../internal/evaluation/comparison_test.go)

- **背景**　恢复与重评中，当前评分 Attempt 可以缺少观测，旧观测仍可能出现在冻结数据里。
- **命令**　定向运行 `TestScoringIdentityAndRequiredTrace`、`TestComparisonNeverJoinsDifferentRepetitions`、`TestComparisonUsesUniqueLegacyObservationOnly` 和 `TestComparisonRejectsReusedAttemptBetweenRepetitions`。
- **结果**　定向回归通过。当前评分缺失时旧记录不影响其他有效配对。组外真实尝试与配对侧复用 Attempt 时仍排除。显式冻结的配对使用原始观测选择，失败原因保持原粒度。
- **原因**　仅在当前观测存在时清除旧观测的身份主张，且 A/B 对照检查组外步骤时只比较远端句柄。
- **解决方案**　分开保留诊断所需观测与可声明身份的观测，组外步骤同时检查句柄及 Attempt，保留唯一旧观测的兼容路径。

<a id="case-exp-0517"></a>

## CASE-EXP-0517 PG-03 · 未确认索引登记的同键重试重复发布正文

[排查思路 · 同键、幂等、重复发送](#diag-2)　[TestUnconfirmedUploadRetryReusesOriginalBody](../internal/artifact/publication_test.go) · [TestPublicationRetryAfterAmbiguousCommit](../internal/artifact/publication_test.go)

- **背景**　正文先发布，再提交索引。请求回执丢失时，同键查回可能暂时读不到记录。
- **命令**　定向运行 `TestUnconfirmedUploadRetryReusesOriginalBody`、`TestPublicationRetryAfterAmbiguousCommit`、`TestPublicationKeepsBodyWhenCommitIsUnconfirmed` 和 `TestInventoryWaitsForPublication`。
- **结果**　同进程重试保持同一正文路径与摘要，不重新脱敏，不新增第二份正文。同键异内容拒绝登记。已提交但回执丢失的版本重启后按持久化索引复用。
- **原因**　进程只记录待确认正文键供盘点排除，原上传身份未关联到待确认正文。索引查回为空时走了新的发布路径。
- **解决方案**　以原发布身份保存待确认的登记内容。验证同键与原摘要后，复用原正文登记。盘点继续排除未确认正文，由持久化索引确认正文归属。

<a id="case-exp-0518"></a>

## CASE-EXP-0518 V3 · 旧 PostgreSQL 参数导致连接失败

**排查思路**　连接串能解析不代表服务器接受启动参数。检查 pgx 运行参数是否残留 gssencmode，再比较备份子进程的 PGGSSENCMODE，排除两条路径处理不同。　[TestPostgresConnectionOptions](../cmd/platform/database_config_test.go)

- **背景**　对照 Infra 0185，旧 libpq 连接选项可能进入 pgx 服务端启动参数。
- **命令**　go test ./cmd/platform -run '^TestPostgresConnectionOptions$'
- **结果**　原解析保留 gssencmode。修复后 disable 从运行参数移除，导出显式传递 PGGSSENCMODE，其他模式拒绝。
- **原因**　服务、备份、恢复分别解析连接串。
- **解决方案**　共用 parseDatabaseConfig，保留 TLS 和业务模式配置。

<a id="case-exp-0519"></a>

## CASE-EXP-0519 V3 · 正式就绪探测漏掉只读和权限变化

**排查思路**　先验证 Ping，再看事务只读标志与 runs 更新、run_events 插入权限。逐项撤权并恢复可区分连接正常但不可写与单纯暂停收单。　[TestRunStorageReadiness](../cmd/platform/database_config_test.go)

- **背景**　数据库能响应 Ping 时，运行写入仍可能被拒。
- **命令**　隔离 PostgreSQL 上执行 go test ./cmd/platform -run '^TestRunStorageReadiness$'，用临时角色分别撤销 runs UPDATE、run_events INSERT。
- **结果**　暂停收单可就绪，事务只读或缺表返回 503，恢复后返回 200。两次撤权都使访问检查失败。
- **原因**　原探测只确认连接与收单状态。
- **解决方案**　检查当前事务和运行核心表权限，不向数据库写探测数据。

<a id="case-exp-0520"></a>

## CASE-EXP-0520 V3 · 启动时无法区分数据库错误

**排查思路**　从启动日志的受控分类开始。超时和取消先查上下文，认证与授权分别查连接身份和对象权限。不要把原始 DSN 贴进日志。　[TestDatabaseFailureReason](../cmd/platform/database_config_test.go)

- **背景**　数据库资格校验失败时日志只有统一提示。
- **命令**　go test ./cmd/platform -run '^TestDatabaseFailureReason$'
- **结果**　超时、取消、连接、授权、认证、验证副本和结构错误均产生固定分类。
- **原因**　启动边界丢弃了底层错误类型。
- **解决方案**　按类型及 SQLSTATE 输出受控原因，响应不含内部错误。

<a id="case-exp-0521"></a>

## CASE-EXP-0521 V3 · 工程检查遗漏两个包

**排查思路**　比较 CI 触发路径与格式、静态检查、构建、测试实际展开的包。触发了流水线却没有对应包输出，说明检查范围漏项。

- **背景**　Go CI 已监听 config 和 integrations，测试范围未同步。
- **命令**　uv run --no-project python scripts/check/project.py go
- **结果**　config 与 integrations/python 已进入格式、静态检查、构建和测试。五项包测试通过。
- **原因**　原检查范围只含 cmd、internal、tests。
- **解决方案**　五个目录共用同一份范围。

<a id="case-exp-0522"></a>

## CASE-EXP-0522 V3 · 恢复测试在 CI 配置下跳过

**排查思路**　看测试事件中的包名、用例名与最终动作。包通过但目标用例只有 skip 时先查临时账号和独立验证库，不能用包退出码证明恢复执行过。　[TestMaintenanceBackup](../cmd/platform/backup_linux_test.go) · [TestRestoreScenarioWithoutCatalog](../cmd/platform/restore_scenario_linux_test.go)

- **背景**　对照 Infra 0132，恢复库缺少只读账号及单独的场景验证库。
- **命令**　隔离实例运行 psql -X -v ON_ERROR_STOP=1 -d postgres -f scripts/check/restore_ci.sql，再执行 TestMaintenanceBackup、TestRestoreScenarioWithoutCatalog 和门禁反例。
- **结果**　PostgreSQL 18 上只读恢复、权限漂移、重启和场景副本通过。跳过、缺失、错误包和进程非零退出均被拒绝。远程 CI 另验。
- **原因**　原入口只看包退出码。
- **解决方案**　CI 准备临时账号，按包和用例核对实际通过事件。

<a id="case-exp-0523"></a>

## CASE-EXP-0523 V3 · 本地进程执行前未确认 cgroup 委派权限

**排查思路**　以服务账号核对挂载类型、委派和空子组创建回收。普通目录也能伪造控制文件，检查文件存在不足以证明内核授权。

- **背景**　仅看控制器标记不能保证服务用户能创建和回收子组。
- **命令**　在 systemd 用户单元设置 Delegate=yes 和专用 PG_V3_TEST_CGROUP，执行 go test ./internal/executor -run '^Test(Delegation|LocalProcess)'。
- **结果**　WSL 上并发空组探测、进程启停和子进程回收通过。普通目录伪标记被拒，已有同级目录保留。
- **原因**　原来直到实际执行才创建子组。
- **解决方案**　装配时探测空组和必要控制文件，清理失败阻止装配。正式机器的服务授权仍需独立核对。

<a id="case-exp-0524"></a>

## CASE-EXP-0524 共享控制台练兵场入口

**排查思路**　若八个菜单均只见隧道提示且没有 API 请求，先查路由是否挂载。页面已打开再区分代理连接失败与来源校验拒绝，不能直接判定后端未部署。　[TestLocalAccess](../cmd/platform/access_test.go)

- 背景与原因　按浏览器主机名替换页面使共享站点无法打开八个菜单，Go 也只接受回环来源。
- 解决方案　直接挂载正式组件，受信控制台同源代理转到回环服务，Go 精确核对登记来源。
- 复验命令与预期结果　Console 的 `corepack yarn test:browser browser-tests/experiment/local-entry.spec.mjs` 验证后端不可用时页面仍可打开，服务端 `go test ./cmd/platform -run TestLocalAccess` 验证错误来源被拒绝。

<a id="case-infra-0226"></a>

## CASE-INFRA-0226 实验平台发布后就绪检查连续返回 503（部署运行 4799ac0f56cb2a58667ac17184fb38b0）

**2027-01-01 补查**　配置同时缺失时启动日志列出两项，仍只提供探针。只缺一项时错误指明对应配置名，不打印配置值。重启复验若使用相同幂等键，可能只查回旧回执，故更换键并验证新任务和报告。[实际命令与输出](knowledge/evidence/2027-01-01-startup/README.md)。

**排查思路**　healthz 200 说明当时 HTTP 进程可响应。readyz 持续 503 时先核对启动参数和配置来源，再查数据库、版本账本、恢复世代。缺少执行器时单独验基础读取。隔离环境的 202 只能证明受理，报告生成才验证后续执行，二者都不能替代 node8 回执。　[TestFirstDeployment](../cmd/platform/first_start_linux_test.go)

背景、当时执行的命令和输出原文见 [Infra 现场记录](https://github.com/DADAFSAF/yxqdlkaf-platform-infra/blob/cd73390/docs/knowledge/project-deployment/CASE-INFRA-0226.md)。node8 未收到数据库连接和恢复世代，healthz 200、readyz 503。代码复核还发现没有装配执行器时，原服务不进入部署就绪检查。

解决方案：数据库由管理员提前导入并校验版本账本，普通启动不建表。基础查询服务与执行能力分开验收，保留恢复保护。

复验：隔离 PostgreSQL 通过 psql 导入和只读验证，重复导入被拒绝。Linux TestFirstDeployment 的 immediate 和 executor-added 两条路径均用交付 SQL 启动并提交模拟实验，收到 HTTP 202 和非空 Run ID，生成报告。人工暂停重启、错误世代、丢失记录和恢复测试通过。未连接 node8。

<a id="case-exp-0526"></a>

## CASE-EXP-0526 修改服务端口后本地 Console 代理仍指向 8095

- **定位**　核对启动配置时发现服务监听已使用站点端口，原 `--print-console-nginx` 却直接输出静态模板。先看 listening 日志，再比较导出文件中的 proxy_pass 和 Host。地址不符时请求到不了进程，仅 Host 不符时还可能被本地访问检查拒绝。4287 是浏览器入口，不应一起替换。
- **处理**　沿用原模板和配置加载器。显式 `--port` 优先，其次为站点端口和内置默认值。导出时拒绝与 4287 冲突，无需数据库连接。
- **复验**　`go test ./config ./cmd/platform -run '^TestConsole(BaselineRoutes|ProxyBudget|ProxyPort)$' -count=1` 通过。Windows 临时制品加载站点端口 55681，导出结果的 7 组地址和 Host 均匹配，直连 /healthz 返回 200。日志同时提示 probes only，未配置数据库，不能推断已可接单。未加载实际 Nginx。

<a id="case-exp-0527"></a>

## CASE-EXP-0527 站点 YAML 显式空值被当作未配置而沿用默认值

- **排查思路**　若修改端口后仍监听默认值，先查启动命令有没有显式传入 `--port`，再确认进程选择的站点文件。保持路径和启动命令不变，对比省略 port、写入数字和只写 `port:` 三种情况。数字能生效说明读取路径正确，空值却没有报错则检查解码后的值是否仍为内置端口。排查时不要输出完整连接串或站点文件。
- **复现与判断**　运行 `go test ./config -run '^TestSiteRejectsEmptyValues$' -count=1`。修改前整份 null、空端口、并发数 null、超时 ~ 和带连接串的空恢复世代均未被加载器拒绝。原有 KnownFields 检查字段名称，YAML null 不会覆盖已有标量，后续范围校验看到的仍是合法默认值。此处验证的是加载器，数据库配对检查仍可能在下一步拒绝启动。
- **修复与复验**　在原加载器覆盖默认值前检查平铺映射和非空标量，保留省略字段、显式空字符串和未知字段校验。Windows 与 WSL Linux 的定向测试通过，错误不含测试凭据。未在 node8 制造配置故障。

<a id="case-exp-0528"></a>

## CASE-EXP-0528 API 端口冲突时启动流程先进入数据库初始化与恢复

- **定位与风险**　从 run 追到 configureService、startIntake 和 ClaimFirstStart。原流程完成服务装配后才绑定端口，若数据库正常，可能已消费首次授权才发现端口被占用。此为调用顺序推断，没有现场丢失授权的证据。
- **如何区分**　先查实际生效端口及占用进程，再按时间核对数据库检查与 listening 日志。冲突时不要重新导入 SQL 或删除 intake.json。隔离测试同时占用回环端口并提供无法解析的 PostgreSQL URL，利用两种错误的先后判断执行顺序，全程不访问真实数据库。
- **反例与复验**　运行 `go test ./cmd/platform -run '^TestStartupReservesPortBeforeDatabase$' -count=1`。修复前先报 invalid PostgreSQL URL。现持有实例锁后直接绑定正式套接字，装配成功才处理 HTTP。显式离线初始化不占端口。Windows 和 WSL Linux 均先报 listen for platform API，释放端口后才报 URL 错误，随后可再次绑定同一地址。

<a id="case-exp-0529"></a>

## CASE-EXP-0529 实验平台连接 node2 时 experiment_app 密码认证失败

- **现场**　从开发机访问 192.168.1.102:5432，pg_isready 提示 accepting connections，应用账号连接却返回 `FATAL: password authentication failed for user "experiment_app"`。前者只能证明实例接受连接，不能证明密码有效。
- **定位**　固定地址、库名和账号，按[重置与换机步骤](../sql/README.md)重置角色密码，再从同一客户端使用原站点配置新建连接。只改变角色密码后认证成功，未修改网络规则或 Infra 账号。没有证据证明重置前使用了哪一个密码。
- **复验**　只读查询返回 `experiment|experiment_app|192.168.1.102|5432`。public 有 USAGE、无 CREATE，pg_tables 中 public 表数为 0。认证已恢复，建表和业务授权仍需管理员执行。开发机成功不能代替 node8 验收。

<a id="case-exp-0530"></a>

## CASE-EXP-0530 正式发布监听端口与探针可能因站点配置而偏离

- **排查**　将 infra-deploy.yml 的 readiness_port、启动参数和站点 YAML 的 port 并排核对。旧声明只指定探针端口，站点改动可能改变实际监听。此风险由代码对照发现，未取得现场故障日志。
- **修复**　在发布声明中显式传入与探针一致的端口。Go 启动入口按已有优先级选用显式参数。配置入口与收单状态共用世代格式检查，避免非法世代进入数据库装配。
- **验证**　配置和收单状态 Go 测试通过，正式发布与实际接单留待目标机验收。
