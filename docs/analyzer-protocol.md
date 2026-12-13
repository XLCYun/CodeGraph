# 语言支持包接入协议

[CLI](cli.md) 接收一次构图请求，调用方仍然只看到一份结果。支持包可以用任何语言实现。在同一台主机上，CLI 通过标准输入和标准输出与支持包交换 UTF-8 JSON。每个子进程处理一次请求，读到 EOF 后返回。

## 哪些内容属于公共接口

| 契约 | 生产者 | 消费者 |
| --- | --- | --- |
| [平台注册清单](../schema/protocol/registry.schema.json) | 可信的构建或发布流程 | CLI 构建工具与安装器 |
| [子进程请求](../schema/protocol/request.schema.json) | CLI | 语言支持包 |
| [分析计划](../schema/protocol/plan.schema.json) | 语言支持包 | CLI 调度器 |
| [图](../schema/codegraph.schema.json)和[失败结果](../schema/build-error.schema.json) | 语言支持包、CLI | CLI 校验器、调用方 |

调用方使用四份 v1 契约。Go 实现共享仓库中的数据类型和校验工具，其他语言可以只依赖上表中的 JSON 契约。支持包按自己的项目规则处理模块归属、环境键、构建条件、类型及静态绑定。

## 构建和安装

在仓库根目录分别执行以下命令。第一条生成主机对应的分析器、压缩包和注册清单。第二条只构建 CLI，它不读取分析器源码。日常开发仍可执行一次 `go run ./tools/build` 构建两者。

```sh
go run ./tools/build -analyzer-only
go run ./tools/build -cli-only -registry dist/registry.json
bin/codegraph build . --offline
```

[Go 包描述](../analyzers/go/pack.json)声明项目入口标志、文件后缀和发现范围。打包工具写出 `protocol: 1`、主机 `platform` 和 `packs` 数组。每项包含包 ID、版本、可处理的语言、入口特征、`binarySha256` 和 `archiveSha256`。一个包可以支持多种语言，自动发现时使用第一种作为入口语言。每种语言只允许一个提供者。

新增支持包时，提供符合协议的独立可执行文件，在可信发布流程中生成各平台的压缩包，将对应记录加入各平台的 `packs`，用该清单重新构建 CLI。无需在 CLI 内增加语言分支。清单是构建输入，目标仓库中的 `codegraph.json` 无权注册程序、指定下载地址或覆盖摘要。

