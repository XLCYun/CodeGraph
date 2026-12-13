package codegraph;

import java.io.IOException;
import java.nio.file.*;
import java.util.*;
import org.codehaus.plexus.util.xml.pull.XmlPullParserException;
import org.gradle.tooling.GradleConnectionException;

/** Keep ownership decisions in the language pack. Never infer Gradle
 * membership from directory nesting or parse the project's DSL as text. */
final class Planner {
    private static final class Candidate {
        final int index;
        final Main.Project project;
        final Path dir;
        final Set<Path> members = new HashSet<>();
        final Set<String> sources = new HashSet<>();
        final List<String> selection = new ArrayList<>();
        boolean modelKnown, unavailable, memberUnavailable;
        Path environment;

        Candidate(int index, Main.Project project, Path dir) {
            this.index = index;
            this.project = project;
            this.dir = dir;
        }

        void inspect(Path root, Path lib, List<Candidate> candidates) throws Exception {
            try {
                environment = project.environmentPath(dir);
            } catch (Main.Failure | IOException e) {
                unavailable = true;
                return;
            }
            if (project.gradle()) {
                // A single project needs no configuration during planning.
                boolean nested = candidates.stream().anyMatch(other -> other.project.gradle()
                    && !other.dir.equals(dir) && other.dir.startsWith(dir));
                if (!nested || !(Files.exists(dir.resolve("settings.gradle")) ||
                        Files.exists(dir.resolve("settings.gradle.kts")))) return;
            }
            try {
                var units = project.gradle() ? Gradle.load(root, dir, project, lib)
                                             : Maven.load(root, dir, project);
                for (var unit : units) {
                    if (!unit.dir.equals(dir)) members.add(unit.dir);
                    sources.addAll(unit.files);
                }
                modelKnown = true;
            } catch (Main.Failure e) {
                if (!e.code.equals("analysis_failed")) throw e;
                unavailable = true;
            } catch (IOException | XmlPullParserException | GradleConnectionException e) {
                // Give this project its own failing job. A broken model must
                // not discard other projects handled by the same Java pack.
            }
        }

        boolean coveredBy(Candidate other) {
            if (index == other.index) return false;
            boolean same = dir.equals(other.dir);
            if (!same && (project.gradle() != other.project.gradle() || !other.members.contains(dir)))
                return false;
            Main.require(project.gradle() == other.project.gradle(), "invalid_configuration");
            if (same && index < other.index) return false;
            if (unavailable) {
                // An explicit but broken member environment must not silently
                // fall back to the parent's settings or poison other builds.
                other.memberUnavailable = true;
            } else if (!other.unavailable && (same || (project.environment() != null && !project.environment().isEmpty()))) {
                Main.require(Objects.equals(environment, other.environment), "invalid_configuration");
            }
            return true;
        }

        Map<String,Object> job() {
            Map<String,Object> job = new LinkedHashMap<>();
            job.put("projectIndex", index);
            if (!selection.isEmpty()) job.put("files", selection);
            if (unavailable || memberUnavailable) job.put("environmentUnavailable", true);
            return job;
        }
    }

    static Object plan(List<Main.Project> projects, List<Path> dirs, Path root, Set<String> files, Path lib)
            throws Exception {
        var candidates = new ArrayList<Candidate>();
        for (int i = 0; i < projects.size(); i++)
            candidates.add(new Candidate(i, projects.get(i), dirs.get(i)));
        for (var c : candidates) c.inspect(root, lib, candidates);

        var entries = new ArrayList<Candidate>();
        for (var c : candidates) {
            boolean member = false;
            for (var other : candidates) member |= c.coveredBy(other);
            if (!member) entries.add(c);
        }
        for (String file : files) {
            Candidate owner = null;
            for (var entry : entries) {
                if (entry.modelKnown ? !entry.sources.contains(file) : !root.resolve(file).startsWith(entry.dir))
                    continue;
                if (owner == null || entry.dir.startsWith(owner.dir)) owner = entry;
                else Main.require(owner.dir.startsWith(entry.dir), "invalid_request");
            }
            Main.require(owner != null, "invalid_request");
            owner.selection.add(file);
        }
        var jobs = entries.stream().filter(c -> files.isEmpty() || !c.selection.isEmpty()).map(Candidate::job).toList();
        Main.require(!jobs.isEmpty(), "invalid_configuration");
        return Map.of("protocol", 1, "jobs", jobs);
    }
}
