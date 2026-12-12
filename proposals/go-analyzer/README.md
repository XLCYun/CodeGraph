# Go 分析器提案

**待评审。建议用 Go 编写第一个语言适配器，先让一个真实的 Go module 生成与[现有样例图](../../examples/graph.json)语义一致的结果。** 随后验证跨包、跨模块和依赖缺失的情况。公共核心的实现语言和交付方式仍可独立决定。

沿用 [v1 接口约定](../../docs/contract.md)。调用方只发起一次 `build({ projectRoot, configPath? })`，得到一张图或一个 `BuildError`。本提案不修改四份 Schema。

## 1. 第一张图要回答的问题

用[四文件样例](../../examples/cross-file.md)里的 `Run` 和 `Start` 验收。`Store` 是接口，`Disk` 和 `Memory` 各有一个值接收者方法 `Save`。

```go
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

| 从哪里开始查 | 图中应当找到的事实 |
| --- | --- |
| `s.Save()` | `Run` 读取参数 `s`，调用 `Store.Save`，`receiverId` 指向 `s`。从 `s` 的 `code.has_type` 可到达另一个文件里声明的 `Store`。 |
| `local := s` | `local` 是独立的 `local_variable`。读取 `s` 有位置。`local → Store` 由类型推断得到，用 `structural`。 |
| `local.Save()` | 第二条调用仍指向 `Store.Save`，接收者改为 `local`。两个调用点分别保留。 |
| `d.Save()` | 调用直接指向 `Disk.Save`。 |
| `Run(d)` 和 `Run(Memory{})` | 两次调用都指向 `Run`。类型检查还可确认两组实现关系，分别连接具体类型和接口、具体方法和接口方法。 |
| `d.Missing()` | 保留读取 `d` 的位置。`Missing` 产生一条 `unresolved` 问题，图中没有这个方法对象或调用边。 |

从 `Store` 反查实现可以找到 `Disk` 和 `Memory`。从 `Memory.Save` 反查直接调用方，结果为空。把这两个查询同时放入测试，可以发现把接口分派误画成具体调用的错误。

## 2. 一次加载，同一套符号

```text
公共核心    读取配置，确定项目范围
Go 适配器   识别 go.mod / go.work，确定工具链、平台和包集合
           → go/packages 加载包、语法树和类型信息
           → 登记声明与归属
           → 解析引用、调用和接口实现
