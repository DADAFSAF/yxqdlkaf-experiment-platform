# 实验平台 Go 后端

面向 Java Web、离线数仓、实时数仓和 MCP/Harness/Agent，提供项目环境与目标管理、故障实验、全链路压测、仿真造数、流量录制与回放。统一控制台通过实验平台 HTTP API 接入。Go 负责目标与权限校验、运行编排、证据和清理，并通过执行器或项目适配器调用底层 CLI、工具 API 或项目测试入口。Infra 负责部署、环境准备和工具版本。

交互原型及其测试由 [统一工程控制台](https://github.com/DADAFSAF/yxqdlkaf-platform-console) 维护。本仓库当前已有 Go 模块、检查入口和场景设计。Go 服务入口、业务包、OpenAPI 合同及真实执行器按实施计划建立。

## 当前仓库结构

```text
yxqdlkaf-experiment-platform/
├─ go.mod / .go-version
├─ AGENTS.md
├─ README.md
├─ PLAN.md
├─ .pre-commit-config.yaml
├─ .github/workflows/go.yml
├─ scripts/check/project.py
└─ docs/
   ├─ architecture.md / development.md
   ├─ adr/ / knowledge/
   ├─ project-environment/
   ├─ fault-experiments/
   ├─ load-tests/
   ├─ data-simulation/
   └─ traffic-recording/
```

## 后端包结构

以下目录随实际功能建立。

```text
cmd/platform/             # HTTP 服务启动、配置加载与依赖装配
internal/config/          # 运行配置、工具路径、执行预算
internal/httpapi/         # 路由、请求校验、返回和错误合同
internal/catalog/         # 项目、环境、目标、能力和场景目录
internal/experiment/      # 运行状态、停止、证据、资源账本与清理
internal/executor/        # 工具进程生命周期与工具 API
internal/adapter/         # 项目专属测试入口及证据回执
internal/loadtest/        # 压测负载、阈值和结果
internal/simulation/      # 样本、写入批次、对账和处置
internal/recording/       # 录制、样本治理、隔离回放及导出
docs/api/                # OpenAPI 合同
tests/integration/       # API、执行器和适配器联合测试
tests/acceptance/        # 隔离环境实际验收
```

## 开发与检查

Go 版本见 [工具链基线](.go-version)。在仓库根目录执行 `uv run --no-project python scripts/check/project.py go`。Go 业务包落地后，该入口运行格式检查、`go vet`、构建和测试，当前会报告没有项目包可检查。

- [主计划与验收顺序](PLAN.md)
- [后端架构与执行器边界](docs/architecture.md)
- [开发与质量门禁](docs/development.md)