- 主机平台使用 `<os>_<arch>`。入口名为 `codegraph-<id>`，Windows 增加 `.exe`。可随包放置运行时、库文件、代码和许可。单程序包可省略 `resources`，多文件包在这个字典中逐项登记相对归档根目录的文件路径和 SHA-256。例见 [TypeScript 打包流程](typescript.md#构建与安装)。
- 路径用 `/` 分隔，不能越界、与入口重名或互为文件和目录。每个支持包独占其顶层资源目录。归档只接受清单内的普通文件，禁止重复、缺失、额外文件及链接。目录项不会作为文件写入。归档和解压文件均无固定大小上限。
- 下载使用本仓库 GitHub Releases 的 `analyzer-<id>-v<version>` 标签。文件名为 `codegraph-<id>_<version>_<os>_<arch>.tar.gz`，Windows 使用 `.zip`。
- 首先校验与 CLI 同目录的程序和资源，随后查看用户缓存中的 `codegraph/analyzers/<id>/<version>/<platform>/<digest>/`。单程序包保留 `binarySha256`，多文件包使用 `archiveSha256`，这样仅修改脚本或库也会得到新的缓存目录。两处均缺失且允许联网时才下载。安装时先核对归档，再逐文件验证，最后原子重命名整个目录。复用时重新验证入口与资源。
- 当前 Go 开发包使用 `0.1.0-rc.2`，TypeScript 和 Java 开发包使用 `0.1.0-rc.1`。已公开的 Go RC1 只接受单项目请求，不支持规划与文件选择，不能与新 CLI 混用。

## 一次构图的过程

```text
调用方 ── projectRoot / config / files ──► CLI
                                          │
                                  读取已注册的入口特征
                                          │
                              按包发现、筛选、校验可执行文件
                                          │
                 ┌────────────────────────┴───────────────────────┐
                 ▼                                                ▼
          codegraph-go                                      其他已注册程序
        plan → 工作区与模块                                  plan → 该语言项目
        每个任务输出一张图                                   每个任务输出一张图
                 │                                                │
                 └────────────────────────┬───────────────────────┘
                                          ▼
                              CLI 逐份校验、重映射 ID、合并
                                          │
                                          ▼
                             调用方收到一张 CodeGraph
```

图中是两个独立的调度范围，当前按清单顺序串行执行。自动发现按 `markers` 顺序选择目录中的第一个匹配文件。已存在的入口越界、链接失效或不是普通文件时返回 `invalid_configuration`，不回退到低优先级入口。`stopAt` 只停止该支持包在此处向下发现，不遮挡嵌套的其他语言项目。

显式配置可用 `language`、`buildSystem` 或 `projectFile` 消除歧义。清单的可选 `buildSystems` 将构建系统映射到已注册的入口文件名，例如 `{"go":["go.work","go.mod"]}`。CLI 按这些条件取交集，同一构建系统内沿用 `markers` 的优先级。没有匹配、仍匹配多个包或命中不同构建系统时报告配置错误。支持包负责校验具体的项目规则。

清单的可选 `trustRequiredFor` 列出需要确认工作区信任的入口文件，必须是 `markers` 的子集。指定文件时，CLI 排除目录内不含任何所选文件的受限入口。其他项目仍由规划器判断归属。CLI 在解析或安装任何支持包之前检查本次选中的全部入口，未获授权则返回 `workspace_trust_required`。只有实际选中受限入口时才向对应包的规划请求和受限入口的分析请求传递 `trustWorkspace: true`。支持包在两阶段都须自行校验，不能依赖已有缓存、项目配置、环境变量或上次调用。该可选字段与错误码不影响现有 Go、TypeScript 请求。

配置中完全重复的条目由 Schema 拒绝。解析目录符号链接并补齐语言和入口文件后，CLI 在安装前合并根路径、入口文件、语言、构建系统和环境设置都相同的候选。不同环境路径是否等价、成员模块是否属于同一工作区，由支持包判断。

### 第一步，由支持包规划任务

给定工作区 `config/go.work` 使用 `../app`，只选 `app/run.go`。CLI 根据后缀选择需要启动的包，把规范化后的候选入口和去重文件列表交给它。候选入口包含这个包所需的原始环境配置。

CLI 为每个子进程设置独立的临时目录。若环境配置引用了 `TMPDIR`、`TEMP` 或 `TMP`，CLI 在对应入口的 `callerEnvironment` 中只传递被引用变量的原值。支持包在规划和分析时展开 `${NAME}`，优先读取这个字段，再读取继承的环境。字段中的空串表示变量不可用。这个字段仅用于本机子进程协议，不接受项目配置覆盖，不写入输出。

```json
{
  "protocol": 1,
  "operation": "plan",
  "projectRoot": "/work/demo",
  "projects": [
    {"root":"app","language":"go","projectFile":"go.mod"},
    {"root":"config","language":"go","projectFile":"go.work"}
  ],
  "files": ["app/run.go"]
}
```

Go 支持包解析工作区成员，合并重复的项目上下文，返回如下计划。索引从 0 开始，索引 1 选择工作区。

```json
{"protocol":1,"jobs":[{"projectIndex":1,"files":["app/run.go"]}]}
```

每个任务引用原始候选入口一次，不能添加新入口或改写环境。未指定文件时，规划和分析请求均省略 `files`。指定文件时，每个任务必须提供非空子集，所有任务恰好覆盖传入此包的文件一次。未选文件只参与绑定。环境路径不可用时，相应任务可设置 `environmentUnavailable: true`，CLI 记录该项目的缺口。计划输出上限为 16 MiB，图仍使用分段校验。

### 第二步，每个任务独立构图

CLI 复用原始入口，通过一个新进程发送分析请求。该请求沿用已有的 v1 结构，省略 `operation`。

```json
{
  "protocol": 1,
  "projectRoot": "/work/demo",
  "project": {"root":"config","language":"go","projectFile":"go.work"},
  "files": ["app/run.go"]
}
```

支持包负责选中文件的实际归属与构建条件，保留直接引用到的未展开声明。分析成功时仅向 stdout 写一张图并退出 0。失败时 stdout 为空，stderr 只写一份 `BuildError`，退出非零。不得在任一标准流混入日志。CLI 对每份图分别检查对象、引用端点、父链、文件范围和 UTF-16 坐标，再同步改写 ID、父 ID、关系端点、接收者和问题来源。不同任务间不按名字推断跨语言关系。

## 失败策略与验收

- 缺包、规划执行失败、项目分析失败分别报告 `environment`、`discovery`、`analysis` 阶段的覆盖缺口。其他独立项目仍可交付。所有任务失败时只返回错误。
- 正常分析完成的空项目可以返回没有对象、关系或问题的空图。只有问题、没有任何对象的结果只贡献诊断。所有任务都失败或只留下诊断时，CLI 返回 `analysis_failed`，stdout 为空。
- CLI 根据失败码或结构化问题字段生成提示。成功图中的 `issues[].message` 和失败时的 `BuildError.message` 均须满足 Schema，原文只供支持包内部排查。接入方应通过 `reason`、`stage`、`coverage` 和源码位置传递诊断语义。
- 按文件构图时，如果规划失败且该包有多个候选入口，CLI 无法确定文件归属，按共同根目录报告一次缺口。所有候选语言一致时附带该语言。这样不会将未选项目逐个标为失败。
- 配置或文件选择无效、摘要不匹配、计划越界、图契约损坏时中止整个构建。校验完成前 stdout 不输出任何图数据。
- [集成测试](../tests/test_registry.py)从不含分析器源码的目录构建 CLI，用真实 Go 支持包和[独立 Python 测试程序](../tests/fixtures/codegraph-sample.py)验证混合调度、缓存、文件选择、ID 冲突、错误隔离和非法计划。测试程序不在默认清单内，不提供 Python 源码分析功能。
