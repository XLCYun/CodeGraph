'use strict';
const fs = require('node:fs');
const path = require('node:path');
const ts = require('./typescript.js');
const K = ts.SyntaxKind;

const kinds = new Map([
  [K.SourceFile, ['container','module']],
  [K.InterfaceDeclaration, ['type','interface']],
  [K.ClassDeclaration, ['type','class']],
  [K.ClassExpression, ['type','class_expression']],
  [K.TypeAliasDeclaration, ['type','type_alias']],
  [K.TypeParameter, ['type','type_parameter']],
  [K.EnumDeclaration, ['type','enum']],
  [K.EnumMember, ['value','enum_member']],
  [K.ModuleDeclaration, ['container','namespace']],
  [K.FunctionDeclaration, ['callable','function']],
  [K.FunctionExpression, ['callable','function_expression']],
  [K.ArrowFunction, ['callable','arrow_function']],
  [K.Constructor, ['callable','constructor']],
  [K.MethodSignature, ['callable','method_signature']],
  [K.MethodDeclaration, ['callable','method']],
  [K.CallSignature, ['callable','call_signature']],
  [K.ConstructSignature, ['callable','construct_signature']],
  [K.GetAccessor, ['callable','getter']],
  [K.SetAccessor, ['callable','setter']],
  [K.IndexSignature, ['value','index_signature']],
  [K.PropertySignature, ['value','property']],
  [K.PropertyDeclaration, ['value','field']],
  [K.PropertyAssignment, ['value','property']],
  [K.Parameter, ['value','parameter']],
  [K.VariableDeclaration, ['value','variable']],
  [K.BindingElement, ['value','local_variable']],
  [K.ClassStaticBlockDeclaration, ['execution_region','static_block']],
]);
function binding(node) {
  return ts.isVariableDeclaration(node) || ts.isParameter(node) || ts.isBindingElement(node);
}
function anchor(d) {
  if (d.name && !ts.isBindingPattern(d.name)) return d.name;
  if (ts.isArrowFunction(d)) return d.equalsGreaterThanToken;
  return d.getFirstToken();
}
function unalias(checker, sym) {
  return sym && sym.flags & ts.SymbolFlags.Alias ? checker.getAliasedSymbol(sym) : sym;
}

function sourcePath(root, sf) {
  const real = fs.realpathSync(sf.fileName);
  const name = path.relative(root, real).split(path.sep).join('/');
  const inProject = !path.isAbsolute(name) && !name.startsWith('../') && !name.split('/').includes('node_modules')
    && !real.startsWith(__dirname + path.sep);
  return {real, name: inProject ? name : undefined};
}

function programFiles(root, parsed) {
  const host = ts.createCompilerHost(parsed.options, true);
  host.useSourceOfProjectReferenceRedirect = () => true;
  const program = ts.createProgram({rootNames: parsed.fileNames, options: parsed.options,
    projectReferences: parsed.projectReferences, host});
  const sources = new Map();
  for (const sf of program.getSourceFiles()) {
    if (program.isSourceFileDefaultLibrary(sf) || program.isSourceFileFromExternalLibrary(sf) ||
        !/\.[cm]?[jt]sx?$/.test(sf.fileName)) continue;
    const {name} = sourcePath(root, sf);
    if (name) sources.set(name, sf);
  }
  return {program, sources};
}