公共核心    分配或合并图内 ID，校验对象、关系和问题，交付一张图
```

建议把 Go 的包加载、类型对象及源码坐标转换都留在适配器内部。公共核心只接收带局部标识的对象、关系和问题，统一重映射 `parentId`、`sourceId`、`targetId`、`receiverId`。首版用内部函数衔接，对整个项目批量分析，无需常驻 gopls 或按引用点逐次查询。

### 项目范围

- 首个里程碑支持单个 `go.mod` 下的纯 Go 普通包。无配置时自动发现。显式配置可写 `{"projects":[{"root":".","language":"go","projectFile":"go.mod"}]}`。首版建议沿用当前目标平台及默认构建条件，`Tests: false`。测试包变体、自定义 tags 配置和 cgo 单独验收。
- 一个构建配置内的项目包一起传给 [`packages.Load`](https://pkg.go.dev/golang.org/x/tools/go/packages#Load)，建议从 `LoadSyntax | NeedModule` 开始。以加载器选中的源码和包身份为准。导入依赖参与类型检查，只将有实际引用的外部符号及必要的归属对象放入图，使用 `origin: "external"` 和空声明列表。
- 支持工作区时，解析 [`go.work` 的 `use` 条目](https://go.dev/ref/mod#workspaces)，将选中的各模块作为同一次加载的入口。例如工作区根目录没有 `go.mod` 时，显式传入 `./app/...` 和 `./storage/...`。约束 `GOWORK`，避免误用仓库上层的工作区。显式独立加载 `go.mod` 时使用 `GOWORK=off`。
- 不同构建配置隔离加载。[不同加载批次的类型身份不能混用](https://pkg.go.dev/golang.org/x/tools/go/packages#Load)。不能仅因导入路径、包名或源码位置相同就跨配置合并对象。

### 从符号到对象

第一遍登记所有项目包和声明，第二遍再连边。两遍共享同一批 `go/ast` 语法树和 [`go/types.Info`](https://pkg.go.dev/go/types#Info)。语法树给出所属函数和表达式形态，`Defs`、`Uses`、`Implicits`、`Selections` 和类型信息决定声明及引用的身份。

| `category` | 建议的 Go `kind` | 归属与身份 |
| --- | --- | --- |
| `container` | `package` | 同一包内多个 `package` 声明共用 ID。文件保留在位置中。 |
| `type` | `struct`、`interface`、`defined_type`、`type_alias`、`type_parameter` | 具名类型按声明登记。保留别名声明，检查类型是否相同时遵循 Go 规则。 |
| `callable` | `function`、`method`、`interface_method`、`function_literal` | 方法归声明它的类型，匿名函数归外层对象。嵌套调用归最内层执行者。 |
| `value` | `variable`、`constant`、`field`、`parameter`、`local_variable` | 具名接收者和具名结果也按参数保留。`_` 不引入可引用的变量。 |
| `execution_region` | `package_initializer` | 包级变量初始化中的调用要有来源。显式 `func init()` 各自作为函数登记。 |

同一批次内用 `types.Object` 对照声明和使用。`x, err := f()` 中，已有的 `err` 可能只是被写入，内层作用域的同名 `err` 也可能是新对象，按绑定区分。实例化方法通过 [`Func.Origin()`](https://pkg.go.dev/go/types#Func.Origin) 回到原声明。包、匿名函数和初始化区域按已加载的包与对应语法节点登记。对 `int`、`len` 等实际绑定到预声明对象的引用，建议按需登记外部类型或内置函数。遇到同名遮蔽仍以实际绑定为准。

位置取 [`PositionFor(pos, false)`](https://pkg.go.dev/go/token#FileSet.PositionFor) 对应的物理文件和字节偏移，忽略 `//line` 的逻辑重定向。按原文件逐行换算为从 0 开始的 UTF-16 列。名称范围用于跳转，`extent` 覆盖完整声明，供审查函数体改动时使用。

## 3. 哪些关系能确认

| 源码场景 | 判断依据及输出 |
| --- | --- |
| `import db "example.org/storage"`、`db.Open()` | 导入从当前包指向已绑定的包，语义为 `code.imports`。限定名用 `Uses[Open]` 找到真实声明，调用点取 `Open`，`db` 不作为接收者。 |
| `s.Save()`、`wrapper.Save()` | 从 `Selections` 找到被选中的方法，包括嵌入字段提升的方法。`receiverId` 只填写能独立识别的直接接收者。`newStore().Save()` 的两次调用分别判断，外层不虚构接收者。 |
| `Echo[int](x)`、`T(x)` | 用 `Instances` 和被引用对象识别泛型调用。先用 `Types[call.Fun].IsType()` 排除类型转换。转换中的类型名保留 `code.type_use`。 |
| `f := d.Save`、`f()` | 取方法值时记录对方法的普通引用。调用函数变量时保留对 `f` 的读取。若无法唯一确认被调函数，记录 `dynamic`，不把 `f` 当作函数声明。 |
| `x = y`、`x++` | 前者记录写 `x` 和读 `y`，后者记录同一位置的读和写。声明自身不重复记写入。 |
| `go f()`、`defer f()`、闭包内的调用 | 按相同绑定规则处理。保留实际调用点和最内层所属函数，不推断运行顺序。 |

### 接口实现

