# Go 版本兼容和语言支持包分发

[返回 Go 提案](README.md) · [Kubernetes 历史基准](kubernetes.md) · [CodeGraph Releases](https://github.com/XLCYun/CodeGraph/releases)

**按分析器和运行主机分发支持包，由项目环境提供 Go SDK。** 同一平台先提供一个 Go 分析器，兼容性用测试矩阵证明。用户可以在联网环境中下载一次，然后在离线环境反复构图。当前只生成本机开发制品，尚未发布到 GitHub。完整矩阵、发布清单和下载命令是发布计划。

### 开发版已经实现的部分

执行 `go run ./tools/build`，得到同版本的 CLI、Go 分析器和单文件压缩包。主程序已锁定这次构建的平台、版本、压缩包摘要和可执行程序摘要。它可以验证相邻程序、读取缓存、按需下载和离线复用。开发版通过[安装器测试](../../internal/pack/pack_test.go)验证下载流程，尚未验证真实 Release。详细顺序和上限见[统一入口](../../docs/cli.md)。

实际运行时只使用 PATH 选定的 SDK，`environment.goRoot` 可要求它与指定路径一致。当前分析器工程的依赖见 [go.mod](../../go.mod)。下文的多 SDK 选择和发布清单仍是后续方案。

## 1. 谁提供哪一部分 Go 环境

### 用户提供项目环境

用户或 CI 提供项目实际使用的 Go SDK、源码和依赖。构图时，[`go/packages` 的默认加载器](https://github.com/golang/tools/blob/v0.54.0/go/packages/golist.go) 调用该 SDK 的 `go list`，获得入选文件、包依赖和模块信息。标准库源码也来自这套 SDK。开发版由分析器逐包检查声明，复用同一次加载中的类型身份。用户无需安装编译 CodeGraph 时用的那一版 Go。

根据 [Go 工具链规则](https://go.dev/doc/toolchain)，对 Go 1.21 起的工具链，`go` 指令规定最低要求，`toolchain` 是建议版本。工作区的 `go` 版本要满足所有成员的要求。文件上的 `//go:build go1.N` 还可能改变该文件的语言版本和是否入选。

### CodeGraph 提供编译好的分析器

我们用 Go 编写适配器。构建时选用经过验证的较新稳定版 Go，其标准库提供 `go/parser`、`go/ast`、`go/token` 和 `go/types`。另外锁定 `golang.org/x/tools` 和 `golang.org/x/mod` 的版本。所需代码编入同一个可执行文件。各主机平台分别发布，用户无需逐个安装这些库，也无需按项目的 `go` 指令下载不同分析器。

**同一份分析器可按多种语言版本检查源码。** 例如用 Go 1.23.8 编译一个小程序，清空运行时的 `PATH`，用 `go/parser` 解析一次含有 `for i := range 3 { _ = i }` 的函数。对同一棵 AST，[`types.Config.GoVersion`](https://pkg.go.dev/go/types#Config) 设为 `go1.21` 时，类型检查报告需要 Go 1.22。设为 `go1.22` 和 `go1.23` 时均通过。对整数使用 `range` 是 [Go 1.22 新增的语言特性](https://go.dev/doc/go1.22)。实际项目由加载器传入模块信息，按 `TypesInfo.FileVersions` 核对各文件适用的规则。

这个实验没有加载外部依赖。旧源码通过检查后，仍需另测分析器与旧 SDK 的协作，包括 `go list` 参数、输出字段、标准库源码和平台文件选择。[Go 1 的兼容性承诺](https://go.dev/doc/go1compat) 主要针对源码。[gopls](https://go.dev/gopls/) 也分别说明可分析的源码版本和运行时支持的 Go 命令版本。CodeGraph 的兼容范围以自己的测试结果为准。

### 构图时如何选择和校验

1. 先检查显式 `environment.goRoot`，否则优先找与项目建议匹配的已安装 SDK，再考虑受信任的本地默认工具链。用选中的可执行文件读取 `go version` 和 `go env`。显式无效、低于硬性要求或与分析器不兼容时，报告 `missing_context`。建议版本缺失时可用满足要求且已验证的 SDK，记录实际选择和差异。
2. 固定 `GOTOOLCHAIN=local`，确认加载器与子进程调用同一个 SDK。禁止隐式切换和下载。用受控环境、独立构建缓存和只读源码执行，禁用外部 driver，不透传任意 `GOFLAGS`。分析器只执行安装端信任的工具。仓库给出的路径只用来选择已有受信 SDK。
3. 记录快照、实际 SDK、分析器版本、目标平台、tags、cgo、测试开关和依赖模式，作为独立的验收或 CI 记录。保持对外图结构不变，过滤路径及凭据。更高版本的 SDK 即使能解析老项目，也可能选中不同文件或标准库 API。
4. 新语法、新模块格式或过新的导出信息超出能力时，不用旧规则猜测。保留能确认的声明和关系。完全没有可信结果时返回 `analysis_failed`。不同 SDK 的独立入口分开加载，不跨加载批次比较类型对象。

### 首批兼容性矩阵

[Go 发布历史](https://go.dev/doc/devel/release)显示，2026-12-12 官方维护线为 Go 1.26 和 1.27。以下是候选测试组合，发布时应重新核对最新维护补丁。

| 组合 | 定位 | 通过条件 |
| --- | --- | --- |
| Go 1.27.5 编译前端，`x/tools v0.54.0`、`x/mod v0.44.0` | 候选发布构建。[x/tools 的 go.mod](https://github.com/golang/tools/blob/v0.54.0/go.mod) 声明最低 Go 1.26.0 并依赖该 x/mod 版本 | 用项目 SDK 1.26.12、1.27.5 分别跑加载、绑定、导出数据兼容和离线测试，逐项通过后标记支持 |
| 项目 `go` 指令为 1.18、1.21、1.22、1.23、1.24、1.25，使用受支持的新 SDK | 旧语言版本回归 | 检查泛型、循环变量、文件版本、别名和版本不允许的新语法。不得将通过结果外推到旧 SDK |
| 项目 SDK 1.23.8，前端 Go 1.23.8、`x/tools v0.26.0`、`x/mod v0.21.0` | 固定历史快照 | 已完成 Kubernetes 局部语义验证。还需对候选发布前端运行相同检查。历史环境不随包分发 |
| 超出已验证范围的 SDK 或 Go 预览版 | 兼容性探测 | CI 先验证。默认不宣称完整支持，必要时明确降级 |

例如 `go 1.22` 项目在 Go 1.27.5 下分析，仍按各文件适用的语言版本检查，但所见标准库来自 1.27.5。若团队要求原样复现 1.22 SDK，需提供该 SDK 并单独验证。只有一份前端无法覆盖确有需求的目标 SDK 时，才考虑额外维护旧版支持包。

## 2. 分发哪些包

建议在 `XLCYun/CodeGraph` 的 GitHub Releases 中按分析器分别打标签。第一批只发布 Go，后续按已有九门语言的分析器分组扩展。

| 支持包 ID | 语言 | 发布计划 |
| --- | --- | --- |
| `go` | Go | 首个候选 `analyzer-go-v0.1.0` |
| `typescript` | TypeScript、JavaScript | 共用 TypeScript 前端 |
| `clang` | C、C++ | 共用 Clang，按编译单元选择语言模式 |
| `java`、`python`、`rust`、`csharp` | 各自对应一门语言 | 各自发布，按工具链测试后声明平台与版本 |

一个支持包包含适配器程序、运行它所需且允许再分发的依赖、许可证和版本信息。Go 包只需提供编译好的程序及元数据。目标项目的 SDK、依赖、生成源码由使用方准备。CLI 已按需启动本地子进程，通过标准输入输出交换版本化请求和结果，不开放网络端口。

**包按运行主机选，源码按目标平台选。** 在 Apple Silicon Mac 上分析 Linux/amd64 项目，下载 `darwin_arm64`，项目选项为 `goos=linux`、`goarch=amd64`。首次计划以下六个构建目标，实际发布列表以各平台通过测试的清单为准。

| 主机 | CPU | 候选压缩包 |
| --- | --- | --- |
| macOS | amd64、arm64 | `codegraph-go_0.1.0_darwin_{amd64,arm64}.tar.gz` |
| Linux | amd64、arm64 | `codegraph-go_0.1.0_linux_{amd64,arm64}.tar.gz` |
| Windows | amd64、arm64 | `codegraph-go_0.1.0_windows_{amd64,arm64}.zip` |

## 3. GitHub 下载、校验与离线使用

正式发布时计划为每个标签附带 `manifest.json` 和通过验收的压缩包。清单由发布流程根据真实产物生成。它属于安装器，不放入用户的 `codegraph.json`。

| 清单字段 | 含义 |
| --- | --- |
| `id`、`version`、`languages` | 支持包 ID、精确版本和语言集合 |
| `protocolMajor`、`graphVersion`、`configurationVersions` | 与核心协商的内部协议、图契约和配置版本 |
| `builtWith`、`testedSDKs` | 实际前端构建版本和验证过的项目 SDK 列表 |
| `assets[]` | 每个制品的 `os`、`arch`、`name`、`size`、`sha256` 和压缩包内固定入口 `entrypoint` |

发布流程先在草稿中上传全部制品和清单，再发布为[不可变 Release](https://docs.github.com/en/code-security/how-tos/secure-your-supply-chain/secure-your-dependencies/verify-release-integrity)。安装端固定仓库和精确标签，从 [Release 资产](https://docs.github.com/en/rest/releases/assets)取得下载地址。内网可镜像经过验证的同一批文件。示例使用支持 [download](https://cli.github.com/manual/gh_release_download)、[verify](https://cli.github.com/manual/gh_release_verify) 和 [verify-asset](https://cli.github.com/manual/gh_release_verify-asset) 的 GitHub CLI，在新建的空目录执行。

```sh
set -eu
repo=XLCYun/CodeGraph
tag=analyzer-go-v0.1.0
asset=codegraph-go_0.1.0_darwin_arm64.tar.gz
gh release verify "$tag" --repo "$repo"
gh release download "$tag" --repo "$repo" --pattern manifest.json --pattern "$asset"
gh release verify-asset "$tag" manifest.json --repo "$repo"
gh release verify-asset "$tag" "$asset" --repo "$repo"
```

这是发布后的下载和来源验证示例。旧版本 `gh` 可能没有两个验证命令。不能跳过验证直接执行下载文件。也可在可信 CI 中先验证，离线传递清单、包及独立锁定的摘要。

安装器随后校验清单中的平台、协议、版本、文件大小和 SHA-256。拒绝绝对路径、越界路径和链接逃逸。先解压到临时目录，完成兼容性检查后原子切换到 `<cache>/codegraph/analyzers/go/0.1.0/darwin_arm64/<binary-sha256>/`。安装端锁定版本、平台和摘要，保留上一版供回滚。下载失败、校验失败或缺少主机制品时保留原安装，禁止悄悄更换版本。

CLI 在调度前查找已验证的支持包，缺失时默认按需下载，`--offline` 禁止下载。单项目没有可用分析器时返回 `analysis_failed`。多项目支持完成后，允许仅对受影响的项目报告 `missing_context`。验收需覆盖正常下载、摘要不符、错误架构、协议不兼容、断网复用和回滚。
