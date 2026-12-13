package codegraph;

import com.google.gson.Gson;
import com.google.gson.GsonBuilder;
import java.io.*;
import java.nio.charset.StandardCharsets;
import java.nio.file.*;
import java.util.*;
import java.util.regex.Pattern;

/** One verified request per process. Keep compiler and build logs off the wire. */
public final class Main {
    private static final Gson JSON = new GsonBuilder().serializeNulls().disableHtmlEscaping().create();
    static final class Failure extends RuntimeException {
        final String code;
        Failure(String code) { super(code); this.code = code; }
    }
    static void require(boolean ok, String code) {
        if (!ok) throw new Failure(code);
    }

    record Project(String root, String projectFile, Map<String, String> environment,
                   Map<String, String> callerEnvironment) {
        boolean gradle() { return !projectFile.equals("pom.xml"); }

        Path setting(String key, Path dir, String fallback) {
            String value = environment == null ? fallback : environment.getOrDefault(key, fallback);
            if (value == null) return null;
            var matcher = Pattern.compile("\\$\\{([A-Za-z_][A-Za-z_0-9]*)}").matcher(value);
            String expanded = matcher.replaceAll(m -> {
                String name = m.group(1);
                if (File.separatorChar == '\\') name = name.toUpperCase(Locale.ROOT);
                String text = callerEnvironment == null ? System.getenv(name)
                    : callerEnvironment.getOrDefault(name, System.getenv(name));
                require(text != null && !text.isEmpty(), "analysis_failed");
                return java.util.regex.Matcher.quoteReplacement(text);
            });
            Path path = dir.resolve(expanded).normalize();
            if (environment != null && environment.containsKey(key))
                require(Files.isDirectory(path), "analysis_failed");
            return path;
        }
    }

    record Request(String projectRoot, Project project, List<Project> projects,
                   List<String> files, boolean trustWorkspace) {}

    static String relative(Path root, Path path) {
        require(path.startsWith(root), "invalid_configuration");
        return root.equals(path) ? "." : root.relativize(path).toString().replace(File.separatorChar, '/');
    }

    static Path within(Path root, Path file) throws IOException {
        Path path = file.toRealPath();
        require(path.startsWith(root), "invalid_configuration");
        return path;
    }

    private static Object run(Request request, Path lib) throws Exception {
        Path root = Path.of(request.projectRoot()).toRealPath();
        List<Project> projects = request.projects != null ? request.projects : List.of(request.project);
        List<Path> dirs = new ArrayList<>();
        for (Project p : projects) {
            if (p.gradle()) require(request.trustWorkspace, "workspace_trust_required");
            Path dir = within(root, root.resolve(p.root));
            require(Files.isRegularFile(within(root, dir.resolve(p.projectFile))), "invalid_configuration");
            if (p.environment != null) {
                var keys = p.gradle() ? Set.of("gradleHome") : Set.of("localRepository");
                require(keys.containsAll(p.environment.keySet()), "invalid_configuration");
            }
            dirs.add(dir);
        }
        Set<String> files = new LinkedHashSet<>();
        if (request.files != null) {
            for (String file : request.files) {
                Path path = root.resolve(file);
                require(file.endsWith(".java") && Files.isRegularFile(path)
                    && relative(root, within(root, path)).equals(file), "invalid_request");
                files.add(file);
            }
        }
        if (request.projects != null) return plan(projects, dirs, root, files);

        Project p = request.project;
        Path dir = dirs.get(0);
        List<SourceSet> units = p.gradle()
            ? Gradle.load(root, dir, p, lib)
            : Maven.load(root, dir, p);
        var graph = new Graph(root, files);
        Set<String> covered = new HashSet<>();
        for (SourceSet unit : units) {
            if (!files.isEmpty() && Collections.disjoint(files, unit.files)) continue;
            covered.addAll(unit.files);
            if (!unit.files.isEmpty()) JavaAnalysis.analyze(unit, graph);
            if (unit.incomplete) graph.incomplete(relative(root, unit.dir), p.projectFile);
        }
        require(covered.containsAll(files), "invalid_request");
        return graph.output();
    }

