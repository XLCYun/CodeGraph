# 九门语言的对象与关系示例

[样例图](graph.json)把下面各段源码中与提案相关的对象放在同一张图里。这里只展示需要检查的关系，省略无关的内置类型和容器。ID 为方便阅读而取名，使用方不能解析 ID 来判断语言或类型。每个代码块独立从第 0 行起算。

## Rust · `store.rs`

```rust
trait Store { fn save(&self); }
struct Disk;
impl Store for Disk { fn save(&self) {} }
```

`rs_impl` 是匿名的 `extension / impl`，方法 `rs_save` 归它所有。`impl` 分别引用 `Store` 和 `Disk`。查类型实现关系直接看 `rs_disk → rs_trait`，无需从方法名推断。

## TypeScript · `counts.ts`

```typescript
interface Bag { [key: string]: number }
type Counts = Bag
```

`ts_index` 是没有名字的索引签名，位置指向 `[`。`ts_counts` 与 `ts_bag` 各有独立身份，类型别名右侧的引用指向 `ts_bag`。

## JavaScript · `cache.js`

```javascript
function init() {}
class Cache { static { init() } }
```

静态初始化块 `js_static` 可以发出调用，自身没有可调用的函数名。`js_static → js_init` 只有一条 `call`，不会再给 `Cache` 重复记一次。

## Python · `service.py`

```python
def trace(fn):
    return fn

@trace
def run(x):
    x.save()
```

`@trace` 绑定到 `py_trace`，用 `python.decorator` 标记引用的用途。`x` 绑定到参数 `py_x`，但没有足够信息确定 `save` 的目标。因此只为方法名记录一条 `dynamic` 问题，不连到其他文件里的同名方法。

## Java · `Entry.java`

```java
interface Row {}
record Entry(int id) implements Row {}
class Use { int read(Entry e) { return e.id(); } }
```

`Entry → Row` 在 `implements Row` 处有显式引用。`id` 组件和 [record 隐式访问器](https://docs.oracle.com/javase/specs/jls/se21/html/jls-8.html#jls-8.10.3)是两个对象。`e.id()` 调用 `java_get_id`，后者通过 `java.accessor_for` 指向 `java_id`。使用方可以据此导航到组件，同时明确访问器没有手写声明。

## Go · `store.go`

```go
package demo
type Store interface { Save() }
type Disk struct{}
func (Disk) Save() {}
func Run(s Store) { s.Save() }
func Start() { Run(Disk{}) }
```

`Run(Disk{})` 要求 `Disk` [满足接口](https://go.dev/ref/spec#Implementing_an_interface) `Store`。类型检查确认后记录 `go_disk → go_store`，没有可标为 `implements` 的引用点。`s.Save()` 仍然只指向 `go_contract`，查 `go_save` 的直接调用方得到空集。

## C# · `Counter.cs` 和 `Read.cs`

```csharp
partial class Counter { public int Value { get; set; } }
```

```csharp
partial class Counter { public int Read() => Value; }
```

两个文件中的 [partial 声明](https://learn.microsoft.com/en-us/dotnet/csharp/programming-guide/classes-and-structs/partial-classes-and-methods)对应同一个 `cs_counter`。从 `Read.cs` 的 `Value` 跳到 `Counter.cs` 的属性。两个访问器是属性的子对象，属性读取记一次 `code.reads`。

## C · `size.c`

```c
#define LIMIT 8
int size(void) { return LIMIT; }
```

在预处理上下文确定时，`LIMIT` 作为宏有自己的 ID。`c_size → c_limit` 是 `c.macro_use` 引用。缺少上下文且有多个可能定义时，不按同名合并宏。

## C++ · `box.cpp`

```cpp
template<class T> struct Box {};
template<> struct Box<int> {};
int read(Box<int>) { return 1; }
int read(double) { return 2; }
int run() { return read(Box<int>{}); }
```

模板 `cpp_box` 与显式特化 `cpp_int_box` 通过 `cpp.specializes` 相连。两个 `read` 重载各有 ID，最后一行只调用 `cpp_read_box`。`signature` 帮助人辨认重载，绑定由语言分析结果决定。
