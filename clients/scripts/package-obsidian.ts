import { execFileSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const dist = path.join(root, 'dist');
const archive = path.join(dist, 'inbox-obsidian.zip');

fs.rmSync(archive, { force: true });
execFileSync(
  'zip',
  [
    '-j',
    archive,
    ...['main.js', 'manifest.json', 'styles.css'].map((name) => path.join(dist, 'obsidian', name)),
  ],
  { stdio: 'inherit' },
);
