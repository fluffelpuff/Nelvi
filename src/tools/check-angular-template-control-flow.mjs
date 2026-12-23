import fs from 'node:fs';
import path from 'node:path';

const root = path.resolve('frontend/src');
const htmlFiles = [];

const walk = dir => {
  for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
    const full = path.join(dir, entry.name);
    if (entry.isDirectory()) walk(full);
    else if (entry.isFile() && entry.name.endsWith('.html')) htmlFiles.push(full);
  }
};
walk(root);

const lineCol = (source, index) => {
  const before = source.slice(0, index);
  const lines = before.split('\n');
  return { line: lines.length, column: lines.at(-1).length + 1 };
};

const fail = (file, source, index, message) => {
  const { line, column } = lineCol(source, index);
  throw new Error(`${path.relative(process.cwd(), file)}:${line}:${column} ${message}`);
};

const isControlStart = (source, at) => /^@(if|else|for|empty|switch|case|default|defer|placeholder|loading|error)\b/.test(source.slice(at));

for (const file of htmlFiles) {
  const source = fs.readFileSync(file, 'utf8');
  const stack = [];
  let pendingControl = null;
  let i = 0;

  while (i < source.length) {
    if (source.startsWith('<!--', i)) {
      const end = source.indexOf('-->', i + 4);
      if (end < 0) fail(file, source, i, 'unterminated HTML comment');
      i = end + 3;
      continue;
    }

    if (source.startsWith('{{', i)) {
      const end = source.indexOf('}}', i + 2);
      if (end < 0) fail(file, source, i, 'unterminated Angular interpolation');
      i = end + 2;
      continue;
    }

    if (source[i] === '<') {
      let quote = null;
      let j = i + 1;
      for (; j < source.length; j++) {
        const ch = source[j];
        if (quote) {
          if (ch === quote && source[j - 1] !== '\\') quote = null;
          continue;
        }
        if (ch === '"' || ch === "'") {
          quote = ch;
          continue;
        }
        if (ch === '>') break;
      }
      if (j >= source.length) fail(file, source, i, 'unterminated HTML tag');
      const rawTag = source.slice(i, j + 1).match(/^<(style|script)(?:\s|>)/i);
      if (rawTag) {
        const close = `</${rawTag[1].toLowerCase()}>`;
        const end = source.toLowerCase().indexOf(close, j + 1);
        if (end < 0) fail(file, source, i, `unterminated ${rawTag[1]} block`);
        i = end + close.length;
        continue;
      }
      i = j + 1;
      continue;
    }

    if (source[i] === '@' && isControlStart(source, i)) {
      const match = source.slice(i).match(/^@(if|else|for|empty|switch|case|default|defer|placeholder|loading|error)\b/);
      pendingControl = { name: match[1], at: i };
      i += match[0].length;
      continue;
    }

    if (source[i] === '{' && pendingControl) {
      stack.push(pendingControl);
      pendingControl = null;
      i++;
      continue;
    }

    if (source[i] === '}') {
      if (!stack.length) fail(file, source, i, 'unexpected Angular control-flow closing block');
      stack.pop();
      pendingControl = null;
      i++;
      continue;
    }

    i++;
  }

  if (stack.length) {
    const block = stack.at(-1);
    fail(file, source, block.at, `unclosed Angular @${block.name} control-flow block`);
  }
}

console.log(`OK  ${htmlFiles.length} Angular templates have balanced control-flow blocks`);