// One graph per request. Identity is anchored in declarations, so different
// programs can refer to the same source without merging overload signatures.
function projectGraph(root, configs, files) {
  const objects = Object.create(null), relations = [], issues = [];
  const ids = new Map(), edges = new Set(), paths = new Map();
  const primitives = new Map();
  const selected = files ? new Set(files) : undefined;
  function fileOf(sf) {
    if (!paths.has(sf)) paths.set(sf, sourcePath(root, sf));
    return paths.get(sf);
  }
  function site(node, extent) {
    const sf = node.getSourceFile();
    const point = offset => {
      const {line, character} = sf.getLineAndCharacterOfPosition(offset);
      return [line, character];
    };
    const range = n => ({start: point(n.getStart(sf)), end: point(n.end)});
    return {file: fileOf(sf).name, ...range(node), ...(extent && {extent: range(extent)})};
  }
  function edge(from, to, semantic, at, receiverId) {
    if (!from || !to || (at && !at.getWidth())) return;
    const kind = !semantic ? 'call' : at ? 'reference' : 'structural';
    const rel = {sourceId: from, targetId: to, kind, semantic, receiverId, site: at && site(at)};
    const key = JSON.stringify(rel);
    if (!edges.has(key)) {
      edges.add(key);
      relations.push(rel);
    }
  }
  function issue(sourceId, kind, at, reason) {
    if (!sourceId || !at || !at.getWidth()) return;
    issues.push({sourceId, kind, site: site(at), reason, message: 'Static binding unavailable.'});
  }
  const visited = new Set();
  const roots = new Set(configs.flatMap(c => c.unavailable ? [] : [...c.names]));
  const unavailable = new Set();
  for (const config of configs) {
    const {parsed, names, project} = config;
    if (config.unavailable) {
      for (const name of names) unavailable.add(name);
      issues.push({project, stage: 'model', reason: 'missing_context', coverage: 'none',
        message: 'Required base configuration unavailable.'});
      continue;
    }
    if (selected && [...selected].every(name => roots.has(name) && !names.has(name))) continue;
    const {program, sources} = programFiles(root, parsed);
    const checker = program.getTypeChecker();
    const before = issues.length;
    const missing = program.getOptionsDiagnostics().some(d => [6053, 2688].includes(d.code));
    const symbol = n => unalias(checker, checker.getSymbolAtLocation(n));
    const declaration = sym => sym?.valueDeclaration ?? sym?.declarations?.[0];
    const target = node => object(declaration(symbol(node)));

    function parent(n, executable = false) {
      for (let p = n.parent; p; p = p.parent) {
        const cat = kinds.get(p.kind)?.[0];
        if (cat && (!executable || cat === 'callable' || cat === 'execution_region' || ts.isSourceFile(p))) return p;
      }
    }
    function object(d) {
      if (!d || !kinds.has(d.kind)) return;
      // A symbol may have several declaration sites. Method signatures
      // deliberately retain separate identities, even on the same symbol.
      let parts = [d];
      if (ts.isInterfaceDeclaration(d) || ts.isModuleDeclaration(d)) {
        const merged = symbol(d.name)?.declarations?.filter(other =>
          other.kind === d.kind && fileOf(other.getSourceFile()).name);
        if (merged?.length) {
          const expanded = selected ? merged.filter(other => selected.has(fileOf(other.getSourceFile()).name)) : merged;
          parts = expanded.length ? expanded : merged;
          d = parts[0];
        }
      }
      const sf = d.getSourceFile();
      const {real, name: file} = fileOf(sf);
      const at = anchor(d);
      if (!at || !at.getWidth(sf)) return;
      const key = JSON.stringify([real, d.kind, d.pos, d.end]);
      if (ids.has(key)) return ids.get(key);
      const id = String(ids.size + 1);
      ids.set(key, id);
      const language = /\.[cm]?jsx?$/.test(real) ? 'javascript' : 'typescript';
      let [category, kind] = kinds.get(d.kind);
      const owner = parent(d);
      if (ts.isVariableDeclaration(d) && (parent(d, true)?.kind !== K.SourceFile || !ts.isVariableStatement(d.parent.parent))) {
        kind = 'local_variable';
      }
      let name = d.name && !ts.isBindingPattern(d.name) ? d.name.getText(sf) : null;
      if (ts.isSourceFile(d)) {
        name = file ?? path.basename(real);
        if (!ts.isExternalModule(d)) [category, kind] = ['execution_region', 'script'];
      }
      if (ts.isConstructorDeclaration(d)) name = 'constructor';
      const obj = {language, category, kind, name, declarations: []};
      objects[id] = obj;
      if (owner) obj.parentId = object(owner);
      if (!file) obj.origin = 'external';
      else {
        for (const part of parts) obj.declarations.push(site(anchor(part), part));
        if (selected && !selected.has(file)) obj.extensions = {'code.declaration_only': true};
      }
      return id;
    }

    function primitive(type, language) {
      if (!(type.flags & (ts.TypeFlags.String | ts.TypeFlags.Number | ts.TypeFlags.Boolean |
          ts.TypeFlags.BigInt | ts.TypeFlags.ESSymbol | ts.TypeFlags.Literal))) return;
      const name = checker.typeToString(type);
      const key = language + ':' + name;
      if (!primitives.has(key)) {
        const id = 'primitive/' + primitives.size;
        primitives.set(key, id);
        objects[id] = {language, category:'type', kind: type.isLiteral() ? 'literal' : 'primitive',
          name, origin:'implicit', declarations:[]};
      }
      return primitives.get(key);
    }

    function emitType(d, id) {
      if (binding(d) || ts.isPropertyDeclaration(d) || ts.isPropertySignature(d)) {
        if (d.type && ts.isTypeReferenceNode(d.type)) {
          const ref = d.type.typeName;
          const type = target(ref);
          const at = ts.isQualifiedName(ref) ? ref.right : ref;
          if (objects[type]?.category === 'type') edge(id, type, 'code.has_type', at);
          else issue(id, 'reference', at, 'unresolved');
        } else if (d.name && !ts.isBindingPattern(d.name)) {
          const type = checker.getTypeAtLocation(d.name);
          const scalar = primitive(type, objects[id].language);
          if (scalar) edge(id, scalar, 'code.has_type', d.type);
          if (d.type) return;
          const decl = declaration(type.aliasSymbol ?? type.getSymbol());
          if (decl && kinds.get(decl.kind)?.[0] === 'type') edge(id, object(decl), 'code.has_type');
        }
      }
    }

    for (const [file, sf] of sources) {
      if ((selected && !selected.has(file)) || visited.has(file) || (roots.has(file) && !names.has(file))) continue;
      visited.add(file);
      const diagnostics = [...program.getSyntacticDiagnostics(sf), ...program.getSemanticDiagnostics(sf)];
      const used = new Set();
      const errorsAt = n => diagnostics.filter(d => d.category === ts.DiagnosticCategory.Error &&
          d.start >= n.getStart(sf) && d.start < n.end);
      function call(n, from) {
        const expr = ts.skipOuterExpressions(n.expression);
        const member = ts.isPropertyAccessExpression(expr) || ts.isElementAccessExpression(expr);
        const at = ts.isPropertyAccessExpression(expr) ? expr.name : ts.isElementAccessExpression(expr)
          ? expr.argumentExpression : ts.isIdentifier(expr) ? expr :
          n.getChildren().find(node => node.kind === K.OpenParenToken) ?? expr;
        used.add(at);
        const signature = checker.getResolvedSignature(n);
        // The checker can return a recovery signature even for TS2769.
        const errors = errorsAt(n);
        if (errors.length) {
          const reason = errors.some(e => [2307, 7016].includes(e.code)) ? 'missing_context' : 'unresolved';
          issue(from, 'call', at, reason);
        } else {
          const to = checker.getTypeAtLocation(expr).isUnion() ? undefined : object(signature?.declaration);
          const receiver = member && (ts.isIdentifier(expr.expression) || ts.isPropertyAccessExpression(expr.expression))
            ? target(expr.expression) : undefined;
          if (to) edge(from, to, undefined, at, receiver);
          else issue(from, 'call', at, 'dynamic');
        }
      }
      function imports(n) {
        const from = object(sf);
        const module = n.moduleSpecifier;
        if (!module) return;
        const bindings = n.importClause?.namedBindings;
        const names = [n.importClause?.name, bindings?.name, ...((bindings ?? n.exportClause)?.elements ?? []).map(e => e.name)].filter(Boolean);
        if (!names.length) names.push(module);
        for (const name of names) {
          const to = target(name);
          if (to) edge(from, to, 'code.imports', name);
          else issue(from, 'reference', name, 'missing_context');
        }
      }
      function reference(n) {
        if (used.has(n)) return;
        const p = n.parent;
        const shorthand = ts.isShorthandPropertyAssignment(p);
        if (!shorthand && ts.isDeclarationName(n)) return;
        if (ts.isQualifiedName(p) || ts.isTypeReferenceNode(p) || ts.isBindingElement(p) && p.propertyName === n) return;
        const sym = shorthand ? checker.getShorthandAssignmentValueSymbol(p) : symbol(n);
        const d = declaration(sym);
        const from = object(parent(n, true));
        const to = object(d);
        if (!to) {
          if (!sym && errorsAt(n).length) issue(from, 'reference', n, 'unresolved');
          return;
        }
        const expr = ts.isPropertyAccessExpression(p) && p.name === n ? p : n;
        const op = expr.parent;
        const assign = ts.isBinaryExpression(op) && op.left === expr && ts.isAssignmentOperator(op.operatorToken.kind);
        const change = (ts.isPostfixUnaryExpression(op) || ts.isPrefixUnaryExpression(op)) &&
          [K.PlusPlusToken, K.MinusMinusToken].includes(op.operator);
        if (assign || change) edge(from, to, 'code.writes', n);
        if (!assign || op.operatorToken.kind !== K.EqualsToken) edge(from, to, 'code.reads', n);
      }
      function visit(n) {
        if (ts.isImportDeclaration(n)) return imports(n);
        if (ts.isExportDeclaration(n) && n.moduleSpecifier) return imports(n);
        const current = object(n);
        if (current) emitType(n, current);
        if (ts.isCallExpression(n) || ts.isNewExpression(n)) call(n, object(parent(n, true)));
        if (ts.isHeritageClause(n)) {
          const semantic = n.token === K.ExtendsKeyword ? 'code.extends' : 'code.implements';
          for (const base of n.types) {
            const at = base.expression.name ?? base.expression;
            used.add(at);
            const to = target(base.expression);
            if (to && !errorsAt(n.parent.name ?? base).some(d => [2420, 2415, 2430].includes(d.code))) {
              edge(object(n.parent), to, semantic, at);
            } else issue(object(n.parent), 'reference', at, 'unresolved');
          }
        }
        if (ts.isTypeReferenceNode(n) && !(n.parent.type === n &&
            (binding(n.parent) || ts.isPropertyDeclaration(n.parent) || ts.isPropertySignature(n.parent)))) {
          const at = ts.isQualifiedName(n.typeName) ? n.typeName.right : n.typeName;
          const to = target(n.typeName);
          if (to) edge(object(parent(n)), to, 'code.type_use', at);
          else issue(object(parent(n)), 'reference', at, 'unresolved');
        }
        if (ts.isIdentifier(n)) reference(n);
        ts.forEachChild(n, visit);
      }
      visit(sf);
    }
    if (missing || issues.slice(before).some(i => i.reason === 'missing_context')) {
      issues.push({project, stage: 'analysis', reason: 'missing_context',
        coverage: sources.size ? 'partial' : 'none', message: 'Project dependencies unavailable.'});
    }
  }
  if (selected && [...selected].some(file => !visited.has(file) && !unavailable.has(file))) throw new Error('Unloaded file');
  return {objects, relations, issues};
}
module.exports = {projectGraph, programFiles};
