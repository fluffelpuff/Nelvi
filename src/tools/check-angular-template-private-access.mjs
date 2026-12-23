import fs from 'node:fs';
import path from 'node:path';

const root = path.resolve('frontend/src/app');
const componentFiles = [];

const walk = dir => {
  for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
    const full = path.join(dir, entry.name);
    if (entry.isDirectory()) walk(full);
    else if (entry.isFile() && entry.name.endsWith('.component.ts')) componentFiles.push(full);
  }
};
walk(root);

const privateMemberPattern = /\bprivate\s+(?:readonly\s+)?([A-Za-z_$][\w$]*)\b/g;
let checkedTemplates = 0;

for (const componentFile of componentFiles) {
  const source = fs.readFileSync(componentFile, 'utf8');
  const templateMatch = source.match(/templateUrl\s*:\s*['"]([^'"]+)['"]/);
  if (!templateMatch) continue;
  const templateFile = path.resolve(path.dirname(componentFile), templateMatch[1]);
  if (!fs.existsSync(templateFile)) throw new Error(`${path.relative(process.cwd(), componentFile)} references missing template ${templateMatch[1]}`);
  // Comments and quoted text inside an expression are no component API.
  const template = fs.readFileSync(templateFile, 'utf8').replace(/<!--[\s\S]*?-->/g, '').replace(/'[^'\n]*'/g, "''");
  checkedTemplates++;

  const privateMembers = new Set();
  for (const match of source.matchAll(privateMemberPattern)) privateMembers.add(match[1]);

  for (const member of privateMembers) {
    // Angular's template type checker may only access public component API. The
    // dotted/call/indexed forms cover services, methods and object-like state,
    // which are the common accidental private-template leaks in Nelvi.
    const use = new RegExp(`(^|[^\\w$])${member.replace(/[.*+?^${}()|[\\]\\]/g, '\\$&')}\\s*(?:\\.|\\(|\\[)`, 'm');
    if (use.test(template)) {
      throw new Error(`${path.relative(process.cwd(), templateFile)} accesses private component member '${member}'. Make template-facing members public or expose a public view method.`);
    }
  }
}

console.log(`OK  ${checkedTemplates} Angular component templates avoid direct private member access`);
