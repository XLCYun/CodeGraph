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

## 4. 文件清单和选定包回归

2026-12-12 在上述快照和平台上运行[可选回归测试](../../analyzers/go/internal/goanalyzer/kubernetes_test.go)。配置和依赖选择复用 Go 分析器。范围检查读取整个工作区的文件清单。语义检查将包范围限制为第 2 节的五项，复用相同的项目模型和构图逻辑，再对序列化结果校验 Schema、引用端点和源码位置。用户 CLI 没有新增包过滤参数。

| 检查 | 结果 |
| --- | --- |
| 文件清单 | 8,017 条路径，与原生 `go list -mod=vendor` 基线一致。没有漏选或额外路径 |
| 样本绑定 | 15 / 15 个调用点各有一条调用边，目标名称、文件和名称范围全部匹配 |
| 接口实现 | `*fooLister → FooLister` 1 条，`fooLister → FooLister` 0 条 |
| 样本图 | 3,437 个对象，7,040 条关系，10 个 `dynamic` 问题。本次逐包处理后的 JSON 为 1,908,356 字节。图内 ID 长度和顺序可能影响体积 |
| 资源 | 本次加载器清单测试用时 3.95 秒，选定包的绑定测试用时 3.09 秒。两者均为 Go 测试报告的单次耗时 |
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
go -C analyzers/go test -count=1 -v ./internal/goanalyzer -run '^TestKubernetes'
```

### 单文件审查回归

2026-12-13 在相同快照上使用开发版 CLI，只展开 `sample-controller/controller.go`。在 CodeGraph 根目录运行以下命令，`CODEGRAPH_KUBERNETES_ROOT` 指向准备好的快照。

```sh
go run ./tools/build
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 bin/codegraph build "$CODEGRAPH_KUBERNETES_ROOT" \
  --file staging/src/k8s.io/sample-controller/controller.go --offline > dist/kubernetes-controller.json
```

本次 Go 1.23.8 实测得到 356 个对象和 575 条关系，其中 234 个对象是未选文件中仅保留声明的项目符号及其归属对象。所有带位置的关系与唯一一个 `dynamic` 问题都在选中文件中。15 个调用点全部命中与选定包测试相同的目标名称、文件及 UTF-16 范围。

`TestKubernetesSelectedFile` 还检查文件清单恰好只有这一项、未选文件中的声明带有 `code.declaration_only` 标记、没有范围外引用或诊断位置。对象数和关系数用于观察变化，验收以实际绑定与范围为准。

## 5. 全工作区的 CLI 构图和交付

2026-12-12 使用同一份快照和 32 个工作区成员，从 CLI 入口执行离线构图。包含从项目发现、子进程分析、结果校验到 stdout 写入本地文件的全过程。独立复核在构图结束后运行。

| 检查 | 结果 |
| --- | --- |
| 入图范围 | 2,464 个有普通源码的项目包。包声明覆盖的 8,017 个文件与第 4 节独立加载清单的路径摘要一致 |
| 图大小 | 582,559,389 字节，约 555.6 MiB |
| 对象与关系 | 540,960 个对象，2,600,087 条关系。其中 335,442 条 `call`、1,989,374 条 `reference`、275,271 条 `structural` |
| 静态绑定 | 15 个样本调用全部匹配，错误目标 0 个。指针实现 1 条，值类型误连 0 条 |
| 缺口 | 8,243 个 `dynamic` 调用。未报告 `unresolved`、`ambiguous` 或 `missing_context` |
| 全流程用时 | 60.53 秒，退出码 0，stderr 为空。包含临时文件读写、分批校验和最终交付 |
| 进程组 RSS 采样峰值 | 819,920 KiB，约 801 MiB。CLI 单独峰值 819,920 KiB，Go 分析器单独峰值 737,680 KiB，其他 Go 子进程同时合计最高 242,176 KiB |
| 源码目录 | 工作区涉及的 66 个文件摘要全部相同。另对照初始源码压缩包，整个目录的 75 个 `go.mod`、`go.sum`、`go.work`、`go.work.sum` 无新增、删除或内容变更 |

测量主机为 macOS ARM64，内存 8 GiB，Go 1.23.8。使用本机已有 Go 缓存、快照自带的 vendor 和同次构建的两个程序。目标为 Linux/amd64，关闭 cgo 和测试变体。用单调时钟计时，每隔约 0.5 秒按进程组采集 `ps` 的 RSS，将同一时刻仍在运行的进程相加后取最高值。各进程的峰值会出现在不同时间。采样可能错过瞬时尖峰，也可能重复计入共享内存。`GOMEMLIMIT` 是每个 Go 进程的软限制。

原先的 CLI 在 2 分钟子进程时限处失败，没有输出图。即便延长时限，原来的 64 MiB 结果上限也容纳不了这张图。改为逐包分析、磁盘暂存和分批校验后，调用方依旧收到一份 v1 JSON。临时空间和超时设置见[大图交付](../../docs/cli.md)。上表记录单独运行 CLI 的一次测量。

增加外部依赖声明不完整的诊断后，另一次全量复跑用时 88.13 秒，进程组 RSS 采样峰值为 771,984 KiB。当时还在运行其他回归测试。两次全量图逐字节一致。不同机器、缓存和并发负载会影响性能，图内 ID 也不承诺跨构建稳定。

在 CodeGraph 根目录复现。先准备好第 1 节的源码快照，保证目录中没有额外的 `codegraph.json`。先用主机平台编译两个程序，再仅对构图命令指定目标平台。

```sh
export CODEGRAPH_KUBERNETES_ROOT=/absolute/path/to/kubernetes
go run ./tools/build
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 GOMAXPROCS=4 GOMEMLIMIT=1600MiB \
  bin/codegraph build "$CODEGRAPH_KUBERNETES_ROOT" --offline > dist/kubernetes-full.json &&
  uv run --with ijson python tools/verify_kubernetes.py dist/kubernetes-full.json
