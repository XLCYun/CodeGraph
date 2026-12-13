package codegraph;

import java.io.*;
import java.nio.file.*;
import java.util.*;
import org.apache.maven.model.*;
import org.apache.maven.model.building.*;
import org.apache.maven.model.io.xpp3.MavenXpp3Reader;
import org.apache.maven.model.resolution.*;
import org.codehaus.plexus.util.xml.Xpp3Dom;

/** Use Maven's model builder without starting Maven, plugins or project extensions. */
final class Maven {
    private final ModelBuilder builder = new DefaultModelBuilderFactory().newInstance();
    private final LocalRepository repository;
    private final Path root;

    private Maven(Path root, Path local) {
        this.root = root;
        this.repository = new LocalRepository(local);
    }

    private record Artifact(String group, String name, String version) {}
    private final Map<SourceSet,Model> modules = new LinkedHashMap<>();
    private final Map<Artifact,SourceSet> reactor = new HashMap<>();
    private final Set<Path> visited = new HashSet<>();

    static List<SourceSet> load(Path root, Path dir, Main.Project project) throws Exception {
        String fallback = Path.of(System.getProperty("user.home"), ".m2", "repository").toString();
        Maven maven = new Maven(root, project.setting("localRepository", dir, fallback));
        maven.read(dir);
        for (var entry : maven.modules.entrySet())
            maven.dependencies(entry.getKey(), entry.getValue(), false);
        return List.copyOf(maven.modules.keySet());
    }

    private void read(Path dir) throws Exception {
        Main.require(visited.add(dir), "invalid_configuration");
        SourceSet unit = new SourceSet(dir);
        var model = model(Main.within(root, dir.resolve("pom.xml")), unit);
        modules.put(unit, model);
        var coordinates = new Artifact(model.getGroupId(), model.getArtifactId(), model.getVersion());
        Main.require(reactor.putIfAbsent(coordinates, unit) == null, "invalid_configuration");
        String source = model.getBuild() == null ? null : model.getBuild().getSourceDirectory();
        if (!"pom".equals(model.getPackaging())) {
            unit.addDirectory(root, dir.resolve(source == null ? "src/main/java" : source));
            if (source != null && source.contains("${")) unit.incomplete = true;
        }
        unit.release = release(model);
        for (String child : model.getModules()) {
            Path path = dir.resolve(child).normalize();
            if (path.endsWith("pom.xml")) path = path.getParent();
            Main.require(path.startsWith(root), "invalid_configuration");
            if (Files.isRegularFile(path.resolve("pom.xml"))) read(Main.within(root, path));
            else unit.incomplete = true;
        }
    }

    private void dependencies(SourceSet unit, Model model, boolean transitive) {
        for (Dependency dep : model.getDependencies()) {
            String scope = Objects.toString(dep.getScope(), "compile");
            if (scope.equals("runtime") || scope.equals("test") ||
                (transitive && (!scope.equals("compile") || dep.isOptional()))) continue;
            if (!"jar".equals(dep.getType()) || dep.getClassifier() != null ||
                !(scope.equals("compile") || scope.equals("provided"))) {
                unit.incomplete = true;
                continue;
            }
            String group = dep.getGroupId(), name = dep.getArtifactId(), version = dep.getVersion();
            SourceSet member = reactor.get(new Artifact(group, name, version));
            if (member != null) {
                if (member != unit && unit.dependencies.add(member)) {
                    if (dep.getExclusions().isEmpty()) dependencies(unit, modules.get(member), true);
                    else unit.incomplete = true;
                }
                continue;
            }
            Path jar = repository.artifact(group, name, version, "jar");
            if (jar != null && Files.isRegularFile(jar)) unit.classpath.add(jar);
            else unit.incomplete = true;
        }
    }

    private static String release(Model model) {
        Xpp3Dom config = null;
        if (model.getBuild() != null) {
            for (Plugin p : model.getBuild().getPlugins()) {
                if ("maven-compiler-plugin".equals(p.getArtifactId())) config = (Xpp3Dom)p.getConfiguration();
            }
        }
        for (String name : List.of("release", "source")) {
            if (config != null && config.getChild(name) != null) return config.getChild(name).getValue();
            String property = model.getProperties().getProperty("maven.compiler." + name);
            if (property != null) return property;
        }
        return model.getProperties().getProperty("java.version");
    }

    private Model model(Path pom, SourceSet unit) throws Exception {
        var request = new DefaultModelBuildingRequest();
        request.setPomFile(pom.toFile());
        request.setModelResolver(repository);
        request.setProcessPlugins(false);
        request.setValidationLevel(ModelBuildingRequest.VALIDATION_LEVEL_MINIMAL);
        try {
            return builder.build(request).getEffectiveModel();
        } catch (ModelBuildingException e) {
            // Missing parent or imported BOM. Keep top-level sources visible but
            // never claim complete coverage or run the build to repair the model.
            unit.incomplete = true;
            try (var input = Files.newInputStream(pom)) {
                return new MavenXpp3Reader().read(input, false);
            }
        }
    }

    @SuppressWarnings("deprecation")
    private record LocalRepository(Path local) implements ModelResolver {
        Path artifact(String group, String id, String version, String extension) {
            for (String part : new String[]{group, id, version}) {
                if (part == null || !part.matches("[A-Za-z0-9_+.-]+") || part.contains("..")) return null;
            }
            Path path = local.resolve(group.replace('.', '/')).resolve(id).resolve(version)
                .resolve(id + "-" + version + "." + extension).normalize();
            return path.startsWith(local) ? path : null;
        }

        public ModelSource resolveModel(String group, String id, String version)
                throws UnresolvableModelException {
            Path pom = artifact(group, id, version, "pom");
            if (pom == null || !Files.isRegularFile(pom))
                throw new UnresolvableModelException("Not cached", group, id, version);
            return new FileModelSource(pom.toFile());
        }
        public ModelSource resolveModel(Parent p) throws UnresolvableModelException {
            return resolveModel(p.getGroupId(), p.getArtifactId(), p.getVersion());
        }
        public ModelSource resolveModel(Dependency d) throws UnresolvableModelException {
            return resolveModel(d.getGroupId(), d.getArtifactId(), d.getVersion());
        }
        public void addRepository(Repository repo) {}
        public void addRepository(Repository repo, boolean replace) {}
        public ModelResolver newCopy() { return this; }
    }
}
