# 故障实验流转

```mermaid
flowchart TD
    A["Infra 用 Ansible 部署平台并准备执行器"] --> B["项目环境登记目标引用和允许能力"]
    B --> C["故障实验页选择目标、场景与参数"]
    C --> D["Go API 创建实验并校验执行条件"]
    D --> E{"条件是否满足"}
    E -->|否| F["报告阻塞原因"]
    E -->|是| G["登记资源意图，准备隔离目标并采集基线"]
    G --> H{"基线通过"}
    H -->|是| I["执行器注入并用探针验证生效"]
    I --> J["采集项目断言和运行关联"]
    H -->|否| L["按资源账本撤销或回收，核对残留"]
    I -->|失败、停止或超时| L
    J --> L
    L --> K["复测恢复并记录清理结论"]
    K --> M["按实验编号查询注入、断言、恢复和清理结果"]
```

## 实施注意事项

- 从[四项目场景目录](scenarios.md)取项目、分类及固定执行入口。登记页允许查看项目支持的分类，实验页按所选场景与目标分类过滤目标。更换项目或场景时清除不兼容的选择。页面保留不可执行的具体原因和证据入口。
- 调用前锁定探针基线、独立健康对照、中止阈值与撤销动作。固定响应走 Go 替身，按请求或调用顺序切换走 WireMock。Toxiproxy 需要流量确实经过代理，规则创建回执和探针实测分别记录。需要组合故障时，每个子故障分别取证，按登记的资源依赖顺序撤销。
- 资源意图在创建外部资源前持久化，账本按实验、目标、资源记录身份、状态和残留。独占名额从基线持续到清理，查询和停止可旁路执行。重启后对账并在确认占用已解除时释放名额，归属不明或仍占用共享资源时给出阻塞原因。多目标清理聚合保留最差清理状态，和实验执行、断言结论分别展示。
- 探针与项目测试各保留证据，运行关联只使用实际回传的项目 run_id 和 trace.id。缺失的追踪 ID 在查询时排除。联动只读 Agent 须验证工具确实访问本次隔离目标，并在注入窗口采集证据。Harness 40 条按原编号和真实证据单独验收。

## HTTP 503 故障实验时序

首批使用平台自有的隔离 Go HTTP 测试替身。由同一探针核对正常响应、注入后的 503 和撤销后的恢复。停止、超时或运行失败同样进入资源核对与清理。

```mermaid
sequenceDiagram
    participant UI as 控制台
    participant API as Go HTTP API
    participant Run as Go 实验编排
    participant DB as 实验与资源账本
    participant Stub as 隔离 Go HTTP 测试替身
    participant Test as 项目探针与断言

    UI->>API: 提交目标 ID、HTTP 503 场景和参数
    API->>API: 校验权限、目标能力和就绪状态
    API->>DB: 创建实验并记录配置
    API-->>UI: 返回 experiment_id

    Run->>Test: 采集注入前基线
    Test->>Stub: 请求测试接口
    Stub-->>Test: 返回实测响应，预期 HTTP 200
    Test-->>Run: 返回基线证据

    alt 基线通过
        Run->>DB: 持久化本次响应规则的资源意图
        Run->>Stub: 启用本次 HTTP 503 响应规则
        Run->>Test: 用同一路径验证注入
        Test->>Stub: 请求测试接口
        Stub-->>Test: 返回实测响应，预期 HTTP 503
        Test-->>Run: 返回状态码和断言结果
        Run->>Stub: 撤销本次响应规则
        Run->>Test: 用同一路径复测恢复
        Test->>Stub: 请求测试接口
        Stub-->>Test: 返回实测响应，预期 HTTP 200
        Test-->>Run: 返回恢复证据
    else 基线失败
        Run->>DB: 记录阻塞原因，跳过注入
    end

    Run->>DB: 保存注入、断言、恢复和清理结果
    UI->>API: 按 experiment_id 查询
    API-->>UI: 返回各项结果
```

