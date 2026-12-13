# TypeScript 与 JavaScript 支持包

一个 `codegraph-typescript` 进程处理一次规划或构图请求。它用项目自己的编译选项加载已有源码和声明，输出与 Go 相同的 [v1 图](contract.md)。当前开发包尚未发布。

## 构建与安装

在 CodeGraph 仓库根目录执行。构建机需要 Go SDK、Python 3 和 curl。首次构建会下载并核验[固定输入](../analyzers/typescript/runtime.json)。分析时由小型原生启动程序运行包内的 Node.js 24.18.0，加载 TypeScript 6.0.3 和配套标准库声明。无需项目提供 Node.js 或全局 `tsc`。

```sh
python3 tools/build_typescript.py --with-go
bin/codegraph build ./demo --offline > graph.json
bin/codegraph build ./demo --offline --file web/src/run.ts > review.json
```

保留同次构建的 `bin/codegraph`、`bin/codegraph-go`、`bin/codegraph-typescript` 和 `bin/codegraph-typescript.d/`。Windows 程序带 `.exe`。资源目录包含运行时、编译器、声明、分析器脚本及许可。每个文件的 SHA-256 由构建时清单固定。安装与缓存规则见[接入协议](analyzer-protocol.md#构建和安装)。

省略 `--with-go` 单独构建本机 TypeScript 支持包，清单位于 `dist/typescript/registry_<os>_<arch>.json`。改用 `--matrix` 生成 macOS、Linux、Windows 的 amd64 和 arm64 归档与清单。构建不会上传或发布制品。

## 项目范围

自动发现优先使用同目录的 `tsconfig.json`，其次使用 `jsconfig.json`。发现时跳过点目录、`node_modules`、`vendor`、`dist`、`build` 和 `coverage`。仅有 `package.json` 时不会推测编译选项。下列 `codegraph.json` 也可显式选择入口。

```json
{
  "version": 1,
  "projects": [
    {"root": "server", "language": "go", "projectFile": "go.mod"},
    {"root": "web", "language": "typescript", "buildSystem": "tsc", "projectFile": "tsconfig.json"},
    {"root": "scripts", "language": "javascript", "projectFile": "jsconfig.json"}
  ]
}
```

- `language` 选择支持包。源码对象按实际扩展名区分语言。支持 `.ts`、`.tsx`、`.mts`、`.cts`、`.js`、`.jsx`、`.mjs`、`.cjs`。JavaScript 的纳入和类型检查遵循 `allowJs`、`checkJs` 等项目配置。本包不接受额外的 `environment` 键。
- [编译器 API](https://github.com/microsoft/TypeScript/wiki/Using-the-Compiler-API)解析继承配置、根文件、模块解析选项和路径别名。项目范围包括从根文件实际加载的本地导入。没有作为根文件或被导入的文件不会展开。只读已有依赖和类型声明，不运行项目脚本，不生成编译输出。分析进程关闭 `traceResolution` 和 `noCheck`，保证标准流只输出协议 JSON，并保留绑定所需的类型诊断。原始配置文件不变。
- 按 [Project References](https://www.typescriptlang.org/docs/handbook/project-references.html) 遍历子项目。每个配置建立自己的 Program，同一引用树里优先使用被引用项目的源码，重复发现的子入口不再另起任务。多个独立入口都能直接认领同一选中文件时返回 `invalid_request`，可用显式配置缩小范围。
- `--file` 只展开选中文件。对直接指向的其他源码声明保留归属和 `code.declaration_only`。已经解析到的第三方声明使用 `origin: "external"`。依赖缺失时保留其余可信结果，检查 `issues` 中的位置和项目覆盖缺口。缺少继承的配置会影响对应项目，语法错误的配置返回 `invalid_configuration`。

## 静态语义

```ts
interface Store { save(key: string): void; save(key: number): void }
function run(s: Store, x: any) {
  const local = s
  s.save("one")
  local.save(1)
  s.save(true)
  x.save(1)
}
```

| 证据 | 图中的结果 |
| --- | --- |
| `s: Store` 与 `local = s` | 参数和局部变量有各自的 ID。两条 `code.has_type` 都指向同一接口，分别为显式引用和推断关系。 |
| 前两个调用 | 从 `run` 分别指向字符串与数字重载的声明，各自保留接收者和 UTF-16 位置。 |
| `s.save(true)` | 诊断 TS2769，记录 `unresolved`，不连向错误恢复时返回的候选。 |
| `x.save(1)` | 缺少静态调用目标，记录 `dynamic`。 |

在这个样例上比较了 6.0.3 和 [7.1.1 RC](https://devblogs.microsoft.com/typescript/announcing-typescript-7-1-rc/)。两者都能选中正确的两个重载，也都可能在 TS2769 时返回第一个签名。当前采用 6.0.3，AST、符号、类型和诊断可在同一个 Node.js 进程内取得。7.1 RC 的实验结果仅用于选型。

多处接口声明合并位置，重载和遮蔽变量分别保留。显式继承和实现逐项检查，使用 `code.extends`、`code.implements`。不枚举结构兼容类型，不推断运行时分派。

- `Box<number>` 与 `Box<string>` 使用不同的 `generic_instance` 对象。每个实例经 `typescript.generic_type` 指向 `Box` 声明。类型检查器在同一 Program 内认定相同的实例可共用 ID。
- `const Ctor = Disk` 的类型是构造器类型，沿 `typescript.constructor_of` 可找到类。`const disk = new Disk()` 的类型指向类的实例类型。没有显式构造器时，可确认的构造调用指向类下的隐式构造器。
- 当前优先覆盖命名类型、基本类型和实际可定位的调用。复杂联合类型、生成类型和动态属性可能没有唯一目标。没有 Vue 单文件组件、打包器插件或运行时模块别名的专用加载器。

## 真实项目回归

固定 [Grafana v12.0.0 源码](https://github.com/grafana/grafana/tree/4c0e7045f97f356716755b47183b22e7f12bb4bf/packages/grafana-data)。[CI](../.github/workflows/typescript.yml) 校验源码归档，只补齐 `@grafana/tsconfig@2.0.0`，保留业务依赖缺失的场景。首次选取 `src/text/` 下的 `markdown.ts`、`string.ts` 和 `text.ts`，再对整份 `packages/grafana-data/tsconfig.json` 运行同样的六个检查点。

```sh
CODEGRAPH_TYPESCRIPT_BIN="$PWD/bin" python3 -m unittest discover -s tests -p test_typescript.py -v
python3 tools/verify_grafana.py /path/to/grafana --full
```

单元测试需要 Python 的 `jsonschema`。复核脚本要求传入 Grafana 仓库根目录。`--full` 增加整个 `grafana-data` 项目，范围不含其他独立项目。校验项包括调用者、调用位置、目标文件、目标名称或匿名箭头、声明位置与是否只保留声明。例如两个 Markdown 渲染函数都应定位到 `sanitize.ts` 中的 `sanitizeTextPanelContent`。六个样本能验证绑定没有漂移，不能据此推算整个项目的准确率。
