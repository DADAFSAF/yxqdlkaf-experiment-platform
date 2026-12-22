# 实验平台 Go 后端

架构、施工与开发约定统一见[练兵场 V3 架构与施工手册](docs/planning/proving-ground-v3-implementation.md)。

练兵场 V3 通过统一执行链组合压测、故障注入、造数、录制回放和数据对比。Infra 负责项目与机器登记、环境准备、部署和重置。统一前端由 [统一工程控制台](https://github.com/DADAFSAF/yxqdlkaf-platform-console) 维护。

## 当前源码与施工入口

```text
cmd/platform/      # V3 本机服务、API 和执行装配
cmd/cli/           # 独立命令行客户端
internal/scenario/ # V3 场景版本与配置复制
scripts/           # 工程检查、发布打包和 Git 钩子
tests/             # 工程工具测试
docs/planning/     # V3 架构与施工手册
```

未配置数据库时仅提供探活。配置数据库、声明和工具绑定后可使用相应的 V3 接口。正式可写服务还需[初始化并显式开放部署收单](docs/planning/proving-ground-v3-implementation.md#deployment-intake-state)。收单状态缺失、损坏或世代不符时，`/readyz` 返回 503，新 Run 被拒绝。暂停期间就绪仍可返回 200。完整交付验收尚未完成。独立构建与操作见[命令行客户端](docs/planning/proving-ground-v3-implementation.md#v3-cli)。

## 开发与检查

Go 版本见 [工具链基线](.go-version)。在仓库根目录执行 `uv run --no-project python scripts/check/project.py go`。该入口运行格式检查、`go vet`、构建和测试。

- [开发与质量门禁](docs/planning/proving-ground-v3-implementation.md#v3-engineering)

### Markdown 快推

安装本仓推送钩子：`uv run --no-project python -m scripts.install_git_hooks`。纯 Markdown 快进推送逐提交检查范围、差异、编码、文件大小、冲突和私钥标记，无需 WSL。混合改动或范围无法确认时执行本仓完整检查。
