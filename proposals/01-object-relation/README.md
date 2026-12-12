# 提案 01 · 跨语言的 Object 与 Relation

**建议固定六种对象类别和三种关系类别，允许每门语言独立增加对象种类、关系语义和属性。** 通用工具只需认识这些类别，就能列出所有可调用对象、跳转到声明、反查引用和调用方。懂某门语言的工具还能识别 Rust 的 `impl`、C 的宏或 Java 的 record 访问器。

本提案供讨论。[现有接口草案](../../README.md)的调用方式保持不变。一次 `build({ projectRoot })` 输出一份含 `objects`、`relations`、`issues` 的 JSON。ID 只在这张图内有效。

[提案 Schema](codegraph.schema.json) · [九门语言的源码与预期结果](examples.md) · [样例图](graph.json)

## 1. 哪些东西值得一个 Object ID

一个符号可以被独立引用，就给它一个 ID。没有名字的声明或代码块，如果需要单独定位、拥有子成员或作为调用的来源，也给它一个 ID。普通表达式、括号和每次引用本身无需单独建对象。

例如，`impl Store for Disk` 没有自己的名字，却包含方法，且分别关联一个 trait 和一个类型。它值得拥有独立身份。

```json
{
  "language": "rust",
  "category": "extension",
  "kind": "impl",
  "name": null,
  "signature": "impl Store for Disk",
  "declarations": [{ "file": "store.rs", "start": [2, 0], "end": [2, 4] }]
}
```

`category` 决定通用工具如何处理对象。`language` 与 `kind` 共同说明它在原语言中的具体含义。两者使用开放的标识符，例如 `go` 与 `interface_method`。同一张图可以有多种语言。

| 固定的 `category` | 用途 | 典型 `kind` |
| --- | --- | --- |
| `container` | 组织声明 | `package`、`module`、`namespace`、`file` |
| `type` | 定义类型或类型别名 | `class`、`struct`、`interface`、`trait`、`record`、`type_alias` |
| `callable` | 声明可调用的行为 | `function`、`method`、`constructor`、`getter`、`lambda` |
| `value` | 定义值、存储位置或可访问的成员 | `variable`、`parameter`、`field`、`property`、`index_signature` |
| `execution_region` | 记录函数之外的代码从哪里发出引用和调用 | `static_block`、`top_level_statements`、`shared_initializer` |
| `extension` | 其余需要独立身份的语言实体 | `impl`、`macro`、`extension_block` |

### 身份和位置

- 同一个符号的多处声明共用 ID，位置全部列入 `declarations`。重载、同名遮蔽和不同语义身份各自拥有 ID。`signature` 可选，只用于展示。
- `name` 允许为 `null`。有源码的匿名对象定位到最能代表它的标记，例如 `impl` 或 `static`。位置沿用从 0 开始的行号和 UTF-16 列号，范围左闭右开。
- `origin` 默认是 `source`，至少有一个位置。语言隐式生成的成员用 `implicit`，项目外已绑定的符号用 `external`，二者的 `declarations` 均为空。不能确定身份时写入 `issues`，不创建占位目标。
- `parentId` 只表达直接归属。一个对象至多有一个父对象，父链不能成环。跨文件的同一对象按语义归属组织，文件位置分别保存。所有 ID 引用必须在图中存在。

## 2. 哪些关系能用于导航

每条关系从 `sourceId` 指向 `targetId`。`kind` 决定如何查询，`semantic` 说明两端的具体关系。

| `kind` | 含义 | `site` | `semantic` |
| --- | --- | --- | --- |
| `call` | 调用点指向静态绑定目标 | 必填 | 可选 |
| `reference` | 其他明确的源码引用 | 必填 | 可选，如 `code.type_use`、`code.reads`、`python.decorator` |
| `structural` | 语言规则能证明、但两端之间没有直接引用点的关系 | 不允许 | 必填，如 `code.implements`、`cpp.specializes` |

### 同一个“实现接口”，两种源码形式

```json
[
  {
    "sourceId": "java_entry", "targetId": "java_row",
    "kind": "reference", "semantic": "code.implements",
    "site": { "file": "Entry.java", "start": [1, 32], "end": [1, 35] }
  },
  {
    "sourceId": "go_disk", "targetId": "go_store",
    "kind": "structural", "semantic": "code.implements"
  }
]
```

