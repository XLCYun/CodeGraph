package codegraph;

import java.io.IOException;
import java.nio.file.*;
import java.util.*;

/** One javac invocation sees only this compilation's inputs and dependencies. */
final class SourceSet {
    final Path dir;
    final Set<String> files = new LinkedHashSet<>();
    final Set<Path> classpath = new LinkedHashSet<>();
    final Set<SourceSet> dependencies = new LinkedHashSet<>();
    String projectFile;
    String release;
    boolean incomplete;

    SourceSet(Path dir) { this.dir = dir; }

    void addDirectory(Path root, Path directory) throws IOException {
        if (!Files.isDirectory(directory)) return;
        try (var sources = Files.walk(Main.within(root, directory))) {
            for (Path path : sources.filter(f -> f.toString().endsWith(".java") && Files.isRegularFile(f))
                    .sorted().toList()) {
                files.add(Main.relative(root, Main.within(root, path)));
            }
        }
    }
}
