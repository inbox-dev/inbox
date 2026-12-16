import { defineConfig } from 'tsdown';

export default defineConfig([
  {
    entry: { index: 'sdk/src/index.ts' },
    outDir: 'sdk/dist',
    format: ['esm', 'cjs'],
    platform: 'node',
    target: 'node20',
    dts: true,
    clean: true,
  },
  {
    entry: { extension: 'vscode/src/extension.ts' },
    outDir: 'vscode/dist',
    format: ['cjs'],
    platform: 'node',
    target: 'node20',
    deps: {
      neverBundle: ['vscode'],
      alwaysBundle: [/^@inbox\//],
    },
    dts: false,
    clean: true,
    outputOptions: {
      entryFileNames: '[name].js',
    },
  },
  {
    entry: { '.desktop': 'obsidian/src/entry.ts' },
    outDir: 'dist/obsidian',
    format: ['cjs'],
    platform: 'node',
    target: 'node20',
    deps: {
      neverBundle: ['obsidian', 'electron'],
      alwaysBundle: [/^@inbox\//],
    },
    dts: false,
    clean: true,
    outputOptions: {
      entryFileNames: '[name].js',
      exports: 'default',
    },
  },
  {
    entry: { '.mobile': 'obsidian/src/mobile-entry.ts' },
    outDir: 'dist/obsidian',
    format: ['cjs'],
    platform: 'neutral',
    target: 'es2022',
    deps: {
      neverBundle: ['obsidian'],
      alwaysBundle: [/^@inbox\//],
    },
    dts: false,
    clean: false,
    outputOptions: {
      entryFileNames: '[name].js',
      exports: 'default',
    },
  },
]);
