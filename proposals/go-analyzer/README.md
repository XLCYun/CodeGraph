# Go 分析器提案

**已实现 Go 类型绑定和工作区加载。** [统一入口](../../docs/cli.md)支持 `go.work` 和独立 `go.mod`，多项目只交付一张图。当前仍使用配置 v1，本文的 v2 选项是待评审方案。

![核心查找或下载支持包，调度本地 Go 适配器加载项目、解析静态绑定并交付图](architecture.png)

[开发计划](../../docs/development-plan.md) · [配置 v2 候选](configuration-v2.schema.json) · [Kubernetes 覆盖基准](kubernetes.md) · [Go 版本和 GitHub 下载方案](distribution.md)

两项判断来自实际验证。在 Kubernetes 中，只扫描根模块会漏掉 4,823 个普通 Go 文件。另一次只加载 18 个项目包的验证中，Go 前端能把抽查的三个同名 `Get()` 分别绑定到三个接口的声明。因此要分别验收项目范围与绑定目标。

图中展示的是目标架构。第一阶段已经采用子进程。CLI 在启动前校验本地语言包，缺失时按策略获取。分析器每次接收一个模块或工作区入口和有效配置，返回图及诊断。CLI 在合并多个入口时重映射所有对象 ID。

## 1. 一个项目可以有几个仓库

沿用[通用项目识别原则](../../docs/contract.md)，首版从 `go.mod` 和 `go.work` 识别项目。无需解析 `.idea` 或新增 `projectManager`、`discovery.provider`。将来若支持从 IDE 配置发现入口，仍由 Go 工具链解析实际依赖和符号。

