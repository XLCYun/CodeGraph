package codegraph;

import com.sun.source.tree.*;
import com.sun.source.util.*;
import java.io.*;
import java.nio.charset.StandardCharsets;
import java.nio.file.*;
import java.util.*;
import javax.lang.model.element.*;
import javax.lang.model.type.*;
import javax.lang.model.util.*;
import javax.tools.*;

final class JavaAnalysis {
    final Graph graph;
    final Trees trees;
    final Elements elements;
    final Types types;
    final Map<CompilationUnitTree,Source> sources = new IdentityHashMap<>();
    private final Map<Element,String> ids = new IdentityHashMap<>();
    private final String scope;
    private final Set<Element> conflicts = Collections.newSetFromMap(new IdentityHashMap<>());

    private JavaAnalysis(Graph graph, JavacTask task, String scope) {
        this.graph = graph;
        this.scope = scope;
        trees = Trees.instance(task);
        elements = task.getElements();
        types = task.getTypes();
    }

    static void analyze(SourceSet unit, Graph graph) throws IOException {
        var compiler = ToolProvider.getSystemJavaCompiler();
        var errors = new DiagnosticCollector<JavaFileObject>();
        try (var manager = compiler.getStandardFileManager(errors, Locale.ROOT, StandardCharsets.UTF_8)) {
            var files = new LinkedHashMap<Path,SourceSet>();
            for (SourceSet s : unit.dependencies) {
                for (String file : s.files) files.put(graph.root.resolve(file), s);
            }
            for (String file : unit.files) files.put(graph.root.resolve(file), unit);
            manager.setLocationFromPaths(StandardLocation.CLASS_PATH, unit.classpath);
            manager.setLocationFromPaths(StandardLocation.SOURCE_PATH, List.of());
            List<String> options = new ArrayList<>(List.of("-proc:none", "-implicit:none", "-Xlint:none",
                                                           "-Xmaxerrs", "0"));
            if (unit.release != null) {
                String release = unit.release.replaceFirst("^1\\.", "");
                Main.require(release.matches("[0-9]+"), "analysis_failed");
                options.addAll(List.of("--release", release));
            }
            var task = (JavacTask)compiler.getTask(null, manager, errors, options, null,
                manager.getJavaFileObjectsFromPaths(files.keySet()));
            var context = new JavaAnalysis(graph, task, Main.relative(graph.root, unit.dir));
            var expanded = new ArrayList<Source>();
            for (var tree : task.parse()) {
                Path file = Path.of(tree.getSourceFile().toUri());
                var src = new Source(tree, Main.relative(graph.root, file), files.get(file),
                                     context.trees.getSourcePositions());
                context.sources.put(tree, src);
                if (src.owner == unit && graph.expanded(src.file)) expanded.add(src);
            }
            var malformed = new HashSet<JavaFileObject>();
            for (var d : errors.getDiagnostics())
                if (d.getKind() == Diagnostic.Kind.ERROR) malformed.add(d.getSource());
            task.analyze();
            if (errors.getDiagnostics().stream().anyMatch(d -> d.getCode().contains("already.defined")
                    || d.getCode().contains("duplicate.class") || d.getCode().contains("name.clash")))
                context.findConflicts();
            boolean parseError = false;
            for (var src : expanded) {
                if (malformed.contains(src.unit.getSourceFile())) {
                    parseError = true;
                    if (src.unit.getTypeDecls().stream().noneMatch(t -> t instanceof ClassTree)) continue;
                }
                var scanner = new Bindings(context, src, errors.getDiagnostics());
                scanner.scan(src.unit, context.packageId(src));
            }
            if (parseError) graph.incomplete(unit, "analysis");
        }
    }

