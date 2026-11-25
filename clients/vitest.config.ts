import { defineConfig } from 'vitest/config';

export default defineConfig({
  test: {
    environment: 'node',
    include: ['{sdk,vscode,obsidian}/src/**/*.test.ts'],
  },
});
