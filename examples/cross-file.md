# 从参数找到类型、实现和调用点

[样例图](graph.json)对应同一个 Go 包的四个源文件。最后一个调用故意拼错，用来验证单处错误不会影响已确认的关系。行首缩进均为一个制表符。

## 构建输入

将以下五个文件放在同一个临时目录，调用方以该目录为工作目录。构建请求为 `{"projectRoot":"."}`，不提供 `codegraph.json`。示例模块无第三方依赖。

`go.mod`

```go.mod
module example.org/codegraph/crossfile

go 1.23.0
```

`store.go`

```go
package app

type Store interface{ Save() }
```

`disk.go`

```go
package app

type Disk struct{}

func (Disk) Save() {}
```

`memory.go`

```go
package app

type Memory struct{}

func (Memory) Save() {}
```

`run.go`

```go
package app

func Run(s Store) {
	s.Save()
	local := s
	local.Save()
}

func Start() {
	d := Disk{}
	d.Save()
	Run(d)
	Run(Memory{})
	d.Missing()
}
```

## 运行对照测试

在 CodeGraph 仓库根目录执行。测试直接从本页提取源码，分别写入两个临时目录，启动真实 CLI 和 Go 分析器。原样例通过显式配置选择子目录，修正版使用自动发现。两者都按声明位置匹配对象，再逐条核对关系和问题。

```sh
uv run --with jsonschema python tests/test_cli.py -v \
  CLITest.test_partial_result_in_configured_subdirectory CLITest.test_four_files
```

## 两次独立构建的预期结果

准备两份输入，一份保留原样例，另一份只把 `d.Missing()` 换成 `d.Save()`。每次构建期间源码保持不变。

| 输入 | 对象 | 引用 | 结构关系 | 调用 | 问题 |
| --- | ---: | ---: | ---: | ---: | --- |
| 原样例 | 12 | 11 | 6 | 5 | `Missing` 处 1 条 `unresolved` |
| 修正最后一行调用 | 12 | 11 | 6 | 6 | 无 |

原样例应得到 [graph.json](graph.json) 中的 22 条关系。修正后，`Start` 仍然读取同一个局部变量 `d`，原问题消失，新增一条调用，合计 23 条关系。下面沿用样例图中的 ID 表示这条新增关系。

```json
{
  "sourceId": "start",
  "kind": "call",
  "targetId": "diskSave",
  "receiverId": "d",
  "site": { "file": "run.go", "start": [13, 3], "end": [13, 7] }
}
```

前一次调用中的 `Save` 位于 `[10, 3]`，也要保留。对齐两次构建的对象身份后，其余关系应完全相同。这个对照可以发现按调用方与目标去重、忽略接收者、为未知方法补边等错误。比较方法见[开发计划](../docs/development-plan.md)。

## 从 `s.Save()` 往回找

下表中的 ID 为方便阅读而取名。实际使用时按 ID 查字典，不依赖命名规则。位置均从 0 起算。

| 使用方想知道什么 | 在图中查看什么 | 本例结果 |
| --- | --- | --- |
| `s` 在哪里声明？ | `run.go` 的 `[3, 1]` 命中 `code.reads`，用目标 ID 查对象 | `s` 是 `Run` 的参数，声明在 `[2, 9]` |
| `s` 的类型是什么？ | 从 `s` 顺着 `code.has_type` 找目标 | `Store`，类型名写在 `run.go` 的 `[2, 11]`，声明在 `store.go` |
| 哪些类型实现了 `Store`？ | 反查以 `store` 为目标的 `code.implements`，筛选来源类别 `type` | `Disk` 和 `Memory`。两次传参都经类型检查确认 |
| 通过 `s` 调用了谁？ | 筛选 `kind = call` 且 `receiverId = s` 的边 | `Run` 中的 `[3, 3]` 调用 `Store.Save` |
| `local` 的类型是什么？ | 从 `local` 顺着 `code.has_type` 找目标 | 也是 `Store`。该声明没有写出类型名，这条边没有 `site` |
| `s` 在哪几处被读取？ | 反查目标为 `s` 的 `code.reads` | `s.Save()` 中的 `s` 和 `local := s` 右侧的 `s` |
| 改动 `local.Save()` 影响哪个函数？ | 对照声明的 `extent`，取包含改动的最内层函数 | `Run`，范围从 `[2, 0]` 到 `[6, 1]` |

## 哪些结论不能从图中推出

- `s.Save()` 和 `local.Save()` 静态绑定到同一个接口方法。接收者不同，两个调用点都要保留。图中有两个实现，也无法仅凭这些关系断定某次运行使用了哪一个。
- `d.Save()` 的接收者具有具体类型 `Disk`，这次调用直接指向 `Disk.Save`。图中没有直接调用 `Memory.Save` 的记录。
- `d.Missing()` 的 `d` 仍然绑定到局部变量。方法名在 `issues` 中有一条 `unresolved` 记录，不能据此生成一条调用边。
