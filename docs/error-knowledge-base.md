# 练兵场错误记录

## 资产管理中的脚本和参数模板刷新后丢失

**背景与复现**　在资产管理打开项目，切换到脚本或参数模板，添加文件后刷新。

**修复前结果**　文件只保存在页面内存中，服务没有对应的上传和版本读取接口。

**处理**　区分本地暂存和项目上传。项目上传复用本地产物卷与版本索引，代理限制路径和大小，读取时核对项目、类型、文件版本和可用性。上传不触发执行。

**验证**　隔离环境中执行 Console 的 `comparison-real-console.spec.mjs`，脚本和模板均追加到第二版，刷新后可下载第一版原文，跨项目、跨类型请求均返回 404。

## 等待超时后重启覆盖了原步骤失败原因

**背景**　练兵场因等待 Harness 超时发起停止，清理确认前重启控制服务。

**复现命令**　在 Linux 配置隔离 PostgreSQL 测试库后运行 `go test -count=1 -v ./cmd/platform -run '^TestHarnessTimeoutRetainsIsolation$/restart'`。

**修复前结果**　重启恢复得到 harness_cancelled，预期 harness_wait_deadline_exceeded。

**原因**　原等待失败原因只在运行内存中保存，恢复时用远端任务状态重新生成本地结论。

**处理与复验**　原停止调用事件增加可选 wait_failure 字段。恢复与正常执行共用同一结论处理函数，独立保存远端状态。live、restart、late_success 三项及独立控制进程中断复验通过。没有原始记录的历史任务无法补推原因。

## Harness 退出标记类型异常导致提前回收

**背景**　远端任务已经返回 cancelled，但子进程退出证据不可信。过早释放隔离可能让新演练和原任务并行。

**复现命令**　`go test ./internal/provider -run TestHarnessExitEvidenceRequiresBooleanWhenPresent`

**修复前结果**　字符串 `"false"`、数字 `1` 和显式 `null` 均出现 `Reclaimed:true`、`CleanupPending:false`。

**原因**　Provider 忽略布尔解码错误，无法区分旧版未提供退出字段和已提供但无效的退出证据。

**处理与复验**　单独计算清理是否待核对，不把异常值写成有效布尔事实。原任务仍由 Runtime 只读查询。上述单测及 Linux 隔离 PostgreSQL 测试 `TestHarnessTimeoutRetainsIsolation` 通过，核对期间不发布报告，确认后保留原步骤超时原因。

## 暂停受理被识别为占槽冲突

对照施工手册和提交处理器，恢复中和暂停受理误返回 409，Console 可能丢失原请求键。修复为 503，正常占槽仍返回 409。go test ./cmd/platform 中 TestIntakeResponses 覆盖三个分支并通过。

## Agent 配对按步骤取结果时混入旧执行尝试

**背景**　报告已经保存冻结 Attempt。同一步骤混入旧 Attempt 的观测时，断言和配对可能取到最后出现的一条任务。

**复验命令**　`go test ./internal/evaluation -run TestEvaluationBindsAssertionAndComparisonToFrozenAttempt -count=1 -v`。

**原行为**　评分和用量按步骤键关联，旧 Attempt 如果排在后面会覆盖原任务。

**处理**　按步骤和 Attempt 核对，重复或错配的观测不参与计分和用量统计。旧数据缺 Attempt 字段且只有一条观测时仍可读取。重评从晚到回执取证时继续使用原 Attempt。

## PG-04.2 Harness 提交在复用连接断开时重复发送

**背景**　服务端完整接收启动请求后断开连接，Runtime 只授权了一次发送。

**复现命令**　`go test -count=1 ./internal/executor -run TestHarnessLostResponseDoesNotReplay`。测试先用成功请求建立可复用连接，随后由本机 HTTP 替身读完请求再断开，按操作统计收包。

**原行为**　`delivery=unknown`，服务端记录 `received=2`。同键出现两次不代表上游创建了两个任务。

**原因**　SDK 的 MaxAttempts 只限制应用层尝试。Go HTTP Transport 对复用连接上的部分读错误可能透明重发带 Idempotency-Key 且正文可重读的请求。

**处理与复验**　Executor 的提交和取消使用独立的 HTTP/1.1 短连接，保留原幂等键并将提交结果未知交给 Runtime。查询仍使用 SDK 默认连接池。`go test -count=20 ./internal/executor -run TestHarnessLostResponseDoesNotReplay` 通过，提交与取消在响应丢失时各收包一次。Linux 隔离 PostgreSQL 的 TestHarnessTimeoutRetainsIsolation 三个分支均通过。部署代理是否重放仍须现场验证。

## PG-05 F07 已知 Harness 任务在人工核对时没有重新查询

**背景**　启动回执已确认，首次查原任务失败。Run 进入 needs_review，重启后提交已有回执引用，接口受理但未查询原任务。

**复现命令**　在 Linux 配置隔离 PostgreSQL 测试库 PG_V3_TEST_DATABASE_URL，运行 `go test -count=1 -v ./cmd/platform -run '^TestHarnessManualReviewAfterRestart$'`。

**原行为**　首次查询和人工核对合计只收到一次 GET。核对返回 original_release_unconfirmed，执行槽持续占用。

**原因**　人工核对要求 needs_review，却调用了仅允许 accepted 和 running 的自动恢复判断。

**处理与复验**　人工核对限定本次原操作和已记录的 Harness 句柄，由 Dispatcher 沿原绑定查询。其他未确认任务继续阻止终态释放。重启后第一次补证查询得到 running，新提交返回 503。以新回执再次核对得到 succeeded 后，新提交返回 202。同键查回复用原核对结果。测试使用本机 HTTP 替身，核对期间没有额外启动或停止。自动恢复的状态范围保持不变。

## PG-05.3 F02 受理提交结果未知后临时执行槽无法归还

**背景**　PostgreSQL 提交结果不明且立即查回失败时，客户端可能已断开。原进程继续持有候选槽，却没有后台接手路径。

**复现命令**　`go test -count=1 ./cmd/platform -run '^TestIntakeResponses$'`。另用 `go test -count=5 ./internal/runtime -run '^TestAdmissionResolution$'` 检查并发取消、截止、归还和退出。

**原行为**　提交未知同时携带 sql.ErrNoRows 时返回 404 plan_not_found。原候选没有后台执行者，同键查回也不能推进已提交的 Run。

**原因**　提交失败和随后的查询错误合并后，HTTP 先匹配了查询缺行。Runtime 保留了槽，但没有保留可核对的事务身份。

**处理与复验**　先返回 503 persistence_unavailable，保留原请求键。原进程按 PostgreSQL 事务 ID 查询提交状态，核对原请求、Run 和计划身份。明确回滚才按原槽令牌释放。已提交的原批次沿用原截止，补查期间的取消使旧查询结果失效。单次查询上限 3 秒，退避从 100 毫秒增加至 5 秒，无法判定时保持关闭并随服务退出停止补查。需要连接原可写数据库，恢复副本不能沿用原进程内的候选身份。

在 Linux 隔离 PostgreSQL 上执行 `go test -count=1 ./cmd/platform -run '^(TestReplaySampleAdmission|TestCommittedAdmissionAfterLostReply)$'`。实际事务的进行中、已回滚、已提交三种状态均符合预期。测试在真实提交后由存储替身隐藏回执，原请求只产生一条受理事件和一次 Harness 替身启动。没有实际切断 PostgreSQL 网络连接。

## PG-05.4 步骤等候期间预算被重新起算

**背景**　同批普通步骤可能同时满足依赖，但前一个工具会占用执行时间。首次调度资格写入的确认也可能晚于步骤截止。

**核对命令与结果**　`rg -n 'schedulable_at|step_deadline_at' migrations internal` 原先只找到 002 表定义。Runtime 到执行单步时才用当前时刻计算预算，时间线无法查回资格时刻。把过期步骤标记为跳过后，原汇总条件还会漏掉该失败。

**原因**　调度资格和启动时刻混用，汇总没有区分启动前超时和依赖跳过。

**处理与复验**　普通独立步骤在同轮判定时起算，模型步骤还需先通过预算预留。每步的首次时间、截止和事件同事务保存，确认前不下发。同一写入结果不明时按原时间核对一次，仍不明则隔离。启动前超时没有 Attempt，整轮记录失败。

`go test -count=5 ./internal/runtime -run '^TestStepWindow$'` 通过。Linux 隔离 PostgreSQL 18 下运行 `go test -count=1 ./cmd/platform -run '^TestCommittedAdmissionAfterLostReply$'`，confirmed 与 expired 均通过。存储替身隐藏真实提交回执，及时确认只启动一次，超过两秒步骤截止才确认时启动零次。没有模拟数据库物理断网或强制并行运行。

## PG-05.4 预检没有核算同时占用的执行名额，远端提交与控制缺少并发限制

**背景**　持续依赖可能要求多步同时运行。远端任务仍运行时，发起请求的本地名额可以归还，停止请求还需要独立的名额。

**核对命令与结果**　`rg -n 'NewStartPool|NewLocalProcesses' cmd/platform` 显示本机各项上限均写死为 1。`rg -n 'Submit|Get|Cancel' internal/executor/harness_http.go` 显示远端请求直接调用 SDK。原预检只判断工具是否提供就绪证据。

**原因**　部署声明没有向预检和执行装配提供一致的池容量。单个 Run 的占用限制也没有约束每类 HTTP 请求的并发量。

**处理与复验**　按阶段先后关系核算每个启动点必须同时占用的名额，按实际池区分持续进程和短调用。部署配置分别控制本机和 Harness 的启动、查询、停止名额。执行 `go test -count=3 ./internal/planner ./internal/executor -run 'Test(Start|Harness)Capacity'` 及 `go test -count=1 ./internal/bootstrap` 通过。HTTP 替身阻塞提交和查询时，取消可达，排队超时无新增请求。预检容量充足时仍拒绝无就绪证据的持续依赖。未验证真实工具组合的原子预留与撤回。

## PG-05.4 跨池组合不能逐个占用名额

**背景**　持续运行的前驱先占满本机名额，后继再等待另一个池时，组合可能无法在截止前同时启动。撤回还可能早于首个调用的回执。

**核对及原结果**　`rg -n 'NewStartPool|acquire' cmd/platform/recording_linux.go internal/executor` 原装配分别创建本机与 Harness 池，只能按次申请，没有同一阶段的容量判定与撤回入口。

**原因**　单个调用的许可和多个步骤共用的容量约束具有不同的有效期。回执晚到时，只靠已返回的引用无法撤回。

**修复与复验**　Executor 统一判定各池需求。执行意图保存阶段、首步和成员绑定，进程内引用仅随调用与回执传递。关闭原调用放行后按其身份沿 Dispatcher、原 Provider 撤回未兑现部分。已兑现部分等待实际调用回收。执行 `go test -count=5 ./internal/executor ./internal/runtime -run TestReservation` 和 `uv run --no-project python scripts/check/project.py go` 通过。覆盖跨池容量不足、准备失败、晚回执、重复兑现、旧引用和撤回竞争。跨模块测试使用替身 Provider 与真实 Dispatcher、名额池。现有生产 Runtime 仍按串行步骤推进，尚未从真实持续依赖生成阶段或验证商城带压组合。

## PG-05.4 独立步骤相互阻塞，存储恢复后可能漏记并发停止回执

**背景**　一个分支正在等待结果提交时，其他已满足依赖的分支应当可以继续推进。存储中断可能使多个外部操作同时停止。

**原结果及原因**　`rg -n 'executeTrafficStep|CompleteTrafficStep|outage.reconciled' internal/runtime` 显示原推进循环同步等待单步执行及提交。存储恢复以 Run 为单位判断，首次恢复后会跳过另一操作携带的补写请求。

**修复与复验**　单个调度循环最多并行推进两个独立步骤，收到提交确认后才推进依赖和结算模型额度。共享录制端口或模型额度的步骤串行。异常关闭放行后等待在途步骤退出。已完成整轮存储恢复时，后到的每条停止回执仍按原调用单独补写。

`go test -count=10 ./internal/runtime -run 'Test(StepScheduler|SharedStep|ConcurrentOutage)'` 通过。在 Linux 隔离 PostgreSQL 18 下执行 `go test ./cmd/platform -run '^TestIndependentStepsCommitBeforeDependents$'` 通过，三个步骤各调用一次 Harness 替身。真实工具持续依赖未验收。

## PG-05.4 就绪证据核对受时区影响，前驱直接成功时必需步骤可能未执行

**背景**　仅部署声明 harness_running_v1 的目标可用原任务运行观测放行一次性依赖。启动应答和直接成功均不能证明已观测到运行。

**复现与输出**　Linux 隔离 PostgreSQL 18 下执行 `go test -count=1 ./cmd/platform -run '^TestHarnessReadyGate$'`，首次出现 `conflicting execution receipt` 并触发保护性停止。另核查汇总条件发现跳过的 prerequisite_unavailable 没有进入失败判断。

**原因与处理**　回执写入使用 UTC，核对时的本地时区使同一时刻得到不同摘要。统一使用 canonicalReceipt 转换后，用原请求、Attempt、操作、句柄和回执摘要核对事实。首次就绪时间与事件一起提交，确认丢失按同一证据核对。未取得就绪证据即结束导致必需下游跳过时整轮失败。

**复验**　固定 UTC+8 的回执核对、提交确认丢失、排队后直接成功均通过。Harness HTTP 使用替身，未连接真实模型。运行 `uv run --no-project python scripts/check/project.py go` 通过。

## PG-05.4 未决依赖遮蔽已知失败，事件无法追溯放行依据

**背景**　下游可能同时等待多个前驱和具名输入。任意必要条件确定无法满足时应传播未执行原因。已经放行的步骤也需能定位当时的前驱证据。

**核对与原结果**　`rg -n 'trafficInputs|step_schedulable' internal/runtime internal/persistence` 显示旧实现遇到首个未完成前驱就返回等待，输入映射遍历顺序也可能影响结果。资格事件仅记截止时间。

**处理**　按冻结依赖和排序后的输入槽判断，已确定的阻断优先于等待。登记资格或跳过步骤时，在原事务中关联同一 Run 的就绪或结束事件。校验具名输出、证据与文件版本。查询按字段白名单返回，不包含工具句柄。

**复验**　`go test -count=10 ./internal/runtime ./internal/transport -run 'Test(DependencyBlockerOverridesPending|PublicEventExposesOnlyDecisionReferences)'` 通过。Linux 隔离 PostgreSQL 18 下 `go test ./cmd/platform -run '^TestHarnessReadyGate$'` 通过。原任务未就绪直接结束时，子步骤及依赖其成功的步骤跳过，仅依赖其终结的步骤运行。两条分支均能按事件序号定位同一条跳过记录。HTTP 使用 Harness 替身。


### PG-05.4 持续依赖在等待名额和启动时失效

**核对与原结果**　`rg -n 'WhileRunning|WhenReady' internal/bootstrap internal/runtime` 显示部署预检拒绝所有持续关系，已有就绪事件只记录首次运行，直接沿用会允许过期授权。

**处理**　为双 Harness 步骤显式登记持续观测合同。续期、失效和启动许可共用 StartGate 的锁。出现观测空档时关闭原许可，取消下游等待或沿原任务停止查回。保持原 Run 占用直到确认清理。

