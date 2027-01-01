# yxqdlkaf-experiment-platform 部署交接 TODO

**请本项目负责人处理。** 沿用现有本地收单机制，验证新安装接单和重启保留暂停，不迁库、不改调度。 先对照当前分支核实已有实现，只补缺口。以下是[原待办](planning/TODO.md)中与本次交接有关的范围，进度回填原待办。

**职责边界**　业务配置、密钥读取、初始化及业务验证由本项目负责。Infra 只处理通用发布和检查。验证时固定提交和制品版本，记录配置来源、重启前后差异及回退结果。原始命令、原始输出和关键日志按项目规则脱敏归档，说明判断依据、未验证项和关联 Case。不要把离线通过标为现场通过。

## 实验平台启动时自行加载配置和初始化收单状态（已推送，待 node8 验收）

**实现和离线复验已完成，提交 `81b381d` 已推送至 `origin/main`。node8 正式部署与验收待完成。** [启动命令、Run ID 与输出](knowledge/evidence/2027-01-01-startup/README.md)。配置覆盖、补齐执行器、重启接新任务、人工暂停拒绝、状态损坏与丢失均已验证。以下勾选保留给实际制品和 node8 复验。

部署运行 `4799ac0f56cb2a58667ac17184fb38b0` 中，node8 的 `/healthz` 返回 200，`/readyz` 连续 12 次返回 503 和 `v3_not_initialized`。进程没有收到数据库连接和恢复世代。这个现象只能说明应用未就绪，无法据此判断数据库为空。排查时先核对应用实际加载的配置，不能靠重复部署或重新导入数据库解决。

**职责边界**　Infra 负责通用构建、分发、服务启停和心跳检查。 应用可部署到满足运行条件的 Linux 主机，node8 是本轮现场验收目标。制品、启动参数（含数据目录）和就绪探针由项目根目录的 `infra-deploy.yml` 统一声明。实验平台直接启动、重启和经 Infra 发布时，统一走项目自己的启动入口。沿用现有配置加载、执行器装配和收单逻辑，先验证已有行为，只补缺失环节。

- [ ] **启动加载配置。** 由实验平台读取内置 `config/application.yml`、Linux 默认站点文件 `/etc/yxqdlkaf-experiment-platform/application.yml`（可由 `PROVING_GROUND_CONFIG` 指定其他绝对路径）及已有环境变量覆盖项。换工作目录启动也能加载。配置无效时指出缺失项或错误来源，日志不得输出凭据。Infra 无需识别业务字段、指定中间件机器或调用项目专属初始化钩子。
- [x] **本轮数据库准备已完成。** 已核验 node2 的 `experiment` 库、20 张表、001～007 迁移和运行账号授权。当前部署复用该库，在目标机站点配置填写连接信息及原恢复世代 `experiment-001`。

  **全新数据库的准备规则。** 管理员按[数据库安装说明](../sql/README.md)提前导入。普通启动核对连接、库结构和恢复世代，不自动建表、迁移或重复导入。缺少必要条件时禁止接单，保留可排查的错误。部署流程不调用 `--initialize-db` 或 `--intake init/open`。
