# CodeGraph

CodeGraph 把一份固定的项目源码构建成一张静态代码图。图中保留参数和局部变量的声明、可确定的静态类型、已知的类型实现关系，以及每个调用点的绑定结果或未解析原因。

**当前进度**　仓库已有接口草案和预期结果。Go 前端已在 Kubernetes 中做过局部验证，CodeGraph 分析器尚未实现。下一步是从[四个 Go 文件](examples/cross-file.md)生成并验证第一张图。详见[开发顺序与验收条件](docs/development-plan.md)。

## 对外接口 · v1 草案

```text
build({ projectRoot, configPath? }) → CodeGraph
```

只需指定项目根目录。构建期间源码、配置和依赖保持不变。成功只返回一张图，整体失败时报告 `BuildError`。接口不规定 CLI、HTTP 或 SDK，也不要求运行查询服务。

| 契约 | 用途 | 样例 |
| --- | --- | --- |
| [BuildRequest](schema/build-request.schema.json) | `projectRoot` 必填，`configPath` 可选 | [最小请求](examples/build-request.json) |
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

实现列表不能证明某次执行会进入哪个具体方法。只有静态绑定能确定的目标才进入调用关系。不能确定目标时保留位置和原因，写入 `issues`。

## 契约和验证

- [接口约定](docs/contract.md)说明项目发现、对象身份、关系方向、源码范围、分析缺口和失败行为。
- [术语表](GLOSSARY.md)和[跨文件示例](examples/cross-file.md)说明如何从同一张图追踪声明、类型和引用。
- [提案 01](proposals/01-object-relation/README.md)保留了最初的跨语言设计和[九门语言示例](proposals/01-object-relation/examples.md)。当前契约以本页链接的四份 Schema 和接口约定为准。
- [Go 分析器提案](proposals/go-analyzer/README.md)包含[架构图](proposals/go-analyzer/architecture.png)、[配置草案](proposals/go-analyzer/configuration-v2.schema.json)、[Kubernetes 验收基准](proposals/go-analyzer/kubernetes.md)和[版本与分发方案](proposals/go-analyzer/distribution.md)。方案待评审。

以下命令用 Python 检查 v1 Schema、已有 JSON 样例和跨对象约束。它只读取样例，不运行 Go 分析器。

```sh
uv run --with jsonschema python tests/test_contract.py
```
