import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const targetDir = path.join(root, 'dist', 'obsidian');
fs.mkdirSync(targetDir, { recursive: true });

for (const filename of ['manifest.json', 'versions.json', 'styles.css']) {
  fs.copyFileSync(path.join(root, 'obsidian', filename), path.join(targetDir, filename));
}
