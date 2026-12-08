import { createHash, randomUUID } from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import type { SplitAnswerResult } from './types.ts';

export const DEFAULT_LONG_TEXT_THRESHOLD = 100;

/**
 * Shared long-text paste threshold across editor clients (VS Code & Obsidian).
 * Counts Unicode code points so CJK and emoji behave consistently.
 */
export function isLongPasteText(text: string, threshold = DEFAULT_LONG_TEXT_THRESHOLD): boolean {
  return Boolean(text) && [...text].length > threshold;
}

export const digest = (value: string | Uint8Array): string =>
  createHash('sha256').update(value).digest('hex');

export const inside = (file: string, root: string): boolean => {
  const relative = path.relative(root, file);
  return relative !== '..' && !relative.startsWith(`..${path.sep}`) && !path.isAbsolute(relative);
};

export const real = (file: string): string | undefined => {
  try {
    return fs.realpathSync(file);
  } catch {
    return undefined;
  }
};

export const json = <T = Record<string, unknown>>(file: string): T => {
  try {
    return JSON.parse(fs.readFileSync(file, 'utf8')) as T;
  } catch {
    return {} as T;
  }
};

export const entries = (dir: string): string[] => {
  try {
    return fs.readdirSync(dir);
  } catch (error) {
    if ((error as NodeJS.ErrnoException).code === 'ENOENT') return [];
    throw error;
  }
};

export function atomicWrite(file: string, bytes: string | Uint8Array, overwrite = false): void {
  if (!overwrite) fs.mkdirSync(path.dirname(file), { recursive: true, mode: 0o700 });
  const temporary = path.join(path.dirname(file), `.${path.basename(file)}.${randomUUID()}.tmp`);
  let fd: number | undefined;
  try {
    fd = fs.openSync(temporary, 'wx', 0o600);
    fs.writeFileSync(fd, bytes);
    fs.fsyncSync(fd);
    fs.closeSync(fd);
    fd = undefined;
    if (overwrite) fs.renameSync(temporary, file);
    else fs.linkSync(temporary, file); // Publish once; another client cannot replace a pending reply.
  } finally {
    if (fd !== undefined) fs.closeSync(fd);
    fs.rmSync(temporary, { force: true });
  }
}

export function splitAnswer(text: string): SplitAnswerResult | undefined {
  let offset = 0;
  let fence: string | undefined;
  let last: { start: number; end: number } | undefined;
  for (const part of text.match(/[^\n]*(?:\n|$)/g) || []) {
    const line = part.replace(/\r?\n$/, '');
    const marker = /^\s*(`{3,}|~{3,})/.exec(line);
    if (marker?.[1]) {
      if (!fence) fence = marker[1][0];
      else if (marker[1][0] === fence) fence = undefined;
    } else if (!fence && /^## (?:回复|Reply|你的答复|Your reply|Your Reply)\s*$/.test(line)) {
      last = { start: offset, end: offset + part.length };
    }
    offset += part.length;
  }
  if (!last) return undefined;
  return {
    head: text.slice(0, last.end),
    tail: text.slice(last.end),
    answer: text
      .slice(last.end)
      .replace(/<!--[\s\S]*?-->/g, '')
      .replace(/&nbsp;/g, ' ')
      .trim(),
  };
}

export class NavigationGate {
  private generation = 0;
  private tail: Promise<unknown> = Promise.resolve();

  begin(): number {
    return ++this.generation;
  }

  cancel(): void {
    ++this.generation;
  }

  current(token: number): boolean {
    return token === this.generation;
  }

  run<T>(callback: (token: number) => Promise<T> | T): Promise<T | undefined> {
    const token = this.begin();
    const result = this.tail.catch(() => {}).then(() => (this.current(token) ? callback(token) : undefined));
    this.tail = result.catch(() => {});
    return result;
  }
}