    // javac can recover a concrete symbol even when two declarations have
    // the same erased signature. Exclude just that binding, including when
    // the duplicate is in a file that is not being expanded.
    private void findConflicts() {
        var typesByName = new HashMap<String,Element>();
        for (Source source : sources.values()) {
            new TreePathScanner<Void,Void>() {
                @Override public Void visitClass(ClassTree tree, Void unused) {
                    Element type = trees.getElement(getCurrentPath());
                    if (type instanceof TypeElement t && t.getNestingKind() == NestingKind.TOP_LEVEL)
                        record(typesByName, t.getQualifiedName().toString(), t);
                    var members = new HashMap<String,Element>();
                    for (Tree member : tree.getMembers()) {
                        Element e = trees.getElement(new TreePath(getCurrentPath(), member));
                        if (e instanceof ExecutableElement m) {
                            var params = m.getParameters().stream().map(p -> types.erasure(p.asType()).toString()).toList();
                            record(members, "method:" + m.getSimpleName() + params, m);
                        } else if (e instanceof VariableElement v) {
                            record(members, "field:" + v.getSimpleName(), v);
                        }
                    }
                    return super.visitClass(tree, unused);
                }
                private void record(Map<String,Element> map, String key, Element e) {
                    var prior = map.putIfAbsent(key, e);
                    if (prior != null) {
                        conflicts.add(prior);
                        conflicts.add(e);
                    }
                }
            }.scan(source.unit, null);
        }
    }

    boolean ambiguous(Element e) {
        for (; e != null; e = e.getEnclosingElement())
            if (conflicts.contains(e)) return true;
        return false;
    }

    String packageId(Source src) {
        Tree pkg = src.unit.getPackageName();
        if (pkg == null) return graph.object("unnamed:" + Main.relative(graph.root, src.owner.dir),
            new Graph.Symbol("package", "container", null, null, "implicit"), null, null);
        String name = pkg.toString();
        String key = "p:" + Main.relative(graph.root, src.owner.dir) + ":" + name;
        return graph.object(key, new Graph.Symbol("package", "container", name, null, null), null,
                            src.location(src.start(pkg), src.end(pkg)));
    }

    static String category(Element e) {
        return switch (e.getKind()) {
            case CLASS, INTERFACE, ENUM, ANNOTATION_TYPE, RECORD, TYPE_PARAMETER -> "type";
            case METHOD, CONSTRUCTOR -> "callable";
            case LOCAL_VARIABLE, BINDING_VARIABLE, RESOURCE_VARIABLE, EXCEPTION_PARAMETER, PARAMETER,
                 FIELD, ENUM_CONSTANT, RECORD_COMPONENT -> "value";
            default -> null;
        };
    }

    static String name(Element e) {
        return (e.getKind() == ElementKind.CONSTRUCTOR ? e.getEnclosingElement() : e)
            .getSimpleName().toString();
    }

    static boolean valid(Element e) {
        return e != null && category(e) != null && !(e instanceof TypeElement && e.asType().getKind() == TypeKind.ERROR);
    }

    String id(Element e) { return id(e, null); }

    String id(Element e, String lexicalOwner) {
        if (!valid(e)) return null;
        if (ids.containsKey(e)) return ids.get(e);
        TreePath path = trees.getPath(e);
        Source src = path == null ? null : sources.get(path.getCompilationUnit());
        String name = name(e);
        String kind = switch (e.getKind()) {
            case RESOURCE_VARIABLE, BINDING_VARIABLE -> "local_variable";
            case EXCEPTION_PARAMETER -> "parameter";
            default -> e.getKind().name().toLowerCase(Locale.ROOT);
        };
        Element enclosing = e.getEnclosingElement();
        String parent = lexicalOwner;
        if (parent == null) {
            if (enclosing instanceof PackageElement) parent = src == null ? null : packageId(src);
            else parent = id(enclosing);
        }
        String signature = e instanceof ExecutableElement ? e.toString() : null;
        var declaration = src == null ? null : src.declaration(path.getLeaf(), name);
        String key, origin = null;
        if (declaration != null) {
            key = "s:" + src.file + ":" + declaration.get("start") + ":" + kind;
        } else {
            origin = src != null || (enclosing != null && trees.getPath(enclosing) != null) ? "implicit" : "external";
            // A source member synthesized by javac is shared by all clients
            // of its declaring type. Classpath-only symbols remain scoped.
            String namespace = origin.equals("implicit") && parent != null ? parent : scope + ":" + parent;
            key = origin + ":" + namespace + ":" + kind + ":" + e;
        }
        var symbol = new Graph.Symbol(kind, category(e), name.isEmpty() ? null : name, signature, origin);
        String id = graph.object(key, symbol, parent, declaration);
        ids.put(e, id);
        return id;
    }
}
