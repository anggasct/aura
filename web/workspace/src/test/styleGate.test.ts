import { beforeAll, describe, expect, it } from 'vitest';

interface DirectoryEntry {
  name: string;
  isDirectory: () => boolean;
}

interface FileSystem {
  readdirSync: (path: string, options: { withFileTypes: true }) => DirectoryEntry[];
  readFileSync: (path: string, encoding: 'utf8') => string;
}

let css = '';
let components: Array<{ path: string; source: string }> = [];

beforeAll(async () => {
  const fsModName = 'node:fs';
  const fs = (await import(/* @vite-ignore */ fsModName)) as FileSystem;
  const filesWithExtension = (dir: string, extension: string): string[] =>
    fs.readdirSync(dir, { withFileTypes: true }).flatMap((entry) => {
      const path = `${dir}/${entry.name}`;
      if (entry.isDirectory()) return entry.name === 'test' ? [] : filesWithExtension(path, extension);
      return entry.name.endsWith(extension) ? [path] : [];
    });
  css = filesWithExtension('src', '.css')
    .map((path) => fs.readFileSync(path, 'utf8'))
    .join('\n');
  components = filesWithExtension('src', '.tsx').map((path) => ({
    path: path.slice('src/'.length),
    source: fs.readFileSync(path, 'utf8'),
  }));
});

function classNamesIn(source: string): string[] {
  const groups: string[] = [];
  for (const match of source.matchAll(/className="([^"]*)"/g)) groups.push(match[1]);
  for (const match of source.matchAll(/className=\{`((?:[^`$]|\$\{[^}]*\})*)`\}/g)) {
    const template = match[1];
    groups.push(template.replace(/\S*\$\{[^}]*\}\S*/g, ' '));
    for (const branch of template.matchAll(/[?:]\s*'([^']*)'/g)) groups.push(branch[1]);
  }
  return groups.flatMap((group) => group.split(/\s+/)).filter(Boolean);
}

describe('stylesheet contract', () => {
  it('styles every class name used by a component', () => {
    const unstyled = components.flatMap(({ path, source }) =>
      classNamesIn(source)
        .filter((name) => !new RegExp(`\\.${name}(?![\\w-])`).test(css))
        .map((name) => `${path}: ${name}`),
    );
    expect([...new Set(unstyled)]).toEqual([]);
  });

  it('styles every pressed or selected state used on a segmented button', () => {
    const states = new Set(
      components.flatMap(({ source }) =>
        [...source.matchAll(/<button\b(?:=>|[^>])*>/g)]
          .map((match) => match[0])
          .filter((tag) => tag.includes('segmented-btn'))
          .flatMap((tag) => [...tag.matchAll(/aria-(pressed|selected)=/g)].map((state) => state[1])),
      ),
    );
    expect(states.size).toBeGreaterThan(0);
    for (const state of states) {
      expect(css).toContain(`.segmented-btn[aria-${state}='true']`);
    }
  });
});
