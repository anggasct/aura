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
  for (const match of source.matchAll(/className=\{([^`{}]*)\}/g)) {
    for (const branch of match[1].matchAll(/(?:^|[?:&|])\s*'([^']*)'/g)) groups.push(branch[1]);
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

  it('styles the selected state of every segmented button', () => {
    const unmarked: string[] = [];
    for (const { path, source } of components) {
      for (const [tag] of source.matchAll(/<button\b(?:=>|[^>])*>/g)) {
        if (!tag.includes('segmented-btn')) continue;
        const states = [...tag.matchAll(/aria-(pressed|selected|checked)=/g)].map((match) => match[1]);
        const styled = states.filter((state) => css.includes(`.segmented-btn[aria-${state}='true']`));
        if (states.length === 0 || styled.length !== states.length) unmarked.push(`${path}: ${states.join(',') || 'none'}`);
      }
    }
    expect(unmarked).toEqual([]);
  });

  it('styles every conditional modifier together with its base class', () => {
    const unstyled = components.flatMap(({ path, source }) =>
      [...source.matchAll(/className=\{`([a-z][\w-]*(?: [a-z][\w-]*)*) (\$\{[^`]*\})`\}/g)].flatMap(([, base, expression]) =>
        [...expression.matchAll(/[?:]\s*'(active|selected|done|blocked|listening)'/g)]
          .map((match) => match[1])
          .filter((modifier) =>
            base
              .split(' ')
              .every((name) => !new RegExp(`\\.${name}\\.${modifier}(?![\\w-])|\\.${modifier}\\.${name}(?![\\w-])`).test(css)),
          )
          .map((modifier) => `${path}: ${base} ${modifier}`),
      ),
    );
    expect([...new Set(unstyled)]).toEqual([]);
  });
});
