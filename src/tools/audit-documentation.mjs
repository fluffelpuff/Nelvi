#!/usr/bin/env node
// Documentation source audit + public Nelvi 1.0.0 allowlist contract.
// Runs only in the full monorepo context; NEVER add it to check:frontend.
import { existsSync, readFileSync, writeFileSync, mkdirSync, readdirSync, rmSync, cpSync } from 'node:fs';
import { join, resolve, relative, dirname, extname, sep } from 'node:path';
import { fileURLToPath } from 'node:url';

const root = resolve(dirname(fileURLToPath(import.meta.url)), '../..');
const publicDir = join(root, 'docs/public');
const manifestPath = join(publicDir, 'manifest.json');
const internalDir = join(root, '.internal/documentation');
const args = process.argv.slice(2);
const outputMode = args.includes('--audit');
const checkMode = args.includes('--check');
const selfTest = args.includes('--self-test');
const exportIndex = args.indexOf('--export');
const fail = msg => { throw new Error(`Nelvi documentation contract: ${msg}`); };
const posix = p => p.split(sep).join('/');
const read = p => readFileSync(p, 'utf8');
const ignored = new Set(['.git', 'node_modules', 'dist', 'dist-public-docs', 'out', 'vendor', '.angular', '.internal']);
const walk = (dir, predicate = () => true) => {
  const out = [];
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    if (entry.isDirectory()) {
      if (!ignored.has(entry.name)) out.push(...walk(join(dir, entry.name), predicate));
    } else if (entry.isFile()) {
      const path = join(dir, entry.name);
      if (predicate(path)) out.push(path);
    }
  }
  return out;
};
const developmentVersion = /\bRC\s*[-_.]?\s*\d+(?:[.-]\d+)*\b|\b1\.0\.0\s*[-.]\s*rc\b/i;
const links = input => {
  const found = [];
  let fenced = false;
  for (const line of input.split('\n')) {
    if (/^\s*(```|~~~)/.test(line)) { fenced = !fenced; continue; }
    if (fenced) continue;
    for (const match of line.matchAll(/(?<!!)\[[^\]]+\]\(([^)]+)\)/g)) {
      const target = match[1].trim().split(/\s+"/)[0].replace(/^<|>$/g, '');
      if (target) found.push(target);
    }
  }
  return found;
};
const localPath = (from, target) => {
  if (/^(?:https?:|mailto:|tel:|data:|#)/i.test(target)) return null;
  const withoutAnchor = target.split('#')[0].split('?')[0];
  if (!withoutAnchor) return null;
  try { return resolve(dirname(from), decodeURIComponent(withoutAnchor)); }
  catch { return resolve(dirname(from), withoutAnchor); }
};
function validatePublic(sourcePath, content, allowedSet) {
  const errors = [];
  if (developmentVersion.test(content) || developmentVersion.test(relative(publicDir, sourcePath))) errors.push('interne Entwicklungskennung');
  if (!content.includes('1.0.0')) errors.push('öffentliche Produktversion 1.0.0 fehlt');
  for (const target of links(content)) {
    const file = localPath(sourcePath, target);
    if (file === null) continue;
    if (!file.startsWith(publicDir + sep)) { errors.push(`Link außerhalb des öffentlichen Pakets: ${target}`); continue; }
    if (!allowedSet.has(file)) { errors.push(`nicht freigegebenes Linkziel: ${target}`); continue; }
    if (!existsSync(file)) errors.push(`Linkziel fehlt: ${target}`);
  }
  return errors;
}
function getManifest() {
  if (!existsSync(manifestPath)) fail('docs/public/manifest.json fehlt');
  const manifest = JSON.parse(read(manifestPath));
  if (manifest.product !== 'Nelvi' || manifest.version !== '1.0.0') fail('falsche öffentliche Produktversion');
  if (manifest.status !== 'draft' && manifest.status !== 'approved') fail('unbekannter Dokumentationsstatus');
  if (!Array.isArray(manifest.documents) || !manifest.documents.includes('README.md') || !manifest.documents.includes('RELEASE.md')) fail('Pflichtdokumente fehlen');
  if (new Set(manifest.documents).size !== manifest.documents.length) fail('doppelte Dokumente im Manifest');
  const allowedSet = new Set();
  for (const rel of manifest.documents) {
    if (!/^[A-Za-z0-9][A-Za-z0-9_-]*\.md$/.test(rel)) fail(`unsicherer Manifest-Pfad: ${rel}`);
    const path = join(publicDir, rel);
    if (!existsSync(path)) fail(`Manifest-Dokument fehlt: ${rel}`);
    allowedSet.add(path);
    // Every listed English document must also exist in German and Simplified Chinese.
    for (const suffix of ['.de.md', '.zh-CN.md']) {
      const translation = join(publicDir, rel.replace(/\.md$/, suffix));
      if (!existsSync(translation)) fail(`Übersetzung fehlt: ${relative(publicDir, translation)}`);
      allowedSet.add(translation);
    }
  }
  const unlisted = walk(publicDir, p => extname(p).toLowerCase() === '.md').filter(p => !allowedSet.has(p));
  if (unlisted.length) fail(`nicht klassifizierte öffentliche Markdown-Dateien: ${unlisted.map(p=>relative(publicDir,p)).join(', ')}`);
  return { manifest, allowedSet };
}
function check() {
  const { manifest, allowedSet } = getManifest();
  for (const file of allowedSet) {
    const errors = validatePublic(file, read(file), allowedSet);
    if (errors.length) fail(`${relative(root,file)}: ${errors.join('; ')}`);
  }
  console.log(`OK Nelvi 1.0.0 public docs: ${manifest.documents.length} approved paths, no development identifiers, links self-contained`);
  return { manifest, allowedSet };
}
function group(rel) {
  const name = rel.split('/').at(-1);
  if (rel.startsWith('docs/public/')) return 'public_draft';
  if (rel === 'docs/entrypoints/README.md' || rel === 'docs/entrypoints/RELEASE.md' || rel === 'docs/README.md') return 'public_landing';
  if (rel === 'AGENTS.md' || rel.includes('CONTRACT')) return 'contract_review';
  if (/^(?:RC\d+|NELVI-RC\d+|RC\d+_)/i.test(name) || /-RC\d+/i.test(name)) return 'historical';
  if (rel.startsWith('docs/') || rel.startsWith('src/docs/')) return 'technical_review';
  return 'component_doc';
}
function audit() {
  check();
  const files = walk(root, p => extname(p).toLowerCase() === '.md').sort();
  const inventory = [];
  const broken = [];
  const byGroup = {};
  for (const path of files) {
    const rel = posix(relative(root, path));
    const content = read(path);
    const category = group(rel);
    const fileLinks = links(content).filter(x => localPath(path,x) !== null);
    const missing = fileLinks.filter(x => !existsSync(localPath(path,x)));
    for (const link of missing) broken.push({ source: rel, target: link });
    inventory.push({ path: rel, group: category, lines: content.split('\n').length, local_links: fileLinks.length, broken_links: missing.length, contains_internal_version: developmentVersion.test(content), sha256: undefined });
    byGroup[category] = (byGroup[category] || 0) + 1;
  }
  // Discover source/check scripts that explicitly depend on legacy Markdown.
  const scripts = walk(join(root,'src/tools'), p => ['.js','.mjs','.ts','.json','.sh','.py'].includes(extname(p)));
  const references = [];
  for (const path of scripts) {
    const content = read(path);
    for (const match of content.matchAll(/(?:README|RELEASE|RC[\d.]+[-_A-Za-z0-9]*|NELVI-[\w.]+)\.md/g)) {
      references.push({ script: posix(relative(root,path)), document: match[0] });
    }
  }
  const report = {
    public_target_version: '1.0.0',
    audit_scope: 'complete checked-in Markdown sources excluding generated/dependency trees',
    total_markdown: files.length, categories: byGroup,
    root_markdown: inventory.filter(x => !x.path.includes('/')).length,
    legacy_entries_referenced_by_contracts: [...new Set(references.filter(x => ['README.md','RELEASE.md'].includes(x.document)).map(x => x.script))].length,
    broken_local_links: broken.length,
    non_public_documents_with_internal_version: inventory.filter(x => x.group !== 'public_draft' && x.contains_internal_version).length,
    archived_documents: JSON.parse(read(join(internalDir,'ARCHIVE-MANIFEST.json'))).documents.length,
    policy: 'Historical development documents are preserved verbatim in the internal SHA-256 archive; only docs/public/ is eligible for publication. Repository landing pages are separately linked and validated.'
  };
  mkdirSync(internalDir, { recursive: true });
  writeFileSync(join(internalDir,'SUMMARY.json'), JSON.stringify(report,null,2)+'\n');
  writeFileSync(join(internalDir,'INVENTORY.json'), JSON.stringify(inventory,null,2)+'\n');
  writeFileSync(join(internalDir,'BROKEN-LINKS.json'), JSON.stringify(broken,null,2)+'\n');
  writeFileSync(join(internalDir,'SOURCE-REFERENCES.json'), JSON.stringify(references,null,2)+'\n');
  console.log(`AUDIT ${files.length} Markdown files; ${broken.length} legacy unresolved local links; ${report.legacy_entries_referenced_by_contracts} source-checks reference root readmes/release notes`);
}
function negativeTests() {
  const allowed = new Set([join(publicDir,'README.md')]);
  const source = join(publicDir,'README.md');
  const fixtures = [
    ['# Nelvi 1.0.0\nSee RC10.1', 'interne Entwicklungskennung'],
    ['# Nelvi 1.0.0\n[Other](../../RELEASE.md)', 'außerhalb'],
    ['# Nelvi 1.0.0\n[Other](MISSING.md)', 'nicht freigegebenes']
  ];
  for (const [content, expected] of fixtures) {
    if (!validatePublic(source, content, allowed).some(x => x.includes(expected))) fail(`Negativtest fehlgeschlagen: ${expected}`);
  }
  console.log('OK public documentation negative tests reject internal versions and unsafe/broken links');
}
if (checkMode) check();
if (selfTest) negativeTests();
if (outputMode) audit();
if (exportIndex >= 0) {
  const dest = args[exportIndex + 1];
  if (!dest) fail('--export benötigt ein Zielverzeichnis');
  const { manifest } = check();
  const target = resolve(dest);
  const approvedExportRoot = join(root, 'dist-public-docs');
  if (!target.startsWith(approvedExportRoot + sep)) fail('Exportziel muss unter dist-public-docs/ liegen');
  if (existsSync(target)) rmSync(target, {recursive:true, force:true});
  mkdirSync(target,{recursive:true});
  cpSync(manifestPath, join(target,'manifest.json'));
  for (const name of manifest.documents) cpSync(join(publicDir,name), join(target,name));
  console.log(`Exported ${manifest.documents.length} Nelvi 1.0.0 public documentation files into ${target}`);
}
if (!args.length) check();
