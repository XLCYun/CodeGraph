package codegraph;

import com.google.gson.Gson;
import java.io.IOException;
import java.nio.file.*;
import java.util.*;
import org.gradle.tooling.GradleConnector;
import org.gradle.tooling.model.GradleProject;

/** Read the configured main Java compilation of each Gradle project. */
final class Gradle {
    private record Model(String dir, String entry, List<String> sources, List<String> outputs,
                         List<String> classpath, String release, boolean incomplete) {}

    static List<SourceSet> load(Path root, Path dir, Main.Project project, Path lib) throws IOException {
        Path home = project.environmentPath(dir);
        Main.require(home != null && Files.isDirectory(home.resolve("lib")), "analysis_failed");
        Path output = Files.createTempFile("codegraph-gradle-", ".json");
        var connector = GradleConnector.newConnector().forProjectDirectory(dir.toFile())
            .useInstallation(home.toFile());
        try (var connection = connector.connect()) {
            var build = connection.model(GradleProject.class).withArguments("--offline", "--no-configuration-cache",
                    "-Porg.gradle.java.installations.auto-download=false", "-Pcodegraph.model=" + output,
                    "--init-script", lib.resolve("model.gradle").toString()).get();
            Main.require(Files.isSameFile(dir, build.getProjectDirectory().toPath()), "analysis_failed");
            Model[] models = new Gson().fromJson(Files.readString(output), Model[].class);
            Main.require(models != null && models.length > 0, "analysis_failed");
            var units = sourceSets(root, models);
            var known = new HashSet<Path>();
            for (var unit : units) known.add(unit.dir);
            // The tooling hierarchy includes aggregation-only projects that
            // have a build script but no JavaCompile task of their own.
            var all = new ArrayDeque<GradleProject>();
            all.add(build);
            while (!all.isEmpty()) {
                var member = all.removeFirst();
                Path path = Main.within(root, member.getProjectDirectory().toPath());
                if (known.add(path)) units.add(new SourceSet(path));
                all.addAll(member.getChildren());
            }
            return units;
        } finally {
            connector.disconnect();
            Files.deleteIfExists(output);
        }
    }

    private static List<SourceSet> sourceSets(Path root, Model[] models) throws IOException {
        var units = new ArrayList<SourceSet>();
        var producers = new HashMap<Path, SourceSet>();
        for (Model model : models) {
            SourceSet unit = new SourceSet(Main.within(root, Path.of(model.dir)));
            unit.projectFile = model.entry;
            unit.incomplete = model.incomplete;
            unit.release = model.release;
            for (String source : model.sources)
                unit.files.add(Main.relative(root, Main.within(root, Path.of(source))));
            for (String output : model.outputs) producers.put(Path.of(output).normalize(), unit);
            units.add(unit);
        }
        for (int i = 0; i < models.length; i++) {
            SourceSet unit = units.get(i);
            for (String item : models[i].classpath) {
                Path path = Path.of(item).normalize();
                SourceSet dependency = producers.get(path);
                if (dependency != null) unit.dependencies.add(dependency);
                else if (Files.exists(path)) unit.classpath.add(path);
                else unit.incomplete = true;
            }
        }
        return units;
    }
}
