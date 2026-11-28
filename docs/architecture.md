# 平台代码目录与依赖

## 首版目录

```text
cmd/platform/                 Go 服务入口、配置读取和依赖装配
internal/config/              启动配置解析及校验
internal/httpapi/             HTTP 路由、请求与响应
internal/catalog/             项目、环境、目标、能力和场景模板
internal/experiment/          实验运行、停止、复跑、证据和清理
internal/executor/            外部执行器实现
internal/adapter/             项目适配实现
internal/web/                 内嵌静态资源及页面服务
frontend/src/pages/           五个页面入口
frontend/src/features/        页面或业务功能专属状态和组件
frontend/src/components/      通用展示组件
frontend/src/composables/     已被多个功能复用的状态逻辑
deploy/ansible/               首版部署入口
docs/api/                     HTTP 接口合同，随首批 API 建立
tests/integration/            平台跨组件测试
tests/acceptance/             隔离环境验收用例与断言入口
```

目录随实际代码建立。页面私有 composable 与功能放在同一目录，出现跨功能调用后再移入公共目录。现阶段只登记职责，状态恢复、长连接和有界列表按真实页面需要实现。Docker 和其他业务目录按主计划后续阶段加入。

## Go 包依赖

- cmd/platform 读取并校验启动配置，创建依赖并注入业务服务。
- httpapi 调用业务服务。experiment 定义自己需要的执行器、项目适配和证据接口。executor 和 adapter 提供具体实现，由 cmd/platform 装配。
- catalog 对外提供登记和查询能力，禁止反向依赖 experiment 或其他上层业务包。
- config 负责端口、运行目录、执行器位置和进程预算等启动参数。运行态的项目与目标由 catalog 管理。执行器及适配器接收所需配置，避免依赖整份全局配置。

## 运行与构建

首版一个 Go 管理服务常驻。k6、Toxiproxy、mitmdump 按任务作为外部进程运行，通过运行 ID 和资源账本管理退出与回收。首版默认同时运行最多一个资源密集型任务。平台在启动执行器前校验并发额度和运行时长预算。独立进程仍共享主机资源，部署验收时测量施压期间的 API 响应和整机峰值内存。只有确需远程调度或独立驻留时才新增 Worker 服务和对应入口。

构建先生成 frontend/dist，再把构建结果暂存到 internal/web 下或使用等效的 Go 嵌入构建步骤。Go 嵌入路径须位于所属包目录内。生成的静态资源目录加入 Git 忽略，项目源码和构建命令入库。Ansible 部署构建完成的 Linux 二进制，Docker 在后续阶段提供同一产物的镜像交付。

首批 HTTP 接口在 docs/api 下维护 OpenAPI 合同。前端和 Go 实现依据同一合同验证字段、错误和运行状态。类型生成及其版本检查随实际 API 接入。当前仅记录归属与时机。

## 检查与验收

Go 模块建立时，在 scripts/check/ 放置项目级 Go 检查入口，统一执行格式检查、go vet、构建和测试。额外 linter 随项目明确启用。前端继续使用 frontend/package.json 的正式入口与覆盖配置。提交钩子和 CI 调用各自入口，单项失败后汇总其余独立检查。通用 skill 用于复核。验收用例记录场景 ID、可复跑入口、断言和清理条件。运行回执关联 experiment_id、项目 run_id 和 trace.id，现场回执按获授权的证据存储方式保存。仓库保留可复跑用例及脱敏样本。

首次完成 Ansible 部署与回滚验证后，在 docs/runbook/ 记录实际部署和恢复步骤。若将来更改进程模型等已生效的架构决策，再按实际需要记录 ADR。
