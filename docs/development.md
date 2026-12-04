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

后端发布目标由 Infra 的部署项目目录登记，编排控制节点由对应环境 inventory 登记。检查通过并提交后，运行 `uv run --no-project python scripts/package_release.py --arch amd64`（aarch64 主机用 arm64），从干净 Git 提交产出 artifacts/release/experiment-<SHA>-linux-<arch> 与同名 .json 清单。构建设置 GOOS=linux、CGO_ENABLED=0、只读模块与 trimpath；相同版本只校验复用，不覆盖已有字节。构建和声明归本仓，Infra 不从源码目录现场编译。

将二进制与清单交付登记的 Infra 控制节点受控位置后，按统一 release-manifest/1 填写 /etc/platform-automation/experiment-platform/release.json（root 所有、不可被组/其他用户写）：project=experiment-platform、target_host 为 Infra 项目登记的目标别名、user=svc_experiment、artifact 为控制节点二进制绝对路径、sha256 为真实摘要、manifest 为同名清单对象；arguments 为 ["--port","8095","--data-dir","/var/lib/platform-experiment-platform"]，health_url=http://127.0.0.1:8095/readyz，ca_path=/etc/ssl/certs/ca-certificates.crt，configuration_ref=/etc/platform-automation/experiment-platform/runtime.env，schema_version=1。

由操作者先在登记的目标机准备上述 runtime.env，提供已有 EXPERIMENT_PLATFORM_TOKEN，root 所有且权限 0600；不提交真实 token。Infra 创建 svc_experiment 非登录系统账号，通过通用 systemd role 管理版本、current 链接、状态目录、就绪、回执与兼容恢复。页面选择 Experiment 后端组即可预检和发布，混组或改传主机会被拒绝。

/healthz 保持原响应；/readyz 返回 status=ready，目标夹具不可用时返回 503。主动实验注入的 HTTP503 不导致平台自身失去就绪。默认仍只监听 loopback，业务页面跨主机访问与 Harness profile 接入另外验证，本发布登记不等价于已部署或已代理。