**复验**　`go test ./internal/runtime -run TestLive -count=3` 覆盖续期、迟到观测、许可领取后过期和等待唤醒。Linux 隔离 PostgreSQL 18 的 `TestHarnessReadyGate/live` 通过，HTTP 替身确认下游只停止一次。


### PG-05.4 前驱回收后跨池预留仍可兑现

**背景与复现**　用本机与 HTTP 两个单名额池执行 `go test ./internal/executor -run TestReservationLeaderReaped`，前驱完成信号关闭后立即申请后继名额。修复前输出 `late follower redeemed after leader reaped`。

**原因**　进程回收只释放自身名额，预留组没有关联原进程的完成信号。后继可以在回收协程运行之前取得旧预留，未被使用的预留也可能持续占用其他池。

**处理**　返回预留引用前关联完成信号。兑现和回收都在同一池锁内核对原组，释放尚未兑现的名额。已兑现的占用继续交由实际调用回收。缺失完成信号时保留下发事实并撤回预留。

**复验**　`go test ./internal/executor -run TestReservation -count=20` 通过。覆盖迟到兑现、无人兑现、已兑现、显式撤回和无完成信号。测试使用可控进程完成通道。


### PG-05.4 跨池预留缺少 Runtime 调用入口

**背景与核对**　`rg -n 'SlotGroup|AuthorizeReserved' internal/runtime` 显示启动许可及意图交接支持预留，生产步骤构造意图时没有创建组，录制执行也没有就绪来源。

**处理**　按冻结的录制与 Harness 持续关系创建组。检查原进程声明的输出文件，等待就绪回执入账。首次有效观测之后才允许后继兑现预留。观察中断或取消时撤回旧预留。录制文件存在不代表样本有效。

**复验**　`go test ./internal/runtime ./internal/bootstrap -run TestCapture` 通过。调度测试使用工具和存储替身，不作为实际商城或模型验收。


### PG-05.4 录制正常停止缺少工具完成证据

**背景与核对**　`rg -n 'stop_after|duration_limit|size_limit' internal/bootstrap/recording.go internal/provider/recording.go integrations/python/mitmdump/record.py` 显示原绑定统一拒绝计划停止，插件只为自然上限写清单。直接强制结束进程可能丢失尚未写完的样本。

**处理**　按冻结的两步依赖在后继结束入账后发起协作停止，独立记录受理，确认回收并检查匹配的完成原因。不复用普通录制的自然结束原因。旧录制计划需重新预览。

**复验**　`go test ./internal/runtime ./internal/provider ./internal/bootstrap -run 'Test(Capture|StopAfter|RecorderCooperative)'` 相关用例通过。Windows 上 `uv run --no-project --python 3.12 --with mitmproxy==12.3.2 python -B integrations/python/mitmdump/check_finish.py` 实测得到 `reason=stop_after`、一条可读流量记录。完整部署联调待验。


### PG-05.4 持续观测中断后误用远端成功判定步骤成功

**复现**　在隔离 PostgreSQL 18 环境运行 `go test ./cmd/platform -run '^TestHarnessReadyGate$/^restart$'`。下游句柄已保存，前驱已结束，下游结束记录尚未提交。重启后 HTTP 替身对原任务返回成功。修复前输出 `recovered status=completed parent=succeeded child=succeeded reason= starts=2 stops=0`。

**原因**　恢复流程读取冻结计划，但原任务查询成功后只看远端终态和原停止原因，遗漏 `while_running` 的持续观测要求。

**修复**　仅对仍待收尾、原任务返回成功且未记录其他失败的持续依赖步骤，保存本地失败原因 `dependency_unconfirmed`。保留原任务身份与终态，已经提交的其他步骤不改写。

**复验**　`TestHarnessReadyGate/restart` 与 `restart_once` 通过。同一中断位置下，持续依赖失败，一次性就绪依赖成功。每次运行仅有两次原启动，无额外停止。

### PG-05.5 缺少释放证据时启动恢复提前放行

**复现**　在隔离 PostgreSQL 18 设置 `PG_V3_TEST_DATABASE_URL`，运行 `go test ./cmd/platform -run '^TestCommittedAdmissionAfterLostReply$'`。清空清理确认或将终态序号指向受理事件，修复前出现 `expected isolation: <nil> 0` 和 `incomplete terminal proof acknowledged`。仅移除释放时间时，重复收尾也误报成功。运行 `go test ./internal/runtime -run TestRecoveryRequiresNativeRelease`，缺少本机释放回调时出现 `finished:true`。

**原因**　启动恢复与重复收尾分别信任时间戳和事件序号。停止回执落库后，本机释放回调缺失会被跳过，委派目录缺失也可能被当作原组已删除。

**修复**　恢复、重复收尾、失败重发和评测共用终态及释放条件。本机恢复必须核对原执行器、句柄和释放结果，原组不存在时先核实委派目录可访问。

**复验**　成功与过期失败两条路径均覆盖清理确认缺失、事件错指和释放时间缺失。恢复原记录后允许收单，失败 Run 可重新取得原计划。`TestReplaySampleAdmission` 验证补证只按原身份释放一次。Linux 下 `go test -race ./internal/executor ./internal/runtime` 通过，`TestReleaseRecoveredRequiresVisibleCgroupRoot` 使用临时目录模拟挂载状态。

### PG-05.5 进度与补证在释放证据不完整时误报已关闭

**背景与复现**　在 Linux 隔离 PostgreSQL 18 设置 `PG_V3_TEST_DATABASE_URL`，执行 `go test ./cmd/platform -run '^Test(CommittedAdmissionAfterLostReply|ReplaySampleAdmission)$'`。清空清理确认或错指终态事件后，进度查询出现 `timeline reported release without proof`。向清理未确认的终态 Run 提交未关联过的回执，得到 `runs/first/reconcile: got 200, want 503`。

**原因**　进度查询直接返回释放时间。补证仅凭结束和释放时间判断原操作已关闭，两处均可能与启动恢复的判断冲突。

**修复**　进度和补证复用释放条件，证据缺失时不展示已释放。保留原键和已关联回执的查回顺序。新事实遇到终态释放未确认且没有未决异常时返回 `503 original_release_unconfirmed`，不消耗请求键。Console 展示缺项并保留原请求。

**复验**　上述两个测试通过。补齐清理记录后新回执可返回 200，无待执行核对。Console 执行 `corepack yarn test:browser browser-tests/experiment --workers=3`，48 条通过，包括刷新后提交同一请求键及正文。浏览器使用模拟响应。

### PG-05.5 人工补证误释放同一 Run 内的其他本机操作

**背景与复现**　录制和回放都有回收回执，原 cgroup 释放尚未确认。运行 `go test ./internal/runtime -run TestManualReviewReleasesOnlySelectedOperation`，只核对回放却得到 `review op-play released [op-record op-play], steps=2 finished=true`。

**原因**　原操作过滤仅覆盖 Harness 查询。Runtime 把已有回收回执的本机尝试当成纯记账，后续仍会调用释放回调。启动恢复也未统一核对句柄与启动记录。

**修复**　按原操作限定现场查询和本机释放。只有确认未下发的尝试可跨操作记账。句柄与启动事实矛盾时保持隔离。

**复验**　`go test ./internal/runtime -run 'TestManualReview|TestRecovery|TestTrafficRecovery'` 覆盖双操作、重复核对及四种异常身份。释放替身只收到回放、录制各一次。`uv run --no-project python scripts/check/project.py go`、Linux 竞态检查和 PostgreSQL 18 隔离联测通过。

### PG-05.5 恢复和补证采信身份错配的执行回执

**复现**　在 Linux 隔离 PostgreSQL 18 设置 `PG_V3_TEST_DATABASE_URL`，执行 `go test ./cmd/platform -run '^TestReplaySampleAdmission$'`。通过 RecordCall、RecordReceipt 登记原启动及停止后，分别错置停止回执内的操作 ID、绑定摘要、句柄和内部请求 ID。修复前四项均输出 `runs/first/reconcile: got 202, want 422`。

**原因**　恢复仅按 Run、步骤与尝试聚合，补证只核对事件列与尝试的归属，未复核回执内容与原调用的一致性。错误的回收标记可能被用于释放原组或提交步骤终态。

**修复及复验**　恢复、补证和首次步骤收尾共用原调用及回执身份核验，保留冲突标记。增加启动操作、启动句柄、结果 ID 三种反例。七项均验证隔离快照标记冲突、新键补证返回 422、步骤终态写入受阻。正常恢复和重发通过。

### PG-05.5 部署暂停未接入正式收单，重启可能提前受理

**背景与定位**　执行 `rg 'SetPaused|IntakePaused' cmd internal`。原有 SetPaused 仅测试调用，正式装配无法从部署目录恢复暂停决定，预检后也没有核对部署状态。进程的就绪响应固定为 503，部署方无法确认暂停是否已经生效。

**修复**　增加部署目录下的暂停记录和显式初始化、查询、暂停、开放命令。在查回原请求后检查暂停，预检后与占槽在同一临界区再次核对。暂停确认等待受理结果查清。服务退出期间才确认提交的 Run 留待重启按未下发收尾。切换操作见 V3 手册的部署状态章节。

**复验**　在隔离 PostgreSQL 18 下用 Linux 运行 `go test -race -count=2 ./cmd/platform -run '^Test(HarnessProcessTakeover|ShutdownDuringAdmission|CommittedAdmissionAfterLostReply)$'`，两轮通过。暂停后强制重启，原键仍可查回，释放后新键仍返回 503。移除或损坏临时状态文件时就绪和新单均返回 503。恢复暂停记录并显式开放后返回 202。另用 `go test ./internal/instance ./internal/runtime -run 'TestPause|TestIntake|TestAdmission'` 核实预检后暂停、未决受理与世代不符。远端采用 Harness HTTP 替身，尚未在正式 Infra 切换。

### PG-05.5 正式恢复未保存核对进度，旧请求被暂停状态掩盖

**背景与定位**　用 `rg 'restoring|ErrSubmissionGeneration|ErrIntakePaused' cmd/platform internal/instance internal/runtime` 核对恢复入口与受理顺序。旧逻辑只识别恢复标志，没有按恢复标识记录时段、外部操作及完成依据。原键查不到时暂停判断排在世代判断前，且旧键和旧计划使用同一诊断。

**修复**　部署目录保存恢复范围及核对进度，开始和完成时独占控制端，完成前核验库内未决 Run 及已保存的外部证据。完成仍暂停。先查原键，再区分旧键与旧计划，保留已有键诊断，旧计划用 `plan_generation_changed`。正式启动遇到旧配置世代只提供探活和未就绪响应。

**复验**　执行 `uv run --no-project python scripts/check/project.py go` 通过。Linux 隔离 PostgreSQL 18 下对 `./cmd/platform` 编译竞态测试并执行 `-test.run '^TestDeploymentRestore$' -test.count=2`，两轮通过。另用实际 Linux 制品及手册中的核对文件执行初始化、`pg_dump -Fc`、异库 `pg_restore -e` 与三步恢复，证据不全和提前开放均被拒绝，重复开始与完成不重置记录。现场证据由测试提供，未核实真实 Infra 任务。

### PG-07.2 维护备份缺少共同快照，显式导出 public 模式导致空库还原冲突

**背景与定位**　执行 `rg -i 'backup|restorepoint|ReadOnlyArtifactRoot' cmd internal`，只有恢复状态管理与文件读取，缺少能同时导出数据库与文件清单的维护入口。首次用 Linux 制品在 PostgreSQL 18 测试库执行备份和异库 `pg_restore -e`，还原报 `schema "public" already exists`。显式选取默认模式会生成重复建模式的语句。

**修复**　默认模式按独立数据库整库导出，命名模式按应用模式导出。由同一只读事务生成文件清单并持有 `pg_dump --snapshot` 使用的快照。Artifact 按原键复制并检验版本，发布前读回校验。备份早退不覆盖已发布目录。隔离查询启动核对清单摘要和还原库历史索引，独立生成查询游标，不装配现场恢复或执行器。

**复验**　实际运行 `platform --backup`、`platform --verify-backup` 和异库还原，默认模式恢复成功。Linux 下对 `TestMaintenanceBackup`、`TestBackupSnapshotExcludesLaterVersion`、`TestDeploymentRestore` 运行 `-race -count=2`，命名模式、只读验收账号、快照后新增版本、原文件缺失、同名文件被替换、导出内容损坏、清单摘要及恢复点 ID 错误均按预期处理。用 `--backup-timeout 1ns` 验证超时失败。未运行正式部署任务。

### PG-07.2 在线备份与到期清理缺少同一进程的保护交接

**背景与定位**　执行 `rg 'BeginCleanup|\.Cleanup\(|ExportBackup' cmd internal`，发现已有下载保护和停写备份，正式服务没有到期清理的调用入口。若由独立脚本按索引删除，快照建立到文件复制之间到期的版本可能提前消失。独立进程也无法看到正式服务中正在读取的文件。

**修复**　正式实例通过私有 Unix 套接字接收部署侧命令。获取快照前暂停新的删除，按快照一次登记所需文件的读取保护后即恢复其他版本的清理。复制结束、导出失败或取消均释放保护。清理按文件和版本翻页，逐项交由同一 Artifact 生命周期管理器检查，沿用未完成的清理意图。

**复验**　执行 `uv run --no-project python scripts/check/project.py go` 通过。隔离 PostgreSQL 18 上用 Linux 测试二进制运行 `-test.run '^Test(Online.*|MaintenanceBackup|BackupSnapshotExcludesLaterVersion|DeploymentRestore)$' -test.count=2`，启用竞态检测，7 项各通过两轮。阻塞实际导出后并行清理，清单内旧版本被推迟，清单外过期版本完成清理。另核对中断恢复、跨页、取消和退出。实测 Linux 制品的 `--online-backup`、`--verify-backup` 与 `--cleanup-expired`，正常收单未关闭。未在正式机器运行清理。

### PG-07.2 隔离副本缺少配置写入边界，就绪响应会被正式部署探针接受

**背景与定位**　执行 `rg -n 'ReadOnly|restoredReadiness|RegisterScenarios' cmd/platform config` 和 `rg 'binary_ready' ../yxqdlkaf-platform-infra/ansible/roles/systemd_binary/tasks/check.yml`。原服务只能选择只读或完整运行，无法独立验证场景复制。只读副本同时返回 HTTP 200 和 `status=ready`，满足 Infra 的正式探针条件。探针未读取隔离模式字段。

**修复**　在正式装配入口区分隔离模式，仅放行受限账号对场景复制和修订的追加写入。保存时记录验收来源，正式启动、备份和恢复完成核对检查该标记。隔离副本返回 `isolated_ready`，按模式隔离事件游标。正式实例继续返回原就绪字段。

**复验**　`uv run --no-project python scripts/check/project.py go`、`go test -v ./config` 通过。三个隔离 PostgreSQL 18 库下执行带竞态检测的 Linux 测试二进制，`TestMaintenanceBackup/scenario_copy` 两轮通过。私有挂载空间的只读路径拒绝写入，副本内复制、修订成功，过期基准、无来源新建、正式接管及演练操作均被拒绝。使用 `unshare -Urm` 时在测试连接中显式指定库账号，避免映射后的系统用户名改变默认登录角色。本地回环请求关闭客户端环境代理后，实际 Linux 程序的隔离就绪、收单拒绝、停写备份和正常恢复命令通过。未发布至 Infra。

