# CodeGraph

CodeGraph 把一份固定的项目源码构建成一张静态代码图。图中保留参数和局部变量的声明、可确定的静态类型、已知的类型实现关系，以及每个调用点的绑定结果或未解析原因。

**当前开发版**　统一 CLI 支持 Go、TypeScript、JavaScript 和 [Java](docs/java.md)。独立项目按各自的配置加载，最后交付一张图。[Kubernetes v1.32.0 全工作区验证](proposals/go-analyzer/kubernetes.md)覆盖 8,017 个普通 Go 文件，抽查了 15 个调用点。[Grafana v12.0.0 回归](docs/typescript.md#真实项目回归)在三个选中文件和整个 `grafana-data` 项目中复核同样的 6 个调用点。

**语言支持包**　[统一 CLI](cmd/codegraph) 负责发现、安装、调度和合图。[Go 分析器](analyzers/go)处理 Go 模块与工作区。[TypeScript 分析器](analyzers/typescript)使用同一套类型检查器处理 TypeScript 和 JavaScript。[Java 分析器](analyzers/java)用 javac 处理 Maven 和 Gradle 项目。各包通过[支持包接入协议](docs/analyzer-protocol.md)独立运行。当前公开的预发布版只含 Go。

## 快速开始

从 [Go 预发布版](https://github.com/XLCYun/CodeGraph/releases/tag/analyzer-go-v0.1.0-rc.1) 选择与运行主机匹配的 `codegraph_0.1.0-rc.1_<os>_<arch>` 压缩包。核对 SHA-256 后解压 CLI。首次在线执行会下载并校验该版本的 Go 分析器。后续可使用 `--offline`。离线机器也可以将同平台的 `codegraph-go` 解压到 CLI 旁边。详见[版本、校验和离线使用](proposals/go-analyzer/distribution.md)。

```sh
./codegraph build ./demo > graph.json
./codegraph build ./demo --offline > offline.json
```

### 从源码构建

要同时支持三门语言，使用本机 Go SDK、Python 3 和 curl 构建。首次构建会下载并核验固定版本的 Node.js 和 TypeScript。将 `bin/` 下的启动程序和资源目录配套使用。分析项目时无需另装 Node.js，项目依赖由使用者提供。

```sh
python3 tools/build_typescript.py --with-go
bin/codegraph build ./demo --offline > graph.json
```

默认发现 `go.work`、`go.mod`、`tsconfig.json` 和 `jsconfig.json`。可跨语言重复传入 `--file`，例如 `--file server/run.go --file web/index.ts`。[TypeScript 与 JavaScript 指南](docs/typescript.md)包含配置示例、绑定规则及当前限制。

### 构建 Java 支持包

使用 JDK 17 或 21，设置 `JAVA_HOME`。下方命令生成带有 Go 和 Java 的 CLI。如果已按上节构建 Go 和 TypeScript，可将 `--with-go` 替换为 `--registry dist/typescript/registry_$(go env GOHOSTOS)_$(go env GOHOSTARCH).json`，保留全部四门语言。

```sh
python3 tools/build_java.py --with-go
bin/codegraph build ./maven-project --offline > graph.json
```

分析 Gradle 项目需要本机 Gradle 和用户对该工作区的明确授权。缺少授权时 CLI 返回 `workspace_trust_required`。调用方确认后再添加 `--trust-workspace`。具体用法和限制见 [Java 指南](docs/java.md)。

### 只构建 Go 版本

在仓库根目录使用本机 Go SDK 构建。当前验证环境为 macOS ARM64、Go 1.23.8。首次构建 CodeGraph 需要取得本仓库的 Go 依赖。

```sh
go run ./tools/build
bin/codegraph build . --offline > graph.json
```

第二条命令分析 CodeGraph 自己，包括根模块和 Go 分析器模块。将 `.` 改为目标 Go 项目目录即可分析其他模块或工作区。调用方只需要执行 `codegraph`，将同次构建的 `codegraph-go` 保留在它旁边。本地构建的程序摘要可能与预发布版不同，两个程序应配套使用。目标项目的 Go SDK 和依赖由使用者提供。

```sh
bin/codegraph build ./demo --config ci.json --offline > demo-graph.json
```

`ci.json` 相对 `./demo` 解析。省略时先找项目根下的 `codegraph.json`，未显式选择入口时自动发现 `go.work` 和 `go.mod`。成功时 stdout 是一张图，非零退出时 stderr 是一份错误 JSON。大型项目可用 `--timeout 30m` 调整每个分析器进程的时限，默认 15 分钟。使用方先检查退出码，再检查成功结果中的 `issues`。配置示例、支持范围和下载策略见[统一入口](docs/cli.md)。

如需分别构建，以下两条命令可在不同步骤执行。第二步只需要 CLI 源码、公共依赖和来自可信构建的对应平台清单。

```sh
go run ./tools/build -analyzer-only
go run ./tools/build -cli-only -registry dist/registry.json
```

### 只分析指定文件

从当前分支构建后，重复使用 `--file` 指定相对项目根目录的源文件。已发布的 RC1 尚未包含这个选项。

```sh
bin/codegraph build . --file cmd/codegraph/main.go --file cmd/codegraph/config.go --offline > review.json
```

图中展开选中代码的声明、参数、局部变量和关系。若 `run.go` 调用 `save.go` 的 `Save()`，只选前者就能定位到 `Save` 的声明。再选上后者才会看到 `Save` 函数体中的调用。审查改动本身适合用这种[文件选择方式](docs/cli.md#按文件审查改动)。要查全项目有哪些调用方受到影响，应使用全量图。

## 对外接口 · v1 草案

```text
build({ projectRoot, configPath?, files? }) → CodeGraph
```

只需指定项目根目录。构建期间源码、配置和依赖保持不变。成功只返回一张图，整体失败时报告 `BuildError`。四份数据契约与调用方式独立。当前提供 CLI，查询由使用方在图上完成。

| 契约 | 用途 | 样例 |
| --- | --- | --- |
| [BuildRequest](schema/build-request.schema.json) | `projectRoot` 必填，`configPath` 和 `files` 可选 | [最小请求](examples/build-request.json) · [指定文件](examples/build-request-files.json) |
| [Configuration](schema/configuration.schema.json) | 可选的 `codegraph.json`，指定项目入口和已有环境。省略时自动发现 | [多项目配置](examples/codegraph.json) |
| [CodeGraph](schema/codegraph.schema.json) | 一份包含 `objects`、`relations`、`issues` 的 JSON | [跨文件图](examples/graph.json) · [部分分析结果](examples/partial-graph.json) |
| [BuildError](schema/build-error.schema.json) | 无法交付可信图时的错误码和说明 | [配置失败](examples/build-error.json) |

## 一次方法调用需要保留什么

```go
func Run(s Store) {
    s.Save()
    local := s
    local.Save()
}
```

**参数和局部变量始终保留。** `s` 和 `local` 都属于 `Run`，各有自己的 ID、声明位置和读取位置。即使两个变量具有相同的静态类型，也能从调用记录中分辨使用了哪一个。

| 要表达的事实 | 样例图如何表示 |
| --- | --- |
| `s` 是参数，`local` 是局部变量 | `kind` 分别为 `parameter`、`local_variable`，两个对象的 `parentId` 都是 `run` |
| `s` 的类型是 `Store` | `s → store`，语义为 `code.has_type`，带签名中 `Store` 的位置 |
| `local` 的类型也为 `Store` | `local → store`，同样是 `code.has_type`，类型由推断得到，没有直接的类型名位置 |
| `Disk` 和 `Memory` 都实现了 `Store` | 从 `store` 反查 `code.implements`，得到两个已确认的类型 |
| `Run` 两次调用了 `Store.Save` | 两条独立的 `call`，`receiverId` 分别为 `s` 和 `local` |

下面是 [run.go 示例](examples/cross-file.md)中第一次调用的完整记录。位置以示例文件为准。

```json
{
  "sourceId": "run",
  "kind": "call",
  "targetId": "storeSave",
  "receiverId": "s",
  "site": { "file": "run.go", "start": [3, 3], "end": [3, 7] }
}
```

对于指针接收者，`*Disk` 和 `Disk` 各有自己的 ID。通过 `go.element_type` 可从指针找到元素类型。若只有 `*Disk` 实现了接口，图中只给指针类型连出该实现关系。

实现列表不能证明某次执行会进入哪个具体方法。只有静态绑定能确定的目标才进入调用关系。不能确定目标时保留位置和原因，写入 `issues`。

## 契约和验证

- [接口约定](docs/contract.md)说明项目发现、对象身份、关系方向、源码范围、分析缺口和失败行为。
- [术语表](GLOSSARY.md)和[跨文件示例](examples/cross-file.md)说明如何从同一张图追踪声明、类型和引用。
- [提案 01](proposals/01-object-relation/README.md)保留了最初的跨语言设计和[九门语言示例](proposals/01-object-relation/examples.md)。当前契约以本页链接的四份 Schema 和接口约定为准。
- [Go 分析器提案](proposals/go-analyzer/README.md)包含[架构图](proposals/go-analyzer/architecture.png)、[配置草案](proposals/go-analyzer/configuration-v2.schema.json)、[Kubernetes 验收基准](proposals/go-analyzer/kubernetes.md)和[版本与分发方案](proposals/go-analyzer/distribution.md)。当前支持范围以[统一入口](docs/cli.md)为准。

[基础 CI](.github/workflows/tests.yml) 在 PR 创建、重新打开和更新时运行 Go 模块检查、`go vet`、Go 测试、真实 CLI 构图和 JSON 契约测试。相关改动会触发 [TypeScript 与 JavaScript 回归](.github/workflows/typescript.yml)，检查六种主机的安装、混合构图与 Grafana 绑定。[Java 回归](.github/workflows/java.yml)检查工作区信任、Maven 和 Gradle 的跨模块绑定、语言包安装与 MyBatis 的静态目标。合入目标为 `codex/rebuild` 或 `main` 的相关改动还会触发 [Kubernetes 回归](.github/workflows/go-kubernetes.yml)，在三套项目 SDK 上复核文件清单、选定包和单文件的语义绑定，并检查六个平台的候选制品。CI 不发布版本。

以下命令可在本地复核。CLI 测试会先构建两个配套程序。

```sh
go test ./...
go vet ./...
go -C analyzers/go test ./...
go -C analyzers/go vet ./...
uv run --with jsonschema python -m unittest discover -s tests -v
```

只检查 Schema 和文档样例时可以单独运行 `uv run --with jsonschema python tests/test_contract.py`。
