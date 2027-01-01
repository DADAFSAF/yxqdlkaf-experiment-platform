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

未配置数据库时仅提供探活。配置数据库、声明和工具绑定后可使用相应的 V3 接口。新库按[人工导入说明](sql/README.md)安装，执行能力就绪后首次启动自动接单。人工暂停和恢复交接按[部署收单规程](docs/planning/proving-ground-v3-implementation.md#deployment-intake-state)操作。收单状态缺失、损坏或世代不符时，`/readyz` 返回 503，新 Run 被拒绝。暂停期间就绪仍可返回 200。完整交付验收尚未完成。独立构建与操作见[命令行客户端](docs/planning/proving-ground-v3-implementation.md#v3-cli)。

## 开发与检查

Go 版本见 [工具链基线](.go-version)。在仓库根目录执行 `uv run --no-project python scripts/check/project.py go`。该入口运行格式检查、`go vet`、构建和测试。

- [开发与质量门禁](docs/planning/proving-ground-v3-implementation.md#v3-engineering)

### Markdown 快推

安装本仓推送钩子：`uv run --no-project python -m scripts.install_git_hooks`。纯 Markdown 快进推送逐提交检查范围、差异、编码、文件大小、冲突和私钥标记，无需 WSL。任意目录下的 AGENTS.md、配置、共享合同或范围无法确认的推送走完整检查。钩子扫描本次所有引用及待推送提交，代码在同批后续提交撤销时仍触发完整检查。

按一个交付目的暂存和提交，功能的配套测试和说明可同批交付。独立文档可单独推送以走快推。开发时先做定向复验，完整推送门禁要求当前 HEAD 和干净工作区。

已存在分支的纯 Go 快进推送合并本机和 Linux 的包依赖，沿生产与测试导入查找直接、间接使用方，只运行命中的本机测试包。普通 Markdown 先校验再从选包范围剔除。共享 common 和 contract、配置、证据文本、未知目录、依赖查询失败、新引用及非快进推送回退全量。格式检查、架构检查、vet 和 build 保持全量。CI 沿用全量检查，Linux 专用测试须在对应环境运行。

## 项目启动配置

实验平台可部署到能够运行所选 Linux 制品、访问数据库且具备所需执行环境的主机。发布目标按环境选择。项目根目录的 [infra-deploy.yml](infra-deploy.yml) 维护制品架构、启动参数（含数据目录）和就绪探针。使用不同架构时同步调整制品声明，API 监听端口须与就绪探针端口一致。

已初始化并授权的数据库直接复用，在目标机站点配置填写数据库连接与原恢复世代。全新数据库由管理员在部署前导入并校验，普通服务启动只检查。具体步骤见 [SQL 安装说明](sql/README.md)。

程序读取[内置默认值](config/application.yml)。Linux 默认从 `/etc/yxqdlkaf-experiment-platform/application.yml` 加载站点配置。指定 `PROVING_GROUND_CONFIG` 绝对路径时改读该文件。显式文件缺失、字段错误或内容无效会阻止启动。站点文件不随制品更新。使用平铺的键值配置。沿用默认值时直接省略字段，不要写空键值、null 或 ~。需要空字符串时写 `""`。

```yaml
# 示例值须替换。含连接信息的文件仅允许服务账号或受信服务组读取，使用 0600 或 0640。
database_url: "postgres://app@localhost:5432/experiment"
recovery_generation: "replace-with-installed-generation"
port: 8095
http_timeout_seconds: 5
max_active_steps: 2
```

已有环境变量如 `PROVING_GROUND_DATABASE_URL` 和 `PROVING_GROUND_RECOVERY_GENERATION` 优先。恢复世代沿用安装值。两项均为空时只提供探活。端口可用 `--port` 覆盖，调整时同步核对探活声明，并使用同一站点配置及端口参数运行 `--print-console-nginx` 重新导出本地代理配置。Console 入口保留 4287。HTTP 读写超时不改变任务期限。并发范围为 2 到 8，执行绑定显式设置的值优先。需要执行时按安装说明提供 `preview_bindings` 和 `artifact_root`。
