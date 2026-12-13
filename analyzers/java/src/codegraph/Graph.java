package codegraph;

import java.nio.file.Path;
import java.util.*;

final class Graph {
    final Path root;
    final Set<String> selection;
    private final Map<String, String> ids = new HashMap<>();
    private final Set<String> declarations = new HashSet<>();
    private final Map<String, Map<String, Object>> objects = new LinkedHashMap<>();
    private final Set<Map<String, Object>> relations = new LinkedHashSet<>();
    private final Set<Map<String, Object>> issues = new LinkedHashSet<>();

    Graph(Path root, Set<String> files) {
        this.root = root;
        selection = files;
    }

    boolean expanded(String file) { return selection.isEmpty() || selection.contains(file); }

    record Symbol(String kind, String category, String name, String signature, String origin) {}

    String object(String key, Symbol symbol, String parent, Map<String, Object> declaration) {
        String id = ids.computeIfAbsent(key, k -> String.valueOf(ids.size()));
        var obj = objects.computeIfAbsent(id, k -> {
            Map<String, Object> fields = new LinkedHashMap<>();
            fields.put("language", "java");
            fields.put("category", symbol.category);
            fields.put("kind", symbol.kind);
            fields.put("name", symbol.name);
            if (parent != null) fields.put("parentId", parent);
            if (symbol.signature != null) fields.put("signature", symbol.signature);
            if (symbol.origin != null) fields.put("origin", symbol.origin);
            fields.put("declarations", new ArrayList<>());
            return fields;
        });
        if (declaration != null) addDeclaration(obj, declaration);
        return id;
    }

    @SuppressWarnings("unchecked")
    private void addDeclaration(Map<String,Object> object, Map<String,Object> declaration) {
        var decls = (List<Map<String,Object>>)object.get("declarations");
        boolean stub = !expanded((String)declaration.get("file"));
        if (stub && decls.isEmpty()) object.put("extensions", Map.of("code.declaration_only", true));
        if (stub && !object.containsKey("extensions")) return;
        if (!stub && object.remove("extensions") != null) decls.clear();
        if (!decls.contains(declaration)) decls.add(declaration);
        if (!stub) declarations.add((String)declaration.get("file"));
    }

    void edge(String from, String to, String kind, String semantic, Map<String,Object> site, String receiver) {
        if (from == null || to == null || (site == null && !kind.equals("structural"))) return;
        var edge = new LinkedHashMap<String,Object>();
        edge.put("sourceId", from);
        edge.put("targetId", to);
        edge.put("kind", kind);
        if (semantic != null) edge.put("semantic", semantic);
        if (site != null) edge.put("site", site);
        if (receiver != null) edge.put("receiverId", receiver);
        relations.add(edge);
    }

    void problem(String from, String kind, Map<String,Object> site, String reason) {
        if (from != null && site != null) issues.add(Map.of("sourceId", from, "kind", kind,
            "site", site, "reason", reason, "message", "Java binding could not be established."));
    }

    int edgeCount() { return relations.size(); }

    void incomplete(SourceSet unit, String stage, boolean bound) {
        var project = new LinkedHashMap<String, String>();
        project.put("language", "java");
        project.put("root", Main.relative(root, unit.dir));
        if (unit.projectFile != null) project.put("projectFile", unit.projectFile);
        issues.add(Map.of("project", project, "stage", stage,
            "coverage", Collections.disjoint(unit.files, declarations) ? "none" : bound ? "partial" : "declarations", "reason", "missing_context",
            "message","Some Java compilation inputs were unavailable."));
    }

    Object output() { return Map.of("objects", objects, "relations", relations, "issues", issues); }
}