```

[独立复核脚本](../../tools/verify_kubernetes.py)分段读取 CLI 交付的文件，只保留清单、计数和待检查的声明。它核对文件路径摘要、15 个调用点、接口实现正反例和缺口原因。文件清单与路径摘要判断覆盖范围，抽查结果只代表这些调用点。动态函数值仍然没有唯一的静态目标，不能由这些检查推算全部调用的准确率。

## 6. Go 预发布版和持续回归

2026-12-13 用 [Go RC1](https://github.com/XLCYun/CodeGraph/releases/tag/analyzer-go-v0.1.0-rc.1) 的分析器复核同一快照。前端由 Go 1.27.5、`x/tools v0.54.0` 和 `x/mod v0.44.0` 构建，项目 SDK 独立选择。

| 项目 SDK | 文件清单 | 选定包的语义检查 | 全工作区图 |
| --- | --- | --- | --- |
| 1.23.8 | 8,017 个路径与基线一致 | 15 个调用点和接口实现正反例通过 | 与第 5 节文件逐字节一致 |
| 1.26.12 | 相同 | 通过 | 本轮未运行 |
| 1.27.5 | 相同 | 通过 | 本轮未运行 |

macOS ARM64 主机运行 RC1 的 CLI，目标 Linux/amd64，关闭 cgo 和测试变体，使用现成缓存。`/usr/bin/time -l` 记录全量构图耗时 37.83 秒，最大常驻内存 789,397,504 字节。该内存指标与第 5 节的进程组采样口径不同。

[GitHub Actions 工作流](../../.github/workflows/go-kubernetes.yml)在 Linux 上校验源码归档 SHA-256，用同一份前端测试程序依次切换三套项目 SDK，[首次运行全部通过](https://github.com/XLCYun/CodeGraph/actions/runs/48995868426)。工作流对相关文件的推送和发往 `codex/rebuild` 或 `main` 的相关 PR 执行清单、选定包与单文件检查。全量复核沿用第 5 节命令，使用 RC1 时将 CLI 路径改为对应平台的预发布程序。仓库只保存验证脚本、固定检查点和基线。

## 7. PR #16 修复后的回归记录

2026-12-13 用 `codex/golang` 的 `1df77e2` 和 Go 1.23.8 重跑同一份 Kubernetes v1.32.0 快照。以下结果来自本地构建的 CLI 和分析器。第 5 节保留早期测量，第 6 节记录已发布的 RC1。

| 分析范围 | 对象 | 关系 | `dynamic` |
| --- | ---: | ---: | ---: |
| 仅展开 `controller.go` | 364 | 581 | 1 |
| 选定包 | 3,491 | 7,089 | 10 |
| 全工作区 | 542,002 | 2,602,937 | 8,243 |

单文件图保留了 240 个只提供声明的对象。全量图覆盖 2,464 个包、8,017 个文件，文件路径摘要与原基线一致。输出共 583,270,286 字节，包含 335,442 条调用、1,990,746 条引用和 276,749 条结构关系。独立复核命中全部 15 个调用目标，指针实现与值类型反例均通过。未出现 `unresolved`、`ambiguous` 或 `missing_context`。
