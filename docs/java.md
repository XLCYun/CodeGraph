# Java 语言支持包

`codegraph-java` 使用 JDK 的 javac 解析 Java 主源码。Maven 和 Gradle 分别提供项目模型，共用同一套符号绑定和图输出。统一入口只读取[注册清单](../analyzers/java/pack.json)中的文件特征和授权要求。CLI 不解析 POM、构建脚本或 Java 语法。

## 从源码运行

准备 Go 1.23、Python 3、curl 和 JDK 17 或 21。确保 `javac` 在 PATH 内，`JAVA_HOME` 指向用于分析的 JDK。运行时若没有设置 `JAVA_HOME`，启动器会尝试 PATH 中的 `java`。分析 Gradle 项目时还需本地 Gradle，已测试 8.14.3。

```sh
python3 tools/build_java.py --with-go
bin/codegraph build ./maven-project --offline > graph.json
bin/codegraph build ./maven-project --file src/main/java/demo/Run.java --offline > review.json
```

使用已有的 TypeScript 和 Go 注册清单可生成四语言 CLI。保留同一目录里的启动程序和资源。

```sh
python3 tools/build_typescript.py --with-go
python3 tools/build_java.py --registry "dist/typescript/registry_$(go env GOHOSTOS)_$(go env GOHOSTARCH).json"
```

## Gradle 必须显式确认信任

发现选中的 `settings.gradle`、`settings.gradle.kts`、`build.gradle` 或 `build.gradle.kts` 后，CLI 在安装或启动任何语言包前检查本次授权。缺少授权时即使有其他可用项目也返回退出码 2，stdout 为空，stderr 形如

```json
{"code":"workspace_trust_required","message":"加载项目可能执行构建脚本。请先确认信任此工作区，再传入 --trust-workspace。"}
```

调用应用根据错误码展示工作区和执行构建脚本的风险。只有用户同意后才对同一请求增加参数重试。应用也可在第一次调用前完成确认。不要根据仓库内容自动重试。每次调用单独授权，CLI 不交互、不缓存授权。

```sh
export GRADLE_HOME=/opt/gradle-8.14.3
bin/codegraph build ./trusted-project --trust-workspace --offline > graph.json
```

子进程的规划和分析请求都检查顶层 `trustWorkspace`。仅显式布尔值 `true` 有效。配置文件和环境变量都不能授予信任。使用 `--file` 时，目录中没有任何所选文件的 Gradle 入口会被排除。选择同目录内 Maven 和 Gradle 中的一个时，请在配置中指定 `buildSystem` 或 `projectFile`。

## 入口和项目模型

```json
{
  "projects": [
    {"root": "service", "language": "java", "buildSystem": "maven", "projectFile": "pom.xml"},
    {"root": "client", "language": "java", "buildSystem": "gradle", "projectFile": "settings.gradle.kts",
     "environment": {"gradleHome": "${GRADLE_HOME}"}}
  ]
}
```

配置沿用[现有 Schema](../schema/configuration.schema.json)。省略 `projects` 时自动发现项目。Java 的环境键按构建系统校验。路径相对项目入口目录，支持 `${NAME}`。显式路径失效时报告失败，不能静默替换。

### Maven

