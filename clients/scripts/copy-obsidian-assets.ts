import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const targetDir = path.join(root, 'dist', 'obsidian');
fs.mkdirSync(targetDir, { recursive: true });

// Stitch the browser-pure mobile bundle and desktop bundle into a single
// `main.js` with zero top-level Node.js / Electron imports so Obsidian Mobile
// (iOS WKWebView / Android WebView) loads cleanly without crashing.
const desktopFile = path.join(targetDir, '.desktop.js');
const mobileFile = path.join(targetDir, '.mobile.js');
const desktopCode = fs.readFileSync(desktopFile, 'utf8');
const mobileCode = fs.readFileSync(mobileFile, 'utf8');

const combined = [
  "'use strict';",
  "const _obsidian = require('obsidian');",
  'function _loadMobile() {',
  '  const module = { exports: {} };',
  '  const exports = module.exports;',
  '  (function(require, module, exports) {',
  mobileCode,
  '  })(require, module, exports);',
  '  return module.exports && module.exports.default ? module.exports.default : module.exports;',
  '}',
  'function _loadDesktop() {',
  '  const module = { exports: {} };',
  '  const exports = module.exports;',
  '  (function(require, module, exports) {',
  desktopCode,
  '  })(require, module, exports);',
  '  return module.exports && module.exports.default ? module.exports.default : module.exports;',
  '}',
  'function _shouldUseMobileMode(app) {',
  '  if (_obsidian && _obsidian.Platform && _obsidian.Platform.isMobile) return true;',
  "  if (typeof process === 'undefined' || !process.versions || !process.versions.node) return true;",
  '  try {',
  '    const base = app && app.vault && app.vault.adapter && app.vault.adapter.getBasePath && app.vault.adapter.getBasePath();',
  '    if (!base) return true;',
  "    const fs = require('node:fs');",
  "    const p = require('node:path');",
  "    if (!fs.existsSync(p.join(base, '.inbox'))) return true;",
  '  } catch {',
  '    return true;',
  '  }',
  '  return false;',
  '}',
  'class InboxAdaptivePlugin extends _obsidian.Plugin {',
  '  constructor(app, manifest) {',
  '    super(app, manifest);',
  '    const Impl = _shouldUseMobileMode(app) ? _loadMobile() : _loadDesktop();',
  '    return new Impl(app, manifest);',
  '  }',
  '}',
  'module.exports = InboxAdaptivePlugin;',
  '',
].join('\n');

fs.writeFileSync(path.join(targetDir, 'main.js'), combined, 'utf8');
fs.rmSync(desktopFile, { force: true });
fs.rmSync(mobileFile, { force: true });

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
