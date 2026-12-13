# 统一入口与语言支持包

## 调用方只运行一个命令

```sh
codegraph build <projectRoot> [--config <file>] [--file <path>]... [--offline] [--trust-workspace] [--timeout <duration>]
```

选用 Go 编写统一 CLI。命令行能被终端、CI 和其他语言以相同方式调用，调用方只需读写 CLI 的标准流。无需启动常驻服务。后续 SDK 可以封装这条命令。主程序不链接各语言的解析器。

- `projectRoot` 是必填目录，按调用方工作目录解析。`--config` 对应 `BuildRequest.configPath`，相对路径以项目根为准。省略时读取根目录的 `codegraph.json`，文件不存在则自动发现入口。
- `--file` 对应本次请求的 `BuildRequest.files`，可重复指定。省略时展开所选项目的全部普通源码。
- `--trust-workspace` 表示调用方已取得用户对本次工作区的信任确认。选择 Gradle 时必须传入。其他语言和 Maven 不需要此参数。
- `--offline` 是调用方的安装策略，不写入项目配置。只使用本机已有的匹配支持包。默认按需下载的范围只有 CodeGraph 官方分析器。项目 SDK 和依赖仍由用户提供。
- `--timeout` 限制每个分析器子进程的运行时间，默认 `15m`，也可写成 `--timeout=90s`。使用带单位的正时长。下载、主程序校验及向调用方写出结果的时间另计。调用方需要限制整条命令时，应同时设置作业时限。
- 用重定向保存结果，例如 `codegraph build ./demo --config ci.json > graph.json`。调用方应先检查退出码，再解析对应的输出流。

| 退出码 | stdout | stderr |
| --- | --- | --- |
| 0 | 恰好一份 [CodeGraph](../schema/codegraph.schema.json)，含 `issues` 也适用 | 空 |
| 2 | 空 | 一份 [BuildError](../schema/build-error.schema.json)，请求、根目录或配置无效，或需要信任确认 |
| 1 | 空 | 一份 `BuildError`，无法取得可信图或结果无效 |

## 应用如何处理工作区信任

应用首次调用时省略 `--trust-workspace`。如果退出码为 2 且 stderr 中的 `code` 为 `workspace_trust_required`，应用应向用户显示项目路径，说明 Gradle 可以执行工作区内的构建脚本。用户同意后，对同一工作区、同一份配置和文件列表补充 `--trust-workspace` 重试。用户拒绝时停止。CLI 自身不读终端输入、不记住选择。`--offline` 只约束语言包安装，无法隔离脚本。

```sh
codegraph build ./gradle-demo --offline
# 仅在用户确认信任 ./gradle-demo 后重试
codegraph build ./gradle-demo --offline --trust-workspace
```

这项授权不能写入 `codegraph.json`，也不能通过环境变量授予。缺少授权时，即使其他语言可以成功分析，也不返回部分图。详见 [Java 支持范围](java.md)。

## 按文件审查改动

以下示例使用当前分支的 CLI 和 Go 分析器。先在 CodeGraph 仓库运行 `go run ./tools/build`，两个程序配套使用。公开的 RC1 尚不支持文件选择。

```sh
bin/codegraph build ./demo --file run.go --offline > review.json
bin/codegraph build ./demo --file run.go --file=save.go --offline > review-both.json
```

假设三个文件中的函数依次调用，`run.go` 的 `Run` 调用 `save.go` 的 `Save`，后者调用 `next.go` 的 `Next`。

| 选择 | 展开的函数 | 调用关系 | 只保留声明的目标 |
| --- | --- | --- | --- |
| `run.go` | `Run` | `Run → Save` | `Save` |
| `run.go` 和 `save.go` | `Run`、`Save` | `Run → Save`、`Save → Next` | `Next` |

- 路径相对 `projectRoot`，可跨包、模块和工作区，重复路径自动去重。CLI 接受开头的 `./`，转成规范相对路径后发送给支持包。路径中的空段、`.`、`..` 或结尾的斜杠均无效。配置中的项目范围依然有效。CLI 只启动包含所选文件的项目入口。Go 工具链只以对应包为加载入口，仍读取同包文件及依赖，以便确定类型、接收者和调用目标。
- 只从选中文件提取带源码位置的关系和诊断。对直接涉及的其他项目内声明及其必要的父对象，保留名称位置和 `parentId`，用 `extensions["code.declaration_only"] = true` 标识。它们没有展开的函数体和局部变量。类型检查仍可提供选中代码能证明的结构关系，缺失的必要上下文仍可产生项目级问题。
- 文件选择适合检查改动代码使用了什么。它不搜索其他文件里的调用方。审查公共接口变更时，需用全量图反查调用方。调用方自行提供当前快照里的文件列表，CLI 不读取 Git diff。
- 传入所选项目的普通源码文件。绝对路径、`..`、越界链接、目录和被构建条件排除的文件会导致 `invalid_request`，退出码为 2。Go 当前排除测试文件和 vendor，TypeScript 与 JavaScript 遵循编译器项目范围，Java 当前处理主源码。CI 从变更清单取值时要过滤已删除文件和不符合构建条件的文件。清单为空时跳过任务，省略所有 `--file` 会触发全量分析。

