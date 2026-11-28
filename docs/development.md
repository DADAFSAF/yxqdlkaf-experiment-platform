# 开发工具与质量门禁

Go 使用根目录单一 Go Modules 模块，工具链版本见 .go-version，开发机复用 GOMODCACHE。前端使用 Node 24.22.3 和 package.json 声明的 Yarn。项目提交 yarn.lock，CI 以不可变模式安装。Go 和前端依赖文件各自由项目声明。

Windows 项目位于 D: 时，可在当前 PowerShell 执行 `$env:YARN_GLOBAL_FOLDER = "D:/yarn-workspace/global"`，再运行 Corepack。Yarn 采用 node-modules 和 hardlinks-global，各项目保留安装布局，安装内容可在同一卷复用。CI 使用运行环境自己的存储。

## 检查

根目录使用 pre-commit install 安装提交钩子。Go 格式检查接收暂存的 Go 文件。前端文件改动触发项目 ESLint。钩子需要 uv，前端检查还需要 Corepack 和已安装的依赖。

完整 Go 检查运行 python scripts/check/project.py go，覆盖格式、go vet、构建和测试。Go 模块尚无业务包时，明确报告无包跳过。前端从 frontend 目录运行 corepack yarn lint、typecheck、test、build 和 test:browser。浏览器首次使用前运行 corepack yarn playwright install chromium。

CI 分开运行前端和 Go。日志、错误、资源和页面状态等行为按项目测试与对应代码检查 skill 取证。

## 提交

先用 go-project-check 或 vue-ts-project-check 检查本次改动。准备提交说明时用 git-commit-purpose 核对暂存差异及实际验证回执。标题写 type(scope): 具体行为变化，正文写目的、变更、验证、边界。符合项目约定时追加一次 Codex 协作者尾注。提交规则详见 AGENTS.md。