    // Group Maven members by declared membership, not by directory ancestry.
    // Gradle ownership is verified against the actual model during analysis;
    // the planning pass never evaluates settings or project scripts.
    private static Object plan(List<Project> projects, List<Path> dirs, Path root, Set<String> files)
            throws Exception {
        var members = new ArrayList<Set<Path>>();
        var sources = new ArrayList<Set<String>>();
        var unavailable = new HashSet<Integer>();
        for (int i = 0; i < projects.size(); i++) {
            Project p = projects.get(i);
            Path dir = dirs.get(i);
            var children = new HashSet<Path>();
            var inputs = new HashSet<String>();
            members.add(children);
            sources.add(inputs);
            if (p.gradle()) {
                if (Files.exists(dir.resolve("settings.gradle")) || Files.exists(dir.resolve("settings.gradle.kts"))) {
                    for (int j = 0; j < projects.size(); j++) {
                        if (projects.get(j).projectFile.startsWith("build.gradle") &&
                            !dirs.get(j).equals(dir) && dirs.get(j).startsWith(dir)) children.add(dirs.get(j));
                    }
                }
                continue;
            }
            try {
                for (SourceSet unit : Maven.load(root, dir, p)) {
                    if (!unit.dir.equals(dir)) children.add(unit.dir);
                    inputs.addAll(unit.files);
                }
            } catch (Failure e) {
                if (!e.code.equals("analysis_failed")) throw e;
                unavailable.add(i);
            }
        }
        var entries = new ArrayList<Integer>();
        for (int i = 0; i < projects.size(); i++) {
            boolean member = false;
            for (int j = 0; j < projects.size(); j++) {
                if (i == j) continue;
                var p = projects.get(i);
                var other = projects.get(j);
                if (dirs.get(i).equals(dirs.get(j))) {
                    require(p.gradle() == other.gradle() && Objects.equals(p.environment, other.environment),
                            "invalid_configuration");
                    if (i > j) member = true;
                } else if (p.gradle() == other.gradle() && members.get(j).contains(dirs.get(i))) {
                    require(p.environment == null || p.environment.equals(other.environment), "invalid_configuration");
                    member = true;
                }
            }
            if (!member) entries.add(i);
        }
        var selections = new LinkedHashMap<Integer,List<String>>();
        for (String file : files) {
            int owner = -1;
            for (int i : entries) {
                boolean directory = projects.get(i).gradle() || unavailable.contains(i);
                if (directory ? root.resolve(file).startsWith(dirs.get(i)) : sources.get(i).contains(file)) {
                    if (owner < 0 || dirs.get(i).startsWith(dirs.get(owner))) owner = i;
                    else require(dirs.get(owner).startsWith(dirs.get(i)), "invalid_request");
                }
            }
            require(owner >= 0, "invalid_request");
            selections.computeIfAbsent(owner, k -> new ArrayList<>()).add(file);
        }
        var jobs = new ArrayList<Map<String,Object>>();
        for (int i : entries) {
            if (!files.isEmpty() && !selections.containsKey(i)) continue;
            Map<String,Object> job = new LinkedHashMap<>();
            job.put("projectIndex", i);
            if (!files.isEmpty()) job.put("files", selections.get(i));
            if (unavailable.contains(i)) job.put("environmentUnavailable", true);
            jobs.add(job);
        }
        require(!jobs.isEmpty(), "invalid_configuration");
        return Map.of("protocol", 1, "jobs", jobs);
    }

    public static void main(String[] args) {
        var out = System.out;
        var errors = System.err;
        System.setOut(new PrintStream(OutputStream.nullOutputStream()));
        System.setErr(System.out);
        ProcessHandle.current().parent().ifPresent(parent ->
            parent.onExit().thenRun(() -> Runtime.getRuntime().halt(1)));
        try {
            Request request = JSON.fromJson(new InputStreamReader(System.in, StandardCharsets.UTF_8), Request.class);
            Object result = run(request, Path.of(args[0]));
            var writer = new OutputStreamWriter(out, StandardCharsets.UTF_8);
            JSON.toJson(result, writer);
            writer.flush();
        } catch (Exception | LinkageError e) {
            String code = e instanceof Failure f ? f.code : "analysis_failed";
            errors.println(JSON.toJson(Map.of("code", code, "message",
                code.equals("workspace_trust_required") ? "Confirm and pass --trust-workspace." : "Java analysis failed.")));
            System.exit(code.equals("analysis_failed") ? 1 : 2);
        }
    }
}
