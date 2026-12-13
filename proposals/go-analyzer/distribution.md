# Go 版本兼容和语言支持包分发

[返回 Go 提案](README.md) · [Kubernetes 历史基准](kubernetes.md) · [CodeGraph Releases](https://github.com/XLCYun/CodeGraph/releases)

**按分析器和运行主机分发支持包，由项目环境提供 Go SDK。** 同一平台先提供一个 Go 分析器，兼容性用测试矩阵证明。用户可以在联网环境中下载一次，然后在离线环境反复构图。预发布版提供六种主机平台的 CLI 和 Go 分析器。

### 开发版已经实现的部分

执行 `go run ./tools/build`，得到配套的 CLI、Go 分析器和 Go 归档。主程序已锁定这次构建的平台、版本、压缩包摘要和可执行程序摘要。它可以验证相邻程序、读取缓存、按需下载和离线复用。[安装器测试](../../internal/pack/pack_test.go)覆盖拒绝篡改的制品和缓存。其他语言可随包提供运行时与库文件，见[接入协议](../../docs/analyzer-protocol.md)。

实际运行时只使用 PATH 选定的 SDK，`environment.goRoot` 可要求它与指定路径一致。当前开发构建的分析器依赖见 [analyzers/go/go.mod](../../analyzers/go/go.mod)，预发布构建另见 [analyzers/go/release.mod](../../analyzers/go/release.mod)。同一次命令使用 PATH 中的一套 SDK。多个 SDK 自动选择仍是后续方案。

## 1. 谁提供哪一部分 Go 环境

### 用户提供项目环境

用户或 CI 提供项目实际使用的 Go SDK、源码和依赖。构图时，[`go/packages` 的默认加载器](https://github.com/golang/tools/blob/v0.54.0/go/packages/golist.go) 调用该 SDK 的 `go list`，获得入选文件、包依赖和模块信息。标准库源码也来自这套 SDK。开发版由分析器逐包检查声明，复用同一次加载中的类型身份。用户无需安装编译 CodeGraph 时用的那一版 Go。

根据 [Go 工具链规则](https://go.dev/doc/toolchain)，对 Go 1.21 起的工具链，`go` 指令规定最低要求，`toolchain` 是建议版本。工作区的 `go` 版本要满足所有成员的要求。文件上的 `//go:build go1.N` 还可能改变该文件的语言版本和是否入选。

### CodeGraph 提供编译好的分析器

我们用 Go 编写适配器。构建时选用经过验证的较新稳定版 Go，其标准库提供 `go/parser`、`go/ast`、`go/token` 和 `go/types`。另外锁定 `golang.org/x/tools` 和 `golang.org/x/mod` 的版本。所需代码编入同一个可执行文件。各主机平台分别发布，用户无需逐个安装这些库，也无需按项目的 `go` 指令下载不同分析器。

**同一份分析器可按多种语言版本检查源码。** 例如用 Go 1.23.8 编译一个小程序，清空运行时的 `PATH`，用 `go/parser` 解析一次含有 `for i := range 3 { _ = i }` 的函数。对同一棵 AST，[`types.Config.GoVersion`](https://pkg.go.dev/go/types#Config) 设为 `go1.21` 时，类型检查报告需要 Go 1.22。设为 `go1.22` 和 `go1.23` 时均通过。对整数使用 `range` 是 [Go 1.22 新增的语言特性](https://go.dev/doc/go1.22)。实际项目由加载器传入模块信息，按 `TypesInfo.FileVersions` 核对各文件适用的规则。

这个实验没有加载外部依赖。旧源码通过检查后，仍需另测分析器与旧 SDK 的协作，包括 `go list` 参数、输出字段、标准库源码和平台文件选择。[Go 1 的兼容性承诺](https://go.dev/doc/go1compat) 主要针对源码。[gopls](https://go.dev/gopls/) 也分别说明可分析的源码版本和运行时支持的 Go 命令版本。CodeGraph 的兼容范围以自己的测试结果为准。

### 多 SDK 自动选择方案（待评审）

1. 先检查显式 `environment.goRoot`，否则优先找与项目建议匹配的已安装 SDK，再考虑受信任的本地默认工具链。用选中的可执行文件读取 `go version` 和 `go env`。显式无效、低于硬性要求或与分析器不兼容时，报告 `missing_context`。建议版本缺失时可用满足要求且已验证的 SDK，记录实际选择和差异。
2. 固定 `GOTOOLCHAIN=local`，确认加载器与子进程调用同一个 SDK。禁止隐式切换和下载。用受控环境、独立构建缓存和只读源码执行，禁用外部 driver，不透传任意 `GOFLAGS`。分析器只执行安装端信任的工具。仓库给出的路径只用来选择已有受信 SDK。
3. 记录快照、实际 SDK、分析器版本、目标平台、tags、cgo、测试开关和依赖模式，作为独立的验收或 CI 记录。保持对外图结构不变，过滤路径及凭据。更高版本的 SDK 即使能解析老项目，也可能选中不同文件或标准库 API。
4. 新语法、新模块格式或过新的导出信息超出能力时，不用旧规则猜测。保留能确认的声明和关系。完全没有可信结果时返回 `analysis_failed`。不同 SDK 的独立入口分开加载，不跨加载批次比较类型对象。

### 首批兼容性实测

统一 CLI 使用[根模块](../../go.mod)，Go 分析器使用[独立模块](../../analyzers/go/go.mod)。发布构建使用 Go 1.27.5 和独立的 [analyzers/go/release.mod](../../analyzers/go/release.mod)，锁定 `x/tools v0.54.0` 和 `x/mod v0.44.0`。本地 Go 1.23.8 编译的分析器遇到较新的模块语言版本可能报告 `missing_context`。更新项目 SDK 无法替换分析器中编译好的语法和类型检查库。

在 macOS ARM64 上用同一份候选程序分别加载下列项目 SDK。SDK 来自本机或 [Go 官方下载清单](https://go.dev/dl/)，下载归档按官方 SHA-256 核验。分析期间固定 `GOTOOLCHAIN=local`。

| 项目 SDK | 样例覆盖 |
| --- | --- |
| 1.18.10、1.19.13、1.20.14、1.21.13 | `go.work` 双模块、跨包泛型函数、标准库调用、项目文件未被改写 |
| 1.22.12、1.23.8 | 上述检查，加上整数 `range` 在 `go 1.21` 和 `go 1.22` 的正反例 |
| 1.24.13、1.25.14、1.26.12、1.27.5 | 上述检查，加上从 `go 1.24` 开始的泛型类型别名 |

每套 SDK 从 `go 1.18` 测到自身对应的语言版本，总计 55 组正例和 6 组反例。详细记录见制品 `compatibility.json`。这组测试只覆盖所列平台和样例。Kubernetes v1.32.0 另用 Go 1.23.8、1.26.12 和 1.27.5 验证文件清单和选定绑定。仅 Go 1.23.8 执行本轮全工作区对比。

## 2. 分发哪些包

`XLCYun/CodeGraph` 的 GitHub Releases 按分析器分别打标签。第一批只发布 Go，后续按已有九门语言的分析器分组扩展。

| 支持包 ID | 语言 | 发布计划 |
| --- | --- | --- |
| `go` | Go | 首个候选 `analyzer-go-v0.1.0-rc.1` |
| `typescript` | TypeScript、JavaScript | 共用 TypeScript 前端 |
| `clang` | C、C++ | 共用 Clang，按编译单元选择语言模式 |
| `java`、`python`、`rust`、`csharp` | 各自对应一门语言 | 各自发布，按工具链测试后声明平台与版本 |

每个 Go 压缩包只含一个编译好的程序。版本清单和第三方许可作为独立附件发布。目标项目的 SDK、依赖、生成源码由使用方准备。CLI 已按需启动本地子进程，通过标准输入输出交换版本化请求和结果，不开放网络端口。

**包按运行主机选，源码按目标平台选。** 在 Apple Silicon Mac 上分析 Linux/amd64 项目，下载 `darwin_arm64`，构图命令设置环境变量 `GOOS=linux GOARCH=amd64`。下表是本次打包目标。CLI 的文件名去掉分析器包名中的 `-go`。

| 主机 | CPU | 分析器压缩包 |
| --- | --- | --- |
| macOS | amd64、arm64 | `codegraph-go_0.1.0-rc.1_darwin_{amd64,arm64}.tar.gz` |
| Linux | amd64、arm64 | `codegraph-go_0.1.0-rc.1_linux_{amd64,arm64}.tar.gz` |
| Windows | amd64、arm64 | `codegraph-go_0.1.0-rc.1_windows_{amd64,arm64}.zip` |

2026-12-13，[六个平台的原生安装验证](https://github.com/XLCYun/CodeGraph/actions/runs/48995698486)全部通过。每台主机运行对应的公开 CLI 和 Go 1.26.12，验证空缓存、自动下载、跨文件调用、离线复用和缓存篡改拒绝。完整的 10 套 SDK 矩阵仅在 macOS ARM64 上运行。

## 3. GitHub 下载、校验与离线使用

从 [GitHub Releases](https://github.com/XLCYun/CodeGraph/releases/tag/analyzer-go-v0.1.0-rc.1) 获取 CLI。以 macOS ARM64 为例，在空目录执行以下命令。校验所需的 SHA-256 来自项目中独立保存的同版本 [SHA256SUMS](../../releases/analyzer-go-v0.1.0-rc.1/SHA256SUMS)。

```sh
set -eu
tag=analyzer-go-v0.1.0-rc.1
asset=codegraph_0.1.0-rc.1_darwin_arm64.tar.gz
gh release download "$tag" --repo XLCYun/CodeGraph --pattern "$asset"
grep -F "  $asset" "/path/to/CodeGraph/releases/$tag/SHA256SUMS" | shasum -a 256 -c -
tar -xzf "$asset"
./codegraph build /path/to/project > graph.json
./codegraph build /path/to/project --offline > offline.json
```

CLI 固定同一平台分析器的归档摘要和二进制摘要。缓存目录包含版本、平台和二进制摘要，`--offline` 禁止网络下载。不同版本的缓存各自保留。回退时要同时切回匹配的 CLI 和分析器。项目配置不能更改下载地址。实际查找顺序和错误行为见[统一入口](../../docs/cli.md)。

`manifest.json` 记录源提交、构建工具链、验证 SDK、主机、协议、归档名、入口和两层摘要。CLI 和分析器归档各包含一个可执行文件。依赖许可随 `THIRD_PARTY_NOTICES.txt` 提供。清单供使用方核对，下载器使用 CLI 构建时嵌入的摘要。

## 4. 复现构建与验证

开发分支的候选版本使用 `0.1.0-rc.2`。六组制品各有一份 `registry_<os>_<arch>.json`，与归档一起校验。下列命令不会上传制品。公开 RC1 的实测数据和下载示例沿用上节的版本。开发时可按[接入协议](../../docs/analyzer-protocol.md)单独打包分析器或只构建 CLI。

在干净的源码检出目录将 Go 1.27.5 放到 PATH 首位。下例在 macOS ARM64 上执行。项目 SDK 参数为本机已准备好的 `go` 可执行文件路径，按需传入多套。

```sh
set -eu
export GOWORK=off GOTOOLCHAIN=local
tag=analyzer-go-v0.1.0-rc.2
go run ./tools/build -release
python3 tools/verify_sdks.py "bin/$tag/darwin_arm64/codegraph" /path/to/sdk/bin/go --report dist/sdk-report.json
go run ./tools/build -release -sdk-report dist/sdk-report.json
python3 tools/verify_release.py "dist/$tag/SHA256SUMS"
```

[构建脚本](../../tools/build/release.go)只接受匹配当前分析器摘要的 SDK 记录。发布目录为 `dist/<tag>/`。选择发布提交，将该目录的文件上传到草稿，回读核对后公开预发布。制品公开后运行下列检查，独立的摘要文件随验证提交保存。

```sh
python3 tools/verify_release.py "releases/$tag/SHA256SUMS" --public darwin_arm64
```

[复核脚本](../../tools/verify_release.py)下载并验证公开 CLI，在隔离缓存中依次检查离线缺包、匿名下载、跨文件调用、缓存摘要、离线复用和篡改拒绝。验证过程只改写本次测试专用的缓存。
