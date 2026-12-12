# 统一入口与语言支持包

## 调用方只运行一个命令

```sh
codegraph build <projectRoot> [--config <file>] [--offline]
```

选用 Go 编写统一 CLI。命令行能被终端、CI 和其他语言以相同方式调用，调用方只需读写 CLI 的标准流。无需启动常驻服务。后续 SDK 可以封装这条命令。主程序不链接各语言的解析器。

- `projectRoot` 是必填目录，按调用方工作目录解析。`--config` 对应 `BuildRequest.configPath`，相对路径以项目根为准。省略时读取根目录的 `codegraph.json`，文件不存在则自动发现入口。
- `--offline` 是调用方的安装策略，不写入项目配置。只使用本机已有的匹配支持包。默认按需下载的范围只有 CodeGraph 官方分析器。项目 SDK 和依赖仍由用户提供。
- 用重定向保存结果，例如 `codegraph build ./demo --config ci.json > graph.json`。调用方应先检查退出码，再解析对应的输出流。

| 退出码 | stdout | stderr |
| --- | --- | --- |
| 0 | 恰好一份 [CodeGraph](../schema/codegraph.schema.json)，含 `issues` 也适用 | 空 |
| 2 | 空 | 一份 [BuildError](../schema/build-error.schema.json)，请求、根目录或配置无效 |
| 1 | 空 | 一份 `BuildError`，无法取得可信图或结果无效 |

## 当前的 Go 输入范围

默认入口是根目录的 `go.mod`。指定 `projects` 时只接收一个项目。若共同根目录为 `/work/demo`，模块在 `backend`，调用方可把下列内容写入 `/work/demo/ci.json`，执行 `codegraph build /work/demo --config ci.json`。

```json
{
  "version": 1,
  "projects": [
    {"root": "backend", "language": "go", "projectFile": "go.mod"}
  ]
}
```

- 默认发现遇到同目录的 `go.work` 时会提示尚未支持。只有显式指定 `go.mod` 才单独加载该模块。首版不递归发现其他模块。
- 本机 PATH 选择项目 SDK。配置中可用 `environment.goRoot` 核对这套 SDK，用 `environment.goModCache` 指定已有模块缓存。环境路径相对项目入口目录解析，支持 `${NAME}`。不运行项目指定的程序，不自动更换 SDK。
- 只处理 `./...` 选中的普通包，固定 `GOWORK=off`、`GOTOOLCHAIN=local`、`CGO_ENABLED=0`、`-mod=readonly`，排除测试、cgo 和 vendor 模式。使用临时副本隔离模块文件和校验和写入。Go 仍会使用本机编译缓存。用户需要事先准备项目的 Go SDK 和依赖。
- 参数、局部变量和类型分别入图。针对具名值类型，用传参和赋值等实际使用位置验证接口实现。暂不展开所有复合类型，也不将 `*Disk` 的实现推给 `Disk`。动态调用、缺少依赖和歧义分别有诊断。无可分析的包时整体失败。
- 现阶段子进程最多运行 2 分钟，图的 JSON 上限为 64 MiB，错误流上限为 16 KiB。完整读取并校验后才向调用方写图。更大项目需要另测内存和传输方式。

## 责任分工

1. 主程序解析请求，校验 v1 配置和入口范围，以项目格式选择分析器。项目配置不能指定下载网址、可执行程序或命令参数。
2. 安装器按主机系统和 CPU 查找本次构建锁定的可执行文件。先检查与主程序一起安装的文件，再检查用户缓存，最后按策略访问 GitHub Releases。校验失败不得启动该文件。
3. 主程序直接启动语言包里的可执行文件，通过标准输入交付一次请求。包加载和符号绑定由该进程完成。分析器只读取目标项目，不下载项目工具链或安装依赖。
4. 主程序等子进程退出，校验返回值、Schema 和对象引用。确认结果完整后才将图写入 stdout。协议不匹配、进程中断或输出损坏时不转发半张图。

## 子进程协议 v1

一个分析器进程只处理一次请求。stdin 为一份 UTF-8 JSON，以 EOF 结束。下面是单个 Go 模块的内部请求。`projectRoot` 为规范化的绝对路径，`project.root` 相对它解析。项目字段来自公共核心已验证的配置或自动发现的入口。

```json
{
  "protocol": 1,
  "projectRoot": "/work/demo",
  "project": {"root": ".", "language": "go", "projectFile": "go.mod"}
}
```

成功时，子进程以 0 退出，stdout 为一份满足 v1 Schema 的图，路径相对 `projectRoot`。协议主版本由分析器检查。失败时非零退出，stderr 输出 `BuildError`。主程序不直接透传未经验证的日志、绝对路径或环境变量。普通源码错误尽量记在图的 `issues`。单项目直接交付校验过的图，多项目合并时需要同步重映射归属、关系端点、接收者和问题来源。

## 缺少语言支持包时

`codegraph-go` 是 CodeGraph 提供的 Go 静态分析器。主程序不内置 Go 解析器，首次只安装主程序的用户可能没有这个配套程序。它与项目所需的 `go` 命令、标准库和第三方依赖分开管理。

运行 `go run ./tools/build` 会在 `bin/` 写入两个程序，在 `dist/` 写入当前主机的语言包，并将支持包和可执行文件的 SHA-256 固定到 CLI 中。直接单独编译主程序会缺少校验数据。发布前请使用同一次构建的两个文件。

1. CLI 先校验同目录的程序，再查看用户缓存中的 `codegraph/analyzers/go/0.1.0/<os>_<arch>/<binary-sha256>/`。本地文件被篡改时拒绝启动。
2. 两处都没有时，默认从 [GitHub Releases](https://github.com/XLCYun/CodeGraph/releases) 的精确标签 `analyzer-go-v0.1.0` 获取主机对应的制品。`--offline` 跳过下载并返回 `analysis_failed`。仓库配置不能更改下载地址。下载超时 1 分钟。
3. 校验压缩包摘要、唯一的普通文件及其名称、程序摘要。压缩包限 64 MiB，程序限 128 MiB。校验通过后原子写入缓存，再启动。下载、校验或安装失败时保留原包。当前未发布真实 Release，下载测试用模拟 HTTP 响应。

## 交付顺序

[四文件对照测试](../examples/cross-file.md)已经走通 CLI 与独立 Go 子进程。接下来按[开发计划](development-plan.md)扩展绑定和多模块支持，完整的[兼容性与发布矩阵](../proposals/go-analyzer/distribution.md)需单独验证。
