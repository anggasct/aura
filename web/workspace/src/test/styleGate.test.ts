import { beforeAll, describe, expect, it } from 'vitest';

interface DirectoryEntry {
  name: string;
  isDirectory: () => boolean;
}

interface FileSystem {
  readdirSync: (path: string, options: { withFileTypes: true }) => DirectoryEntry[];
  readFileSync: (path: string, encoding: 'utf8') => string;
}

interface DesignTokensFile {
  type: Record<string, { size: number; line: number; weight: number }>;
}

const LEGACY_INLINE_STYLE_CEILING = 915;

let css = '';
let uiFoundationCss = '';
let phonesSettingsCss = '';
let combinedTokensCss = '';
let components: Array<{ path: string; source: string }> = [];
let sourceFiles: Array<{ path: string; source: string }> = [];
let allowedTypeNames = new Set<string>();
let allowedRemValues = new Set<string>();

beforeAll(async () => {
  const fsModName = 'node:fs';
  const pathModName = 'node:path';
  const fs = (await import(/* @vite-ignore */ fsModName)) as FileSystem;
  const pathMod = (await import(/* @vite-ignore */ pathModName)) as {
    resolve: (...segments: string[]) => string;
  };

  const filesWithExtensions = (dir: string, extensions: readonly string[]): string[] =>
    fs.readdirSync(dir, { withFileTypes: true }).flatMap((entry) => {
      const fullPath = `${dir}/${entry.name}`;
      if (entry.isDirectory()) return entry.name === 'test' ? [] : filesWithExtensions(fullPath, extensions);
      return extensions.some((ext) => entry.name.endsWith(ext)) ? [fullPath] : [];
    });

  const cssPaths = filesWithExtensions('src', ['.css']);
  css = cssPaths.map((filePath) => fs.readFileSync(filePath, 'utf8')).join('\n');
  uiFoundationCss = fs.readFileSync('src/styles/ui-foundation.css', 'utf8');
  phonesSettingsCss = fs.readFileSync('src/styles/phones-settings.css', 'utf8');
  combinedTokensCss = [
    fs.readFileSync('src/styles/tokens.generated.css', 'utf8'),
    fs.readFileSync('src/styles/tokens.css', 'utf8'),
  ].join('\n');

  components = filesWithExtensions('src', ['.tsx']).map((filePath) => ({
    path: filePath.slice('src/'.length),
    source: fs.readFileSync(filePath, 'utf8'),
  }));

  sourceFiles = filesWithExtensions('src', ['.ts', '.tsx', '.css']).map((filePath) => ({
    path: filePath.slice('src/'.length),
    source: fs.readFileSync(filePath, 'utf8'),
  }));

  const tokensJson = JSON.parse(
    fs.readFileSync(pathMod.resolve('..', '..', 'design', 'tokens.json'), 'utf8'),
  ) as DesignTokensFile;
  allowedTypeNames = new Set(Object.keys(tokensJson.type));
  allowedRemValues = new Set(
    Object.values(tokensJson.type).map((entry) => `${entry.size / 16}rem`),
  );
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

function findUiClassLiterals(source: string): string[] {
  const classes: string[] = [];
  for (const match of source.matchAll(/['"](ui-[a-z0-9-]+(?:\s+ui-[a-z0-9-]+)*)['"]/g)) {
    classes.push(...match[1].split(/\s+/));
  }
  return classes.filter(Boolean);
}

function findUnstyledClasses(classNames: readonly string[], stylesheet: string): string[] {
  return classNames.filter((name) => !new RegExp(`\\.${name}(?![\\w-])`).test(stylesheet));
}

function isGuardedFoundationPath(relativePath: string): boolean {
  return (
    relativePath.startsWith('components/ui/') ||
    relativePath.startsWith('features/team/') ||
    relativePath === 'features/settings/RemoteAccessSettingsPanel.tsx' ||
    relativePath === 'styles/ui-foundation.css' ||
    relativePath === 'styles/phones-settings.css'
  );
}

function findInlineStyleAttributes(source: string): string[] {
  return [...source.matchAll(/\bstyle\s*=/g)].map((match) => match[0]);
}

function findHexColors(source: string): string[] {
  return [...source.matchAll(/#[0-9a-fA-F]{3,8}\b/g)].map((match) => match[0]);
}

function findRawColorFunctions(source: string): string[] {
  return [...source.matchAll(/\b(?:rgba?|hsla?|hwb|lab|lch|oklab|oklch)\s*\(/gi)].map((match) => match[0]);
}

function isAllowedFontSizeToken(rawValue: string): boolean {
  const cleaned = rawValue.trim().replace(/^['"]|['"]$/g, '');
  const tokenMatch = /^var\(\s*--type-([a-z0-9-]+)-size\s*\)$/i.exec(cleaned);
  if (tokenMatch && allowedTypeNames.has(tokenMatch[1])) return true;
  return allowedRemValues.has(cleaned) || cleaned === 'inherit';
}

function findOffScaleFontSizes(source: string): string[] {
  const violations: string[] = [];

  for (const match of source.matchAll(/font-size\s*:\s*([^;}\n]+)/gi)) {
    const value = match[1].trim();
    if (!isAllowedFontSizeToken(value)) {
      violations.push(`font-size: ${value}`);
    }
  }

  for (const match of source.matchAll(/(?:^|[;{\s])font\s*:\s*([^;}\n]+)/gi)) {
    const declaration = match[1].trim();
    const sizeTokens = [
      ...declaration.matchAll(/(?:var\(\s*--[a-z0-9-]+\s*\)|\b\d+(?:\.\d+)?(?:px|rem|em|pt|%))\s*(?:\/[^\s,;]+)?/gi),
    ];
    for (const token of sizeTokens) {
      const sizePart = token[0].split('/')[0].trim();
      if (!isAllowedFontSizeToken(sizePart)) {
        violations.push(`font: ${declaration}`);
        break;
      }
    }
  }

  for (const match of source.matchAll(/\bfontSize\s*:\s*([^,}\n]+)/g)) {
    const value = match[1].trim();
    if (!isAllowedFontSizeToken(value)) {
      violations.push(`fontSize: ${value}`);
    }
  }

  for (const match of source.matchAll(/\bfontSize\s*=\s*(?:\{([^}]+)\}|["']([^"']+)["'])/g)) {
    const value = (match[1] ?? match[2] ?? '').trim();
    if (!isAllowedFontSizeToken(value)) {
      violations.push(`fontSize=${value}`);
    }
  }

  return violations;
}

describe('stylesheet contract', () => {
  it('styles every class name used by a component', () => {
    const unstyled = components.flatMap(({ path, source }) =>
      findUnstyledClasses(classNamesIn(source), css).map((name) => `${path}: ${name}`),
    );
    expect([...new Set(unstyled)]).toEqual([]);
  });

  it('styles every ui-* class literal across components/ui and features/team including lookup maps and helpers', () => {
    const guardedComponents = sourceFiles.filter(
      ({ path }) =>
        (path.startsWith('components/ui/') || path.startsWith('features/team/')) &&
        (path.endsWith('.ts') || path.endsWith('.tsx')),
    );
    const allUiClasses = guardedComponents.flatMap(({ source }) => findUiClassLiterals(source));
    expect(new Set(allUiClasses).size).toBeGreaterThanOrEqual(40);

    const unstyled = guardedComponents.flatMap(({ path, source }) =>
      findUnstyledClasses(findUiClassLiterals(source), css).map((name) => `${path}: ${name}`),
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

describe('design foundation style guards', () => {
  it('forbids inline style=, hex colours, raw colour functions, and off-scale font sizes under components/ui, features/team, and ui-foundation.css', () => {
    const guarded = sourceFiles.filter(({ path }) => isGuardedFoundationPath(path));
    expect(guarded.length).toBeGreaterThanOrEqual(7);

    const violations: string[] = [];
    for (const { path, source } of guarded) {
      for (const match of findInlineStyleAttributes(source)) {
        violations.push(`${path}: inline ${match}`);
      }
      for (const hex of findHexColors(source)) {
        violations.push(`${path}: hex ${hex}`);
      }
      for (const fn of findRawColorFunctions(source)) {
        violations.push(`${path}: colour function ${fn}`);
      }
      for (const badSize of findOffScaleFontSizes(source)) {
        violations.push(`${path}: ${badSize}`);
      }
    }

    expect(violations).toEqual([]);
  });

  it('defines every CSS variable referenced by styles/ui-foundation.css and styles/phones-settings.css in the token stylesheets', () => {
    const definedVars = new Set<string>();
    for (const match of combinedTokensCss.matchAll(/(--[a-z0-9-]+)\s*:/gi)) {
      definedVars.add(match[1]);
    }
    const undefinedRefs: string[] = [];
    for (const sheet of [uiFoundationCss, phonesSettingsCss]) {
      for (const match of sheet.matchAll(/var\(\s*(--[a-z0-9-]+)\s*\)/gi)) {
        if (!definedVars.has(match[1])) {
          undefinedRefs.push(match[1]);
        }
      }
    }
    expect([...new Set(undefinedRefs)]).toEqual([]);
  });

  it('keeps legacy inline style={{ count outside guarded folders at or below the recorded ceiling', () => {
    const legacyFiles = sourceFiles.filter(
      ({ path }) =>
        (path.endsWith('.ts') || path.endsWith('.tsx')) &&
        !isGuardedFoundationPath(path),
    );
    const totalInlineStyles = legacyFiles.reduce(
      (sum, { source }) => sum + [...source.matchAll(/\bstyle\s*=\s*\{\{/g)].length,
      0,
    );
    expect(totalInlineStyles).toBeLessThanOrEqual(LEGACY_INLINE_STYLE_CEILING);
  });

  it('detects synthetic unstyled dynamic ui-* classes, inline style=, colours, and off-scale font sizes', () => {
    const dynamicMap = `const MAP = { ok: 'ui-btn ui-phantom-missing' };`;
    expect(findUnstyledClasses(findUiClassLiterals(dynamicMap), css)).toEqual(['ui-phantom-missing']);

    expect(findInlineStyleAttributes('<div style={{ gap: 8 }} />')).toHaveLength(1);
    expect(findInlineStyleAttributes('<div style = {{ gap: 8 }} />')).toHaveLength(1);
    expect(findInlineStyleAttributes('<div style="color:red" />')).toHaveLength(1);
    expect([...'<div style = {{ gap: 8 }} />'.matchAll(/\bstyle\s*=\s*\{\{/g)]).toHaveLength(1);

    expect(findHexColors('color: #f5f5f7; border-color: #FFF;')).toEqual(['#f5f5f7', '#FFF']);
    expect(
      findRawColorFunctions('background: rgba(0, 0, 0, 0.5); color: rgb(255, 0, 0); border-color: hsl(10, 50%, 50%); fill: oklch(0.5 0.1 200);'),
    ).toEqual(['rgba(', 'rgb(', 'hsl(', 'oklch(']);

    expect(findOffScaleFontSizes('font-size: 11px; font-size: var(--type-body-size);')).toEqual(['font-size: 11px']);
    expect(findOffScaleFontSizes('font: 600 11px/16px sans-serif;')).toEqual(['font: 600 11px/16px sans-serif']);
    expect(findOffScaleFontSizes('fontSize: 13, fontSize: "0.875rem"')).toEqual(['fontSize: 13']);
    expect(findOffScaleFontSizes('<text fontSize={11} /><text fontSize="13px" />')).toEqual([
      'fontSize=11',
      'fontSize=13px',
    ]);
    expect(findOffScaleFontSizes('font-size: var(--type-control-size); font-size: 1rem;')).toEqual([]);
  });
});
