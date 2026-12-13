package codegraph;

import com.sun.source.tree.*;
import com.sun.source.util.*;
import java.util.*;
import javax.lang.model.element.*;
import javax.lang.model.type.*;
import javax.tools.*;

final class Bindings extends TreePathScanner<Void,String> {
    private final JavaAnalysis ctx;
    private final Source src;
    private final Graph graph;
    private final List<Diagnostic<? extends JavaFileObject>> errors;
    private final Map<Tree,String> role = new IdentityHashMap<>();

    Bindings(JavaAnalysis ctx, Source src, List<Diagnostic<? extends JavaFileObject>> diagnostics) {
        this.ctx = ctx;
        this.src = src;
        graph = ctx.graph;
        errors = diagnostics.stream().filter(d -> d.getKind() == Diagnostic.Kind.ERROR &&
            src.unit.getSourceFile().equals(d.getSource())).toList();
    }

    private Element element() { return ctx.trees.getElement(getCurrentPath()); }

    private String error(Tree tree) {
        for (var d : errors) {
            if (src.start(tree) <= d.getPosition() && d.getPosition() < src.end(tree))
                return d.getCode().contains("ambiguous") ? "ambiguous" : "unresolved";
        }
        return null;
    }

    private static boolean missingType(TypeMirror type) {
        return missingType(type, Collections.newSetFromMap(new IdentityHashMap<>()));
    }

    private static boolean missingType(TypeMirror type, Set<TypeMirror> seen) {
        if (type == null || !seen.add(type)) return false;
        return switch (type.getKind()) {
            case ERROR -> true;
            case ARRAY -> missingType(((ArrayType)type).getComponentType(), seen);
            case DECLARED -> missingType(((DeclaredType)type).getEnclosingType(), seen) ||
                ((DeclaredType)type).getTypeArguments().stream().anyMatch(t -> missingType(t, seen));
            case WILDCARD -> missingType(((WildcardType)type).getExtendsBound(), seen) ||
                             missingType(((WildcardType)type).getSuperBound(), seen);
            case TYPEVAR -> missingType(((TypeVariable)type).getUpperBound(), seen) ||
                            missingType(((TypeVariable)type).getLowerBound(), seen);
            case INTERSECTION -> ((IntersectionType)type).getBounds().stream().anyMatch(t -> missingType(t, seen));
            default -> false;
        };
    }

    // javac locates a constructor conflict at "new", and can choose an
    // arbitrary overload after an argument failed to type-check. The name
    // alone is therefore too small a range for checking recovered symbols.
    private String callError(Element target, Tree call, Tree name, List<? extends ExpressionTree> args) {
        if (ctx.ambiguous(target)) return "ambiguous";
        if (target instanceof ExecutableElement method &&
            method.getParameters().stream().anyMatch(p -> missingType(p.asType()))) return "missing_context";
        for (var d : errors) {
            if (d.getPosition() >= src.start(call) && d.getPosition() < src.end(name))
                return d.getCode().contains("ambiguous") ? "ambiguous" : "unresolved";
        }
        for (int i = 0; i < args.size(); i++) {
            var arg = args.get(i);
            TypeMirror type = ctx.trees.getTypeMirror(new TreePath(getCurrentPath(), arg));
            if (type == null || missingType(type)) return "unresolved";
            if (error(arg) != null && !independentLambda(target, arg, i, args.size())) return "unresolved";
        }
        return null;
    }