**一个 GoLand Project 可以同时管理多个 Git 仓库。** [Content Root](https://www.jetbrains.com/help/go/configuring-content-roots.html) 决定 IDE 展示和索引哪些目录，[Directory Mappings](https://www.jetbrains.com/help/go/settings-version-control-directory-mappings.html) 把目录映射到 Git 等版本控制系统。Go 用另外一套规则决定哪些文件参与构建、哪些包可以导入。

| 层级 | 决定什么 | CodeGraph 如何使用 |
| --- | --- | --- |
| Project / Content Root | 开发者在 IDE 里一起打开的目录 | `projectRoot` 是一次分析的路径基准，`projects[]` 选择项目入口。 |
| Git repository | 文件的版本和历史 | 允许零个或多个 Git 根。构图期间固定各目录的源码，不读取分支来猜依赖。 |
| Workspace · `go.work` | [多个主模块一起解析依赖](https://go.dev/ref/mod#workspaces)，包括 `use` 和工作区级 `replace` | 在同一构建配置下将入选的成员一起加载。 |
| Module · `go.mod` | 模块路径、Go 版本、依赖要求及替换 | 一个仓库可以有多个模块。工作区和模块都是项目加载的输入。 |
| Package | 参与同一包编译的文件和作用域 | 以加载器返回的包身份建 `package` 对象，跨文件共用 ID。 |

例如把两个仓库放在一个共同目录下，`go.work` 中有 `use ./app` 和 `use ./storage`。

```text
workspace/                  ← projectRoot
├── codegraph.json
├── go.work
├── app/                    ← 仓库 A，含 go.mod
│   └── main.go
└── storage/                ← 仓库 B，含 go.mod
    └── disk.go
```

自动发现时先展开 `go.work` 的 `use` 成员，遵循 Go 的 `replace` 规则。同一工作区的入选包一起加载。若 `app` 导入了仓库 B 的包，已绑定的 `storage.Open` 可直接指向其中的声明。没有工作区时，各 `go.mod` 独立加载。即使两个模块都在磁盘上，也不自动将一个替换为另一个。

沿用 [v1 的路径约定](../../docs/contract.md)。多仓库分析需指定可包含所有源码入口的公共根。解析符号链接后越界的显式入口报 `invalid_configuration`。工作区中超出范围的成员不作为项目源码，按外部依赖处理。无法在允许的范围内还原工作区时报告缺口，不改写 `go.work`。首版不增加远程仓库清单、克隆操作或跨盘路径映射。

## 2. 配置只增加影响分析结果的选项

上面的多仓库工作区可以自动发现，省略 `codegraph.json` 即可。若只想选择该工作区，现有 v1 配置已经足够。

```json
{
  "projects": [
    { "root": ".", "language": "go", "projectFile": "go.work" }
  ]
}
```

现有 [Configuration v1](../../schema/configuration.schema.json) 能表达自动发现、项目路径和环境路径，但 `additionalProperties: false` 会拒绝新增的 `options`。建议引入显式 [Configuration v2 候选](configuration-v2.schema.json)。未写版本、`{}` 或 `version: 1` 继续使用 v1。其余三份 Schema 不变。**候选文件只用于评审，以下示例需用 v2 Schema 校验。**

下面的配置可描述 [Kubernetes 基准](kubernetes.md) 的目标环境。`GO_SDK_HOME` 是调用者提供的本地 SDK 目录变量，机器已有合适 SDK 时可省略整段 `environment`。

```json
{
  "version": 2,
  "projects": [{
    "root": ".",
    "language": "go",
    "projectFile": "go.work",
    "environment": { "goRoot": "${GO_SDK_HOME}" },
    "options": {
      "goos": "linux",
      "goarch": "amd64",
      "buildTags": [],
      "includeTests": false,
      "cgo": false,
      "dependencyMode": "vendor"
    }
  }]
}
```

| `projects[]` 中的字段 | 建议规则 |
| --- | --- |
| `root`、`language`、`projectFile` | 保留现有入口。Go 的入口为目录下的 `go.work` 或 `go.mod`。使用 `options` 时必须明确 `language: "go"`。如需填写 `buildSystem`，值为 `go`。 |
| `environment.goRoot`、`environment.goModCache` | 指向已有 SDK 根目录与模块缓存。实际使用前校验路径和工具来源。失效的显式设置不能被本机默认值覆盖。 |
| `options.goos`、`goarch` | 同时提供或同时省略，省略时读取目标环境。适配器再校验 SDK 支持的平台组合。 |
| `options.buildTags` | 额外构建标签，默认 `[]`。只允许独立标签，拒绝注入命令行参数。 |
| `options.includeTests` | 默认 `false`。启用时区分普通包、带内部测试的变体和外部测试包。剔除生成的测试入口，同一普通声明不得重复计数。 |
| `options.cgo` | 省略时按有效工具环境判断。显式 `false` 才有意选择无 cgo 的变体。缺少所需 cgo 上下文时报告缺口。 |
| `options.dependencyMode` | 默认 `auto`，遵循 Go 的 vendor 选择规则。`vendor` 强制使用已有 vendor，`readonly` 使用已有模块缓存并禁用 vendor。 |

`options` 按语言分派到闭合的子 Schema，今后其他语言可添加自己的验证规则。仅凭 `projectFile` 识别出 Go 时，也要在发现后校验 Go 的环境键和组合。Schema 只检查结构，适配器检查路径、SDK、构建条件和实际能力。尚未实现测试变体或 cgo 时，明确报告请求的范围缺失。

不把下载 URL、可执行命令、任意 `GOFLAGS` 或语言包版本放进源码仓库的配置。发布与安装方单独维护[版本及校验信息](distribution.md)。

## 3. AST 和语义分析如何协作

一次构图可包含多个独立项目。**同一个工作区或独立模块、同一套有效构建配置下的项目包放在同一次 `packages.Load` 中**，共享类型身份。Go 适配器完成前端分析，再把结果交给核心。

| 步骤 | 使用的包 | 实施方法 |
| --- | --- | --- |
| 识别入口 | [`golang.org/x/mod/modfile`](https://pkg.go.dev/golang.org/x/mod/modfile) | `ParseWork` 读取 `use`，`Parse` 读取模块声明。自动发现优先展开工作区，成员去重，再处理独立模块。跳过 `.git`、`vendor` 和缓存。显式入口优先，配置冲突报错。 |
| 确定文件与依赖 | [`golang.org/x/tools/go/packages`](https://pkg.go.dev/golang.org/x/tools/go/packages#Load) | 一次读取包名、文件、`CompiledGoFiles`、导入、依赖、模块和目标平台的类型大小。工作区显式设置 `GOWORK`，展开每个成员的包模式。独立模块用 `GOWORK=off`。 |
| 解析入选源码 | [`go/parser`](https://pkg.go.dev/go/parser#ParseFile)、[`go/ast`](https://pkg.go.dev/go/ast)、[`go/token`](https://pkg.go.dev/go/token) | 按依赖顺序逐包执行 `parser.ParseFile`，使用共享的 `token.FileSet`，保留有语法错误时可恢复的声明。跳过解析器自己的对象解析，统一使用类型检查器的身份。 |
| 确认静态绑定 | [`go/types`](https://pkg.go.dev/go/types#Info) | `types.Config` 使用包所在模块的语言版本、目标架构的类型大小及 SDK 解析好的导入表。每个导入方复用同一个 `*types.Package`。项目包检查函数体，外部依赖只检查声明。 |
| 输出图 | Go 适配器 + 公共核心 | 项目包完成绑定后将三类记录分别写入临时文件，释放用完的语法树和 `TypesInfo`。CLI 分批校验并在多项目合并时重映射所有 ID。 |

[加载流程](../../analyzers/go/internal/goanalyzer/load.go)使用 [逐包类型检查](../../analyzers/go/internal/goanalyzer/check.go)，不需要同时持有整个工作区的 AST 和图。保留跨包共享的类型、符号和对象 ID。导入关系只取自该包的 `Imports` 表。无法证明的调用仍需记录缺口。

例如 `app` 与 `storage` 要分别传入 `./app/...` 和 `./storage/...`。仅跑工作区根的 `./...` 会遗漏嵌套模块。依赖提供类型信息，入图范围外的已确认对象按需登记为 `external`。不同加载批次的 `types.Object` 和 `types.Type` 不可混用，不能按名称或路径拼接类型身份。

### 从符号到对象

在单个项目包内，先登记所有文件中的类型和其他声明，再提取各文件中的关系。两遍共享同一批 `go/ast` 语法树和 [`go/types.Info`](https://pkg.go.dev/go/types#Info)。语法树给出所属函数和表达式形态，`Defs`、`Uses`、`Implicits`、`Selections` 和类型信息决定声明及引用的身份。

| `category` | 建议的 Go `kind` | 归属与身份 |
| --- | --- | --- |
| `container` | `package` | 同一包内多个 `package` 声明共用 ID。文件保留在位置中。 |
| `type` | `struct`、`interface`、`defined_type`、`type_alias`、`type_parameter` | 具名类型按声明登记。保留别名声明，检查类型是否相同时遵循 Go 规则。 |
| `callable` | `function`、`method`、`interface_method`、`function_literal` | 方法归声明它的类型，匿名函数归外层对象。嵌套调用归最内层执行者。 |
| `value` | `variable`、`constant`、`field`、`parameter`、`local_variable` | 具名接收者和具名结果也按参数保留。`_` 不引入可引用的变量。 |
| `execution_region` | `package_initializer` | 包级变量初始化中的调用要有来源。显式 `func init()` 各自作为函数登记。 |

同一批次内用 `types.Object` 对照声明和使用。`x, err := f()` 中，已有的 `err` 可能只是被写入，内层作用域的同名 `err` 也可能是新对象，按绑定区分。实例化方法通过 [`Func.Origin()`](https://pkg.go.dev/go/types#Func.Origin) 回到原声明。包、匿名函数和初始化区域按已加载的包与对应语法节点登记。对 `int`、`len` 等实际绑定到预声明对象的引用，建议按需登记外部类型或内置函数。遇到同名遮蔽仍以实际绑定为准。

位置取 [`PositionFor(pos, false)`](https://pkg.go.dev/go/token#FileSet.PositionFor) 对应的物理文件和字节偏移，忽略 `//line` 的逻辑重定向。按原文件逐行换算为从 0 开始的 UTF-16 列。名称范围用于跳转，`extent` 覆盖完整声明，供审查函数体改动时使用。

## 4. 从调用点验证对象关系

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

### 如何区分容易混淆的引用

| 源码场景 | 判断依据及输出 |
| --- | --- |
| `import db "example.org/storage"`、`db.Open()` | 导入从当前包指向已绑定的包，语义为 `code.imports`。限定名用 `Uses[Open]` 找到真实声明，调用点取 `Open`，`db` 不作为接收者。 |
| `s.Save()`、`wrapper.Save()` | 从 `Selections` 找到被选中的方法，包括嵌入字段提升的方法。`receiverId` 只填写能独立识别的直接接收者。`newStore().Save()` 的两次调用分别判断，外层不虚构接收者。 |
| `Echo[int](x)`、`T(x)` | 用 `Instances` 和被引用对象识别泛型调用。先用 `Types[call.Fun].IsType()` 排除类型转换。转换中的类型名保留 `code.type_use`。 |
| `f := d.Save`、`f()` | 取方法值时记录对方法的普通引用。调用函数变量时保留对 `f` 的读取。若无法唯一确认被调函数，记录 `dynamic`，不把 `f` 当作函数声明。 |
| `func(){}()`、`factory()()` | 无名称的调用以对应实参列表的左括号为位置。前者指向函数字面量，后者的外层调用记录 `dynamic`。若被调用的值不具备函数类型，记录 `unresolved`。 |
| `x = y`、`x++` | 前者记录写 `x` 和读 `y`，后者记录同一位置的读和写。声明自身不重复记写入。 |
| `go f()`、`defer f()`、闭包内的调用 | 按相同绑定规则处理。保留实际调用点和最内层所属函数，不推断运行顺序。 |

### 绑定与作用域的边界

- 同一个包中的重复声明可能让类型检查器在错误恢复时保留其中一个对象。即使只展开调用方所在的文件，分析器也要检查同包的声明冲突。无法唯一绑定的引用点记录 `ambiguous`，省略该边，其余可证明的绑定照常保留。
- 成员选择还要检查接收者和沿途的嵌入字段。若 `x` 的声明有冲突，不能用错误恢复选出的类型来绑定 `x.Save()`，也不能据此证明接口实现。若 `Wrapped` 嵌入 `Store` 并满足该接口，保留 `Wrapped → Store`，省略 `Store.Save` 指向自身的实现关系。
- 只对用了冲突声明的包，在内存中暂时屏蔽这些引用，再用 `go/types` 检查推断结果。变量声明仍保留，依赖歧义的类型、调用目标和实现关系不入图。重复声明的函数体也有独立归属。第二次检查不会改写用户源码或将临时诊断写入图中。
- 局部图保留调用方直接依赖的声明。该声明的参数或返回值缺少必要的类型信息时，报告项目级 `missing_context`，未选函数体中的错误不影响覆盖状态。
- `func _()` 和以 `_` 命名的方法仍可包含参数、局部变量和调用。每个函数或方法保留独立 ID，名称为 `null`，声明定位到 `_`。普通空白变量不入图。
- 对于 `switch v := x.(type)`，每个分支的 `v` 都有独立的对象标识，共用条件中 `v` 的声明位置。分支内的读取、静态类型和方法接收者指向该分支的变量。泛型方法接收者声明的类型参数也有自己的标识。
- `for i = range xs` 写入已有变量 `i`。`Disk{Data: v}` 写入字段 `Data` 并读取 `v`。在 `map[string]int{k: v}` 里，`k` 和 `v` 都是读取。
- `const N Count = 1` 使用带位置的 `code.has_type`，从其他具名常量推断出的同一类型使用结构关系。

### 接口实现

先从传参、赋值、返回、显式转换和 `var _ Store = (*Disk)(nil)` 这样的编译期断言收集具体类型与目标接口。对候选对去重后，用 [`types.Implements`](https://pkg.go.dev/go/types#Implements) 确认，再从实际方法集查找每个接口方法对应的声明。只有类型与方法签名信息完整时才记录 `code.implements`。无效类型、未实例化的泛型和仅用于约束的接口不能直接套用此规则。

多返回值按位置匹配目标类型。混合短声明中只检查已有变量，保留新声明的类型推断。若接口同时嵌入 `A.Save()` 和 `B.Save(int)`，检查每个原始方法签名，拒绝为冲突的组合接口生成实现关系。直接使用 `A` 或 `B` 的代码仍可独立绑定。

每组已确认的类型与接口之间记一条 `structural` 关系，每对对应方法也各记一条。传参、断言中的显式名称另按原位置记录。多个接口贡献同名方法时保留可证明的声明来源。结果只覆盖已验证的候选对，未参与上述场景的实现可能缺席。

当形参是 `stores ...Store` 时，`Use(Disk{}, Memory{})` 分别核对两个实参与 `Store` 的实现关系。`Use(stores...)` 直接传入切片，不从中猜测元素的具体类型。

### 指针类型和泛型实例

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

按 Go 的[方法集](https://go.dev/ref/spec#Method_sets)和[调用规则](https://go.dev/ref/spec#Calls)，可寻址的 `d` 可以调用指针接收者方法，但只有 `*Disk` 满足这里的 `Store`。分析器按 Go 类型身份复用指针对象。下面展示同一张图的部分关系。

```text
d         ── code.has_type ────→ Disk
s         ── code.has_type ────→ Store
*Disk     ── go.element_type ──→ Disk
*Disk     ── code.implements ──→ Store
Check     ── call (d) ─────────→ (*Disk).Save
Check     ── call (s) ─────────→ Store.Save
```

下列对象表示 `*Disk`。`implicit` 表示由类型系统构造、没有独立声明的类型。`go.receiver` 描述方法声明的接收者形式。显式的 `p *Disk` 保留 `Disk` 的 `code.type_use`，另用结构关系从 `p` 指向完整指针类型。推断出的 `q := &d` 也指向同一指针对象。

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

`Box[int]` 和 `Box[string]` 对应两个独立的 `instantiated_type` 对象，分别通过 `go.instantiates` 指回 `Box` 的声明。构造类型用 `typeutil.Map` 按 Go 类型身份复用，`signature` 仅供展示。方法和字段的使用仍指向原始声明。嵌入方法调用保留外层直接接收者。多个嵌入接口贡献相同方法时，按每处已证实的声明记录方法实现关系。缺少方法签名或嵌入要求时，跳过无法证实的实现关系。

`[]Store` 里的 `Store` 是元素类型。第一步保留 `code.type_use`，等能标识整个切片时再生成指向切片的 `code.has_type`。

## 5. 环境与失败处理

按[版本兼容策略](distribution.md)选择本地 Go SDK。默认只用本地已有工具链、依赖缓存或项目选用的 vendor。固定 [`GOTOOLCHAIN=local`](https://go.dev/doc/toolchain#select)，禁用外部包加载驱动和任意构建参数，限制网络访问，避免执行项目脚本、生成器和完整构建。遇到需要 cgo 的配置，先报告受影响范围，不能静默切换到另一份源码集合。

加载器调用 [`go list`](https://pkg.go.dev/cmd/go#hdr-List_packages_or_modules) 获取入选文件和依赖信息。单用 [`-mod=readonly`](https://go.dev/ref/mod#build-commands) 会忽略 vendor，也无法保证工作区文件完全不变。建议在只读源码和独立可写缓存下验证加载行为，检查 `go.mod`、`go.sum`、`go.work`、`go.work.sum` 无新增或改写。无法满足限制时报告缺口。

同时检查加载错误、各包的 `Errors` 和具体绑定信息。单处类型错误可能只影响一个引用点。

| 情况 | 输出 |
| --- | --- |
| 方法不存在、选择器歧义或函数变量目标未知 | 在准确的引用点报告 `unresolved`、`ambiguous` 或 `dynamic`。保留其余已确认的关系。 |
| 缺少依赖、工具链不兼容、包集合不完整 | 受影响的项目报告 `missing_context`，按实际结果填写 `partial`、`declarations` 或 `none`。能定位受影响引用时也保留该点的问题。 |
| 所有项目均因分析错误无法交付可信结果 | 返回 `BuildError`，`code` 为 `analysis_failed`。配置错误和图校验错误沿用各自的错误码。 |

## 6. 开发与验收

按[开发计划](../../docs/development-plan.md)推进。先比较[同一项目改动一个调用前后的两张图](../../examples/cross-file.md)，再用 [Kubernetes 检查点](kubernetes.calls.json)验证跨模块绑定。各阶段的交付范围、完成条件和文档更新时机统一维护在开发计划中。
