# HTTP 固定 503 本地联调

该场景使用平台随进程启动的 HTTP 夹具。由 Go 探针对同一个 `GET /probe` 请求取证，预期依次为 200、503、200。API 和夹具均监听本机 IPv4 回环地址。夹具端口由系统分配，实验请求只接受内置目标 `local-http-fixture`。正式控制台已提供本地联调入口，离线控制台原型继续使用模拟数据。

## 启动

在仓库根目录执行以下 PowerShell 命令。API 默认监听 `127.0.0.1:8095`。

```powershell
$env:EXPERIMENT_PLATFORM_TOKEN = [Convert]::ToHexString([Security.Cryptography.RandomNumberGenerator]::GetBytes(32))
go run ./cmd/platform -port 8095 -data-dir ./platform-data
```

用同一个令牌在 API 客户端设置 `Authorization: Bearer <token>`。本地开发采用一个服务实例独占一个数据目录。运行记录位于 `<data-dir>/runs/`。初次请求前可通过 `GET /healthz` 检查 API 进程。

只验收部署和就绪时，可以省略令牌。`/healthz` 和 `/readyz` 仍可用，实验接口返回 HTTP 401，直到服务配置令牌并重启。

## 请求

| 方法和路径 | 行为 |
| --- | --- |
| `GET /api/v1/fault/target` | 查询内置夹具和实时探测结果 |
| `POST /api/v1/fault/runs` | 以 JSON 发起实验，返回 HTTP 202、`experiment_id` 和查询地址 |
| `GET /api/v1/fault/runs/{id}` | 查询状态、参数、探针证据和清理结果 |
| `POST /api/v1/fault/runs/{id}/stop` | 请求停止，使用查询接口等候清理完成 |
| `POST /api/v1/fault/runs/{id}/retry` | 使用已完成清理的历史运行参数创建新编号，保留 `retry_of` |

```json
{
  "target_id": "local-http-fixture",
  "scenario_id": "http-fixed-503-v1",
  "injection_duration_ms": 1000,
  "client_timeout_ms": 500,
  "rule_ttl_ms": 2000
}
```

注入窗口为 100 至 60000 毫秒，单次探针超时为 50 至 2000 毫秒。规则有效期至少覆盖注入窗口与一次探针超时之和，上限为 65000 毫秒。查询结果中的 `baseline`、`injection`、`recovery` 带预期状态码、实测状态码和采集时间。停止接口受理后仍可能处于清理中。基线失败会结束运行并保留证据，预算或目标不合法的请求返回 400，名额占用返回 409。

运行与规则意图会先写入记录，随后才能启用规则。进程异常退出时，旧夹具随进程消失。下一次启动会通过新夹具探测恢复并对账，未完成的运行标记为 `interrupted`，已经完成的历史继续可查。

从浏览器发起见[控制台本地联调](https://github.com/DADAFSAF/yxqdlkaf-platform-console/blob/main/doc/experiment/local-http-503.md)。项目环境通用登记、项目级身份隔离和外部执行器属于后续联调步骤。

[HTTP 接口合同](../api/fault-http503.openapi.yaml)