    // A broken lambda body can change overload selection. A cast fixes the
    // functional type independently. Other overloads can only compete if
    // they accept a lambda at this position.
    private boolean independentLambda(Element target, ExpressionTree arg, int index, int arity) {
        if (!(target instanceof ExecutableElement method) ||
                !(method.getEnclosingElement() instanceof TypeElement owner)) return false;
        boolean cast = false;
        while (true) {
            if (arg instanceof ParenthesizedTree p) arg = p.getExpression();
            else if (arg instanceof TypeCastTree c) {
                if (error(c.getType()) != null) return false;
                cast = true;
                arg = c.getExpression();
            } else break;
        }
        if (!(arg instanceof LambdaExpressionTree lambda) || error(lambda.getBody()) == null) return false;
        if (cast) return true;
        // Search the receiver's members, not just the recovered method's
        // declaring class. If the method came from an import or an outer
        // scope and is not a member, this is not proof of a unique target.
        if (getCurrentPath().getLeaf() instanceof MethodInvocationTree call) {
            Tree select = call.getMethodSelect();
            if (select instanceof MemberSelectTree member) {
                var qualifier = new TreePath(new TreePath(getCurrentPath(), select), member.getExpression());
                var receiver = ctx.trees.getTypeMirror(qualifier);
                if (!(receiver instanceof DeclaredType d) || !(d.asElement() instanceof TypeElement t)) return false;
                owner = t;
            } else {
                owner = ctx.trees.getScope(getCurrentPath()).getEnclosingClass();
                if (owner == null) return false;
            }
        }
        var candidates = ctx.elements.getAllMembers(owner);
        if (!candidates.contains(method)) return false;
        for (var member : candidates) {
            if (member == method || !(member instanceof ExecutableElement other) ||
                !method.getSimpleName().equals(other.getSimpleName())) continue;
            int count = other.getParameters().size();
            if (count != arity && !(other.isVarArgs() && arity >= count - 1)) continue;
            TypeMirror formal = other.getParameters().get(Math.min(index, count - 1)).asType();
            if (other.isVarArgs() && index >= count - 1 && formal instanceof ArrayType array)
                formal = array.getComponentType();
            if (formal.getKind().isPrimitive() || formal.getKind() == TypeKind.ARRAY) continue;
            if (formal.getKind() == TypeKind.DECLARED &&
                ctx.types.asElement(formal) instanceof TypeElement t && !ctx.elements.isFunctionalInterface(t)) continue;
            return false;
        }
        return true;
    }

    private void call(String owner, Tree tree, Tree nameTree, String name, String receiver,
                      List<? extends ExpressionTree> args) {
        var site = src.site(nameTree, name);
        Element target = element();
        String reason = callError(target, tree, nameTree, args);
        if (reason == null && target instanceof ExecutableElement)
            graph.edge(owner, ctx.id(target), "call", null, site, receiver);
        else graph.problem(owner, "call", site, reason == null ? "unresolved" : reason);
    }

    private Tree raw(Tree type) {
        while (type instanceof AnnotatedTypeTree a) type = a.getUnderlyingType();
        return type instanceof ParameterizedTypeTree t ? t.getType() : type;
    }

    @Override public Void visitClass(ClassTree tree, String owner) {
        String id = ctx.id(element(), owner);
        if (tree.getExtendsClause() != null) role.put(raw(tree.getExtendsClause()), "code.extends");
        for (var t : tree.getImplementsClause())
            role.put(raw(t), tree.getKind() == Tree.Kind.INTERFACE ? "code.extends" : "code.implements");
        return super.visitClass(tree, id);
    }

    @Override public Void visitMethod(MethodTree tree, String owner) {
        if (src.end(tree) <= src.start(tree)) return null; // generated default constructor
        Element method = element();
        String id = ctx.id(method, owner);
        if (method instanceof ExecutableElement m && m.getKind() == ElementKind.METHOD &&
            m.getEnclosingElement() instanceof TypeElement type && !m.getModifiers().contains(Modifier.STATIC))
            overrides(id, m, type, type, new HashSet<>());
        return super.visitMethod(tree, id);
    }

    private void overrides(String id, ExecutableElement method, TypeElement owner,
                           TypeElement type, Set<Element> seen) {
        for (var base : ctx.types.directSupertypes(type.asType())) {
            if (base.getKind() != TypeKind.DECLARED ||
                !(ctx.types.asElement(base) instanceof TypeElement parent) || !seen.add(parent)) continue;
            for (var member : parent.getEnclosedElements()) {
                if (member instanceof ExecutableElement target && member.getKind() == ElementKind.METHOD &&
                    member.getSimpleName().equals(method.getSimpleName()) &&
                    !ctx.ambiguous(target) && !ctx.ambiguous(method) &&
                    ctx.elements.overrides(method, target, owner)) {
                    String semantic = parent.getKind().isInterface() && !owner.getKind().isInterface()
                        ? "code.implements" : "code.overrides";
                    graph.edge(id, ctx.id(target), "structural", semantic, null, null);
                }
            }
            overrides(id, method, owner, parent, seen);
        }
    }

