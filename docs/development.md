# 开发工具与质量门禁

Go 使用根目录单一 Go Modules 模块。工具链版本见 [.go-version](../.go-version)，开发机可复用 GOMODCACHE。

## 检查

在仓库根目录执行 `uv run --no-project python scripts/check/project.py go`，覆盖 Go 格式、`go vet`、构建与测试。本地 HTTP 503 链路使用此入口运行实验包和真实回环 HTTP 集成测试。CI 通过 Python 调用同一个检查脚本。

使用 `pre-commit install` 安装提交钩子。钩子通过 uv 启动格式检查，仅接收暂存的 Go 文件。

## 提交

修改或评审 Go 代码时先用 go-project-check。准备提交说明时使用 git-commit-purpose，核对暂存差异与实际验收证据。提交规则见 [AGENTS.md](../AGENTS.md)。


## Harness 接入规范

统一依赖规范维护在 Infra docs/ansible-deployment-guide.md 第11节，API事实在 Harness docs/phase3a-api-queue-worker.md 第13节。Go接入使用 Harness clients/go，不复制任务状态机。实验平台自身实验ID与Harness run_id分别保存；停止等待不取消远端任务，取消受理不等于取消完成。

当前实验平台执行本地受控HTTP503夹具，Harness普通任务API仅支持已登记profile。没有已授权的实验profile和明确的映射前，不把本地故障任务改为远端执行，不声明真实集成完成。Client首先完成本地协议验证，后续在正式接入点装配BaseURL、身份和证书并补完整链路验收。


## 固定二进制与 Infra 页面发布

页面从 Infra 已纳管机器中选择部署目标。Infra 从本仓固定提交读取 `infra-deploy.yml`，使用已核验的固定制品，缺少时调用 `scripts/package_release.py --arch amd64`（aarch64 用 arm64）。项目声明制品来源键、架构、启动参数与就绪端点，Infra 按同一份声明派生账号、安装目录及 systemd 单元。项目接入和首次安装沿用同一入口。

手工验证制品时可运行 `uv run --no-project python scripts/package_release.py --arch amd64`。构建从干净 Git 提交产出 Linux 静态二进制及 JSON 清单，同一版本复用已校验的输出。

/healthz 保持原响应；/readyz 返回 status=ready，目标夹具不可用时返回 503。主动实验注入的 HTTP503 不导致平台自身失去就绪。默认仍只监听 loopback，业务页面跨主机访问与 Harness profile 接入另外验证，本发布登记不等价于已部署或已代理。
