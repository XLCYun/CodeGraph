'use strict';
const fs = require('node:fs');
const path = require('node:path');
const ts = require('./typescript.js');
const { projectGraph, programFiles } = require('./graph.cjs');

class Failure extends Error {
  constructor(code) { super(code); this.code = code; }
}
function check(condition, code = 'invalid_request') {
  if (!condition) throw new Failure(code);
}

function relative(file, root) {
  const rel = path.relative(root, file).split(path.sep).join('/');
  return rel || '.';
}
function local(name) {
  return typeof name === 'string' && name.trim() && !/^[A-Za-z]:|[\\\0]/.test(name) &&
    name.split('/').every(part => part && part !== '.' && part !== '..');
}
function record(value, allowed) {
  return value && typeof value === 'object' && !Array.isArray(value) &&
    Object.keys(value).every(key => allowed.includes(key));
}
function request(data) {
  const input = JSON.parse(new TextDecoder('utf8', { fatal: true }).decode(data));
  const plan = input?.operation === 'plan';
  check(record(input, ['protocol', 'projectRoot', 'files', ...(plan ? ['projects', 'operation'] : ['project'])]));
  check(input.protocol === 1 && typeof input.projectRoot === 'string' && path.isAbsolute(input.projectRoot));
  const root = fs.realpathSync(input.projectRoot);
  const projects = plan ? input.projects : [input.project];
  check(Array.isArray(projects) && projects.length);
  if ('files' in input) {
    check(Array.isArray(input.files) && input.files.length && new Set(input.files).size === input.files.length);
    for (const file of input.files) {
      check(local(file) && relative(fs.realpathSync(path.join(root, file)), root) === file);
    }
  }
  for (const p of projects) {
    check(record(p, ['root', 'language', 'buildSystem', 'projectFile', 'environment', 'callerEnvironment']));
    check((p.root === '.' || local(p.root)) && local(p.projectFile));
    check(['typescript','javascript'].includes(p.language) &&
      ['jsconfig.json','tsconfig.json'].includes(p.projectFile) &&
      (!('buildSystem' in p) || p.buildSystem === 'tsc') &&
      (!('environment' in p) || record(p.environment, [])), 'invalid_configuration');
    check(!('callerEnvironment' in p) || (record(p.callerEnvironment, ['TEMP','TMP','TMPDIR']) &&
      Object.values(p.callerEnvironment).every(v => typeof v === 'string' && !v.includes('\0'))));
  }
  return { root, projects, files: input.files, plan };
}

// Each config keeps its own module resolution rules. A solution file owns
// its project references even if the referenced outputs do not exist yet.
function loadProjects(root, projects) {
  const configs = new Map();
  function load(file, parents = new Set()) {
    check(fs.existsSync(file), 'invalid_configuration');
    const key = fs.realpathSync(file);
    check(local(relative(key, root)) && !parents.has(key), 'invalid_configuration');
    if (configs.has(key)) return configs.get(key);
    const parsed = ts.getParsedCommandLineOfConfigFile(key, {traceResolution: false, noCheck: false}, {
      ...ts.sys, trace() {}, write() {}, onUnRecoverableConfigFileDiagnostic() { throw new Failure('invalid_configuration'); }
    });
    const missingBase = diagnostic => [5083, 6053].includes(diagnostic.code);
    check(parsed && !parsed.errors.some(d => ![18002, 18003].includes(d.code) && !missingBase(d)), 'invalid_configuration');
    const names = new Set();
    for (const f of parsed.fileNames) {
      if (!fs.existsSync(f)) continue;
      const rel = relative(fs.realpathSync(f), root);
      check(local(rel), 'invalid_configuration');
      if (!rel.split('/').includes('node_modules') && /\.[cm]?[jt]sx?$/.test(rel)) names.add(rel);
    }
    const project = {root: relative(path.dirname(key), root), projectFile: path.basename(key),
      language: path.basename(key) === 'jsconfig.json' ? 'javascript' : 'typescript'};
    const config = { parsed, names, refs: [], project, unavailable: parsed.errors.some(missingBase) };
    configs.set(key, config);
    for (const ref of parsed.projectReferences ?? []) {
      config.refs.push(load(ts.resolveProjectReferencePath(ref), new Set([...parents, key])));
    }
    return config;
  }
  return projects.map(p => load(path.join(root, p.root, p.projectFile)));
}

function closure(config, seen = new Set()) {
  if (!seen.has(config)) {
    seen.add(config);
    for (const child of config.refs) closure(child, seen);
  }
  return seen;
}

function run({root, projects, files, plan}) {
  const configs = loadProjects(root, projects);
  const groups = configs.map(c => [...closure(c)]);
  const entries = groups.map((group, i) => i).filter(i => configs.indexOf(configs[i]) === i &&
    !groups.some(group => group.slice(1).includes(configs[i])));
  const jobs = new Map();
  if (files) {
    const extra = new Map();
    // A file can be part of a program solely through imports, even when
    // omitted from "files". Avoid loading every program for obvious roots.
    function imports(config, file) {
      if (config.unavailable || !config.names.size) return false;
      if (!extra.has(config)) extra.set(config, new Set(programFiles(root, config.parsed).sources.keys()));
      return extra.get(config).has(file);
    }
    for (const file of files) {
      let owners = entries.filter(i => groups[i].some(c => !c.unavailable && c.names.has(file)));
      if (!owners.length) owners = entries.filter(i => groups[i].some(c => imports(c, file)));
      if (!owners.length) owners = entries.filter(i => groups[i].some(c => c.unavailable && c.names.has(file)));
      check(owners.length === 1);
      if (!jobs.has(owners[0])) jobs.set(owners[0], {projectIndex: owners[0], files: []});
      jobs.get(owners[0]).files.push(file);
    }
  } else {
    for (const i of entries) jobs.set(i, {projectIndex: i});
  }
  if (plan) {
    for (const [index, job] of jobs) {
      if (groups[index].every(c => c.unavailable)) job.environmentUnavailable = true;
    }
    return {protocol: 1, jobs: [...jobs.values()]};
  }
  return projectGraph(root, groups[0], files);
}

let input;
try {
  input = request(fs.readFileSync(0));
  const graph = run(input);
  process.stdout.write(JSON.stringify(graph));
} catch (error) {
  const code = error instanceof Failure ? error.code : (input ? 'analysis_failed' : 'invalid_request');
  process.stderr.write(JSON.stringify({code, message: 'TypeScript project or request unavailable.'}));
  process.exitCode = code === 'analysis_failed' ? 1 : 2;
}
