# Go 分析覆盖基准 · Kubernetes

[返回 Go 提案](README.md) · [15 组调用点与声明位置](kubernetes.calls.json)

**选择 [Kubernetes v1.32.0](https://github.com/kubernetes/kubernetes/tree/70d3cc986aa8221cd1dfb1121852688902d3bf53) 作为固定回归样本。** 它同时包含多个模块、vendor、泛型、嵌入接口、生成代码和平台专用文件。这个历史版本的 [go.work](https://github.com/kubernetes/kubernetes/blob/v1.32.0/go.work) 声明 Go 1.23.0，适合用本地 Go 1.23.8 建立可复查的基线。升级样本时保留旧基线，避免把上游文件变化当作分析器退化。

## 1. 先检查有没有漏掉整个模块

快照固定在 `70d3cc986aa8221cd1dfb1121852688902d3bf53`。在 macOS/arm64 上用 Go 1.23.8 选择 Linux/amd64 源码，`CGO_ENABLED=0`，无额外标签，使用仓库中的 vendor，排除测试文件。对比同一工作区中的两组 `go list` 入口。

| 入口 | 模块 | 包记录 | 含普通源码的包 | 仅含测试文件的包 | 去重普通源码文件 |
| --- | ---: | ---: | ---: | ---: | ---: |
| 仅根目录 `./...` | 1 | 1,283 | 1,198 | 85 | 3,194 |
| 展开全部 `use` 成员 | 32 | 2,557 | 2,464 | 93 | 8,017 |

只查根目录会漏掉 **4,823 个普通 Go 文件**。两组清单都没有包加载错误。统计取自 `go list` 的 `GoFiles` 和 `CgoFiles`，排除依赖包、测试文件和构建条件不匹配的文件。项目内已选中的生成文件计入分母。结果只适用于上述版本和配置。

使用已经准备好的指定源码快照，在其根目录用 Python 3 复核清单。下列命令仅列出包，不运行测试、生成器或项目程序。

```python
import json, os, pathlib, subprocess

root = pathlib.Path.cwd()
env = dict(os.environ, GOENV="off", GOFLAGS="", GOWORK=str(root / "go.work"),
           GOTOOLCHAIN="local", GOPROXY="off", GONOPROXY="none",
           GOOS="linux", GOARCH="amd64", CGO_ENABLED="0")

def go(*args):
    return subprocess.check_output(["go", *args], env=env, text=True)

def packages(patterns):
    data = go("list", "-mod=vendor", "-json", *patterns)
    decoder, offset = json.JSONDecoder(), 0
    while offset < len(data):
        if data[offset].isspace():
            offset += 1
            continue
        pkg, offset = decoder.raw_decode(data, offset)
        yield pkg

members = json.loads(go("work", "edit", "-json"))["Use"]
for patterns in [["./..."], [m["DiskPath"] + "/..." for m in members]]:
    rows = list(packages(patterns))
    sources = {pathlib.Path(p["Dir"]) / f for p in rows
               for f in p.get("GoFiles", []) + p.get("CgoFiles", [])}
    regular = sum(bool(p.get("GoFiles") or p.get("CgoFiles")) for p in rows)
    tests = sum(not (p.get("GoFiles") or p.get("CgoFiles"))
                and bool(p.get("TestGoFiles") or p.get("XTestGoFiles")) for p in rows)
    print(len({p["Module"]["Path"] for p in rows}), len(rows), regular, tests, len(sources))
```

## 2. 再检查同名方法到底调用了谁

使用临时 Go 程序，固定 `x/tools v0.26.0` 和 `x/mod v0.21.0`，保持上一节的目标环境，用 `packages.LoadSyntax | packages.NeedModule` 一次加载这些入口。

```text
./staging/src/k8s.io/sample-controller/...
./staging/src/k8s.io/client-go/util/workqueue
./staging/src/k8s.io/client-go/listers/apps/v1
./staging/src/k8s.io/client-go/kubernetes/typed/apps/v1
./staging/src/k8s.io/client-go/kubernetes
```

实测 18 个入口包、57 个 AST 文件，入口包的 `Errors` 为空，`IllTyped` 均为假。对 [controller.go](https://github.com/kubernetes/kubernetes/blob/v1.32.0/staging/src/k8s.io/sample-controller/controller.go) 中选出的 15 个调用，通过 `Selections` 或 `Uses` 找到函数，用 `Func.Origin()` 在项目包的 `Defs` 中查找声明。下表行号从 1 开始，方便在 GitHub 上核对。

| 调用位置 | 预期声明 | 能发现的错误 |
| --- | --- | --- |
| [201 行](https://github.com/kubernetes/kubernetes/blob/v1.32.0/staging/src/k8s.io/sample-controller/controller.go#L201) 的 `c.workqueue.Get()` | [`TypedInterface[T].Get`](https://github.com/kubernetes/kubernetes/blob/v1.32.0/staging/src/k8s.io/client-go/util/workqueue/queue.go#L32) | 嵌入接口和泛型实例被误连到具体实现 `(*Typed[T]).Get` |
| [245 行](https://github.com/kubernetes/kubernetes/blob/v1.32.0/staging/src/k8s.io/sample-controller/controller.go#L245) 的 `Foos(...).Get(...)` | [`FooNamespaceLister.Get`](https://github.com/kubernetes/kubernetes/blob/v1.32.0/staging/src/k8s.io/sample-controller/pkg/generated/listers/samplecontroller/v1alpha1/foo.go#L62) | 丢失前一次调用的返回类型 |
| [267 行](https://github.com/kubernetes/kubernetes/blob/v1.32.0/staging/src/k8s.io/sample-controller/controller.go#L267) 的 `Deployments(...).Get(...)` | [`DeploymentNamespaceLister.Get`](https://github.com/kubernetes/kubernetes/blob/v1.32.0/staging/src/k8s.io/client-go/listers/apps/v1/deployment.go#L62) | 跨模块同名方法混淆 |
| [270 行](https://github.com/kubernetes/kubernetes/blob/v1.32.0/staging/src/k8s.io/sample-controller/controller.go#L270) | `AppsV1`、`Deployments`、`Create`、`newDeployment` 四个独立目标 | 链式或嵌套调用只取最外层 |
| [318 行](https://github.com/kubernetes/kubernetes/blob/v1.32.0/staging/src/k8s.io/sample-controller/controller.go#L318) 的 `foo.DeepCopy()` | [`(*Foo).DeepCopy`](https://github.com/kubernetes/kubernetes/blob/v1.32.0/staging/src/k8s.io/sample-controller/pkg/apis/samplecontroller/v1alpha1/zz_generated.deepcopy.go#L39) | 过滤掉已生成的项目源码 |

另做两组对照。只加载前四个入口时，`AppsV1` 有类型绑定，但声明不在这批项目 AST 里。加入最后一个入口后，15 个调用都能回到项目源码。对 [`fooLister`](https://github.com/kubernetes/kubernetes/blob/v1.32.0/staging/src/k8s.io/sample-controller/pkg/generated/listers/samplecontroller/v1alpha1/foo.go#L38) 调用 `types.Implements`，值类型返回 `false`，指针类型返回 `true`。

## 3. CodeGraph 的验收条件

- **范围**。在相同条件下，将加载器选中的项目源码路径集合与清单逐项比较，报告漏选和误选。不要从图中声明位置反推所有参与分析的文件。整个工作区可按需安排在夜间 CI。
- **绑定**。用 [JSON 检查点](kubernetes.calls.json) 的 `site` 找到唯一的 `call`，沿 `targetId` 检查目标的 `declarations` 包含预期文件与名称范围。坐标从 0 开始，以 UTF-16 记列，忽略实际 ID 字面值。要求 15 处全部匹配，无重复调用、无额外猜测目标。另验 `*fooLister → FooLister` 成立，`fooLister → FooLister` 不成立。
- **缺口**。用隔离副本制造依赖缺失，要求受影响位置或模块出现 `missing_context`，未受影响的绑定保持。另用小样例覆盖作用域遮蔽、类型转换、函数变量、测试变体和错误恢复。
- **资源**。按相同平台、缓存状态和包范围记录耗时、峰值内存、图大小、错误目标数及各类未解析数。分开报告自动排除的文件与分析失败的文件。

## 4. CodeGraph 实测结果

2026-12-12 在上述快照和平台上运行[可选回归测试](../../internal/goanalyzer/kubernetes_test.go)。配置和依赖选择复用 Go 分析器。范围检查读取整个工作区的文件清单。语义检查将包范围限制为第 2 节的五项，复用相同的项目模型和构图逻辑，再对序列化结果校验 Schema、引用端点和源码位置。用户 CLI 没有新增包过滤参数。

| 检查 | 结果 |
| --- | --- |
| 文件清单 | 8,017 条路径，与原生 `go list -mod=vendor` 基线一致。没有漏选或额外路径 |
| 样本绑定 | 15 / 15 个调用点各有一条调用边，目标名称、文件和名称范围全部匹配 |
| 接口实现 | `*fooLister → FooLister` 1 条，`fooLister → FooLister` 0 条 |
| 样本图 | 3,437 个对象，7,040 条关系，10 个 `dynamic` 问题，JSON 为 1,907,100 字节 |
| 资源 | 复用本机已有 Go 编译缓存。文件清单检查 4.39 秒。单独运行已编译的样本测试进程耗时 15.51 秒，`/usr/bin/time -l` 报告最大常驻内存 386,203,648 字节 |
| 项目文件 | 运行前后比对 66 个模块、工作区及对应的校验和文件，内容相同 |

路径采用根目录相对路径和 `/` 分隔符。去重排序后每行一个路径，最后一行也带 LF。基线的 SHA-256 为 `2d33997475ff07c0013a34f816f5de6a98666d3f83e0e3c45a85e9b8c6db39cf`。可在第 1 节脚本的全成员循环中用下列片段复算。

```python
import hashlib
paths = sorted(p.relative_to(root).as_posix() for p in sources)
print(hashlib.sha256("".join(p + "\n" for p in paths).encode()).hexdigest())
```

在 CodeGraph 根目录执行下面的命令。`CODEGRAPH_KUBERNETES_ROOT` 指向已准备好的快照，省略时普通测试会跳过这两项。`CODEGRAPH_KUBERNETES_GRAPH` 可选，指定后只在样本检查通过时写入图。

```sh
mkdir -p dist
CODEGRAPH_KUBERNETES_ROOT=/absolute/path/to/kubernetes \
CODEGRAPH_KUBERNETES_GRAPH="$PWD/dist/kubernetes-sample.json" \
go test -count=1 -v ./internal/goanalyzer -run '^TestKubernetes'
```

这些结果验证了工作区的文件范围和选定调用的映射。全量语义构图、整图传输和资源测量仍待完成。样本命中率不能外推到其他调用或其他版本。