    private String region(Tree tree, String owner, String kind, String category) {
        var declaration = src.marked(tree, src.start(tree), 1);
        if (declaration == null) return owner;
        return graph.object(src.file + ":" + src.start(tree) + ":" + kind,
                            new Graph.Symbol(kind, category, null, null, null), owner, declaration);
    }

    @Override public Void visitLambdaExpression(LambdaExpressionTree tree, String owner) {
        return super.visitLambdaExpression(tree, region(tree, owner, "lambda", "callable"));
    }

    @Override public Void visitBlock(BlockTree tree, String owner) {
        if (getCurrentPath().getParentPath().getLeaf() instanceof ClassTree)
            owner = region(tree, owner, tree.isStatic() ? "static_initializer" : "initializer", "execution_region");
        return super.visitBlock(tree, owner);
    }

    @Override public Void visitNewClass(NewClassTree tree, String owner) {
        Tree identifier = raw(tree.getIdentifier());
        String name = identifier instanceof MemberSelectTree m ? m.getIdentifier().toString()
                                                               : identifier.toString();
        call(owner, tree, identifier, name, null, tree.getArguments());
        scan(tree.getEnclosingExpression(), owner);
        scan(tree.getTypeArguments(), owner);
        if (tree.getIdentifier() instanceof ParameterizedTypeTree t) scan(t.getTypeArguments(), owner);
        scan(tree.getArguments(), owner);
        scan(tree.getClassBody(), owner);
        return null;
    }

    @Override public Void visitImport(ImportTree tree, String owner) {
        Tree imported = tree.getQualifiedIdentifier();
        if (tree.isStatic() && imported instanceof MemberSelectTree member) {
            String name = member.getIdentifier().toString();
            var path = new TreePath(getCurrentPath(), member);
            var qualifier = new TreePath(path, member.getExpression());
            if (ctx.trees.getElement(qualifier) instanceof TypeElement type &&
                type.asType() instanceof DeclaredType declared && JavaAnalysis.valid(type)) {
                if (name.equals("*")) {
                    graph.edge(owner, ctx.id(type), "reference", "code.imports",
                        src.site(member.getExpression(), type.getSimpleName().toString()), null);
                    return null;
                }
                // A static import can denote a whole overload set. Resolve
                // accessible static members against the compiler-bound owner.
                String problem = error(member);
                boolean found = false;
                if (problem == null) {
                    var scope = ctx.trees.getScope(getCurrentPath());
                    var members = ctx.elements.getAllMembers(type).stream()
                        .filter(e -> e.getSimpleName().contentEquals(name) && e.getModifiers().contains(Modifier.STATIC))
                        .toList();
                    for (var e : members) {
                        if (!ctx.ambiguous(e) && ctx.trees.isAccessible(scope, e, declared)
                                && members.stream().noneMatch(other -> other != e && ctx.elements.hides(other, e))) {
                            graph.edge(owner, ctx.id(e), "reference", "code.imports", src.site(member, name), null);
                            found = true;
                        }
                    }
                }
                if (!found) graph.problem(owner, "reference", src.site(member, name),
                                          problem == null ? "unresolved" : problem);
                scan(qualifier, owner);
                return null;
            }
        }
        role.put(imported, "code.imports");
        return super.visitImport(tree, owner);
    }

    @Override public Void visitMemberReference(MemberReferenceTree tree, String owner) {
        String name = tree.getMode() == MemberReferenceTree.ReferenceMode.NEW ? "new" : tree.getName().toString();
        reference(tree, name, owner);
        return super.visitMemberReference(tree, owner);
    }

