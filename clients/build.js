'use strict';
const fs = require('node:fs');
const path = require('node:path');
const esbuild = require('esbuild');
const root = __dirname;

async function main() {
  const common = { bundle: true, platform: 'node', format: 'cjs', target: 'node18', logLevel: 'info' };
  await Promise.all([
    esbuild.build({
      ...common,
      entryPoints: [path.join(root, 'vscode/extension.js')],
      outfile: path.join(root, 'vscode/dist/extension.js'),
      external: ['vscode'],
    }),
    esbuild.build({
      ...common,
      entryPoints: [path.join(root, 'obsidian/main.js')],
      outfile: path.join(root, 'dist/obsidian/main.js'),
      external: ['obsidian', 'electron'],
    }),
  ]);
  for (const filename of ['manifest.json', 'styles.css']) {
    fs.copyFileSync(path.join(root, 'obsidian', filename), path.join(root, 'dist/obsidian', filename));
  }
}

main().catch(error => { console.error(error); process.exitCode = 1; });