## TypeScript 和 JavaScript 输入

使用 `python3 tools/build_typescript.py --with-go` 构建混合版。按 `tsconfig.json`、`jsconfig.json` 的顺序发现入口。共享的支持包加载本地配置、项目引用和已有类型声明。参见[配置、源码范围与语义](typescript.md)。同一次调用可选择多个包的源码。

```sh
bin/codegraph build ./demo --offline --file server/run.go --file web/index.ts --file web/helper.js
```

## 当前的 Go 输入范围

可以把多个仓库放在同一个 `projectRoot` 下。省略配置时，CLI 递归发现 Go 入口。进入含 `go.work` 的目录后，按该工作区的 `use` 选择成员，不再把其下的其他模块自动加入图。没有工作区时，发现的各个 `go.mod` 分别加载。自动发现跳过以 `.` 或 `_` 开头的目录、`vendor`、`node_modules`、`testdata` 和目录符号链接。

下面的配置只分析一个工作区和一个独立模块。将其放在共同根目录的 `ci.json` 中，执行 `codegraph build . --config ci.json --offline`。

```json
{
  "version": 1,
  "projects": [
    {"root": "services", "language": "go", "projectFile": "go.work"},
    {"root": "tools", "language": "go", "projectFile": "go.mod"}
  ]
}
```

- 同一工作区的成员一次加载，保留跨仓库绑定。显式选择 `go.mod` 可以独立分析该模块。重复发现工作区成员时按工作区去重。两个工作区争用同一成员、同一入口的环境设置互斥或显式入口越界会返回 `invalid_configuration`。
- 本机 PATH 选择项目 SDK。配置中可用 `environment.goRoot` 核对这套 SDK，用 `environment.goModCache` 指定已有模块缓存。环境路径相对各项目入口目录解析，支持 `${NAME}`。不运行项目指定的程序，不自动更换 SDK。
- 只处理当前 `GOOS`、`GOARCH` 选中的普通包，固定 `GOTOOLCHAIN=local`、`CGO_ENABLED=0`。不加载测试变体，不透传 `GOFLAGS`。Go SDK 按项目规则使用 vendor 或已有依赖。单模块使用临时模块文件并设置 `GOWORK=off`，工作区使用显式的临时 `go.work` 和校验和副本。工作区的 vendor 需要本机允许创建临时目录符号链接。Go 仍会使用本机编译缓存。
- 参数、局部变量和类型分别入图。指针和泛型实例按 Go 类型身份复用。只从传参、赋值、返回和转换等实际用法验证接口实现，不枚举所有类型组合。见[类型语义和限制](../proposals/go-analyzer/README.md)。
- 独立项目分别启动进程，局部 ID 只在本次加载内有效。合并时同步改写父对象、关系两端、接收者和问题来源。某个独立项目失败时，其他项目可交付，失败项目有 `coverage: "none"`。同一工作区内缺依赖时尽量将 `partial` 定位到受影响的模块。若外部包的声明依赖缺失，直接使用该外部包的模块会报告 `missing_context`，可确认的调用仍然保留。工作区本身无效时，整个入口可能失败。所有入口均无结果时返回 `analysis_failed`。

## 大图交付和资源要求

1. Go 分析器按导入依赖顺序处理包，将对象、关系、问题分别暂存到三个临时文件。完成后组成一份 v1 JSON。CLI 把分析器的 stdout 写到私有临时文件，stderr 仍限制为 16 KiB。
2. 分析器正常退出后，CLI 分批校验每条记录的 Schema。按输入顺序登记引用，检查 ID、父链、重复关系、文件和 UTF-16 位置。允许引用稍后声明的对象。图的 JSON 已取消 64 MiB 限制。内存仍随对象数、关系数、源码行数和最大单条记录增长。
3. CLI 根据已校验的原因和问题类别生成诊断文本，保留位置和覆盖信息。单项目保留原 ID，多个项目分别校验并用独立前缀重映射 ID。结果分段暂存，全部检查通过后再输出一张图。分析器超时按该入口失败处理。任一结果违反契约，整次构建返回 `invalid_graph`。中断或终止整个 CLI 时停止分析。输出开始前失败时 stdout 为空。重定向目标空间不足或管道在传输期间断开，调用方应丢弃已写出的字节。