### PG-07.3 初始化未核对持久暂停，升级前备份依赖新列

**背景与定位**　在 Linux 临时库使用同一状态目录执行 `platform --initialize-db`，未初始化部署记录时即建表到 006。执行 `--intake init` 和 `--intake open` 后再次初始化也成功。核对 `cmd/platform/main.go` 发现原入口只持实例锁，未锁定部署决定。另用 `rg 'upload_project_id|artifactSelect|CheckDeployment' internal/persistence cmd/platform` 核对，普通备份要求完整候选结构，产物查询引用 006 的新列。旧库不能直接用该路径生成 005 升级前的恢复点。

**修复**　初始化与停写备份按相同顺序持实例锁和部署写锁，确认原世代正常且暂停。迁移前检查场景验收标记和未决 Run。已核实的旧批次复用原连接池生成快照和清单，清单仅读取前后版本共有的正文列。升级须先发布并输出备份回执，普通在线和停写备份仍校验完整部署结构。施工手册同步补入 006 和初始化顺序。

**复验**　`uv run --no-project python scripts/check/project.py go` 通过。Linux PostgreSQL 18 上执行 `go test -race -count=2 ./cmd/platform -run '^Test(MigrationProtectsPreviousBatch|RollbackBeforeBusiness|HarnessProcessTakeover|CommittedAdmissionAfterLostReply|ShutdownDuringAdmission)$'` 对应的测试二进制，两个回退分支、暂停竞争、旧版结构及备份中断通过。实际制品拒绝缺记录和已开放时初始化，暂停后通过。未接管正式环境。

### PG-07.4 CLI 写回执不完整时误报成功，再次复制场景沿用旧 Run

**背景与定位**　用 `rg -n 'copyDraft|io.Copy|Idempotency-Key' cmd/cli` 和 `rg -n 'from_run_id|RunMatchesScenario' internal/scenario` 核对。原客户端把 2xx JSON 正文直接写入标准输出。代理正常结束传输但正文残缺时，命令仍可能成功退出。场景复制只替换来源版本，上一轮的 `from_run_id` 会使服务端按新来源核对旧 Run。另在 PostgreSQL 18 隔离联调中，首次补证和查回的截止时间分别以 UTC 和本地偏移表示，同一时刻的回执不能逐字段比较。

**修复**　CLI 在输出前读取完整 JSON 并核对关键标识，区分连接未建立与写入结果未知，原键查回和带 `retry_of` 的新提交共用冻结计划合同。复制指定场景版本时清除祖先 Run。补证按原操作与事件序号提交、按核对 ID 查询，存储层查回和恢复待处理任务时统一使用 UTC。

