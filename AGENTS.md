# 实验平台开发约定

平台范围、技术栈和实施顺序以 [V3 施工手册](docs/planning/proving-ground-v3-implementation.md) 为准。项目仓库负责维护依赖版本、正式检查命令和 CI。

## 错误知识库

- 本仓发现的问题暂统一记录在 `docs/error-knowledge-base.md`，首次记录时创建。每个问题使用一个标题，按背景、当时执行的命令、输出的结果、原因、解决方案记录，并在定位和复验后更新同一条记录。命令和输出须去除凭据及其他敏感信息。
- 跨仓问题由负责修复的仓库维护主条目，本仓相关记录可引用主条目。

## 提交前检查

- 提交代码前必须根据本次差异识别涉及的语言，使用 `code-quality-review`（CQR）和 `go-project-check` 完成校验。
- 多语言改动应覆盖各语言适用的项目检查。以实际检查结果和仓库现有质量门禁为准，记录跳过或未验证的范围，适用校验通过后再提交代码。
- 涉及跨阶段交付链路设计或故障时，分别按适用范围使用 `workflow-design-closure` 或 `pipeline-failure-recovery`。

- 以用户指定的变更范围为准。检查已暂存改动时，注明命令实际运行在暂存版本还是当前工作树。
- 执行 [V3 手册的开发与质量门禁](docs/planning/proving-ground-v3-implementation.md#v3-engineering) 中的 Go 检查入口。单项失败后继续其他可独立执行的检查。
- 一次性汇总已发现的问题。写明适用的通用条款编号、项目约定场景、实际命令与结果，并区分行为通过、失败和未验证。缺少功能、测试或运行环境时，记录原因。

## Go 改动与提交说明

- 修改或评审 Go 代码前读取 go-project-check。Go 工程检查按 [V3 手册的开发与质量门禁](docs/planning/proving-ground-v3-implementation.md#v3-engineering) 的入口运行。
- 准备或检查提交说明时使用 git-commit-purpose。按实际暂存差异写具体标题，正文写目的、变更、验证和边界。
- 用户明确要求 Codex 提交且包含 Codex 实质改动时，保留用户 Git 作者与提交者配置，并按会话约定追加一次 Codex 协作者尾注。

## 跨仓依赖与交付规范（长期约束）

- 修改依赖、公共包、Client/API、任务身份/Trace 或发布路径前，必须读取[Infra 统一基线](../yxqdlkaf-platform-infra/docs/ansible-deployment-guide.md)第10.8、11节，以及[Harness API 与任务语义](../yxqdlkaf-agent-harness/docs/phase3a-api-queue-worker.md)第13节；接口事实核对[OpenAPI 快照](../yxqdlkaf-agent-harness/contracts/openapi.yaml)与实际路由。规则正文仅在所属权威文档维护，本文件只保留执行要求。
- 进程内复用用声明过的共享库，跨服务调用用 API/Client，应用部署用固定制品。共享库/SDK 不承载服务端状态机、宿主凭据或隐式服务启动；不能以本地 import、源码目录或 editable 依赖代替正式应用交付。
- 开发时允许显式本地 editable；跨仓 Git 依赖锁完整 commit 并提交锁文件；正式交付构建一次、按同一制品晋级，校验清单与 SHA256。项目自有声明决定包/运行资源；不复制 .venv、凭据、未声明源码工作树或开发产物。
- 提交、查询、取消及轮询遵守已有 API：受理不等于完成，停止等待不等于取消，取消受理不等于取消完成。重试复用幂等身份，未知执行效果先查询核对，不重新造任务；幂等去重与任务创建保持事务原子性。
- Trace 按 W3C/OTel 上下文传播，跨队列保存/提取元数据；run_id、task_id、experiment_run_id、Trace 与授权身份分别处理，关联 ID 不作为授权。错误码、HTTP 状态和既有字段保持兼容。

### 本仓职责

- Go 后端接 Harness 使用其 clients/go；在正式入口装配 BaseURL、身份、证书与 context，保存 experiment_run_id 和 Harness run_id 映射，不复制 Python 服务端实现或任务状态机。
- 当前仍是受控本地实验链路，远端实验 profile、授权与完整调用验收未落地；已提供 scripts/package_release.py 固定 Linux 二进制/manifest 入口，发布目标由 Infra 部署目录登记；配置/制品交付和 VM 验收仍需分别记录，不宣称已部署。

### 验证与变更纪律

- 正式本地检查：`uv run --no-project python scripts/check/project.py go`，见 [V3 手册的开发与质量门禁](docs/planning/proving-ground-v3-implementation.md#v3-engineering)；该入口执行格式、vet、build、test。当前提交 hook 仅 Go 格式检查，不能冒充完整验收。
- 改打包声明/依赖时验证真实构建与消费者；改 API/SDK 时验证请求响应、兼容与反例；改部署时验证制品身份、恢复边界和回执。仅格式通过不能替代这些检查，缺环境时明确写未验证，不改成通过。
- 先使用现有 hook、正式检查入口和 CI；本地 hook 可被绕过，CI 是否自动触发、是否为分支必需检查分别核实。缺少远程强制门禁时不得宣称已防止绕过，也不擅自启用付费资源或修改仓库保护。
- 规则变更先修改权威文档，列出受影响的生产者/消费者、兼容性、迁移与验证，再同步本仓引用和门禁；不能用局部 AGENTS.md、放宽检查或跳过失败悄悄覆盖跨仓合同。权威文档不可用时，先记录具体缺项，暂停依赖该合同的变更，继续不依赖它的工作。
- 交付说明必须列出本次影响的依赖/接口/制品合同、实际检查及未验证边界。代码存在、离线通过、提交成功、制品发布、真实 VM 验收分别陈述。

## 外部服务地址与部署拓扑

- 实验平台调用的 Harness、MCP 或其他外部服务，其地址、端口、TLS 信任和凭据引用由部署环境集中维护。新增配置统一归入本仓的 `config/`，由 Go 启动入口读取后注入对应 Client。
- 允许使用服务 DNS、负载均衡地址和容器服务名。远端调用地址、Go 监听参数、节点身份与数据目录分别配置，部署节点从 Infra 登记读取。
- 执行代码禁止内嵌环境节点名、IP 或外部端口。测试使用虚构地址或测试进程实际分配的回环端口。

Markdown 快推由仓库推送钩子自动判定，规则见 README 和 `git-commit-purpose`。提交前核对范围，推送时保留对应门禁的真实结果。


## 提交与推送分批

- 每次提交按一个交付目的核对暂存差异。功能及配套测试、合同和验收说明可以同批，独立的文档整理可以单独提交和推送。
- 开发阶段先运行受影响的定向测试。正式推送扫描本次所有引用及待推送提交，纯 Go 快进推送在普通文档校验通过后按依赖选择本机测试包。共享合同、配置或无法确认范围时走完整检查。
- 任意目录下的 AGENTS.md 使用完整门禁。普通 Markdown 快推继续按 README 执行。
