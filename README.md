# 实验平台 Go 后端

文档分类见[文档索引](docs/README.md)。

面向 Java Web、离线数仓、实时数仓和 MCP/Harness/Agent，提供项目环境与目标管理、故障实验、全链路压测、仿真造数、流量录制与回放。统一控制台通过实验平台 HTTP API 接入。Go 负责目标与权限校验、运行编排、证据和清理，并通过执行器或项目适配器调用底层 CLI、工具 API 或项目测试入口。Infra 负责部署、环境准备和工具版本。

交互原型及其测试由 [统一工程控制台](https://github.com/DADAFSAF/yxqdlkaf-platform-console) 维护。本仓库已实现本地隔离 HTTP 固定 503 实验，提供发起、查询、停止和复跑。运行记录及恢复证据保存在本地数据目录。

## 当前仓库结构

```text
yxqdlkaf-experiment-platform/
├─ go.mod / .go-version
├─ AGENTS.md
├─ README.md
├─ PLAN.md
├─ .pre-commit-config.yaml
├─ .github/workflows/go.yml
├─ cmd/platform/                         # 本地 Go API 入口
├─ internal/                             # experiment、fault、httpapi
├─ tests/integration/                    # 真实 HTTP 夹具与 API 回归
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

已落地 cmd/platform、internal/experiment、internal/httpapi、internal/fault 和 tests/integration。其中 fault 管理实验专用 HTTP 夹具。首条 OpenAPI 合同已放在 docs/api。其余目录随功能建立。

```text
cmd/platform/             # HTTP 服务启动、配置加载与依赖装配
internal/config/          # 运行配置、工具路径、执行预算
internal/httpapi/         # 路由、请求校验、返回和错误合同
internal/catalog/         # 项目、环境、目标、能力和场景目录
internal/experiment/      # 运行状态、停止、证据、资源账本与清理
internal/fault/           # 隔离 HTTP 固定响应夹具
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

Go 版本见 [工具链基线](.go-version)。在仓库根目录执行 `uv run --no-project python scripts/check/project.py go`。该入口运行格式检查、`go vet`、构建和测试。

- [HTTP 503 本地联调](docs/fault-experiments/local-http-503.md)
- [主计划与验收顺序](docs/planning/PLAN.md)
- [后端架构与执行器边界](docs/architecture.md)
- [开发与质量门禁](docs/development.md)

### Markdown 快推

安装本仓推送钩子：`uv run --no-project python -m scripts.install_git_hooks`。纯 Markdown 快进推送逐提交检查范围、差异、编码、文件大小、冲突和私钥标记，无需 WSL。混合改动或范围无法确认时执行本仓完整检查。