**复验**　`go test -count=1 ./cmd/cli` 覆盖响应丢失、残缺正文、错配身份、原键查回、补证和复制。`uv run --no-project python scripts/check/project.py go` 通过。Linux 在 `TZ=Asia/Shanghai` 下用隔离 PostgreSQL 18 运行 CLI、存储和平台的竞态测试。四入口联调核对一次启动、一次停止、同一 Run、原核对回执和同版报告，详见[施工手册 PG-07.4](planning/proving-ground-v3-implementation.md#pg-07-4)。远端 Harness 为测试替身。

### PG-07.4 新制品已安装，旧进程仍可能通过就绪检查

**背景与定位**　对照 `scripts/package_release.py`、`cmd/platform/main.go` 和 `deploymentReadiness`。原缓存复用只比较项目、提交与二进制摘要。原开放命令核对部署状态，未核对已验收制品及当前监听者。在临时 Git 仓库对同一提交分别执行 `python3 scripts/package_release.py --arch amd64` 和带 `GOFLAGS=-tags=netgo` 的独立构建，保留各自清单。启动旧版后原子替换安装文件，`GET /readyz` 仍返回 200。新文件和旧进程可以同时满足原有检查。

**修复**　缓存增加清单格式、部署类型、架构与运行约定核对。发布脚本标记正式包，开放收单必须提供原验收记录。部署入口核对清单、Go 构建身份、实际进程文件和内嵌声明。运行进程在指定回环端口回答带随机值的就绪查询。核验和显式开放共用部署决定锁，校验失败不写入开放状态。普通健康检查不触发文件读取。

**复验**　运行 `go test ./cmd/platform ./internal/instance -run 'Test(VerifyPaused|Release)' -count=1`、项目 Go 统一检查与 Linux 竞态测试。隔离 PostgreSQL 18 上运行真实打包程序。错误缓存被拒绝，旧进程监听、新旧二进制混用、目录变更及缺少验收记录均未开放收单。正确进程接管后核验及显式开放成功，同一制品四入口联调通过。命令及验证边界见[施工手册](planning/proving-ground-v3-implementation.md#release-listener-check)。

### PG-08.1 新增能力时，录制单测因重复维护全量注册表失败

**背景与定位**　在当前工作树加入 `load.http@v1`，执行 `go test ./internal/bootstrap ./internal/planner ./internal/transport ./cmd/platform ./config`。正式装配测试通过，`TestPreviewServiceFreezesEffectiveParameterAndRejectsLimit` 报 `capabilities/http-load-v1.yaml: spec.adapter: adapter is not registered`。录制单测读取全部 YAML，却只在测试里注册了原有的适配器和工具。

**修复**　单测从内嵌声明读取本用例所需的录制能力与 mitmdump 合同。完整目录由 `bootstrap.LoadCatalog` 装配，`TestLoadCatalogAndFreeze` 核对真实目录的分类、标签、工具绑定和计划摘要。

**复验**　执行 `uv run --no-project python scripts/check/project.py go` 通过。Linux 下 `go test -race -count=1 ./internal/bootstrap ./internal/planner ./internal/catalog` 通过。

### PG-08.1 预检把样本和目标错误归到工具选择字段

**背景与定位**　用 `rg -n 'resolveExact|assess binding' internal/planner` 追踪预检错误。原 `resolveExact` 将指定或默认 Provider 的所有候选检查错误写作 `provider`。首次执行 `TestHTTPLoadPreview` 时错误请求均返回 422，但只检查状态码会漏掉字段错位。

**修复**　对确定的 Provider 保留 `scenario.FieldError` 的字段路径和说明，其他工具选择错误仍指向 `provider`。目标、样本和上限校验分别返回对应字段。

**复验**　Linux 临时 PostgreSQL 18 上执行 `go test -race -count=1 -v ./cmd/platform -run '^TestHTTPLoadPreview$'`。14 个无效请求均指向原步骤及预期字段，唯一合法计划可查，尝试提交后零 Run、零目标请求。运行入口尚未安装 k6。

### PG-08.2 辅助调用跨过采样边界导致真实负载被误记为缺测

**背景与定位**　Linux 隔离执行 `TestK6LiveProcess`，目标实际收到 48 次计量请求，两次运行的 7 个闭合窗口分别计入 42 和 30 次。窗口与终态汇总本就可能有差额，单靠数量无法判断原因。构造迭代标记在 990 ms、目标请求在 1000 ms、丢弃迭代在 1001 ms、下一标记在 1200 ms 的固定输入。运行 `go test ./internal/provider -run '^TestK6RequestBeforeNextTick$' -count=1` 复现 `sealed a window without the covering tick`。原处理把越过边界的第一条记录当成封口依据，辅助调用结束后目标请求可能早于下一条迭代标记。

**修复**　Provider 在等待覆盖标记时只暂存相邻下一个窗口的发起和丢弃计数。标记确认连续覆盖后，计数归属各自的左闭右开区间。超出覆盖范围仍记缺测。已封口后到达的迟到点不能回填窗口。

**复验**　`TestK6RequestBeforeNextTick` 检查两个相邻窗口各有一次计量发起，只有后一个窗口有一次丢弃。以 `TestK6PointCoverage` 和 `TestK6SlowConsumerDisablesLiveStream` 同时验证已确认零值、缺测、迟到点和队列溢出。在施工手册 PG-08.2 的隔离环境运行 `go test -race -count=3 -v ./cmd/platform -run "^TestK6LiveProcess$"`，三次均通过。每次 8 个闭合窗口，未报缺测，48 次发起与目标实收一致。

### PG-08.2 隔离 k6 能运行，正式提交仍拒绝压测

**背景与定位**　用 `rg -n 'HTTPLoadRef|ValidateTrafficPlan' internal/bootstrap/recording.go` 和 `rg -n 'ledger.Accept|NewK6Strategy' cmd/platform/k6_linux_test.go` 核对收单路径。修改前预检能冻结压测计划，但运行校验对所有压测步骤直接返回 `execution_binding_not_supported`。原测试绕过提交接口写入测试 Run，手动装配单次策略，无法证明正式服务能接收、停止或回收。原 `/samples` 上传只生成录制包，无法提供压测需要的 `load-dataset@v1`。

**修复**　Linux 部署经 `load.execution` 显式装配。首轮可以空目标启动，先用独立数据集接口上传并查回版本，再登记目标重启。收单重建冻结绑定并检查原样本，执行前再次核对内容。每次启动独享窗口流，回执存储重试保留原流，不重复发压。Runtime 写入窗口并按错误率止损，沿原句柄确认回收，报告使用单独的压测规则。未启用或含其他步骤的压测计划仍禁止执行。

**复验**　在 PG-08.2 的 Linux 隔离环境运行 `go test -race -count=1 -v ./cmd/platform -run '^(TestK6Admission|TestK6LiveProcess|TestHTTPLoadPreview)$'`。正式入口正常组实收 48 次，报告证据正文可按原 Run 读回。持续 503 和人工取消各实收 8 次，均已结束且释放占用。样本摘要不符或冻结后更改目标地址、脚本版本、重置范围修订并重启，原计划均返回 422，Run 和目标请求均为零。用 `go test ./internal/runtime -run 'TestStandaloneLoadEvidence|TestRecordedDispatchNeverRepeatsAStartToRetryReceiptStorage'` 覆盖缺测、丢失观测流、临界错误率和回执重试。真实商城与故障注入未在此测试中执行。

### PG-08.2 压测单步能执行，带压响应延迟却无法预检

**背景与定位**　运行 `rg -n '仅支持计划预检|HTTPLoadRef|liveSources' catalog/capabilities/http-load-v1.yaml internal/bootstrap/recording.go`。旧目录仍称压测只能预检，持续依赖只覆盖录制或 Harness 接 Harness。目录也没有响应延迟声明，无法冻结受控代理路径。多窗口稳定要求还有一项必要条件。上一窗口有效期小于或等于窗口宽度时，下一窗口闭合时已经无法沿用此前的连续覆盖。

**修复**　更新单步说明，登记响应延迟能力和 Toxiproxy 声明。在现有 Planner 预检中按 `while_running` 的真实依赖检查负载源、目标、重置范围、方向、时限和窗口。冻结干预路径及清理引用。运行入口对该组合保持整单拒绝，防止先发压再发现不能安全撤销规则。

**复验**　Linux 隔离 PostgreSQL 上运行 `go test -race -count=1 -v ./cmd/platform -run '^(TestHTTPLoadPreview|TestK6Admission)$'`。两处 `latency_pair` 用例通过，步骤正反顺序均能查回原代理实例。仅有就绪依赖、覆盖到其他服务、延迟超限、预算不足或多窗口有效期过短均拒绝生成计划。启用 k6 后提交组合返回 422，Run 数和目标请求数均为零。代理执行仍待联调。

### PG-08.2 不达标窗口等待入库时，已领取的干预许可仍可启动

**背景与定位**　运行 `go test -count=1 ./internal/runtime -run '^TestLoadLossRevokesBeforeWriteReturns$'`。阻塞窗口写入后，错误率恰好达到止损线、低速、缺测、丢弃超限、失败数大于返回数五组均复现 `launches=1 error=<nil>`。原逻辑等待写入完成才判断窗口是否达标，且干预许可未复用单步的错误率判据。

**修复**　Runtime 在进入窗口存储前持锁撤销已失效的许可，释放锁后写入。只有持久化确认后仍满足新鲜度、连续覆盖和原操作身份的窗口才可放行。错误率触线或计数异常时关闭本次干预步骤，正常窗口不能将其重新打开。错误率按实际返回数计算，分母为零时保留未知。

**复验**　运行 `go test -count=5 ./internal/runtime -run '^(TestLoadLossRevokesBeforeWriteReturns|TestLoadEvidenceAtPoolBoundary)$'` 和 Linux `go test -race -count=1 ./internal/runtime`，全部通过。五种异常在写入尚未返回时实际启动次数均为零。临时低速后重新达标须用新请求，触线停止不能重开。测试使用真实许可和受控启动回调，没有向代理发送请求。

### PG-08.2 创建回执丢失后，原规则缺少可核对的地址

**背景与定位**　核对 `internal/persistence/execution_records.go` 的原操作校验和 `ValidateControlDispatch`，两处控制请求均依赖 `external_handle`。代理已创建规则但响应丢失时，句柄尚未入账。先查到空列表也无法排除原创建随后落地。

**修复**　只允许已登记的 `toxiproxy / proxy-http / proxy-rule` 绑定在缺失句柄时按已持久化的原规则名止损。对同一 Attempt 串行检查创建次数。单独记录原规则命中时点，删除受理不能当作解除。Runtime 在 Run 锁内核对事件先后，确认原创建落地后发起的新查询查无规则，才记录解除事实。

**复验**　在专用 PostgreSQL 和真实回环代理上运行 `go test -race -count=1 -v ./cmd/platform -run '^TestProxyOriginalRule$'`。首次合成负载窗口时出现 `runtime launch deadline or evidence expired`，原因是把五个历史窗口同时送入时效检查。改为按窗口结束时间逐个推进测试时钟，正式门禁不变。正常与迟到丢回执两组均通过，创建未决时查空没有提前放行。另以 `go test -count=1 ./internal/runtime ./internal/provider ./internal/executor -run '^TestProxy'` 核对删除受理、乱序查询、错误路由和建连期间撤权。

### PG-08.3 带压干预未接入 Runtime 的持续观测和原规则收尾

**背景与定位**　用 `rg -n 'BindLoad|CommitLoad|RemoveLatency|waitLoad|bindLive' internal/runtime -g '!*test.go'` 核对。调度器原先将所有持续依赖交给通用就绪检查，压测窗口没有发布就绪证据，延迟步骤还会进入本地进程收集路径。启动恢复遇到延迟步骤时也会直接跳过。正式组合收单已关闭，问题在施工链路中发现。

**修复**　负载窗口持久化后发布一次可追溯的就绪记录，干预只使用当次连续负载区间。原规则控制与进程回收分别处理。撤销核对、提交不明查回和恢复窗口计时保持先后顺序。重启时使用原计划及原 Attempt 核对规则，恢复不了的观测仍记未证实。

**复验**　Linux 隔离环境执行 `go test -race -count=1 -v ./cmd/platform -run '^(TestK6Intervention|TestProxyOriginalRule)$'`。正常到期、提前退出、干预中退出、观测中断、取消及模拟停止登记断连分别验证。正常组得到一个新的 500 ms 带压区间，注入前退出组未创建规则，干预受阻的各组均确认解除且无恢复区间。创建回执丢失后重新从库读取现场身份完成撤销，未再次发送创建。观测截断、断连和提交丢回执由测试注入。

### PG-08.4 带压组合报告遗漏恢复窗口，重评读取一直返回首版

**背景与定位**　用 `rg -n 'LoadRule|recovery' internal/evaluation/worker.go` 和 `rg -n 'LatencyEvidence|trafficEvaluationInputs' internal/persistence/recording_completion.go` 核对。原报告沿用单步压测维度，业务和恢复均为 `not_applicable`，无法区分无干预、负载中断与解除后仍有负载。首次隔离复验正常路径记录 3025 ms 重叠和 500 ms 恢复负载，随后报 `context deadline exceeded`。检查 `FindReport` 发现未指定版本固定读取首版，测试一直在首版入口等待 v2。

**修复**　按原连续负载区间保留时间边界，终态事务从同一次执行的回执提取代理与负载证据。规则核对和恢复窗口分别计算，不推断调用侧命中或业务自行恢复。两个 Console 页面共用报告展示。重评测试明确指定 v2，再读 v1 比较原结果，没有改动默认查询语义。

**复验**　执行 `go test -count=3 ./internal/evaluation ./internal/runtime -run '^(TestIntervention.*|TestLoadRecovery.*)$'` 通过。在 PG-08.3 的隔离依赖下执行 `go test -race -count=1 -v ./cmd/platform -run '^TestK6Intervention$'`，六组均通过，正常组记录 3019 ms 重叠、500 ms 恢复负载，业务仍为 `unverified`。整包复跑观察到 3008 ms 重叠。两个数值分别属于不同批次。

### PG-08.4 汇总转存后缺少正文复读，步骤时间边界未与原观测逐窗核对

**背景与定位**　运行 `rg -n 'LoadCollector.Collect|ReleaseOutputs|checkLoadWindows' internal/runtime/recording_run.go internal/persistence/intervention.go`。原收尾在 k6 汇总发布后直接清理原目录，收集失败也会走到同一个清理入口。组合报告取步骤声明的起止时间，未核对原始样本计数是否仍完整，导致回收前证据不可读和窗口缺段两类情况可能被忽略。

**修复**　正常回收写入进程后，从目标存储重新核对原版本、发布身份与正文，持有读保护直到原目录释放。转存或复读失败时保留原工作目录，进入异常核对。组合收尾事务复读同一操作的数据库观测，复用运行时的计数、门槛及止损逻辑。核对失败保留已确认的停止和撤销记录，禁止按步骤摘要推断负载恢复。该处理不申请 Infra 重置。

**复验**　执行 `go test -count=3 ./internal/evaluation ./internal/persistence ./internal/runtime -run '^(TestInterventionEvidence|TestStoredLoadSample|TestLoadSummaryPreservation|TestLoadRecovery.*)$'` 通过。Linux 隔离测试 `TestK6Intervention/paired_missing_window` 首次模拟缺失计数时用字符串匹配时间，返回 `sql: no rows in result set`。测试改按同一时刻匹配后可定位原样本。运行 `go test -race -count=1 -v ./cmd/platform`，七组带压路径均通过。步骤成功后丢失最后一窗计数时，收尾事件与报告都保留未证实结果，原规则只创建和撤销一次。正常组重叠 3015 ms、解除后负载 500 ms，业务恢复仍未证实。

### PG-08.4 已发布的压测汇总在步骤结果提交前中断，恢复时丢失原证据关联

**背景与定位**　用 `rg -n 'finishLoadSummary|ReleaseOutputs|releaseOriginal|recovery_result_unconfirmed' internal/runtime` 核对。原路径复读正文后清理本机工作目录，步骤事务稍后才关联汇总。在两者之间中断时，恢复逻辑只核对已回收的进程，未重新读取已发布的原汇总。原清理写入只检查消费方使用，缺少对未结束生产 Run 的直接保护。

**修复**　在移除原目录前登记 `load_summary_verified`，按原操作确认提交，步骤结果事务核对同一版本。清理写入同时核对未结束的生产 Run 和仍在使用中的消费方。恢复时沿原 Attempt、输出槽和已冻结的操作查回，按同一 Provider 合同复读。缺少正文、内容损坏、核验版本不符时保持隔离。确认后只恢复证据关联，执行结论仍保留中断状态。

**复验**　在独立 PostgreSQL、回环目标和真实 k6 下执行 `go test -race -count=1 -v ./cmd/platform -run '^TestK6SummaryRestart$'`。提交回执丢失后按原操作确认，重建服务没有重复发压、登记或关联。首次整包回归中 `TestK6LiveProcess` 在只发布文件后直接提交步骤，得到 `conflicting execution receipt`。将其保留为反例，并按正式入口增加复读与持久核验。随后执行 `go test -race -count=1 -v ./cmd/platform`，整包通过，包含版本冲突、原证据补回和重复重启场景。

### PG-08.4 重置范围和本轮申请未分开，计划无法表达重置前置条件

**背景与定位**　用 `rg -n 'ResetScope|ValidateTrafficPlan' internal/bootstrap internal/planner` 追踪负载目标到收单校验。原有登记包含机器和重置范围，场景与计划没有独立的重置请求、批准版本和保全义务。只看目标登记无法判断本轮是否要求重置，也无法阻止把必须重置的演练当作普通压测受理。

**修复**　场景显式请求，部署侧提供批准引用。Planner 核验有效绑定及目录输出合同，将公开要求和私有机器指纹一同计入执行摘要。跨项目复制禁止沿用原批准。尚未接通重置交接时，正式收单在创建 Run 前拒绝含申请的计划。

**复验**　执行 `go test -count=3 ./internal/planner ./internal/scenario ./internal/bootstrap -run Reset`，三个包均通过。在隔离 PostgreSQL 和本机回环环境执行 `go test -race -count=1 -v ./cmd/platform -run '^TestResetPreview$|^TestK6Admission$/^reset_required$'`，两组通过。预览和历史查询均未返回指纹，变更指纹会改变摘要。启用 k6 后提交重置计划返回 422，Run 和目标请求计数均为零。没有向 Infra 发起重置，远端受理、重新核对与释放仍待验证。

### PG-08.4 k6 退出后、首次发布前中断，启动恢复提前移除了进程组

**背景与定位**　执行 `rg -n 'releaseOriginal|recoverLoadSummary|OriginalLoadSummary' internal/runtime internal/persistence`。原恢复路径先释放空进程组，随后只查已发布索引。若正常退出回执已提交但首次发布中断，汇总文件仍在工作目录，索引却不存在，后续也无法再核实原进程组身份。

**修复**　有正常退出依据时先按原操作核对计划并查发布记录。仅当从未核验且索引明确不存在时，利用启动前保存的目录身份、文件声明及原空进程组读取原输出。沿用原 Provider 和产物槽发布、复读、登记，再释放空进程组。对丢失的已核验版本、旧标记或身份冲突保留隔离。另在终态事务拦截重置和新就绪尚未核实的计划。

**复验**　执行 `go test -race -count=1 ./internal/executor` 和隔离环境下的 `go test -race -count=1 -v ./cmd/platform -run '^TestK6SummaryRestart$|^TestK6UnpublishedRestart$|^TestResetPreview$|^TestK6Admission$'`，均通过。发布前中断后，缺失文件及不完整正文阻止释放。恢复原文件并两次装配服务，目标请求数不增加，启动、汇总、核验与证据关联各一份，原步骤仍为结果未证实。另行构造已受理的重置计划，重复恢复未释放原槽位。以上为进程上下文取消与服务重建，未重启虚拟机或下发重置。

### PG-08.4 独立重置与原压测共用步骤键，恢复时容易误判为重复启动

**背景与定位**　执行 `rg -n 'operation_type|one original attempt per step|MarkReview' internal/persistence internal/runtime`，发现原恢复逻辑只按步骤键识别操作，同时原输入使用会在步骤完成时解除，无法覆盖独立重置。首次隔离测试把事务故障安排在 Run 进入 `needs_review` 后，得到 `run has unfinished work or a reset reservation`。这是新申请被正确拒绝，需要在运行中核验并保存意图，进入待核对后只查回原记录。

**修复**　冻结独立收尾实现版本，在生产步骤结束时固定观测范围与摘要。Runtime 保护原文件并要求实际现场依据。锁定 Run 后，校验原操作回收、在途启动、证据关联和时限，将重置 Attempt、独立使用与事件同事务提交。原步骤和重置通过操作类型区分。重置登记后，普通启动意图和更换请求 ID 的启动调用都不得越过该边界。提交结果未知时只查回原操作，发现保护丢失时继续隔离。

**复验**　在本机回环、独立 PostgreSQL 和受委派进程组中执行 `go test -race -count=1 -v ./cmd/platform -run '^TestK6ResetReservation$'`。通过真实 k6 生产汇总，现场核验由测试替身提供。指纹不符、窗口记录被改或最后一条事件插入失败时三项均为零。提交后回执丢失时三项各一份，不重复发压或发起 Infra 请求。核对启动恢复与使用登记异常，原 Run 保持隔离。未在真实机器验证独占、换绑防护、重置受理或重置后就绪。

### PG-08.4 重置受理与完成混淆可能导致重复提交或提前释放

**背景与定位**　执行 `rg -n 'ResetStage|StoreReset|ResetUse|checkOrdinaryStart' internal cmd/platform`，确认已有独立重置意图和证据保护，普通启动会拒绝重置，当时没有实际受理通道。再核对 Infra 的 `deployment_console/machine_reset.py` 和路由，重置按受理时的机器登记执行，任务 ID 由 Infra 分配。断连时练兵场无法凭原请求键判断是否已经受理，重发可能创建第二个任务。单次现场核验也覆盖不了排队和建连期间的变化。

**修复**　冻结私有路由并使用独立名额。按原 Run 锁定登记唯一调用，Executor 领取许可与连接就绪时重新核对证据、现场和待执行状态。只把 202 和唯一合法任务 ID 作为受理回执，与独立 Attempt 同事务关联。失败只重存原回执，恢复时核对身份并保持隔离。真实环境还需要覆盖 Infra 受理窗口的绑定保障，正式收单继续拒绝重置计划。

**复验**　执行 `go test ./internal/provider ./internal/runtime -run 'TestInfraReset|TestResetPermit'`，核对重定向、重复字段、许可复用和关停撤销。按手册在隔离环境运行 `go test -race -count=1 -v ./cmd/platform -run '^TestK6ResetHandoff$'`。回环受理与断连分别收到一次请求，只有前者登记句柄。建连后换绑或转入待核对时均为零请求，篡改句柄后重复准备与恢复均报身份冲突。补充待核对检查后，项目门禁发现未使用的 `database/sql` 导入和文件格式问题，移除导入并执行 `gofmt` 后重跑 `uv run --no-project python scripts/check/project.py go` 通过。使用真实 k6 与独立数据库，现场核验与 Infra 由测试替身提供，未向实际机器发起重置。

### PG-08.4 Infra 回执不含原动作，重置与挂载检查的 ready 容易串用

**背景与定位**　执行 `rg -n 'ResetHandoff|validateOriginal|ResetUse' internal`，原执行链只有重置受理和证据保护，恢复时没有读取原任务结果。对照 Infra 的 `deployment_console/machine_reset.py`，结果按机器和任务 ID 查询，没有回传原动作。重置成功、挂载探测完成都可返回 `ready`。再查 `orchestration/mount_probe_host.py`，挂载分类依据部署目录的设备属性，不能替代根目录自己的 LVM 标志。

**修复**　从冻结计划、独立意图、启动调用和持久化受理回执恢复查询身份。查询前登记原句柄，查询后核对回执与调用的归属和摘要。只有原重置成功回执已入账的执行路径能登记独立挂载检查。分开处理两个动作的响应，拒绝重复句柄和歧义字段，保留原检查的观测时间、健康和根卷事实。恢复只查询未决的原任务。新观测不满足时间要求或尚未核对基线时不得释放。

**复验**　在独立 PostgreSQL、真实 k6 和回环 Infra 替身上运行 `go test -race -count=1 -v ./cmd/platform -run '^TestK6ResetHandoff$'`。11 组场景覆盖正常等待、换绑、转待核对、断连、失败、串用、重复 ID 和数据库拒写。受理回执拒写时查询为零，重置完成回执拒写时检查任务为零。运行 `go test -count=1 -v ./internal/provider ./internal/runtime -run 'TestInfraReset|TestMountResult|TestFreshMount|TestResetPermit'`，7 项通过。未向真实机器发送操作，尚缺实际环境的机器绑定、冻结基线和释放验收。

### PG-08.4 重置后缺少可比对的基线，无法确认何时能解除隔离

**背景与定位**　执行 `rg -n 'ResetView|ResetPlan|ErrResetPending|CompleteTrafficRun' internal/planner internal/runtime internal/persistence`。计划已有基线引用，缺少可与挂载回执比对的冻结值。普通终态事务会拦住重置计划，按原任务查回两条成功回执后也没有独立证明机器就绪并释放槽位的路径。直接取消拦截会把任务成功误判为原机器和服务都已恢复。

**修复**　部署登记提供私有根卷 UUID 和挂载分类，Planner 计入计划摘要。Runtime 在原检查时限内取得独立就绪证明，复读已保护的汇总。终态事务重新检查原步骤绑定、两次回执、基线与使用记录，将就绪事件、两个操作回收、证据解除、初评、终态和槽位释放一并提交。恢复时校验解除记录指向的事件序号和证明摘要。旧计划缺少依据、核对超时或已转人工核对时继续隔离。

**复验**　在隔离 PostgreSQL、真实 k6 和回环 Infra 替身上执行 `go test -race -count=1 -v ./cmd/platform -run '^TestK6ResetRelease$|^TestResetPreview$'`。首次整包检查中，`changed_receipt` 报 `mount attempts=1 results=0 requests=1 reads=1`，原因是测试修改根卷后仍按原值统计。改为核对实际改动值并要求返回 `ErrReceiptConflict`，重跑预检和 11 个释放场景通过。拒写最后一条终态事件时，无就绪事件、无初评，汇总使用仍受保护。接管时重新取得证明，未重发原任务。运行 `go test -count=1 ./internal/planner ./internal/persistence -run '^TestResetPlanValidation$|^TestResetReadinessIdentityAndExpiry$'` 通过。最终用 `uv run --no-project python scripts/check/project.py go` 和 Linux 下的 `go test -race -count=1 ./cmd/platform` 复验通过，后者使用预编译的测试二进制执行。单独运行时跳过仅供接管子进程使用的 `TestTakeoverChild`。破坏解除记录中的证明摘要或删除就绪事件后，恢复扫描均能发现异常。未在真实机器执行重置，正式入口仍拒绝此类计划。

### PG-08.4 缺失重置操作时终态可能跳过释放校验

用 `rg -n 'terminalProofSQL|releasedRunSQL' internal/persistence` 核对正式恢复和初评路径。原条件只检查表中已有的重置操作。冻结计划要求重置但该操作缺失时，已有终态和释放时间可能通过校验。共享释放条件现在要求这类计划至少保有原重置操作，并继续核对其挂载回执、就绪事件和证据解除记录。

在隔离 PostgreSQL 中将已完成 Run 的重置操作改为无法识别的类型，确认恢复扫描将其列为终态证据不全。通过 Linux 竞态测试的正常释放、中断接管子例及计划预检，也通过 `uv run --no-project python scripts/check/project.py go`。

### PG-08.5 回放输入校验遗漏能力版本和产物身份

核对 checkReplaySample 与 HasReplaySample 时发现，前置录制只比较能力 ID，录制产物的归属查询只比较存储键。若存储键被多条登记共用，归属可能取到另一份登记。现按完整能力引用及文件 ID 和版本校验。Go 工程检查及 go test -count=1 ./internal/bootstrap ./internal/persistence 通过，回归用例验证录制 v2 被拒绝、v1 可用。

复核迁移 003 后确认当前表对 body_key 有唯一约束，共用存储键不是当前数据库允许的状态。按文件 ID 和版本查归属是为了直接对应指定产物。已在隔离 PostgreSQL 18 上执行 go test -count=1 -v ./cmd/platform -run '^TestReplaySampleAdmission$'，验证原项目成功、跨项目和不存在的版本拒绝。

### PG-08.5 回放报告未标识目标侧业务证据缺口

用 rg 核对 evaluation/worker.go 的 TrafficRule。既有规则可判定 HTTP 响应状态匹配，但把业务维度标为不适用，遗漏商城目标写入尚未核实的状态。沿用现有业务维度标记未验证，保留 HTTP 判定及原执行状态。运行 go test -count=1 ./internal/evaluation ./internal/runtime ./internal/persistence 通过。新增用例确认 HTTP 匹配时业务仍为未验证。

### PG-08.5 多步回放可因部分匹配误判完整效果

以 rg 核对 trafficEvaluationInputs 和 TrafficRule。旧聚合仅累加已返回的计数，计划中的回放步骤未留下结果时，其他步骤的匹配记录仍可能满足 HTTP 通过条件。现在从冻结计划统计未取得可核对结果的回放步骤，映射为 missing_steps。运行 go test -count=1 ./internal/evaluation ./internal/persistence ./internal/runtime，回归检查确认有 HTTP 匹配且缺少一步时，效果为未验证。

### PG-08.5 复制 Python 解释器后标准库定位失效

在隔离 Linux 目录复现 Executor 的工具复制行为。用 env -i 启动复制后的 Python 并仅指定 PYTHONPATH 时，启动报 ModuleNotFoundError: No module named encodings。解释器位置移出原安装后，编译时前缀无法定位标准库。Provider 进程策略同时接受部署侧的 PythonHome 与 PackageDirectory，以 PYTHONHOME 和 PYTHONPATH 传给新进程。使用真实 DuckDB 1.4.4 重跑，生成的 comparison.json 核对出一个缺失键与一个重复键。Provider 测试同时验证左右输入分别绑定原操作和版本，脚本摘要不符时拒绝。

### PG-08.5 对账结果缺少计数字段时会被解释为零

检查 ComparisonCollector 的结果解码时发现，普通 JSON 数值字段在缺失或为 null 时可能被处理成零，无法区分完整的零差异和部分结果。采集器改为要求完整计数并按明细复算，同时核对冻结键映射和原操作身份。执行 go test -count=1 -v ./internal/provider -run ^TestComparison，缺字段、空计数、计数矛盾、错操作、换映射、非法键、截断输出均被拒绝，合法样本以原 Attempt 的 result 槽发布。测试使用受控输出和发布替身，未通过正式 Run 执行。

### PG-08.5 非法对账键类型被归为 Provider 错误

隔离 PostgreSQL 执行 go test -count=1 -v ./cmd/platform -run ^TestComparisonPreviewPinsProjectArtifactVersions 时，非法键类型返回 field=provider。确切 Provider 的检查包装只会为 scenario.FieldError 保留字段位置。将映射与工作区错误改用该合同后，非法键类型返回 parameters.mapping，左右产物错误仍定位到各自槽位。重跑对账预检和回放准入均通过。

### PG-08.5 DuckDB 正常退出但 Executor 未找到结果文件

在隔离 Linux 委派 cgroup 和 PostgreSQL 运行 TestLinuxComparisonRun 时，初评报 comparison_output_invalid。Executor 从 outputs 目录读取声明的结果，策略原先让 Python 写在工作目录根部。改为明确写入 outputs/comparison.json，正式 API 复验能采集并登记差异文件，报告识别一个缺失键和一个重复键，原提交键复用同一个 Run，两份输入使用均释放。

### PG-08.5 对账输入只能通过测试夹具登记

检查 transport/samples.go 的 RegisterSamples 和 TestLinuxComparisonRun，发现正式服务缺少 comparison-jsonl@v1 的上传和查询入口，隔离验收直接调用 Publisher。复用已有版本化样本路由，增加 comparison-datasets、原字节校验和较小的上传上限。执行 go test -count=1 -v ./internal/transport -run ^TestComparisonDataset，8 项格式与边界校验通过。Linux 正式 API 测试验证相同上传键复用版本、不同内容冲突、跨项目追加失败、重复属性拒绝，以及实际上传后执行对账和出报告。

### PG-08.5 发布版 Console 的代理未放行 JSONL 数据集

用 rg -n comparison-datasets 对照 Vite 配置和 Go 二进制内置的 console-local.nginx.conf。开发代理有 JSONL 路由，Nginx 的原始 URI 匹配与二进制上传段仍只有 samples。补齐 JSONL 的精确 GET 和 POST 路由，同源与内容类型检查，限制 16 MiB 并流式转发。nginx -t 通过。真实 Chromium 测试先核对 403、415、413，再走上传、选择版本、冻结、执行和初评。首次浏览器测试定位到两个同名导航链接，将定位收紧后通过。

### PG-08.5 上游发布部分样本时缺少显式放行合同

用 rg 核对 decideDependencies、ValidateRelationships 和 CompleteTrafficStep。旧逻辑只看上游成功或失败，无法同时表达原批未达标与已发布子集可用。增加命名输出范围条件，按原 Attempt 的已入账产物、业务键、条数及 after_terminal 放行，保留 after_success 语义。隔离 PostgreSQL、委派 cgroup 和真实 DuckDB 运行 TestLinuxGeneratorPartialScope，五组启动数量符合预期并验证了原终态到下游启动序号以及报告覆盖面。商城写入和实地只读查询未在该用例中执行。

### PG-08.5 产物已发布但步骤写入失败后查不到报告

Linux 隔离库运行 `TestLinuxGeneratorPartialScope/restart_generate`，触发器拒绝步骤终态后出现 `report_pending`，下一单返回 `503 run_recovery_in_progress`。写失败把任务标为待复核，原启动逻辑跳过该状态，且工作目录回收后无法还原自报条数。将生成清单与文件索引同事务保存，按原正常退出回执、文件及冻结意图重验。复跑造数与对比两个断点，原执行和对应证据各一条，均能查到报告。

### PG-08.5 同版本 Python 包内容变更未被识别

核对 ComparisonStrategy 和 GeneratorStrategy 时发现原绑定只固定解释器与脚本。把标准库及包目录摘要纳入冻结计划并在启动前复算。`go test ./integrations/... ./internal/provider` 覆盖同大小文件替换与旧绑定拒绝，隔离 Linux 运行实际 DuckDB 通过。执行期间仍须由部署保证只读。

### PG-08.5 发布前中断及执行记录滞留

原恢复路径依赖已登记产物，完成执行后也可能保留内存条目或原目录。隔离 Linux 库运行 `TestLinuxGeneratorPartialScope`，在造数和对比的产物登记与终态提交处分别强制失败。改为先查原正常退出回执，未登记时核验原工作目录补采，提交后按归属回收。四个断点复跑均无重复执行、重复证据或遗留工作目录。`TestRetireCompletedAttempts` 验证一万条模拟执行回收及读者保护。

### Python 依赖故障影响服务及重复读取

初始化把可选工具缺失作为服务错误，且每次执行重复读取整棵依赖树。改为仅关闭相关新启动，保留控制和历史查询，Linux 按文件身份复用未变化的内容摘要。`go test ./integrations/...` 与 Linux `TestLinuxComparisonRun` 通过，覆盖错误目录类型、等长替换及缺包重启。

### PG-09 异步受理和现场完成容易混淆

预检与部署各有独立 ID，预检成功可能没有可执行计划，部署响应丢失仍可能已执行。通过独立操作键、发送前复核及原句柄只读查询隔离这些状态。`go test ./internal/provider -run 'TestInfraMiddleware|TestMiddlewareAssessment'` 回环测试通过，覆盖建连后撤销、过期、断连、错绑和未知结果。尚未用真实 Infra 验收。

### PG-08 压测数据集在控制台无法访问

核对 `internal/transport/samples.go`、`config/console-local.nginx.conf` 与 Console 发现服务已支持 load-datasets，但代理未登记该路由，场景也无法选择压测样本。新增精确读写路径、原始文本大小与请求头限制，和录制、对账样本分开。同步造数和对比声明的主分类。运行 `uv run --no-project python scripts/check/project.py go` 和隔离 `comparison-real-console.spec.mjs` 通过，验证文本上传、追加版本和对账列表隔离。

### T09 重评提交结果未知时误清请求键

`POST /api/v3/runs/{id}/reevaluate` 的提交失败后回查路径可能同时返回写入未知和查询错误。运行 `go test -count=1 -v ./internal/transport -run TestReassessmentCommitUncertainty`，修复前两例分别返回 404 和 409，Console 会清除原键。修复后 `internal/transport/run_reports.go` 优先识别写入未知，保留 503 和原键查回语义。四个分支通过，单独的不存在与冲突仍返回 404 和 409。路由测试注入组合错误，未实际中断数据库提交。

### T09 部分录制证据不可用仍判汇总通过

`internal/persistence/recording_completion.go` 累加全部录制条数，`internal/evaluation/worker.go` 过去按任一文件可读判断整体通过。运行 `go test -count=1 -v ./internal/evaluation -run TestRecordingRequiresCompleteEvidence`，修复前过期、缺失、损坏三例均被判通过。统一按全部证据核验后，三例均保留执行成功，效果及证据为未验证，全可读的对照例通过。原报告不回写。

当前工作树运行 `uv run --no-project python scripts/check/project.py go` 和 `uv run --no-project python scripts/check/doc_anchors.py` 通过。隔离 Console 真实代理用例通过，覆盖正常重评与报告版本查回。未执行真实商城带压、Infra 部署和模型对照验收。

## 报告版本、证据范围和翻页游标因查询参数解析不完整而改变

- 背景　回看历史报告、关联证据和复盘时需要保持指定版本，日志续读需要保持同一事件流。
- 命令　`go test ./internal/transport -run 'TestVersionQueryScope|TestDeleteReviewRejectsPartialVersionBeforeWrite'`。
- 输出　修复前分两批复现 11 和 5 个无效请求仍进入存储，空版本传入默认查询，重复版本取第一个，错误编码可能丢失报告限制。修复后上述请求均返回 400，复盘删除也在写入前拒绝损坏的版本参数。
- 原因　Go 的 URL.Query 会忽略解码失败的参数，Values.Get 只返回首值。存储层用空版本表示首版，用空报告引用表示整批查询。
- 解决方案　入口先检查完整解析结果、允许的参数和唯一性，再区分省略与显式指定。项目 Go 检查和隔离 Console 真实比较流程通过。

## 补证提交后漏掉唤醒导致后台停等

- 背景　核对请求已经提交，启动扫描未看到新记录，提交方未发出唤醒。
- 命令　隔离 PostgreSQL 18 下执行 `go test ./cmd/platform -run '^TestReplaySampleAdmission$' -count=1`（本次在 Windows 交叉编译 Linux 测试二进制后于 WSL 执行）。
- 输出　首次扫描模拟漏读后，原实现等待 6 秒仍为 `unexpected releases: []`。修复后 3.29 秒通过，原截止时间不变，释放回调一次。
- 原因　成功读取空集合后工作协程仅等待通知或进程退出。
- 解决方案　保留即时通知，空闲 3 秒复查未完成核对，从 PostgreSQL 原记录接手，沿用受理预算。

## 写操作在重复请求头下错误选取幂等键

- 背景　同一请求可能携带多个键，代理也可能合并为逗号分隔值。
- 命令　`go test ./internal/transport -run TestAmbiguousWriteKey`。
- 输出　修复前四个入口共 12 个异常样例均调用服务并得到 202。修复后均为 400 且服务调用为零。单键正常。
- 原因　Header.Get 仅读取首值，合并值则被当作新键。
- 解决方案　新建、取消、补证和重评统一校验键的唯一性、长度及编码。

## 取消结果未知被查回冲突覆盖

- 背景　取消尚未确认持久化，复查错误同时携带冲突信息。
- 命令　`go test ./internal/transport -run TestCancelUnconfirmedPrecedesConflict`。
- 输出　两种复合错误曾返回 409，修复后返回 503 和原 Run 标识，单独冲突仍为 409。
- 原因　取消路由先匹配幂等冲突。
- 解决方案　优先处理停止未确认和执行写入未知，保留待核对状态。

## 预览与提交可能混淆普通新建和原样重发

- 背景　刷新原计划时附带空覆盖，或提交时显式传空 `retry_of`，可能意外进入其他分支。
- 命令　`go test ./internal/transport -run 'TestPlanSourceBoundary|TestSubmissionExplicitRetry'`。
- 输出　修复前 9 个异常预览进入服务并返回 201，5 个异常提交进入服务并返回 202。修复后均在入口返回 400，服务调用为零。
- 原因　结构体解析将空值视作未提供，允许大小写别名和后值覆盖，丢失来源字段是否出现的信息。
- 解决方案　逐项解析顶层字段，核对确切名称、唯一性、非空值及来源互斥，普通提交省略重发来源。

## 计划保存无法确认时误报来源不存在

- 背景　计划提交结果未知后按计划 ID 查回，底层未查到行。
- 命令　`go test ./internal/transport -run TestPlanSourceBoundary`。
- 输出　普通预览和重发刷新均曾返回 404，修复后均返回 503 且无 Location。确实缺失来源时仍返回 404。
- 原因　存储异常同时包装计划不可用和查无记录，路由按底层错误判断。
- 解决方案　优先识别计划持久化无法确认，保留原有来源缺失和世代变更分支。

## 重发来源与计划不匹配时缺少字段定位

- 背景　正式提交时找不到来源 Run 会被标为计划不存在，来源或执行条件冲突只返回通用错误。
- 命令　`go test ./internal/transport -run TestRetrySubmissionDiagnostics`，隔离 PostgreSQL 18 运行 `TestReplaySampleAdmission`。
- 输出　修复后能区分两类 404。错误原计划引用返回 422 与 `source_plan_id`，场景、版本或执行摘要不同各自返回对应字段。隔离库流程通过。
- 原因　来源查询和计划查询共用底层查无记录错误，比较时丢失差异位置。
- 解决方案　来源查询与事务复核使用相同错误分类，按原计划、场景及执行条件返回字段名，不回显冻结值。

## 复盘引用在保存后重新排序

- 背景　同一 Run 先关联 v2 后关联 v1，按固定复盘版本查回和导出，软删除后重复验证。
- 命令　Windows 下用 `GOOS=linux CGO_ENABLED=0 go test -c ./cmd/platform` 的等效 PowerShell 命令交叉编译，在 WSL 隔离 PostgreSQL 18 中运行 `./test -test.run '^TestConsoleHistory$' -test.v`。
- 输出　修复前回执为 v2、v1，查回和导出为 v1、v2。修复后保存、回看与导出顺序一致，软删除后仍可查看。重复引用清单或全部关联丢失返回 503，不存在的版本返回 404。
- 原因　原关系表不存位置，读取固定按标识排序，内连接还可能隐去缺失关联。
- 解决方案　在每版已有来源元数据保存顺序，与报告关系逐项核验。未保存顺序的旧版沿用原排序，不猜测提交顺序。

## 历史筛选条件解析失败后范围扩大

- 背景　复盘按 Run 筛选，演练历史按关键词和偏移量翻页。
- 命令　同一隔离库运行 `./test -test.run '^TestConsoleHistory$/history_filters' -test.v` 所覆盖的子测试。
- 输出　修复前 8 种无效查询有 7 种返回 200，一种返回 503。修复后全部返回 400，空关键词和有效 Run 筛选正常。项目 Go 检查和 Console 真实比较流程通过。
- 原因　URL.Query 丢弃解码错误，Get 默认只取首值，导致筛选缺失或偏移量变化。
- 解决方案　完整解析后校验允许的字段、唯一性和编码，复盘专用的 Run 标识不得为空。

## 上传原键查回时正文丢失或损坏被误报为导入服务不可用

- 背景　独立上传已经登记，磁盘正文在原键重试前被删除或等长改写，索引仍显示可用。
- 命令　Windows 交叉编译 Linux 版 `go test -c ./cmd/platform`，在 WSL 隔离 PostgreSQL 18 运行 `./test -test.run '^TestUploadRetryAvailability$' -test.v`，另运行 `go test -count=1 ./internal/artifact ./internal/transport`。
- 输出　修复前 missing、corrupt 两项均返回 503 `sample_import_unavailable`。修复后这两项以及保留期届满和确认删除四项通过，重复查回保持单一版本，同键异内容仍返回 409。
- 原因　快速查回在发布与清理锁外读取原索引，校验错误直接上抛，已确认的正文异常未更新到可用状态。
- 解决方案　查回与清理串行。只对直接上传在确认异常后更新对应版本状态，更新成功再返回原引用。未知存储错误和状态更新未确认保留错误。运行产物仍需原始正文通过核验。

## CLI 计划文件存在重复身份字段时仍可提交

- 背景　预览回执或本地文件中同时出现多个计划 ID、世代或摘要，直接解码可能覆盖先前值。
- 命令　`go test ./cmd/cli -run TestAmbiguousPlanNeverSent`。
- 输出　修复前请求抵达测试服务，修复后 5 种歧义输入均在发送前被拒绝。
- 原因　结构体反序列化接受大小写别名和重复键。
- 解决方案　预览、计划读取与提交共用精确身份解析，额外的计划说明字段仍可保留。

## CLI 重发回执和查询结果未完整核对来源

- 背景　原样重发返回旧批次，或查询命中错误报告版本、能力版本、场景对比侧、证据或评测批次。
- 命令　`go test ./cmd/cli -run 'TestAmbiguousWritesNeverReplayOrPublishPartialReceipts|TestRejectCrossedReadResponses'`。
- 输出　修复前错误回执进入标准输出。修复后读请求拒绝错配，重发收到旧 Run 时提示结果待确认且只发送一次。
- 原因　部分命令只校验 JSON 和 HTTP 状态，默认报告也未限定首版。
- 解决方案　逐项核对原请求身份。隔离联调对照了 Console 批次的 v1、v2 报告及证据，另验证同键提交查回。

## CLI 事件续读未核对返回游标

- 背景　流版本正确但事件页乱序或游标与末条不符时，下一页可能漏读或重复。
- 命令　`go test ./cmd/cli -run TestEventPageCursor`。
- 输出　修复前错误页通过，修复后 10 个正反用例通过。真实服务按每页 3 条读取 9 条事件，末页游标与快照一致。
- 原因　原先只核对流版本和事件数组存在性。
- 解决方案　检查严格递增、页大小、空页和下一游标，错误响应不写入标准输出。

## 能力筛选异常时扩大结果且目录未说明停用原因

- 背景　能力目录、历史步骤和预览对同一版本的可用性提示不一致。
- 命令　`go test ./cmd/platform -run '^TestCatalog'`，Console 运行 `corepack yarn test:browser browser-tests/experiment/routes.spec.mjs`。
- 输出　修复前 `q=%zz` 丢掉筛选条件后返回 200，重复分类只取第一项。修复后异常查询返回 400，列表与单版本测试通过。
- 原因　宽松查询解析吞掉解码错误，目录只读布尔值，遗漏 Provider 声明及脚本不可用原因。
- 解决方案　校验参数并保留多标签交集，目录共用同一版本视图，Console 按实际绑定展示停用原因，Planner 继续检查具体目标。

## 再次复制配置误带上游 Run 身份

- 背景　从 Run 创建副本后，再复制该场景版本时只应记录直接来源。
- 命令　`go test ./internal/scenario -run TestDefinitionCopyProject`，隔离 PostgreSQL 执行 `TestConsoleHistory`。
- 输出　修复前同项目和跨项目复制都保留了上游 Run ID。修复后两种复制均通过，数据库回读和双版本对比通过，旧基线再次修订返回 409。
- 原因　Go 复制方法深拷贝完整定义后只更新了场景引用，遗留上游 Run ID。
- 解决方案　配置复制清除间接 Run 来源。显式从 Run 复制继续校验归属，同一场景追加修订继续沿用原来源。

## 场景保存与计划预览接受有歧义的 JSON

- 背景　同一请求中重复指定基线、目标或参数会改变实际生效的配置。
- 命令　`go test ./internal/transport -run 'TestScenarioWireLineage|TestPlanSourceBoundary|TestVersionQueryScope'`。
- 输出　修复前重复覆盖进入预览并返回 201，重复基线读取了最后一个版本。修复后非法请求返回 400，未调用存储或预览服务。
- 原因　普通结构体和映射解码会接受重复键，显式空来源也可能退化成普通新建。
- 解决方案　解码前核对各层键的唯一性、编码和来源字段，按精确版本读取。正例覆盖区分大小写的变量、零、false、合法空值和大整数。

## 冻结计划与收单对总时限的范围判断不一致

- 背景　冻结成功后收单才发现总时限无法转换成 Go 时长，步骤时限也可能在计算截止时间时溢出。
- 命令　`go test ./internal/planner ./internal/transport -run 'TestStepDurationBoundary|TestPreviewServiceFreezes|TestPlanSourceBoundary|TestScenarioWireLineage'`。
- 输出　修复前 9223372036855 毫秒可冻结。修复后上界 9223372036854 可用，超出 1 毫秒的请求在入库或冻结前被拒绝。
- 原因　收单校验了毫秒转换上界，保存和预览只检查正数。Console 还遗漏了预览回执与用户所选时限及来源的核对。
- 解决方案　共用毫秒范围检查。Console 按本次覆盖、场景配置和服务默认的优先级核对时限和来源，回执不一致时阻止发起。

## 缺失模型预算上限被当成显式零值

- 背景　漏填模型上限可能意外暂停模型任务，空的步骤覆盖也可能被静默忽略。
- 命令　`go test ./internal/transport -run 'TestPlanSourceBoundary|TestScenarioWireLineage'`。
- 输出　修复前空模型预算对象和空上限可通过预览。修复后返回 400，合法的零次调用仍能保存和冻结。
- 原因　Go 数值字段的零值不能区分未提供与明确填写 0。
- 解决方案　解码前核对预算对象的 limit 和可选 pairs，并要求每个步骤的参数覆盖为对象。Console 保存和预览入口共享校验，留空时省略预算。

## 冻结后停用工具或收紧参数约束，旧计划仍通过启动复核

- 背景　普通预览检查能力声明，旧计划受理和重发刷新还需要按原版本核对当前约束。
- 命令　`go test ./internal/bootstrap ./internal/transport -run TestFrozen`。
- 输出　修复前工具停用、录制上限降至 20 秒、单位改为毫秒三个反例均返回成功。修复后拒绝三个反例，单独改变默认值仍可通过。两个 HTTP 入口均保留 422 的步骤和字段诊断。
- 原因　复核重建了工具执行参数并比对绑定，但缺少对 Provider 停用状态和原能力参数声明的检查，错误映射还丢失了字段。
- 解决方案　按原版本复查能力、工具和冻结参数，不引入新默认值。新启动与历史控制分开校验，保留查回和收尾路径。

## 非法取消请求关闭普通启动许可

- 背景　取消请求持久化前要先阻止新的启动，输入错误必须更早识别。
- 命令　`go test ./internal/runtime ./internal/transport -run 'TestInvalidCancellation|TestCancelInput'`。
- 输出　修复前非法理由可进入存储路径，修复后拒绝请求且原许可仍可领取。
- 原因　仅校验理由长度和空白，未拦截空字符及无效 UTF-8，结构体解码还会覆盖同名字段。
- 解决方案　入口精确校验字段和事件流版本，Runtime 在改变运行状态前再次校验文本。

## Harness 退出与记录证据重复字段覆盖

- 背景　任务进入终态时，退出证据影响隔离释放，业务记录影响断言。
- 命令　`go test ./internal/provider -run 'TestHarnessExitEvidence|TestRecordEvidence'`。隔离 PostgreSQL 环境另跑 `TestHarnessTimeoutRetainsIsolation/duplicate_exit`。
- 输出　修复前后一个 true 覆盖前一个 false。修复后重启仍保留隔离，明确确认后才出报告，全程一次提交、一次取消。
- 原因　直接解码为 map 会覆盖同名键，大小写变体还可能被当成旧协议缺省字段。
- 解决方案　逐层核对字段名，退出证据有歧义时继续查原任务，业务记录歧义单独标记格式错误。

## 同一请求里的重复字段改变复盘引用和重评判据

- 背景　报告版本和重评规则必须能唯一确定。
- 命令　`go test ./internal/transport -run TestAmbiguousReassessment`，隔离 PostgreSQL 下运行 `TestConsoleHistory/ambiguous_review`。
- 输出　修复前重复规则进入受理流程，重复引用返回 201，含空字符的事实说明返回 503。修复后这些请求返回 400。
- 原因　直接解码为结构体会按出现顺序覆盖同名值，也会匹配字段的大小写别名。
- 解决方案　在结构体解码之前逐层检查字段名、重复键和文本，保留 Go 客户端未提供必需清单时的兼容行为。

## JSON null 被当成已发布的完整报告

- 背景　报告查询和复盘导出必须读取原版结构化结果。
- 命令　在隔离 PostgreSQL 下运行 `TestConsoleHistory/report_order/invalid_report_body`。
- 输出　修复前正文为 JSON null 时报告查询、复盘读取和导出均返回 200。修复后返回 503，多报告保存失败后复盘总数不变。
- 原因　jsonb 列的非空约束允许 JSON null，Go 解码到结构体时仍可得到零值。
- 解决方案　报告读取、复盘关联和导出前均检查正文的顶层类型，发现非对象时停止并回滚未完成的修订。

## 补证请求中的操作与回执序号有歧义

- 背景　补证只允许指向同一 Run 的一条明确回执。
- 命令　`go test ./internal/transport -run TestReviewBeforeAdmission`。
- 输出　修复前 6 个非法请求都到达受理服务，修复后均返回 400，服务调用次数为零。
- 原因　默认结构体解码允许同名键覆盖和大小写别名，未完整校验路径与说明。
- 解决方案　复用固定字段解码器，按原文校验操作标识和说明。

## 新键补证未核实原回执摘要与观测时间

- 背景　新核对依据必须能回溯到同一条已入账观测。
- 命令　隔离 PostgreSQL 执行 `go test ./cmd/platform -run TestReplaySampleAdmission`。
- 输出　分别修改摘要、正文和事件时间时，修复前均返回 202，修复后均返回 422。
- 原因　原查询只检查摘要存在和时间范围。
- 解决方案　核验原回执结构，重算摘要并核对微秒级观测时间。原键同内容仍优先查回已受理记录。

## 核对结果可偏离原操作或截止时间

- 背景　重启接手必须沿用原操作、预算和核对 ID。
- 命令　隔离 PostgreSQL 执行 `go test ./cmd/platform -run 'TestReplaySampleAdmission|TestHarnessManualReviewAfterRestart'`。
- 输出　修复前可写入不同操作的结论，受理事件失联时重试误报 Run 不存在。修复后拒绝错配结果，原键和原 ID 查回失联事件均返回 503。
- 原因　结束写入只检查待核对状态，查询未区分无受理记录和已受理但事件缺失。
- 解决方案　查回时核对请求与事件归属，结束前校验操作、截止时间和结果。相同结论可重复确认，冲突结论拒绝写入。

## CLI 将不完整或错误的证据保存为成功下载

- 背景　证据下载须与指定 Run、证据和报告版本对应。
- 命令　`go test ./cmd/cli -run TestEvidenceTransfer`。
- 输出　修复前 206、截断、超长、同长度不同内容及其他 Run 的元数据均未阻止保存。修复后拒绝以上响应，分块传输仍校验实际大小，已有文件保持原样。
- 原因　仅检查响应类型和复制错误，没有对照原索引。
- 解决方案　按相同查询参数读元数据和正文，校验状态、大小和 SHA-256，保留 409 与 410 诊断。

## 追加上传未核对返回文件身份

- 背景　向原文件追加版本时，用户提供了文件 ID。
- 命令　`go test ./cmd/cli -run TestUploadChecksRequestedFile`。
- 输出　修复前返回另一文件 ID 时仍成功，修复后提示结果未确认且不输出错误回执。
- 原因　只检查 ID 和版本是否非空。
- 解决方案　比对指定文件 ID，检查版本为规范正整数。

## 上传请求包含冲突的文件头

- 背景　三类上传共用二进制入口校验。
- 命令　`go test ./internal/transport -run TestUploadRejectsAmbiguousHeaders`。
- 输出　修复前重复头进入存储可用性检查并返回 503。修复后文件名重复返回 400，类型或编码不合规返回 415。
- 原因　读取首个头值会忽略后续值。
- 解决方案　导入前检查头数量，拒绝重复文件名、重复内容类型以及携带内容编码的请求。

## CLI 跨项目复制继承原重置批准

- 背景　重置批准只适用于已登记的项目和机器。
- 命令　`go test ./cmd/cli -run TestCopy`。
- 输出　修复前跨项目副本保留原批准，重复来源字段也可进入复制。修复后同项目保留重置配置，跨项目清除，错误回执不输出。
- 原因　CLI 直接改写原始配置，未应用场景复制的重置规则，且普通 map 解码会覆盖重复键。
- 解决方案　核对原始对象与引用，按目标项目清除重置配置，校验新场景 ID、版本、项目与来源。

## 嵌套场景字段可通过大小写别名覆盖

- 背景　步骤、输入文件引用和模型配对都直接影响后续冻结结果。
- 命令　`go test ./internal/transport -run 'TestScenarioWireLineage|TestPlanSourceBoundary'`。
- 输出　修复前混用 id 和 ID、version 和 Version 或配对 a 和 A 均进入保存或预览。修复后返回 400，自定义参数大小写、零值和大整数仍能保留。
- 原因　原校验只约束顶层和少数特定字段，Go 结构体解码默认接受大小写别名。
- 解决方案　区分固定合同字段、输入槽名和自由配置，逐层校验，拒绝 null 目标覆盖。

## 事件页跳号导致续读遗漏

- 背景　同一事件流分页必须覆盖游标以后的连续事件。
- 命令　`go test ./cmd/cli ./internal/transport -run 'TestEventPageCursor|TestContinuousEventPage'`。
- 输出　修复前游标 4 后收到 5、7 仍能推进至 7，事件 6 无法从下一页补回。
- 原因　只核对递增关系和页尾游标，没有核对首条与相邻序号。
- 解决方案　服务端对照流末序号检查连续性与翻页标记，异常返回 503。CLI 独立拒绝跳号响应，保留原游标。

## 复盘导出无法区分清理与恢复点排除

- 背景　导出需要保留历史报告结论，并说明引用正文当前是否可用。
- 命令　`go test ./internal/transport -run TestReviewDownloadChecksCurrentFileAndKeepsPublishedResult`。
- 输出　原先等待清理和恢复点排除均显示暂不可核验，超过保留期和确认删除均显示已到期。
- 原因　导出端没有区分文件索引中的清理、恢复和删除确认状态。
- 解决方案　按精确文件版本分别显示已知状态，测试同时断言原判定和引用仍保留。

## 复盘和重评入口漏检路径标识

- 背景　路径标识和查询条件决定读取或修改的对象。
- 命令　`go test ./internal/transport -run 'TestVersionQueryScope|TestDeleteReviewRejectsPartialVersionBeforeWrite|TestReassessmentRunSelector'`。
- 输出　无效复盘编号可进入存储查询，评测列表会忽略多余的版本参数。
- 原因　只核验了版本查询或重评正文，遗漏路径和不支持的筛选条件。
- 解决方案　复用 validSelector 检查路径，重评与列表拒绝额外查询参数。

## 场景写入忽略 URL 中的来源和基线

- 背景　调用方将复制来源放入 URL，或同时提供相互矛盾的修订基线。
- 命令　`go test ./internal/transport -run TestScenarioWireLineage`。
- 输出　修复前新建返回 201 并丢失来源，修订仍按正文访问存储。
- 原因　场景写入只解码正文，没有检查额外查询条件。
- 解决方案　可写入口先检查查询串，再读取正文。复验返回 400，无存储调用。

## 场景历史跨筛选续读跳过结果

- 背景　切换项目或名称后带入旧边界。
- 命令　在隔离 PostgreSQL 运行 `go test ./cmd/platform -run TestConsoleHistory/scenario_cursor_scope`。
- 输出　修复前使用其他项目的版本作边界时返回 200 和空列表。
- 原因　查询边界时间时未应用列表筛选。
- 解决方案　两次查询共用项目和名称条件。复验不匹配时返回 409，合法分页覆盖相同时间戳及名称中的百分号。

## CLI 接受不匹配的场景保存回执

- 背景　请求可能已经入库，客户端需要核对实际保存的场景和版本。
- 命令　`go test ./cmd/cli -run 'TestScenarioWriteReceipts|TestAmbiguousWritesNeverReplayOrPublishPartialReceipts'`。
- 输出　修复前错误首版、不同项目、缺失来源 Run、错误修订基线均返回成功。
- 原因　新建和修订未保留请求中的项目、来源与基线供响应核对。
- 解决方案　按写入类型核对回执。复验异常只请求一次，退出非零且不输出回执，正常新建和继承来源的修订通过。

## 提交不明时补写回执覆盖了工具原始错误

- 背景　执行超时和回执提交不明可能发生在同一次调用中。
- 命令　`go test ./internal/runtime -run 'TestReceiptRecoverySeparatesToolFailureFromCommit|TestCaptureOverlapScheduler'`。
- 输出　复验已提交、确认缺失、冲突、查回不可用四种情况均只启动一次，只有确认缺失补写。录制与并行步骤测试通过。
- 原因　存储重试丢弃了工具错误，重置路径又保留了已经消除的写入错误。强制并行的预留检查早于回执查回。
- 解决方案　保留本次工具错误和原会话。提交不明先查原事实，冲突或查回失败时暂停。查回后再次核对并行预留。

## 进程重启后的回收绕过原工具绑定

- 背景　恢复进程没有原启动会话，仍要核对原执行绑定后才能释放资源。
- 命令　`go test ./internal/dispatch ./internal/runtime -run 'TestRecoverOnlyThroughRetainedBinding|TestRecoveryRequiresNativeRelease|TestManualReview'`。隔离 Linux 环境复验 `TestLinuxGeneratorPartialScope`。
- 输出　失配和未确认回收的请求均未进入释放逻辑。造数与对比在发布前后四处中断的恢复用例通过。
- 原因　正式装配把本地执行器的释放和清理函数直接交给了恢复模块。
- 解决方案　恢复模块经 Dispatcher 按原 Provider、Executor 和绑定摘要找到保留的控制实现，再由 Provider 转换进程身份。步骤提交后才清理已发布的工作目录。

## 调用摘要一致时没有复核调用正文

- 背景　登记事件的动作被改动，原摘要仍与请求一致时，不应继续转发或确认关联回执。
- 命令　使用隔离 PostgreSQL 运行 `go test ./cmd/platform -run TestHTTPLoadPreview`。
- 输出　错置已登记的动作后，转发前检查和回执确认均返回冲突。还原原动作后查回成功。
- 原因　转发前只对比了登记摘要，查回时也没有核对原调用和回执的先后关系。
- 解决方案　按 UTC 统一时间，校验完整调用及事件归属。查回时在同一数据库快照中验证原调用先于回执，核对两份正文、摘要和观测时间。重置与挂载检查在转发前也核对原登记。

## Harness 重评误收操作身份不匹配的迟到回执

- 背景　同一任务结束后可补齐原先缺失的输出，已受理的评测必须保持原快照。
- 命令　隔离 Linux 和 PostgreSQL 下运行 `go test ./cmd/platform -run TestHarnessTimeoutRetainsIsolation/late_success`。
- 输出　修复前将迟到查询回执的操作编号错置，仍读到了 invalid_format。复验错配输出未进入重评，修正后仅新键采纳，原键仍返回原评测。
- 原因　查询允许空尝试编号匹配其他尝试，且只提取了记录字段，未与原调用逐项核对。
- 解决方案　核对原尝试、任务、现场终态、登记调用和回执顺序。复用补证的时间和摘要校验，按受理时的序号限定范围。

## 评测和报告发布状态在不同读端判断不一致

- 背景　报告版本有对应的正式评测，复盘固定引用该版本。
- 命令　隔离 PostgreSQL 运行 `go test ./cmd/platform -run TestConsoleHistory/report_order`。
- 输出　把第二版评测改为失败后，报告、评测列表、复盘保存与读取、导出均拒绝不一致记录。首版仍可读取。
- 原因　部分读取路径只验证了正文或版本，未核对评测是否完成。
- 解决方案　统一核对发布状态、首版标识、Run 与评测关联和正文类型。同键查回与报告范围内的证据查询使用相同条件。

## 证据查询没有核对产物的生成步骤

- 背景　证据可从运行详情或固定报告版本访问，正文必须属于登记的产物来源。
- 命令　隔离 Linux、PostgreSQL、Python 和 DuckDB 环境运行 `go test ./cmd/platform -run TestLinuxComparisonRun/evidence_owner`。
- 输出　将输出引用改为上传的输入文件后，两种入口的元数据和正文请求都返回 404。原报告仍可读取。
- 原因　原查询只通过产物编号关联文件，缺少生成步骤、尝试和输出槽的校验。
- 解决方案　首版评测、重评和证据读取复用生成来源校验。单独保留没有生成尝试的 Run 级上传样本引用。

## 预览、提交和核对忽略额外来源，场景可保存无效版本引用

- 背景　原样重发需要保留原 Run 关联。查询参数与路径或请求正文表达不同身份时，不能静默采用其中一份。
- 命令　运行 `go test ./internal/transport -run 'TestExactPlanAndSubmissionSelectors|TestPlanSourceBoundary|TestScenarioWireLineage|TestReconciliationRejectsConflictingQuery'` 和 `uv run --no-project python scripts/check/project.py go`。
- 输出　修复前，测试中仅在 URL 指定 retry_of 仍返回 202 并调用一次提交服务，四个含无效引用或目标的场景均写入成功。修复后，来源冲突返回 400，非法场景引用返回 422，未触发提交或保存。
- 原因　部分路由直接取路径或请求正文，未检查额外查询参数。嵌套版本引用只检查非空，覆盖映射只检查值的类型。
- 解决方案　预览、提交和补证只接收约定的正文与路径。能力版本、计划、Run 快照和核对结果仅按路径读取。复用精确标识校验，并保留用户参数的原始大小写与内容。

## 远端超时收尾期间的用户停止覆盖原主因

- 背景　Harness 等待超时，原任务接受停止后仍显示运行中。此时用户再次请求停止。
- 命令　在隔离 Linux 和 PostgreSQL 18 下执行 `go test -count=1 ./cmd/platform -run '^TestHarness(EndDecisionBeforeCleanup|TimeoutRetainsIsolation)$'`。Windows 执行 `uv run --no-project python scripts/check/project.py go`。
- 输出　修复前清理中的快照主因为空，迟到的停止使最终主因变成 `run_cancelled`。修复后超时优先和用户取消优先两组用例通过。重启后原超时主因可查，清理未确认时报告返回 409。远端仅收到一次启动和一次停止。
- 原因　取消受理只检查退出和回收回执，未识别先前因等待失败已发起的停止。整轮主因到发布终态时才写入。
- 解决方案　在原 Run 锁内核对是否仍有可中断步骤。最后一个可中断步骤因等待失败发起停止时，同事务记录调用和整轮主因。显式取消先发生时与停止意图一起保存取消主因。保留原清理和释放条件。联调用 HTTP 替身模拟远端，不代表真实模型验收。

## 并发已满时后继步骤漏计就绪后的等待时间

- 背景　两个前驱都在运行，后继只依赖两者就绪。后继的 1 秒预算应从首次具备调度资格开始。
- 命令　在隔离 Linux、PostgreSQL 18 和 Harness HTTP 替身环境运行 `go test -count=1 ./cmd/platform -run '^TestReadyWhileWorkersBusy$'`，再执行 `uv run --no-project python scripts/check/project.py go`。
- 输出　修复前出现 `expired while queued=false starts=3 status=completed`。修复后只有两次启动，后继只写一次资格事件，无执行尝试，以 `deadline_exceeded` 跳过，整轮报告保留超时原因。
- 原因　调度循环收到就绪消息后只记录前驱标识。工作协程占满时，下一轮在判断调度资格前就退出了派发扫描。
- 解决方案　确认就绪后立即复用首次资格检查，按原预算记录截止，保留模型额度预留条件。工作协程空闲后按原截止判断能否下发。

## 历史报告的证据链接随产物索引变化

- 背景　运行产物的输出槽缺失，或文件版本与已发布报告不一致时，旧链接仍能读取正文，重评可能将错配文件作为有效证据。
- 命令　在隔离 Linux、PostgreSQL 18 和 DuckDB 环境执行 `go test -count=1 ./cmd/platform -run '^TestLinuxComparisonRun$'`，并执行 `uv run --no-project python scripts/check/project.py go`。
- 输出　修复前缺输出槽的元数据和错配版本的报告正文返回 200，重评快照标为 available。修复后不匹配的关联返回 404。还原原文件版本后，v1 与重新受理的 v3 均可下载，v2 保留 missing，正文仍返回 404。
- 原因　输出槽缺省时跳过了匹配。历史查询只查评测引用的证据 ID，重评直接采用当前产物版本。
- 解决方案　步骤输入依据、评测与证据读取核对完整生成来源。历史报告按指定版本的唯一文件引用读取，重评按原首版文件引用核对并固定缺项。

## 复盘接受了无法回读的报告，修订参数可能被忽略

- 背景　Console 按验收维度展示和比较报告，复盘按原版报告生成 Markdown。保存成功后必须可以回读同一版内容。
- 命令　Linux 隔离 PostgreSQL 18 运行 `go test ./cmd/platform -run '^TestConsoleHistory$'`。Windows 运行 `uv run --no-project python scripts/check/project.py go`。
- 输出　修复前，引用错误维度的报告返回 201，仅在 URL 指定修订基线也返回 201。修复后前者返回 503 并回滚，后者返回 400。首版正文损坏时重评未受理，正常版本的顺序、软删除后回查和导出测试通过。
- 原因　保存时只核对报告是 JSON 对象，导出时才按结构读取。复盘写接口忽略查询参数。重评查询把异常发布记录过滤成尚未发布。
- 解决方案　发布、报告回读、重评和复盘共用结果解析与维度检查。复盘仅从正文接收业务字段。重评按原键优先查回，再区分尚未发布和已完成但报告损坏。

## 同键查回未核对原受理事件和计划关联

- 背景　受理已提交但响应丢失后，调用方只能用原键核对首次受理身份。
- 命令　在隔离 Linux、PostgreSQL 18 运行 `go test -count=1 ./cmd/platform -run '^TestCommittedAdmissionAfterLostReply$'`。
- 输出　修复前替换首条事件的请求 ID、改变请求受理时间或计划摘要均返回 202。修复后均返回 503，恢复记录后同键异内容返回 409，同内容返回原 Run，外部启动仍为一次。
- 原因　查回只比较提交内容与请求表摘要，没有验证请求与 Run、首条事件和计划的关联。
- 解决方案　以原请求为查询起点，核对受理信息并重算原始请求摘要。已有记录不一致时阻止新下发。

## 终态时间和主因错配仍允许释放与重发

- 背景　进度、重发、恢复和评测共用运行释放证明。
- 命令　在隔离 Linux、PostgreSQL 18 运行 `go test -count=1 ./cmd/platform -run '^Test(CommittedAdmissionAfterLostReply|DeploymentRestore|ShutdownDuringAdmission)$'`。
- 输出　修复前释放早于结束、主因冲突、结束时间不一致都允许失败批次重发。修复后隐藏释放时间、拒绝重发并保持恢复隔离，原键仍可查回。恢复一致记录后通过。
- 原因　终态事件只核对类型和状态，释放时间只检查是否存在。
- 解决方案　共用条件增加终态主因、发生时间及释放先后检查。保留旧记录中双方均未填写主因的兼容行为。

## 重置前汇总输出错配与重启后挂载查询错配

- 背景　V3 重置须保护原压测汇总，机器就绪事件须能追溯两次独立的现场查询。
- 命令　在 Windows 运行 `go test -c -o platform.test ./cmd/platform`（GOOS=linux、CGO_ENABLED=0），在隔离 PostgreSQL 18、k6 v1.0.0 和委派 cgroup 中分别运行 `platform.test -test.run '^TestK6ResetReservation$'` 和 `platform.test -test.run '^TestK6ResetRelease$'`。
- 输出　修复前把挂载查询替换成重置查询，出现 `accepted reset query as mount confirmation`。修复后汇总输出错配时无重置意图、占用或下发，查询错配时恢复扫描保持隔离。预留测试和放行的 11 个子用例通过。
- 原因　重置前只关联产物版本和生产操作，漏核证据的输出槽。恢复扫描比对解除记录与就绪事件的摘要，未追溯两次查询。
- 解决方案　校验证据输出与产物生产槽一致。恢复时按原操作、句柄、请求和回执核对重置完成、挂载查询、就绪事件的先后，并校验挂载意图指向原重置。只读本地记录，不重发远端命令。

## 机器就绪后恢复扫描漏查启动回执与挂载观测

- 背景　重置和挂载检查分别启动、分别查询。恢复时如原启动记录与外部任务不符，或现场观测偏离冻结预期，必须继续隔离。
- 命令　在隔离 PostgreSQL 18、k6 和委派 cgroup 中运行 Linux 测试二进制 `platform.test -test.run '^TestK6ResetRelease$/^ok$'`，再运行 `platform.test -test.run '^TestK6Reset(Reservation|Handoff|Release)$'`。
- 输出　修复前分别替换两条启动句柄、根卷 UUID 或健康状态，均出现 `released after changing`。修复后四种错配均保持隔离，另覆盖根卷 LVM 标记和挂载分类。恢复原记录后重新放行。
- 原因　恢复只追溯查询与就绪回执，遗漏启动意图、启动受理与原冻结挂载要求。
- 解决方案　复用启动事件匹配条件，核对两个任务各自的受理句柄、重置完成与挂载意图的顺序，按原计划复核根卷与挂载观测。一次读取当前重置步骤的记录供两次核对使用。回归期间并行测试曾耗尽 WSL 临时文件系统，换用磁盘临时目录重跑。Harness 重启补证曾超出测试等待时间，未放宽时限，调整查询后单项连续三次通过。

## 普通步骤回收证明缺失时仍显示已释放

- 背景　V3 要求失败重发、初评领取和恢复收单都先确认原操作已经回收或确实没有下发。已有收单键仍须能查回原 Run。
- 命令　在隔离 Linux 和 PostgreSQL 18 上执行 `platform.test -test.run '^Test(CommittedAdmissionAfterLostReply|ReplaySampleAdmission|DeploymentRestore)$'`，并运行 `uv run --no-project python scripts/check/project.py go`。
- 输出　修复前将已完成操作改回仅登记意图，或撤掉回执的回收确认，时间线仍显示释放且下一单占槽成功。修复后两项均保持隔离，同键仍可查回。失败 Run 缺少对应步骤结束事件时，原样重发预览返回 409，恢复事件后返回 201。隔离回归与 Go 检查通过。
- 原因　普通步骤完成时核对过回执，后续 Run 终态和恢复检查仅依赖步骤结束时间与整轮清理标志，未复核逐次操作的持久证据。
- 解决方案　首次终态事务与释放判断复用原操作事实，逐项核对步骤结束事件、操作身份、回收或明确未下发证明。保留未产生操作的到期路径，机器重置及挂载检查仍单独核对。

## 评测任务与终态事件或原重评请求脱节时仍能发布报告

- 背景　V3 PG-06 要求首版评测身份来自终态事件，重评对应原受理请求，计算和发布使用同一份冻结输入。
- 命令　在隔离 Linux、PostgreSQL 18 上执行 `platform.test -test.run '^TestEvaluationHandoff$'`，并运行 `uv run --no-project python scripts/check/project.py go`。
- 输出　修复前不匹配的首版评测和无请求的重评都进入队列，改动规则仍能发布。修复后无来源任务不能领取，替换规则、输入、证据引用或撤掉释放证明均不能发布。重复发布首版后合法重评得到 v2，默认读取仍为 v1。15 项隔离集成测试与 Go 检查通过。
- 原因　恢复判断未关联终态事件中的评测 ID，后台只检查运行释放和任务状态，发布时未复核领取后的输入与来源。
- 解决方案　恢复核对同一 Run 的初评身份，扫描和领取重评时核对受理记录与首版报告。在发布事务内锁定运行和评测，复核冻结字段、来源及释放证明，再分配版本。历史缺少初评身份的终态记录保持隔离，不自动推断。

## 复盘原报告的评测身份漂移

- 背景　固定版本的复盘和 Markdown 导出需保持原报告的评测来源，软删除后也应如此。
- 命令　在隔离 PostgreSQL 18 中运行 Linux 测试二进制 `platform.test -test.v -test.run '^TestConsoleHistory$'`。
- 输出　修复前替换同一报告的评测 ID 或规则版本，读取和导出均返回 200。修复后四个异常场景均返回 503，恢复原关联后再次导出返回 200。
- 原因　复盘只保存 Run、报告 ID 和版本，读取时直接使用报告当前关联的评测及规则。
- 解决方案　保存事务内锁定报告及评测，把服务端查得的评测 ID 和规则版本一并写入有序引用。回看和导出逐项核对。旧记录未保存这两项时仍按原引用读取，无法追溯保存当时的评测身份。

## 场景副本的配置正文与直接来源关联不一致

- 背景　PG-02 要求从历史 Run 创建副本、追加版本或再次复制时，保留正确的直接来源场景及版本。
- 命令　在隔离 PostgreSQL 18 上执行 Linux 测试二进制 `platform.test -test.v -test.run '^TestConsoleHistory$'`。
- 输出　删除来源关联后，修复前单版本读取仍返回 200。修复后读取、对比、再次复制均返回 503，改指其他有效版本同样拒绝读取。恢复原关联后对比返回 200。
- 原因　正文摘要未覆盖单独保存的来源列，历史版本读取只复核了自身标识和项目。
- 解决方案　在读取同一条版本记录时核对正文的 from 与两个来源列。无来源的普通场景允许两侧均为空，副本两侧必须一致。沿用原存储错误响应，不自动改写历史记录。

## 重评受理未核对首版报告的证据清单

- 背景　PG-06 要求报告与评测使用同一批固定证据，正文缺失时保留原引用，已受理的重评按原键查回。
- 命令　在隔离 PostgreSQL 18、委派 cgroup 和 DuckDB 1.4.4 上执行 Linux 测试二进制 `platform.test -test.v -test.run '^TestLinuxComparisonRun$'`，并执行 `TestEvaluationHandoff`。
- 输出　修复前清空原评测的证据清单后新重评返回 202。修复后清空或替换清单均返回 503，不新增受理记录，原键仍返回 200。索引版本变化时原有缺口处理和历史报告读取按原合同通过。
- 原因　发布时检查了任务和数据库输入，却未对照结果中的证据 ID。重评直接使用评测表中的引用，未与首版报告相互核对。
- 解决方案　发布时逐项核对任务与结果的证据 ID 和顺序。新重评在幂等查回之后、固定证据之前核对已发布首版与原评测引用，区分清单不一致与正文缺失。

## 已保存压测窗口但监控页无法查看计数

**背景与原因**　Run 已记录负载窗口，事件公开视图遗漏窗口与就绪引用，监控指标只消费离线注入。

**排查与修复**　用 `rg load_observation internal/persistence internal/transport` 对照写入与读取，发现公开事件缺少对应分支。增加按字段投影和按步骤、尝试关联的只读窗口表。缺测、零流量和无响应分别显示。

**复验**　`go test ./internal/transport` 与 Console 的 `yarn test:browser browser-tests/experiment/closure.spec.mjs -g monitor`，覆盖计数、缺测、私有字段隔离与步骤切换。商城实测另验。

## PG-09 远程部署仍在执行时查询回执无法入账

**现象与原因**　查询返回 running，Provider 同时标记清理待办。未退出的执行与清理待办互相冲突，导致回执无法通过持久化校验。

**修复与复验**　仅在确认退出且仍需清理时标记 CleanupPending。使用临时 PostgreSQL 设置 PG_V3_TEST_DATABASE_URL，运行 `go test ./cmd/platform -run '^TestMiddlewareLedger$' -count=1 -v`。normal 分支验证一次部署、重新装配后两次查询，先运行中再退出，均不自动释放占用。disconnect 分支验证响应丢失后不猜 ID、不重复部署。

## PG-09 单独登记 Infra 后未接管原任务

**背景与定位**　用 `rg 'preview.Harness|dispatch.New' cmd/platform/recording_linux.go` 检查执行装配，发现仅有中间件登记时会提前返回。启动扫描也没有处理中间件操作，无法查回已入账部署。

**修复与复验**　将中间件接入公共 Dispatcher，控制查询独立于启动开关。临时 PostgreSQL 下运行 `go test ./cmd/platform -run '^TestMiddlewareLedger$' -count=1 -v`。automatic_timeout 输出步骤超时，重启后识别一个待核对 Run，按原 ID 收到完成回执，部署写入次数保持一次。startup_disconnect 和 startup_drift 验证无句柄或绑定变化时不会补发或查错现场。

## Infra 预检实例名相同但角色目标发生变化

**背景和定位**　通过 `rg 'middlewareAssessment|middlewareMatch' internal/provider/infra_middleware.go` 定位到预检只检查实例集合、执行顺序与到期时间。相同实例名下若角色或执行单元换机，原逻辑仍可给出可执行结论。远端成功也未区分必需检查证据是否完整。

**修复和复验**　比对原始角色、机器登记摘要和冻结单元，保留预检计划摘要供部署回查。使用隔离 PostgreSQL 执行 `go test ./cmd/platform -run '^TestMiddlewareLedger$/^automatic_(wrong_machine|changed_hash)$' -count=1`。预检错机时部署写入为零，部署记录摘要变化时结果为 binding_changed，不释放占用。

## 依赖条目齐全但顺序错误仍通过

**定位**　PG-11 的普通下单任务要求按顺序提交源码依据。原包含判据只检查各标识是否出现，交换锁库存与地址查询也能通过。

**修复和复验**　有顺序要求的目标显式登记 `exact-sequence-v1`，保留旧规则的包含语义。执行 `go test ./internal/evaluation -run 'TestSequence' -count=1` 核对乱序、增减、重复和重评失败不修改原规则。按施工手册 PG-11.1 运行 TestOrderContextPair，检查两次远端成功仍得到不同的独立评分。

## Harness 原任务有轨迹，练兵场报告没有追踪入口

**背景和定位**　Harness 客户端在任务顶层返回 trace。原 Provider 只从 result 提取消耗与判据，导致报告无法按该版轨迹追踪。任务 ID 和 Trace ID 的用途不同，不能互换。

**修复和复验**　终态查回且原句柄相符时单独提取 trace_id，不保存完整 trace。用 `go test ./internal/provider -run TestHarnessTrace -count=1` 核对无效、重复、缺结果的响应，用 TestOrderContextPair 核对 A/B 配对。Console 用 `corepack yarn test:browser experiment/progress.spec.mjs agent/workspace.spec.mjs` 验证进度、固定报告版本、旧版无轨迹和刷新后按原标识查询。实际 span 留存与费用不在该测试范围。

## 报告可读但保存与查回指标基线返回 403

**背景与原因**　Go 已注册三条基线路由，Console 本机 Nginx 与 Vite 代理缺少对应方法、路径和查询参数。直接测 Go 或拦截请求不能验证代理。

**修复和复验**　按指标类型限定 window，保留来源和内容类型检查。执行 `go test ./config -run TestConsoleBaselineRoutes -count=1` 和 Console 的 `node --test tests/experiment-proxy.test.mjs`。在隔离 PostgreSQL 与 Nginx 使用浏览器分别对 v1、v2 保存和查回，三个请求均为 200。跨源保存与附加参数查回均为 403。

## Console V3 正式代理、运行准入与样本对账联调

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

## 练兵场可预览但 Infra 拒绝中间件预检或机器重置

**背景**　V3 代理的浏览器请求与实验后端向 Infra 发出的请求是两个独立的 HTTP 调用。浏览器可以读到能力目录和冻结计划，不能据此判断控制器会接受后续 POST。

**排查命令**　在 Infra 仓库执行 `rg -n "HTTP_ORIGIN|8192" deployment_console/api/routes.py`，核对 `deployment_console/middleware/deployment/planning.py` 的 REQUIRED 和注册目录。实验平台执行 `go test ./internal/provider ./internal/executor ./internal/bootstrap ./cmd/platform`。准备隔离 PostgreSQL 后，再设置 PG_V3_TEST_DATABASE_URL 并运行 `go test -v ./cmd/platform -run '^TestMiddlewareLedger$' -count=1`，检查确实运行且没有跳过。

**输出**　调用 Infra 的 Application.route，使用测试存储和真实 normalize，省略 Origin 返回 403，设置与配置一致的来源并提供完整 Redis 实例后返回 202。旧模拟端点没有校验请求头，旧样例也缺少 version、mode、distribution。

**原因与修复**　Infra 专用 HTTP 通道在 POST 时使用部署登记的控制端 origin，去除尾斜杠。控制端地址须与 Infra 的 origin 一致，不能照搬练兵场浏览器地址。不要关闭 TLS 或来源校验。中间件请求按编码后字节数限制在 8192 以内，实例登记需提供 type、version、mode、distribution、role_bindings，不能直接传 credential_bindings。版本和角色以实际 Infra 目录为准。

**复验边界**　配置的 preflight_step 和 deployment_step 必须与页面输入一致，两步同目标且部署依赖预检成功。正式控制台本地验证通过，使用 pre 和 deploy 能保存并冻结计划。测试替代了远端机器和真实部署写入，现场还需确认 TLS 信任、控制器配置、机器登记与目标可用性。

## 部分绑定时能力目录仍允许选择未登记的目标

**背景**　仅登记 Infra 中间件的实验环境可以读取完整目录。原有页面仍提供 Harness、压测等场景入口，冻结计划才发现没有目标可解析。

**排查命令**　在实验仓库执行 `go test ./cmd/platform -run TestCatalogContract -count=1`。控制台 frontend 执行 `corepack yarn test:browser browser-tests/experiment/bindings.spec.mjs`。本地代理使用 `curl 'http://127.0.0.1:4287/console/experiment-v3/capabilities?offset=0&limit=100'`。省略分页参数会被 Nginx 白名单拒绝，返回 403，不能据此判断服务离线。

**结果**　在隔离 PostgreSQL 和本地 Nginx 下仅配置中间件，八个页面首个业务查询均返回 200。九项能力中两项中间件保留入口，另外七项显示未登记，直接打开 Harness 场景链接也提示重新选择。

**原因与修复**　目录只检查了部分工具的运行状态，缺少部署目标登记检查。列表和详情共用 unavailable_reason，页面保留参数与历史查询，阻止选择未登记能力。登记仅证明存在目标，具体项目、请求字段及运行环境仍须在预览与执行时校验。

### 实验平台中间件预览与执行权限

隔离环境登记项目 `infra`、目标 `vm`、步骤 `pre` 和 `deploy`，关闭 `middleware_execution`。页面曾报 `locator.selectOption: option being selected is not enabled`，直接提交场景和计划均返回 HTTP 201。目录混用了未登记与仅预览两个原因，页面也把执行限制应用到了预览操作。

实验平台和控制台需同步更新。未登记返回 `middleware_not_registered`，已登记且仅预览返回 `middleware_preview_only`。仅预览允许保存场景、冻结和回读计划，禁止发起运行。使用隔离数据库、本地代理和上述登记，在 frontend 目录复验，端口按本地代理调整。

```sh
LAB_CHECK_ORIGIN=http://127.0.0.1:4287 PG_V3_REAL_INFRA_PREVIEW=1 corepack yarn test:browser --config playwright.lab.config.mjs -g "registered middleware"
```

本地联调通过。回读前后执行按钮均禁用，未发出 POST /runs。

实验平台此前统一按 8192 字节限制 Infra 请求体，合法的大预检请求会在发送前被拦截。按 Infra 路由分别限制预检 65536 字节、部署确认 8192 字节。运行 `go test -count=1 ./internal/transport ./internal/provider ./cmd/platform`，三个包均通过，覆盖两个上限及各超出一字节的拒绝用例。
