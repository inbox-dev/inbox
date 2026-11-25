'use strict';
const fs = require('node:fs');
const path = require('node:path');
const { execFileSync } = require('node:child_process');
const dist = path.join(__dirname, 'dist');
const archive = path.join(dist, 'inbox-obsidian.zip');
fs.rmSync(archive, { force: true });
execFileSync('zip', ['-j', archive, ...['main.js', 'manifest.json', 'styles.css'].map(name => path.join(dist, 'obsidian', name))], { stdio: 'inherit' });
