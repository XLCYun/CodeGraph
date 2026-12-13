package codegraph;

import com.sun.source.tree.*;
import com.sun.source.util.SourcePositions;
import java.io.IOException;
import java.util.*;
import java.util.regex.Pattern;

/** javac offsets and String indexes both count UTF-16 code units. Its line
 * map expands tabs, so derive columns from the original text instead. */
final class Source {
    private static final Pattern TOKEN = Pattern.compile(
        "//[^\\r\\n]*|/\\*(?s:.*?)\\*/|\"(?:\\\\.|[^\"\\\\])*\"|'(?:\\\\.|[^'\\\\])*'|"
        + "(\\p{javaJavaIdentifierStart}\\p{javaJavaIdentifierPart}*)|([({])");
    final CompilationUnitTree unit;
    final String file;
    final SourceSet owner;
    private final String text;
    private final Translated translated;
    private final SourcePositions positions;
    private final int[] lines;

    Source(CompilationUnitTree unit, String file, SourceSet owner, SourcePositions positions) throws IOException {
        this.unit = unit;
        this.file = file;
        this.owner = owner;
        this.positions = positions;
        text = unit.getSourceFile().getCharContent(true).toString();
        translated = Translated.of(text);
        lines = new int[1 + (int)text.chars().filter(c -> c == '\n').count()];
        for (int i = 1; i < lines.length; i++) lines[i] = text.indexOf('\n', lines[i-1]) + 1;
    }

    // JLS 3.3 translates escapes before tokenization. Keep physical offsets
    // for the wire even when an identifier is longer than its decoded name.
    private record Translated(String value, int[] offsets) {
        static Translated of(String text) {
            if (!text.contains("\\u")) return new Translated(text, null);
            int[] offsets = new int[text.length() + 1];
            StringBuilder value = new StringBuilder();
            int slashes = 0;
            boolean previousEscape = false;
            for (int i = 0; i < text.length();) {
                offsets[value.length()] = i;
                char c = text.charAt(i++);
                boolean eligible = previousEscape || slashes % 2 == 0;
                previousEscape = false;
                if (c == '\\' && eligible && i < text.length() && text.charAt(i) == 'u') {
                    int j = i;
                    while (j < text.length() && text.charAt(j) == 'u') j++;
                    if (j + 4 <= text.length() && text.substring(j, j + 4).matches("[0-9a-fA-F]{4}")) {
                        c = (char)Integer.parseInt(text, j, j + 4, 16);
                        i = j + 4;
                        previousEscape = true;
                    }
                }
                value.append(c);
                slashes = c == '\\' ? slashes + 1 : 0;
            }
            offsets[value.length()] = text.length();
            return new Translated(value.toString(), Arrays.copyOf(offsets, value.length() + 1));
        }
        int physical(int logical) { return offsets == null ? logical : offsets[logical]; }
        int logical(int physical) { return offsets == null ? physical : Arrays.binarySearch(offsets, physical); }
    }

    int start(Tree tree) { return tree == null ? -1 : (int)positions.getStartPosition(unit, tree); }
    int end(Tree tree) { return tree == null ? -1 : (int)positions.getEndPosition(unit, tree); }

    private List<Integer> position(int offset) {
        int index = Arrays.binarySearch(lines, offset);
        int row = index < 0 ? -index - 2 : index;
        return List.of(row, offset - lines[row]);
    }

    Map<String,Object> location(int start, int end) {
        if (start < 0 || end <= start || end > text.length()) return null;
        return Map.of("file", file, "start", position(start), "end", position(end));
    }

    Map<String,Object> site(Tree tree, String name) {
        int right = end(tree);
        int left = translated.logical(right) - name.length();
        if (left < 0 || !translated.value.startsWith(name, left)) return null;
        int physical = translated.physical(left);
        return physical < start(tree) ? null : location(physical, right);
    }

    Map<String,Object> declaration(Tree tree, String name) {
        int start = start(tree), end = end(tree);
        if (start < 0 || end <= start || name == null || name.isEmpty()) return null;
        int limit = end;
        if (tree instanceof VariableTree v && start(v.getInitializer()) > start)
            limit = start(v.getInitializer());
        if (tree instanceof MethodTree m && start(m.getBody()) > start)
            limit = start(m.getBody()) + 1;
        int from = translated.logical(start), to = translated.logical(limit);
        if (from < 0 || to < from || to > translated.value.length()) return null;
        var tokens = TOKEN.matcher(translated.value).region(from, to);
        int found = -1;
        boolean pending = false, classKeyword = false;
        while (tokens.find()) {
            String word = tokens.group(1);
            if (word == null && tokens.group(2) == null) continue;
            if (tree instanceof MethodTree && pending && tokens.group(2) != null) break;
            if (word != null && name.equals(word) && (!(tree instanceof ClassTree) || classKeyword)) {
                found = tokens.start();
                if (tree instanceof ClassTree) break;
            }
            pending = name.equals(word);
            classKeyword = word != null && switch (word) {
                case "class", "interface", "enum", "record" -> true;
                default -> false;
            };
        }
        if (found < 0) return null;
        int left = translated.physical(found);
        return marked(tree, left, translated.physical(found + name.length()) - left);
    }

    Map<String,Object> marked(Tree tree, int offset, int length) {
        var loc = location(offset, offset + length);
        if (loc == null || start(tree) < 0 || offset < start(tree) || offset + length > end(tree)) return null;
        Map<String,Object> result = new LinkedHashMap<>(loc);
        result.put("extent", Map.of("start", position(start(tree)), "end", position(end(tree))));
        return result;
    }
}
