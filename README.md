# 跨项目故障实验与压测平台

提供故障实验、全链路压测、仿真造数和流量录制。项目环境页维护各业务可用的目标。后端采用 Go，前端采用 Vite、Vue 3 和 TypeScript。首版用 Ansible 部署 Linux 二进制到 VMware 虚拟机，Docker 后续接入。

目前已有五个前端导航入口、路由浏览器测试和前端 CI 配置。Go 服务、实验业务、执行器和部署角色随实施计划增加。

## 仓库布局

```text
yxqdlkaf-experiment-platform/
├── .gitignore
├── .go-version                        # 项目 Go 工具链基线
├── AGENTS.md                          # 开发与检查约定
├── PLAN.md                            # 平台主计划
├── README.md
├── go.mod                             # 待 Go 模块建立
├── go.sum                             # 有模块校验和时纳入版本管理
├── cmd/
│   └── platform/
│       └── main.go                    # Go 服务入口与依赖装配
├── internal/
│   ├── config/                        # 启动配置解析、校验和预算
│   ├── httpapi/                       # HTTP 路由、入参校验和响应
│   ├── catalog/                       # 项目、环境、目标、能力和模板
│   ├── experiment/                    # 运行状态、停止、复跑、证据和清理
│   │   ├── service.go
│   │   ├── service_test.go            # Go 单测与业务包同层
│   │   └── testdata/                  # 本包测试夹具
│   ├── executor/                      # 外部执行器实现
│   ├── adapter/                       # Harness 和电商项目适配
│   ├── web/                           # 前端静态资源嵌入与服务
│   ├── loadtest/                      # 后续全链路压测业务
│   ├── simulation/                    # 后续仿真造数业务
│   └── recording/                     # 后续流量录制业务
├── frontend/
│   ├── .gitignore
├── .go-version                        # 项目 Go 工具链基线
│   ├── package.json
│   ├── yarn.lock
│   ├── .yarnrc.yml
│   ├── index.html
│   ├── vite.config.ts
│   ├── tsconfig.json
│   ├── eslint.config.mjs
│   ├── playwright.config.mjs
│   ├── check-coverage.json
│   ├── src/
│   │   ├── main.ts
│   │   ├── App.vue
│   │   ├── router.ts
│   │   ├── pages/
│   │   │   ├── FaultExperiments.vue
│   │   │   ├── LoadTests.vue
│   │   │   ├── DataSimulation.vue
│   │   │   ├── TrafficRecording.vue
│   │   │   ├── ProjectEnvironment.vue
│   │   │   └── NotFound.vue
│   │   ├── features/                  # 功能专属状态、请求和组件
│   │   ├── components/                # 跨页面通用组件
│   │   └── composables/               # 跨功能复用的状态逻辑
│   ├── tests/
│   │   ├── unit/                      # 前端单元测试
│   │   └── integration/               # 构建、路由装配及接口替身测试
│   └── browser-tests/
│       └── routes.spec.mjs
├── scripts/
│   └── check/                         # 项目级 Go 检查命令
├── tests/
│   ├── integration/                   # 平台 API、执行器和适配器测试
│   └── acceptance/                    # 隔离环境验收入口、用例和夹具
├── deploy/
│   ├── ansible/
│   │   ├── inventory/                 # 可提交的环境示例
│   │   ├── group_vars/
│   │   ├── playbooks/
│   │   │   └── deploy.yml
│   │   └── roles/
│   │       └── platform/              # 二进制、systemd、健康检查和回滚
│   └── docker/                        # 后续镜像交付
├── docs/
│   ├── architecture.md
│   ├── frontend-runtime-contract.md
│   ├── api/                           # OpenAPI 合同
│   └── runbook/                       # 实测部署与恢复步骤
└── .github/
    └── workflows/
        ├── frontend.yml
        └── go.yml
```

目录随对应代码建立。现有工程与构建测试为 frontend/tests/project-check.test.mjs，后续随测试入口调整至 frontend/tests/integration/。

## 快速开始

Go 工具链基线见 .go-version。前端使用 Node 24.22.3 和 frontend/package.json 声明的 Yarn。进入 frontend 后执行 corepack yarn install --immutable 安装依赖，执行 corepack yarn dev 启动开发服务。

工具链、本机缓存、检查命令与提交规范见 docs/development.md。后续实施见 PLAN.md，包依赖和部署设计见 docs/architecture.md。
