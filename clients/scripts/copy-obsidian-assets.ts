import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const targetDir = path.join(root, 'dist', 'obsidian');
fs.mkdirSync(targetDir, { recursive: true });

for (const filename of ['manifest.json', 'styles.css']) {
  fs.copyFileSync(path.join(root, 'obsidian', filename), path.join(targetDir, filename));
}

const manifest = JSON.parse(fs.readFileSync(path.join(root, 'obsidian', 'manifest.json'), 'utf8')) as {
  version?: string;
  minAppVersion?: string;
};
const versions = JSON.parse(fs.readFileSync(path.join(root, 'obsidian', 'versions.json'), 'utf8')) as Record<
  string,
  string
>;
if (manifest.version && manifest.minAppVersion && !versions[manifest.version]) {
  versions[manifest.version] = manifest.minAppVersion;
}
fs.writeFileSync(path.join(targetDir, 'versions.json'), `${JSON.stringify(versions, null, 2)}\n`, 'utf8');