以 [Kubernetes 全工作区](../proposals/go-analyzer/kubernetes.md) 为例，单项目图约 556 MiB。分析器的分段文件和 CLI 接收的图会短暂共存，临时目录建议预留图大小两倍以上的空间，另计最终输出、工具链临时文件及缓存。多项目还要为已合并的记录预留空间。正常返回、校验失败或取消时会清理本次临时文件。强制杀死主进程或系统崩溃可能留下临时文件。

## 责任分工

1. 主程序解析请求，校验 v1 配置和入口范围，以项目格式选择分析器。项目配置不能指定下载网址、可执行程序或命令参数。
2. 安装器按主机系统和 CPU 查找本次构建锁定的可执行文件。先检查与主程序一起安装的文件，再检查用户缓存，最后按策略访问 GitHub Releases。校验失败不得启动该文件。
3. 主程序直接启动语言包里的可执行文件，通过标准输入交付一次请求。包加载和符号绑定由该进程完成。分析器不下载项目工具链或安装依赖。读取 Gradle 模型需要显式授权，项目脚本可能在配置阶段写入文件。
4. 主程序等子进程退出，校验返回值、Schema 和对象引用。确认结果完整后才将图写入 stdout。协议不匹配、进程中断或输出损坏时不转发半张图。

## 子进程协议 v1

CLI 从构建时嵌入的[平台注册清单](../schema/protocol/registry.schema.json)发现候选项目。按文件构图时，只安装和启动与选定文件匹配的包。每个包先处理一次 `operation: "plan"` 请求，再按计划启动一个或多个分析进程。完整输入输出及混合项目的错误隔离见[语言支持包接入协议](analyzer-protocol.md)。

一个分析器进程只处理一次请求。stdin 为一份 UTF-8 JSON，以 EOF 结束。下面是单个 Go 模块的内部请求。`projectRoot` 为规范化的绝对路径，`project.root` 相对它解析。项目字段来自公共核心已验证的配置或自动发现的入口。

```json
{
  "protocol": 1,
  "projectRoot": "/work/demo",
  "files": ["run.go"],
  "project": {"root": ".", "language": "go", "projectFile": "go.mod"}
}
```

`files` 可省略，提供时必须为非空列表。支持包确定文件归属，CLI 校验计划后按入口分组发送，各组路径仍然相对共同的 `projectRoot`。CLI 校验图时拒绝未选文件中的引用点、问题位置及没有声明标记的范围外源码对象。

分析成功时，子进程以 0 退出，stdout 为一份满足 v1 Schema 的图，路径相对 `projectRoot`。协议主版本由分析器检查。失败时非零退出，stderr 输出 `BuildError`。主程序不转发子进程的错误说明或 `issues[].message` 原文，避免带出本机路径或环境变量值。普通源码错误尽量记在图的 `issues`。每个项目在自己的 ID 范围内校验，合并时保持引用的一一对应。

## 缺少语言支持包时

`codegraph-go` 是 CodeGraph 提供的 Go 静态分析器。主程序不内置 Go 解析器，首次只安装主程序的用户可能没有这个配套程序。它与项目所需的 `go` 命令、标准库和第三方依赖分开管理。

运行 `go run ./tools/build` 会在 `bin/` 写入两个程序，在 `dist/` 写入当前主机的语言包，并将支持包和可执行文件的 SHA-256 固定到 CLI 中。直接单独编译主程序会缺少校验数据。本地开发请使用同一次构建的两个文件。预发布版 CLI 锁定了对应平台的线上制品。

1. CLI 先校验同目录的程序和资源，再按[清单与缓存规则](analyzer-protocol.md#构建和安装)查看用户缓存。文件被篡改时拒绝启动。
2. 两处都没有时，默认从 [GitHub Releases](https://github.com/XLCYun/CodeGraph/releases) 的精确标签 `analyzer-<id>-v<version>` 获取主机对应的制品。开发包尚未发布，本地请配套构建。`--offline` 跳过下载，其他包能产出结果时报告缺口，全部不可用时返回 `analysis_failed`。仓库配置不能更改下载地址。下载超时 1 分钟。
3. 下载时将归档流式写入临时文件并计算 SHA-256。核对成功后逐文件解压和校验，在同一文件系统内原子安装整个目录。没有固定的归档或程序大小上限。安装期间需留出归档与解压文件同时存在的磁盘空间。公开 Go 版的复核方式见[分发文档](../proposals/go-analyzer/distribution.md)。

## 交付顺序

[四文件对照测试](../examples/cross-file.md)已经走通 CLI 与独立 Go 子进程。大图已通过 Kubernetes 全工作区验证。[Go 预发布版](../proposals/go-analyzer/distribution.md)已在六种主机上验证安装。[混合构图测试](../tests/test_typescript.py)使用真实 Go、TypeScript 和 JavaScript 源码。后续安排见[开发计划](development-plan.md)。