先从传参、赋值、返回、显式转换和 `var _ Store = (*Disk)(nil)` 这样的编译期断言收集具体类型与目标接口。对候选对去重后，用 [`types.Implements`](https://pkg.go.dev/go/types#Implements) 确认，再从实际方法集查找每个接口方法对应的声明。只有类型与方法签名信息完整时才记录 `code.implements`。无效类型、未实例化的泛型和仅用于约束的接口不能直接套用此规则。

每组已确认的类型与接口之间记一条 `structural` 关系，每对对应方法也各记一条。传参、断言中的显式名称另按原位置记录。多个接口贡献同名方法时保留可证明的声明来源。结果只覆盖已验证的候选对，未参与上述场景的实现可能缺席。

### 待评审的 Go 扩展 · 指针类型

在另一份样例里，把 `Save` 改为指针接收者。

```go
type Store interface{ Save() }
type Disk struct{}
func (*Disk) Save() {}

func Check() {
    d := Disk{}
    d.Save()
    var s Store = &d
    s.Save()
}
```

按 Go 的[方法集](https://go.dev/ref/spec#Method_sets)和[调用规则](https://go.dev/ref/spec#Calls)，可寻址的 `d` 可以调用指针接收者方法，但只有 `*Disk` 满足这里的 `Store`。建议为需要独立查询的指针类型按 Go 类型身份复用一个对象。下面展示同一张图的部分关系。

```text
d         ── code.has_type ────→ Disk
s         ── code.has_type ────→ Store
*Disk     ── go.element_type ──→ Disk
*Disk     ── code.implements ──→ Store
Check     ── call (d) ─────────→ (*Disk).Save
Check     ── call (s) ─────────→ Store.Save
```

建议用下列对象表示 `*Disk`。这里的 `implicit` 表示由类型系统构造、没有独立声明的类型。这个用法和 `go.element_type` 需要评审。`go.receiver` 继续描述方法声明的接收者形式。即使暂缓这个扩展，也不能生成 `Disk → Store`。

```json
{
  "language": "go",
  "category": "type",
  "kind": "pointer_type",
  "name": null,
  "signature": "*Disk",
  "origin": "implicit",
  "declarations": []
}
```

同理，`[]Store` 里的 `Store` 是元素类型。第一步保留 `code.type_use`，等能标识整个切片时再生成指向切片的 `code.has_type`。

## 4. 环境与失败处理

默认只用本地已有工具链、依赖缓存或项目选用的 vendor。固定 [`GOTOOLCHAIN=local`](https://go.dev/doc/toolchain#select)，禁用外部包加载驱动和任意构建参数，限制网络访问，避免执行项目脚本、生成器和完整构建。遇到需要 cgo 的配置，先报告受影响范围，不能静默切换到另一份源码集合。

加载器可能调用 [`go list`](https://pkg.go.dev/cmd/go#hdr-List_packages_or_modules) 获取导出数据，需要临时缓存。单用 [`-mod=readonly`](https://go.dev/ref/mod#build-commands) 会忽略 vendor，也无法保证工作区文件完全不变。建议在只读源码和独立可写缓存下验证加载行为，检查 `go.mod`、`go.sum`、`go.work`、`go.work.sum` 无新增或改写。无法满足限制时报告缺口。

同时检查加载错误、各包的 `Errors` 和具体绑定信息。单处类型错误可能只影响一个引用点。

| 情况 | 输出 |
| --- | --- |
| 方法不存在、选择器歧义或函数变量目标未知 | 在准确的引用点报告 `unresolved`、`ambiguous` 或 `dynamic`。保留其余已确认的关系。 |
| 缺少依赖、工具链不兼容、包集合不完整 | 受影响的项目报告 `missing_context`，按实际结果填写 `partial`、`declarations` 或 `none`。能定位受影响引用时也保留该点的问题。 |
| 所有项目均因分析错误无法交付可信结果 | 返回 `BuildError`，`code` 为 `analysis_failed`。配置错误和图校验错误沿用各自的错误码。 |

## 5. 实现次序与验收

1. **单模块、跨文件。** 把四文件样例放进临时 `go.mod`，从构建请求跑到 JSON。预期 12 个对象、22 条关系（11 条引用、6 条结构关系、5 条调用）、1 个未解析调用。按对象归属和源码位置对齐 ID，逐条比较目标、接收者、语义和范围，忽略排序及 ID 字面值。
2. **跨包与易混淆的绑定。** 加入同名异包、导入别名、变量遮蔽、闭包、指针接收者、嵌入方法、泛型调用、类型转换和函数值。每例同时断言应出现和禁止出现的边。加入中文、非 BMP 字符、制表符和 `//line` 的坐标测试。
3. **工作区与不完整环境。** 验证同一 `go.work` 内 `app` 调用 `storage`、按构建条件选文件、使用 vendor 和缺少依赖的情况。检查断网可运行、项目文件不变、缺口可见。记录冷启动耗时、峰值内存和图大小，作为后续优化基线。

验收时沿用[契约测试](../../tests/test_contract.py)校验数据形状，另用真实 Go 项目验证静态绑定。现有测试只读取预期结果，不能替代分析器的端到端测试。
