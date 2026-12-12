# 同名方法的跨文件解析

三个类型各有一个名为 `Save` 的方法。只用[构建完成的图](graph.json)，就能从调用点找到对应的声明，再从声明反查调用点。

以下四个文件属于同一个 Go 包。行首缩进是一个制表符。最后一处调用故意写错，用来检查分析器是否保留已确定的关系。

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

`store.go`

```go
package app

type Store interface{ Save() }
```

`run.go`

```go
package app

func Run(d Disk, s Store) {
	d.Save()
	s.Save()
	d.Missing()
}
```

## 从调用点找到声明

以下位置按 `[行, 列]` 表示，从 0 开始计数。把光标放在方法名上，先匹配图中的 `site`，再按 `targetId` 读取对象。

| `run.go` 中的位置 | 表达式 | 结果 |
| --- | --- | --- |
| `[3, 3]` | `d.Save()` | `o2`，即 `Disk.Save`，声明在 `disk.go` 的 `[4, 12]`。 |
| `[4, 3]` | `s.Save()` | `o6`，即 `Store.Save`，声明在 `store.go` 的 `[2, 22]`。 |
| `[5, 3]` | `d.Missing()` | 在 `issues` 中找到 `unresolved`，没有指向任何方法的边。 |

## 从声明反查

- 在 `disk.go` 的 `[4, 12]` 找到对象 `o2`。筛选 `targetId = o2`，得到 `run.go` 中从 `[3, 3]` 开始的那次调用。它的 `sourceId` 是 `o7`，即 `Run`。
- 筛选 `sourceId = o7` 且 `kind = call`，得到 `o2` 和 `o6`。同一个来源在 `issues` 中还有一个未解析的调用点。
- 筛选 `targetId = o4`，即 `Memory.Save`，得到空集。即使 `Memory` 满足 `Store` 接口，`s.Save()` 也不能证明这次调用会执行 `Memory.Save`。
