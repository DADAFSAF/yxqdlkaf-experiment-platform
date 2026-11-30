# 开发工具与质量门禁

Go 使用根目录单一 Go Modules 模块。工具链版本见 [.go-version](../.go-version)，开发机可复用 GOMODCACHE。

## 检查

在仓库根目录执行 `uv run --no-project python scripts/check/project.py go`，覆盖 Go 格式、`go vet`、构建与测试。本地 HTTP 503 链路使用此入口运行实验包和真实回环 HTTP 集成测试。CI 通过 Python 调用同一个检查脚本。

使用 `pre-commit install` 安装提交钩子。钩子通过 uv 启动格式检查，仅接收暂存的 Go 文件。

## 提交

修改或评审 Go 代码时先用 go-project-check。准备提交说明时使用 git-commit-purpose，核对暂存差异与实际验收证据。提交规则见 [AGENTS.md](../AGENTS.md)。