后续联动只读 Agent 时，在探针确认 503 生效后、规则撤销前发起 Agent 任务。Agent 的查询工具必须访问同一隔离替身。通过 `experiment_id` 关联 Agent 的 `run_id`，分别记录注入生效与 Agent 诊断证据。

## 五个开源工具的选型与接入时机

各执行器共用上面的运行流程，具体注入点、调用接口、探针和清理动作由各适配器定义。

| 执行器 | 调用、验证和清理 | 首版定位 |
| --- | --- | --- |
| Go HTTP 测试替身 | 切换 HTTP 响应规则，探针直接访问替身核对 200 → 503 → 200 | 首条验收 |
| [Toxiproxy](https://github.com/Shopify/toxiproxy) | Go 调控制 API 增删 TCP 代理规则，探针沿同一代理路径验证延迟和恢复 | 首个开源执行器 |
| [Grafana k6](https://github.com/grafana/k6) | CLI 触发接口过载、库存并发和重试放大，项目断言核对结果 | 复用全链路压测的 k6，随负载型场景启用 |
| [WireMock](https://github.com/wiremock/wiremock) | 管理 API 增删响应映射，探针核对替身状态码或内容 | 有复杂 HTTP 匹配或状态模拟需求时接入 |
| [ChaosBlade](https://github.com/chaosblade-io/chaosblade) | CLI 或 API 创建实验，按实验 UID 查询和撤销，再核对主机资源恢复 | Ubuntu 主机级场景具备隔离条件后接入 |
| [Chaos Mesh](https://github.com/chaos-mesh/chaos-mesh) | Kubernetes API 管理故障资源，由控制器执行，清理后核对资源状态和工作负载恢复 | 有 Kubernetes 隔离环境和对应场景后接入 |

Kafka 消费位置、Flink 作业状态和 VM 生命周期分别复用系统自身或 Infra 的管理入口。Go HTTP 替身是自有夹具。项目专属测试负责业务与数据断言，验收结果与执行器回执分别记录。

按本页时序细化提交与查询合同、Go 权限与就绪校验、执行器调用、证据与清理字段。首条 HTTP 503 验收及 TCP 延迟接入顺序以[主计划](../planning/PLAN.md)为准。

## Toxiproxy TCP 数据流延迟时序

探针和被测任务使用同一隔离代理路径。Go 通过控制 API 管理规则，Toxiproxy CLI 用于人工验证。

```mermaid
sequenceDiagram
    participant UI as 控制台
    participant API as Go HTTP API
    participant Run as Go 实验编排
    participant DB as 实验与资源账本
    participant Proxy as Toxiproxy 隔离代理
    participant Test as 项目探针与断言
    participant Up as 隔离上游

    UI->>API: 提交目标 ID、TCP 延迟场景和参数
    API->>API: 校验权限、能力和就绪状态
    API->>DB: 创建实验并保存配置
    API-->>UI: 返回 experiment_id
    Run->>DB: 记录代理进程与规则的资源意图
    Run->>Proxy: 启动自有代理并配置隔离上游
    Run->>Test: 采集代理路径基线
    Test->>Proxy: 发送基线请求
    Proxy->>Up: 转发到隔离上游
    Test-->>Run: 返回基线耗时

    alt 基线通过
        Run->>Proxy: 通过控制 API 添加延迟规则
        Proxy-->>Run: 返回规则创建回执
        Run->>Test: 通过同一代理路径验证延迟
        Test->>Proxy: 发送验证请求
        Proxy->>Up: 转发到隔离上游
        Test-->>Run: 返回实测耗时、断言与可用的项目运行标识
        Run->>DB: 分别记录规则回执与探针生效证据
    else 基线失败
        Run->>DB: 记录阻塞原因，跳过注入
    end

    opt 已尝试创建规则
        Run->>Proxy: 按资源标识核对并撤销本次规则
        Run->>Test: 沿同一代理路径复测恢复
        Test-->>Run: 返回恢复证据
    end
    Run->>Proxy: 停止自有代理并确认退出
    Run->>DB: 记录清理结果和残留
    UI->>API: 按 experiment_id 查询
    API-->>UI: 返回注入、断言、恢复和清理结果
```
