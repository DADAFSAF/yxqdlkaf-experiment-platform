# 实验平台 PostgreSQL 人工安装

## 复用已初始化的数据库

在所选应用主机配置数据库连接和原恢复世代，再用服务账号验证连通性和权限。此环境已在 node2 的 experiment 库完成建表、迁移账本核验和运行授权，沿用 experiment-001。更换应用主机时使用已有库和原世代，按下文换机步骤交接本地状态。

## 全新环境首次建库

在 node2（192.168.1.102，PostgreSQL 端口 5432）从仓库根目录执行。确保 postgres 系统用户可读取 sql 目录。实验平台使用独立库 experiment 和运行账号 experiment_app，不修改 Infra 的 phase3a。若已手工完成建库和基础授权，跳过建库脚本，直接检查连接。

```bash
sudo -u postgres psql -X -p 5432 -d postgres \
  -c "SELECT datname FROM pg_database WHERE datname = 'experiment';" \
  -c "SELECT rolname FROM pg_roles WHERE rolname = 'experiment_app';"
```

两项均为空时执行 [建库脚本](create_database.sql)。已有任一对象时脚本会停止。CREATE DATABASE 不能放在事务中，中途失败先检查已创建的对象，禁止直接删库重试。

```bash
sudo -u postgres psql -X -p 5432 -d postgres -f sql/create_database.sql
```

成功后交互设置密码。不要把密码写进 SQL、命令行参数或仓库。

```bash
sudo -u postgres psql -X -p 5432 -d postgres -c '\password experiment_app'
psql -X -h 127.0.0.1 -p 5432 -U experiment_app -d experiment -W \
  -c 'SELECT current_database(), current_user, version();'
```

确认返回 experiment 和 experiment_app。然后在新库中按顺序安装、验证、[授权](grant_runtime.sql)。将示例世代替换为本次安装的唯一标识，站点配置使用相同值。此处与下方通用安装流程二选一。

```bash
(
  set -eu
  export PROVING_GROUND_RECOVERY_GENERATION=experiment-001
  sudo -u postgres psql -X -p 5432 -d experiment -v ON_ERROR_STOP=1 \
    -v generation="$PROVING_GROUND_RECOVERY_GENERATION" -f sql/install.sql
  sudo -u postgres psql -X -p 5432 -d experiment -f sql/verify.sql
  sudo -u postgres psql -X -p 5432 -d experiment -f sql/grant_runtime.sql
)
```

最后在所选应用主机交互验证远程连接。命令以当前数据库地址为例。预期权限依次为真、真、假、假。若本机成功而远程失败，检查目标地址、网络和 pg_hba.conf 中对应来源、数据库与账号的规则。

```bash
psql -X -h 192.168.1.102 -p 5432 -U experiment_app -d experiment -W \
  -c "SELECT current_database(), current_user,
      has_table_privilege('runs','INSERT'),
      has_table_privilege('platform_first_start','DELETE'),
      has_table_privilege('platform_first_start','INSERT'),
      has_schema_privilege('public','CREATE');"
```

## 已有账号重置密码与换机

**只改密码**　在数据库主机执行下面的命令。先确认实例端口和账号，再交互输入两次新密码。此操作影响所有使用 experiment_app 建立的新连接，不会修改 Infra 的账号。

```bash
sudo -u postgres psql -X -p 5432 -d postgres -c '\du experiment_app'
sudo -u postgres psql -X -p 5432 -d postgres -c '\password experiment_app'
```

对应的 SQL 是 `ALTER ROLE experiment_app PASSWORD '<新密码>';`。这里仅展示语法，实际使用上面的交互命令，避免密码进入历史和日志。密码重置后同步更新所有使用该账号的站点配置。连接串密码中的特殊字符按 URI 规则编码。

**只换应用主机，原数据库继续用**　先在新应用机验证连接，替换下列地址为实际数据库主机。无需重新建库或重置密码。

```bash
psql -X -h 192.168.1.102 -p 5432 -U experiment_app -d experiment -W \
  -c "SELECT inet_server_addr(), inet_server_port(), current_database(), current_user,
             current_schema(), to_regclass('public.runs'), to_regclass('public.platform_schema_migrations');"
```