Java 的 `implements Row` 提供了目标名称的位置。Go 示例中，类型检查器可以确认 [`Disk` 满足 `Store`](https://go.dev/ref/spec#Implementing_an_interface)，而 `Disk` 的声明里没有写出 `Store`。给这条关系编造位置会让“查引用”多出一条不存在的结果。

| 使用方想查什么 | 如何筛选 |
| --- | --- |
| 定义、全部引用 | 只查带 `site` 的关系。按位置找目标，或按目标 ID 反查位置。声明本身可直接查 `declarations`。 |
| 调用方、被调用方 | 只查 `call`。同一调用点只记一次，不再重复记 `reference`。不同调用点分开保留。 |
| 哪些类型实现了这个接口 | 查 `semantic = code.implements` 且目标为该接口的关系，来源类别为 `type`。 |
| 它包含哪些成员 | 反查 `parentId`。 |

实现关系不转换成调用关系。`s.Save()` 静态绑定到 `Store.Save`，即使图里只看到一个实现，也不能据此添加指向 `Disk.Save` 的调用。第一版建议只记录在传参、赋值等场景中已确认的隐式实现。查询返回图中已知的实现，不能据此排除其他可能的实现。

跨语言关系也需要语义依据。例如 TypeScript 导入 JavaScript 函数时，只有模块解析和符号绑定确定了目标，才能把两个文件连起来。同名、路径相似或置信分数都不能单独证明关系。多个配置给同一引用点带来互斥目标且无法区分时，记录 `ambiguous`。无法解析的调用保留在 `issues`，不影响其他已确认的边。

## 3. 增加语言特性时的判断顺序

1. **有独立身份**，优先复用现有类别，新增本语言的 `kind`。只有前五类都不合适时，才用 `extension`。
2. **连接两个对象**，建立关系。通用语义使用 `code.*`，例如 `code.imports`、`code.type_use`、`code.reads`、`code.writes`、`code.extends`、`code.implements` 和 `code.overrides`。语言专有语义使用自己的命名空间，如 `java.accessor_for`。
3. **仅描述已有对象或关系**，放进可选的 `extensions`，例如 `{"go.receiver":"value"}`。不把需要遍历的对象关联藏在属性里，也不能用扩展改写公共字段的语义。

遇到未知的语言或对象 `kind` 时，使用方按 `category` 处理。遇到未知的 `semantic` 时，仍可按关系 `kind` 导航，不能将未知的结构关系解释为调用。例如接入 Kotlin 时，`companion_object` 可以先归入 `container`，通用工具就能列出它的成员。新增这种映射无需改公共 Schema，实际绑定仍由对应语言的分析器负责。

JSON Schema 负责字段和组合约束。构图时还要检查 ID 是否存在、父链是否成环、源码位置是否有效，以及绑定结果能否支持这条关系。通过格式校验只能说明图的结构合法。

## 4. 与旧版及当前草案的关系

旧版[七个分析器](https://github.com/XLCYun/CodeGraph/blob/949a61b34971a890796c4d200762bf65cf7da2c3/README.zh-CN.md#L35-L43)覆盖九门语言，TypeScript 与 JavaScript 共用一个，C 与 C++ 共用一个。此处参考了 [`codegraph.analyzer/1` 图协议](https://github.com/XLCYun/CodeGraph/blob/949a61b34971a890796c4d200762bf65cf7da2c3/docs/protocol.md#L56-L71)和[旧对象模型](https://github.com/XLCYun/CodeGraph/blob/949a61b34971a890796c4d200762bf65cf7da2c3/analyzers/common/src/model.rs#L3-L112)。

| 旧版设计 | 本提案的取舍 |
| --- | --- |
| 六类 `category`、`language`、`native_kind`、`extensions` | 沿用六类和命名空间，把原生种类放进当前草案的 `kind`。 |
| `root_contains`、`contains`、节点内的 `references` | 继续使用当前草案的 `parentId` 与独立的 `relations`，按引用点保存位置。 |
| 内部、外部、未解析三类目标 | 已知目标统一通过 ID 查对象。未知目标只进 `issues`。 |
| 稳定 ID、`code`、`source` | 只承诺图内身份。保留定位信息，按需回到原始文件看源码。 |

**采用成本**　与当前草案相比，对象新增必填的 `language`、`category`，允许匿名对象。原有样例需要补齐分类，读取关系的代码需要识别无位置的 `structural`。旧协议没有逐次引用的源码位置，不能靠更名无损转换，需从语义分析结果重新构图。