    @Override public Void visitVariable(VariableTree tree, String owner) {
        Element e = element();
        String value = ctx.id(e, owner);
        if (value != null) {
            TypeKind kind = e.asType().getKind();
            Tree type = raw(tree.getType());
            boolean explicit = src.start(type) >= 0 && src.end(type) > src.start(type);
            if (kind == TypeKind.DECLARED || kind == TypeKind.TYPEVAR || kind.isPrimitive()) {
                if (explicit) role.put(type, "code.has_type");
                else {
                    String target = kind.isPrimitive() ? primitive(kind) : ctx.id(ctx.types.asElement(e.asType()));
                    graph.edge(value, target, "structural", "code.has_type", null, null);
                }
            }
        }
        scan(tree.getModifiers(), value);
        scan(tree.getType(), value);
        if (e != null && e.getKind().isField() && tree.getInitializer() != null)
            owner = region(tree.getInitializer(), value, "field_initializer", "execution_region");
        scan(tree.getInitializer(), owner);
        return null;
    }

    private String primitive(TypeKind kind) {
        String name = kind.name().toLowerCase(Locale.ROOT);
        return graph.object("primitive:" + name, new Graph.Symbol("primitive", "type", name, null, "implicit"),
                            null, null);
    }

    @Override public Void visitPrimitiveType(PrimitiveTypeTree tree, String owner) {
        if (tree.getPrimitiveTypeKind().isPrimitive() && src.start(tree) >= 0 && src.end(tree) > src.start(tree)) {
            graph.edge(owner, primitive(tree.getPrimitiveTypeKind()), "reference",
                       role.getOrDefault(tree, "code.type_use"), src.location(src.start(tree), src.end(tree)), null);
        }
        return null;
    }

    @Override public Void visitMethodInvocation(MethodInvocationTree tree, String owner) {
        Tree select = tree.getMethodSelect();
        if (src.end(select) <= src.start(select)) return null;
        String receiver = null;
        String name;
        if (select instanceof MemberSelectTree member) {
            var expr = member.getExpression();
            Element e = ctx.trees.getElement(new TreePath(new TreePath(getCurrentPath(), select), expr));
            if (e instanceof VariableElement && !Set.of("this","super").contains(e.getSimpleName().toString()))
                receiver = ctx.id(e);
            name = member.getIdentifier().toString();
            scan(expr, owner);
        } else name = select.toString();
        call(owner, tree, select, name, receiver, tree.getArguments());
        scan(tree.getTypeArguments(), owner);
        scan(tree.getArguments(), owner);
        return null;
    }

    private void reference(Tree tree, String name, String owner) {
        if (owner == null || Set.of("this","super","class","*").contains(name)) return;
        var site = src.site(tree, name);
        if (site == null) return;
        Element e = element();
        if (e instanceof PackageElement) return;
        String problem = ctx.ambiguous(e) ? "ambiguous" : error(tree);
        if (!JavaAnalysis.valid(e) || problem != null) {
            graph.problem(owner, "reference", site, problem == null ? "unresolved" : problem);
            return;
        }
        String semantic = role.get(tree);
        if (semantic == null && JavaAnalysis.category(e).equals("type")) semantic = "code.type_use";
        if (e instanceof VariableElement && semantic == null) {
            Tree parent = getCurrentPath().getParentPath().getLeaf();
            boolean assign = parent instanceof AssignmentTree a && a.getVariable() == tree;
            boolean update = parent instanceof CompoundAssignmentTree c && c.getVariable() == tree ||
                switch (parent.getKind()) {
                    case PREFIX_INCREMENT, PREFIX_DECREMENT, POSTFIX_INCREMENT, POSTFIX_DECREMENT -> true;
                    default -> false;
                };
            if (update) graph.edge(owner, ctx.id(e), "reference", "code.reads", site, null);
            semantic = assign || update ? "code.writes" : "code.reads";
        }
        graph.edge(owner, ctx.id(e), "reference", semantic, site, null);
    }

    @Override public Void visitIdentifier(IdentifierTree tree, String owner) {
        reference(tree, tree.getName().toString(), owner);
        return null;
    }

    @Override public Void visitMemberSelect(MemberSelectTree tree, String owner) {
        reference(tree, tree.getIdentifier().toString(), owner);
        return super.visitMemberSelect(tree, owner);
    }
}