- 认证失败时，先核对主机、端口、用户名和应用实际读取的凭据。本机成功而新机失败时检查新来源地址的网络和 PostgreSQL 访问规则。
- 连接成功但表名为空时，检查数据库、schema 与安装记录。仅确认全新空库后执行上方安装和授权命令。原库曾有业务数据时先排查连接目标和备份，禁止重新初始化。
- 原库正常时，先暂停旧实例并确认任务已收尾，按[收单恢复规程](../docs/planning/proving-ground-v3-implementation.md#deployment-intake-state)交接状态目录、产物和原恢复世代。旧实例停止后再启新实例，不能两台机器同时接单。

Linux 站点配置默认路径如下。仓库不保存真实密码。若服务使用环境变量覆盖，也要更新对应来源。

```bash
sudo install -d -m 0755 /etc/yxqdlkaf-experiment-platform
sudoedit /etc/yxqdlkaf-experiment-platform/application.yml
# 将 SERVICE_GROUP 替换为实际服务组
sudo chown root:SERVICE_GROUP /etc/yxqdlkaf-experiment-platform/application.yml
sudo chmod 0640 /etc/yxqdlkaf-experiment-platform/application.yml
```

**换数据库主机且保留历史**　先按[备份恢复规程](../docs/planning/proving-ground-v3-implementation.md#backup)恢复数据和产物，核对运行账号及权限，更新连接地址。不要用新库安装脚本覆盖恢复库。切换后重新验证远程连接、表权限、就绪状态和历史 Run。

## 新环境通用安装

只在空的专用库或空的专用 schema 执行。先核对目标库、服务账号、候选制品、执行目标和允许接单的时间。为这次部署选定唯一的恢复世代，普通重启保持不变。数据库连接通过本地 PostgreSQL 客户端配置提供。管理员与服务使用相同的业务 schema。

从仓库根目录执行，先在当前终端设置 PGDATABASE 和 PROVING_GROUND_RECOVERY_GENERATION。世代应使用不含空白、冒号、逗号的唯一短标识。

```bash
(
  set -eu
  : "${PGDATABASE:?请先指定实验平台空库}"
  : "${PROVING_GROUND_RECOVERY_GENERATION:?请先指定新环境的恢复世代}"
  psql -X -v ON_ERROR_STOP=1 -v generation="$PROVING_GROUND_RECOVERY_GENERATION" -f sql/install.sql
  psql -X -v ON_ERROR_STOP=1 -f sql/verify.sql
)
```

安装脚本在同一事务内建表、写入 001 至 007 的迁移账本和一条首次启动授权，并调用只读验证脚本。保留两个文件的相对路径。表已存在、验证失败或世代非法时停止。应用启动还会核对内置迁移摘要、关键列和实际访问权限。更新 migrations 时须同步 SQL 交付物和测试。

服务账号需要 schema 使用权、迁移账本读取权、业务表所需读写权限，以及 platform_first_start 的 SELECT、DELETE 权限。不给服务账号创建或补发首次启动授权的权限。单独使用非表所有者的运行账号。不要把数据库密码提交到仓库。

## 启动和接单

- 按 [启动配置说明](../README.md) 设置 database_url 和与安装时一致的 recovery_generation，也可用 PROVING_GROUND_DATABASE_URL 和 PROVING_GROUND_RECOVERY_GENERATION 覆盖。保留服务数据目录。需要立即接单时，在启动前准备可执行的 PROVING_GROUND_PREVIEW_BINDINGS 和制品目录 PROVING_GROUND_ARTIFACT_ROOT。录制执行配置可提供自身的制品目录。单有预览声明不能执行实验。
- 新环境不执行 `--intake init`、`--initialize-db` 或 `--intake open`。首次正常启动消费一次授权并创建 deployment/intake.json。执行器就绪时直接开放。缺少执行器时可以查询，提交返回 503 run_execution_unconfigured。补齐并重启后自动开放。执行过人工暂停的环境仍须按正式验收流程开放。
- 检查本机 `curl -fsS http://127.0.0.1:8095/readyz`。HTTP 200 表示基础服务就绪。接单还需确认 intake.paused、intake.recovery_pending、intake.busy、intake.admission_pending 均为 false。
- 首次授权只可领取一次。若消费后本地写入中断、文件丢失、世代不匹配或已有业务记录，保持关闭，核对数据库和原部署记录。不要手工重插授权或删除本地状态。恢复旧库时按[正式恢复规程](../docs/planning/proving-ground-v3-implementation.md#deployment-intake-state)更新世代，禁止复用未启动的空库镜像在不同环境自动接单。

## 已有环境

已经应用 007 的库只执行 verify.sql，不需要补建授权表。服务沿用原收单记录。低于 007 的旧库必须先暂停、停服、核对未决任务并完成备份，按[维护迁移规程](../docs/planning/proving-ground-v3-implementation.md#deployment-intake-state)由管理员操作。不要在已有库执行 install.sql。
