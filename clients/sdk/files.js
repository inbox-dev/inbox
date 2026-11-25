'use strict';

const fs = require('node:fs');
const path = require('node:path');
const { createHash, randomUUID } = require('node:crypto');

const digest = value => createHash('sha256').update(value).digest('hex');
const inside = (file, root) => {
  const relative = path.relative(root, file);
  return relative !== '..' && !relative.startsWith('..' + path.sep) && !path.isAbsolute(relative);
};
const real = file => { try { return fs.realpathSync(file); } catch { return undefined; } };
const json = file => { try { return JSON.parse(fs.readFileSync(file, 'utf8')); } catch { return {}; } };
const entries = dir => { try { return fs.readdirSync(dir); } catch (error) { if (error.code === 'ENOENT') return []; throw error; } };

function atomicWrite(file, bytes, overwrite = false) {
  if (!overwrite) fs.mkdirSync(path.dirname(file), { recursive: true, mode: 0o700 });
  const temporary = path.join(path.dirname(file), `.${path.basename(file)}.${randomUUID()}.tmp`);
  let fd;
  try {
    fd = fs.openSync(temporary, 'wx', 0o600);
    fs.writeFileSync(fd, bytes); fs.fsyncSync(fd); fs.closeSync(fd); fd = undefined;
    if (overwrite) fs.renameSync(temporary, file);
    else fs.linkSync(temporary, file); // Publish once; another client cannot replace a pending reply.
  } finally {
    if (fd !== undefined) fs.closeSync(fd);
    fs.rmSync(temporary, { force: true });
  }
}

function splitAnswer(text) {
  let offset = 0, fence, last;
  for (const part of text.match(/[^\n]*(?:\n|$)/g) || []) {
    const line = part.replace(/\r?\n$/, '');
    const marker = /^\s*(`{3,}|~{3,})/.exec(line);
    if (marker) {
      if (!fence) fence = marker[1][0];
      else if (marker[1][0] === fence) fence = undefined;
    } else if (!fence && /^## (?:你的答复|Your reply|Your Reply)\s*$/.test(line)) last = { start: offset, end: offset + part.length };
    offset += part.length;
  }
  if (!last) return undefined;
  return { head: text.slice(0, last.end), tail: text.slice(last.end), answer: text.slice(last.end).replace(/<!--[\s\S]*?-->/g, '').replace(/&nbsp;/g, ' ').trim() };
}

class NavigationGate {
  constructor() { this.generation = 0; this.tail = Promise.resolve(); }
  begin() { return ++this.generation; }
  cancel() { ++this.generation; }
  current(token) { return token === this.generation; }
  run(callback) {
    const token = this.begin();
    const result = this.tail.catch(() => {}).then(() => this.current(token) ? callback(token) : undefined);
    this.tail = result.catch(() => {});
    return result;
  }
}

module.exports = { digest, inside, real, json, entries, atomicWrite, splitAnswer, NavigationGate };