- [ ] **首次启动自动接单。** 仅在确认是新安装、数据库检查通过且已有可用执行器时，由应用自行初始化本地 `intake.json` 并开放收单。用有效计划向 `POST /api/v3/runs` 提交一次，确认返回 202、取得 Run ID 且能查到任务。仅有心跳 200 不算接单验收通过。
- [ ] **执行器尚未配置。** 保持现有查询模式，提交任务返回 503。补齐实际需要的执行绑定后重启，之前仅因等待执行器而暂停的新安装应自动接单。普通 HTTP 任务不强制配置录制工具，不虚构执行目标。
- [ ] **重启不重置业务状态。** 已开放的实例正常重启后继续接单。人工暂停后重启或再次发布仍保持暂停。已有实例的状态文件丢失、损坏或世代不符时，拒绝新任务，按[收单恢复规程](planning/proving-ground-v3-implementation.md#deployment-intake-state)处理，禁止当成首次安装自动开放。

**启动顺序复核**　[CASE-EXP-0528](error-knowledge-base.md#case-exp-0528) 已验证端口冲突时在数据库装配前退出。服务先绑定回环端口，装配完成才处理 HTTP。端口能连接不能代替就绪检查和实际任务验收。

**验收记录**　复用 [TestFirstDeployment](../cmd/platform/first_start_linux_test.go) 和[收单状态测试](../internal/instance/intake_test.go)，补录实机启动、提交和重启的命令及脱敏输出。保留现有本地存储和执行器架构。本项不涉及收单状态迁库、集群调度或新增中间件。

### 站点配置切换和实际接单验证（离线通过，待 node8 联调）

**离线验证已通过，现场验收保留。** [绑定切换、失败回退与三种收单状态的命令和日志](knowledge/evidence/2027-01-01-startup/binding-switch.md)。node2 已从开发机只读核验 20 张表、7 条迁移及运行权限。node8 仍需用正式服务账号验证配置可读性、远程连接、进程重启和实际收单。

**背景与目标**　查询模式和人工暂停期间都可能返回 200。用同一制品区分配置是否生效、服务能否查询、当前是否允许提交，避免把暂停误判为部署失败或在重启时误开收单。

- [ ] 固定数据库和恢复世代，分别用 `PROVING_GROUND_CONFIG` 与环境覆盖选择不同的测试绑定文件。修改后重启，核对实际加载的绑定，再撤销覆盖复核。文件缺失或不可读时记录错误，不自动改写本地收单状态。
- [ ] 复用上面的首次部署场景，对照仅查询、首次具备执行能力、人工暂停后三种状态。逐项记录心跳、只读查询和同一类有效任务的提交结果。只有允许接单的场景应生成新 Run，暂停时重启不得产生额外任务或执行数据库初始化。

**配置生效的三种做法**　[Grafana](https://grafana.com/docs/grafana/latest/setup-grafana/configure-grafana/) 允许按配置项覆盖默认值，适合验证优先级。[GitLab](https://docs.gitlab.com/omnibus/settings/configuration/) 通过显式重新配置应用变更，便于追溯生效时间。[Gitea](https://docs.gitea.com/administration/config-cheat-sheet/) 以配置文件和重启为边界，便于回退。这里优先复用项目已有入口，验证重启或下一次启动后的实际行为，不增加配置中心。

**可用性验证的三种做法**　[Azure](https://learn.microsoft.com/en-us/azure/architecture/patterns/health-endpoint-monitoring) 按检查目的选择健康信号，[GitLab](https://docs.gitlab.com/administration/monitoring/health_check/) 区分存活、就绪和依赖检查，[AWS CloudWatch](https://docs.aws.amazon.com/AmazonCloudWatch/latest/monitoring/CloudWatch_Synthetics_Canaries.html) 用模拟用户操作验证完整路径。项目侧保留脱敏的配置来源、版本、请求结果和恢复记录，业务验证不放入 Infra 心跳。

## 接管 Infra 旧运行配置校验（待验收）

Infra 仍检查 `PROVING_GROUND_DATABASE_URL` 和 `PROVING_GROUND_RECOVERY_GENERATION`。 配置加载、校验和故障诊断由实验平台负责。Infra 侧另行清理项目专属必填规则。

- [ ] 核对项目启动入口对现有数据库连接来源与恢复世代的加载及校验。按现有配置契约提供凭据，缺项、不可读和世代不符时由应用给出脱敏诊断。
- [ ] 使用已初始化并授权的数据库，以部署目标机的服务账号验证首次满足执行条件时可接单，已有实例人工暂停后重启仍保持暂停。沿用现有本地收单状态。
- [ ] 固定应用版本和制品，记录启动或重启命令、脱敏输出及业务结果。应用侧验收完成后，与 Infra 复验新预检的放行决定。关联记录为 CASE-INFRA-0226。