[Maven Model Builder](https://maven.apache.org/ref/3.9.11/maven-model-builder/) 读取有效 POM。按 `modules` 收集子模块，按依赖坐标连接当前构建中的模块。每个模块只加载自身及可见依赖中的源码，两个无依赖关系的模块可以有同名的类。主源码目录默认是 `src/main/java`。项目依赖由本地仓库提供，可通过 `environment.localRepository` 指定，默认使用 `~/.m2/repository`。不启动 Maven、Wrapper 或项目插件。

首版处理常见的编译期 JAR、provided 依赖和工程内的普通模块依赖。缺少父 POM 或导入的 BOM 时尝试从原始 POM 提取基本信息，报告 `missing_context`。尚未复现外部传递依赖的完整仲裁、所有 profile、插件添加的源码根和注解处理器生成代码。缺少签名时应先检查真实构建环境和图中的问题。

### Gradle

通过 [Tooling API](https://docs.gradle.org/current/userguide/tooling_api.html) 的 [useInstallation](https://docs.gradle.org/current/javadoc/org/gradle/tooling/GradleConnector.html) 选择已有安装。项目指定的 `environment.gradleHome` 优先于 `GRADLE_HOME`。不调用项目 Wrapper，不自动安装 Gradle。加载模型时使用离线解析并关闭 Gradle 的工具链自动下载。[初始化脚本](../analyzers/java/model.gradle)在项目配置后读取各个 `main` 的 `JavaCompile` 源文件、编译路径和版本，将依赖的类目录或 JAR 对应到生产它们的项目。分析器不请求执行编译或测试任务。

单个入口只在分析时配置 Gradle。发现嵌套的 Gradle 入口时，规划阶段也会加载父项目模型，以确认哪些目录是实际成员。这种情况下构建配置可能运行两次，两个阶段都检查本次授权。

加载模型会运行设置脚本、插件和其他构建逻辑，可能写入缓存、启动 Gradle daemon，或执行项目自定义操作。离线选项不能阻止构建代码自行联网或访问本机文件。授权应覆盖整个工作区，不能只信任所选 Java 文件。首版面向标准 Java 插件的单构建与多项目构建，暂不承诺 Android 变体、复合构建、任意自定义任务或额外 source set。

## Java 语义

- [JavacTask](https://docs.oracle.com/en/java/javase/21/docs/api/jdk.compiler/com/sun/source/util/JavacTask.html) 执行 parse 和 analyze，关闭注解处理和隐式编译，不生成应用的 class 文件。项目配置的语言版本通过 `--release` 约束 javac。仅配置源码版本时也用该版本限制标准库 API。未声明版本时使用本机 JDK 的默认版本。
- [Trees](https://docs.oracle.com/en/java/javase/21/docs/api/jdk.compiler/com/sun/source/util/Trees.html) 取得引用目标和源码范围。[Elements.overrides](https://docs.oracle.com/en/java/javase/21/docs/api/java.compiler/javax/lang/model/util/Elements.html) 检查重写与实现。接口调用绑定到静态方法，另记实现关系。方法引用、调用、读取及写入分别建模。重载冲突保留问题，不按同名猜测。
- 保留参数、局部变量和直接接收者。显式类型和 `var` 推断类型均可沿 `code.has_type` 查到声明。列按 UTF-16 码元计算。遇到 [Java 的 Unicode 转义](https://docs.oracle.com/javase/specs/jls/se21/html/jls-3.html#jls-3.3) 时仍使用物理文件中的原始范围。`--file` 保留直接目标及其父链，未选文件的源码目标带 `code.declaration_only`。
- 当前以 UTF-8 主源码和普通 classpath 为范围。暂不承诺 JPMS 模块路径、测试源码、完整泛型实例与数组类型对象、预览语法、反射及运行时注入。遇到语法错误或缺依赖时部分绑定可能无法取得，图中的调用数量不能当作实际运行次数。

## 打包和回归

`python3 tools/build_java.py` 只构建主机语言包。`--matrix` 构建 macOS、Linux 和 Windows 的 amd64、arm64 制品。打包脚本验证固定版本的 Maven 3.9.11 和 Gradle Tooling API 8.14.3 下载摘要，随包分发启动器、分析器 JAR、所用库、模型脚本与许可。JDK 及 Gradle 安装由使用者提供。当前包为开发版，未发布到 GitHub Releases。

```sh
python3 tools/build_java.py --with-go
CODEGRAPH_JAVA_BIN=bin python3 -m unittest discover -s tests -p test_java.py -v
python3 tools/verify_mybatis.py ./mybatis-3-mybatis-3.5.19 --full
```

测试依赖 Python 的 `jsonschema`。设置 `GRADLE_HOME` 后运行自建的 Gradle 样例。[Java CI](../.github/workflows/java.yml) 在六种主机上安装并运行语言包，Linux amd64 额外校验固定版本的 [MyBatis 3.5.19](https://github.com/mybatis/mybatis-3/tree/mybatis-3.5.19)。

MyBatis 使用空的本地 Maven 仓库，检查未下载依赖时仍然可信的静态关系。对单个文件和全部 386 个主源码文件核对同样的 7 处调用。全量图另查两组重载实现。例如 [DefaultSqlSession 第 154 行](https://github.com/mybatis/mybatis-3/blob/mybatis-3.5.19/src/main/java/org/apache/ibatis/session/defaults/DefaultSqlSession.java#L154) 必须指向 [Executor 第 42 行的四参数 query](https://github.com/mybatis/mybatis-3/blob/mybatis-3.5.19/src/main/java/org/apache/ibatis/executor/Executor.java#L42)，不能误连六参数版本或具体实现。
