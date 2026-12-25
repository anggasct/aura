import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { beforeEach, describe, expect, it } from 'vitest';
import { App } from '../App';
import { AuraWorkspaceClient } from '../api/client';
import { MockRuntimeBridge } from './mockBridge';

interface RGBA {
  r: number;
  g: number;
  b: number;
  a: number;
}

interface RGBA8 {
  r: number;
  g: number;
  b: number;
  a: number;
}

function parseColor8(raw: string): RGBA8 {
  const s = raw.trim();
  const hex6 = /^#([0-9a-f]{6})$/i.exec(s);
  if (hex6) {
    const n = Number.parseInt(hex6[1], 16);
    return { r: (n >> 16) & 255, g: (n >> 8) & 255, b: n & 255, a: 255 };
  }
  const hex8 = /^#([0-9a-f]{8})$/i.exec(s);
  if (hex8) {
    const n = Number.parseInt(hex8[1], 16);
    return { r: (n >>> 24) & 255, g: (n >>> 16) & 255, b: (n >>> 8) & 255, a: n & 255 };
  }
  const rgbaMatch = /^rgba?\(\s*(\d+)\s*,\s*(\d+)\s*,\s*(\d+)\s*(?:,\s*([0-9.]+)\s*)?\)$/i.exec(s);
  if (rgbaMatch) {
    const alpha = rgbaMatch[4] === undefined ? 1 : Number(rgbaMatch[4]);
    return {
      r: Number(rgbaMatch[1]),
      g: Number(rgbaMatch[2]),
      b: Number(rgbaMatch[3]),
      a: Math.round(alpha * 255),
    };
  }
  throw new Error(`Unsupported color token format: ${raw}`);
}

function parseColor(raw: string): RGBA {
  const c = parseColor8(raw);
  return { r: c.r, g: c.g, b: c.b, a: c.a / 255 };
}

function compositeOver(fg: RGBA, bg: RGBA): RGBA {
  const a = fg.a;
  return {
    r: fg.r * a + bg.r * (1 - a),
    g: fg.g * a + bg.g * (1 - a),
    b: fg.b * a + bg.b * (1 - a),
    a: 1,
  };
}

function relativeLuminance(c: RGBA): number {
  const channel = (v: number) => {
    const s = v / 255;
    return s <= 0.03928 ? s / 12.92 : Math.pow((s + 0.055) / 1.055, 2.4);
  };
  return 0.2126 * channel(c.r) + 0.7152 * channel(c.g) + 0.0722 * channel(c.b);
}

function contrastRatio(fgRaw: string, bgRaw: string, baseRaw?: string): number {
  const base = baseRaw ? parseColor(baseRaw) : { r: 255, g: 255, b: 255, a: 1 };
  const bg = compositeOver(parseColor(bgRaw), base);
  const fg = compositeOver(parseColor(fgRaw), bg);
  const l1 = relativeLuminance(fg);
  const l2 = relativeLuminance(bg);
  return (Math.max(l1, l2) + 0.05) / (Math.min(l1, l2) + 0.05);
}

function resolveTokensFor(css: string, theme: 'light' | 'dark', palette: 'graphite' | 'stone' | 'pine'): Record<string, string> {
  const blocks: Array<{ selector: string; specificity: number; order: number; vars: Record<string, string> }> = [];
  const blockRe = /([^{}]+)\{([^{}]+)\}/g;
  let match: RegExpExecArray | null;
  let order = 0;

  while ((match = blockRe.exec(css)) !== null) {
    const rawSelectors = match[1].replace(/\/\*[\s\S]*?\*\//g, '').trim();
    const body = match[2];
    const vars: Record<string, string> = {};
    const varRe = /(--[a-z0-9-]+)\s*:\s*([^;]+);/gi;
    let vm: RegExpExecArray | null;
    while ((vm = varRe.exec(body)) !== null) {
      vars[vm[1]] = vm[2].trim();
    }
    if (Object.keys(vars).length === 0) continue;

    for (const sel of rawSelectors.split(',').map((s) => s.trim())) {
      let matches = false;
      let specificity = 0;
      if (sel === ':root') {
        matches = true;
        specificity = 1;
      } else if (sel === `[data-palette='${palette}']`) {
        matches = true;
        specificity = 1;
      } else if (theme === 'dark' && sel === `[data-theme='dark']`) {
        matches = true;
        specificity = 1;
      } else if (theme === 'dark' && sel === `[data-theme='dark'][data-palette='${palette}']`) {
        matches = true;
        specificity = 2;
      }
      if (matches) {
        blocks.push({ selector: sel, specificity, order: order++, vars });
      }
    }
  }

  blocks.sort((a, b) => a.specificity - b.specificity || a.order - b.order);
  const resolved: Record<string, string> = {};
  for (const b of blocks) {
    Object.assign(resolved, b.vars);
  }
  return resolved;
}

async function loadCombinedTokensCss(): Promise<{
  generatedCss: string;
  combinedCss: string;
  tokensJson: { palettes: Record<string, Record<string, Record<string, string>>> };
}> {
  const fsSpec = 'node:' + 'fs';
  const pathSpec = 'node:' + 'path';
  const fsMod = (await import(/* @vite-ignore */ fsSpec)) as {
    readFileSync: (filePath: string, encoding: 'utf8') => string;
  };
  const pathMod = (await import(/* @vite-ignore */ pathSpec)) as {
    resolve: (...segments: string[]) => string;
    dirname: (p: string) => string;
  };
  const tokensCssPath = pathMod.resolve('src/styles/tokens.css');
  const rawTokensCss = fsMod.readFileSync(tokensCssPath, 'utf8');
  const importPattern = /@import\s+['"]\.\/tokens\.generated\.css['"]\s*;/;
  expect(rawTokensCss).toMatch(importPattern);
  const generatedPath = pathMod.resolve(pathMod.dirname(tokensCssPath), 'tokens.generated.css');
  const generatedCss = fsMod.readFileSync(generatedPath, 'utf8');
  const combinedCss = rawTokensCss.replace(importPattern, generatedCss);
  const tokensJsonRaw = fsMod.readFileSync(pathMod.resolve('..', '..', 'design', 'tokens.json'), 'utf8');
  const tokensJson = JSON.parse(tokensJsonRaw) as {
    palettes: Record<string, Record<string, Record<string, string>>>;
  };
  return { generatedCss, combinedCss, tokensJson };
}

function createAuthenticatedBridge(): MockRuntimeBridge {
  return new MockRuntimeBridge((pathName) => {
    if (pathName === '/v1/app/web/me') {
      return {
        device_id: 'dev_web_craft',
        owner_id: 'owner_1',
        device_name: 'Workstation Browser',
        platform: 'web',
        profile: 'native-linux',
        safe_mode: false,
        passkey_enrolled: true,
        capabilities: ['chat', 'approvals', 'canvas', 'voice', 'config_admin'],
        csrf_token: 'csrf_tok',
        mesh_status: { enabled: false, role: 'primary', node_name: 'station' },
      };
    }
    if (pathName === '/v1/app/personas') {
      return {
        default_agent_id: 'main',
        personas: [{ id: 'main', name: 'Aura', is_default: true }],
      };
    }
    if (pathName === '/v1/app/projects') return { projects: [] };
    if (pathName === '/v1/app/nodes') return { targets: [] };
    if (pathName.startsWith('/v1/app/sessions')) return { sessions: [] };
    if (pathName === '/v1/app/commands/catalog') return { commands: [], groups: [] };
    if (pathName === '/v1/app/approvals') return { items: [] };
    if (pathName === '/v1/app/clarifications') return { items: [] };
    if (pathName === '/v1/app/canvas/panels') return { panels: [] };
    if (pathName === '/v1/app/config') {
      return {
        active_revision: 6,
        global_revision: 6,
        node_local_revision: 0,
        config_mode: 'sqlite',
        safe_mode: true,
        pending_restart: false,
        pending_restart_fields: [],
        config: { models: { providers: {}, definitions: {}, routing: {} }, model_routes: {} },
      };
    }
    if (pathName === '/v1/app/config/schema') return { properties: {} };
    if (pathName === '/v1/app/secrets') return { items: [] };
    if (pathName === '/v1/app/secrets/legacy') return { count: 0, items: [] };
    if (pathName.startsWith('/v1/app/config/revisions')) return { items: [] };
    if (pathName === '/v1/app/auth/webauthn/credentials') return { credentials: [] };
    if (pathName === '/v1/app/avatars/profiles') return { profiles: [] };
    return {};
  }, { mode: 'web' });
}

describe('Aura v2 Craft Web Workspace design system', () => {
  beforeEach(() => {
    window.localStorage.clear();
    document.documentElement.removeAttribute('data-theme');
    document.documentElement.removeAttribute('data-palette');
    window.history.replaceState({}, '', '/chat');
  });

  it('switches and persists Aura v2 palettes (Monochrome, Stone, Pine) and dark/light theme only on explicit user action', async () => {
    const client = new AuraWorkspaceClient(createAuthenticatedBridge());
    render(<App initialClient={client} />);

    await waitFor(() => expect(screen.getByTestId('chat-workspace')).toBeInTheDocument());
    expect(document.documentElement.getAttribute('data-palette')).toBe('graphite');
    expect(document.documentElement.getAttribute('data-theme')).toBe('light');
    expect(window.localStorage.getItem('aura_ui_theme')).toBeNull();
    expect(window.localStorage.getItem('aura_ui_palette')).toBeNull();

    fireEvent.click(screen.getByTestId('palette-btn-stone'));
    expect(document.documentElement.getAttribute('data-palette')).toBe('stone');
    expect(window.localStorage.getItem('aura_ui_palette')).toBe('stone');

    fireEvent.click(screen.getByTestId('palette-btn-pine'));
    expect(document.documentElement.getAttribute('data-palette')).toBe('pine');
    expect(window.localStorage.getItem('aura_ui_palette')).toBe('pine');

    fireEvent.click(screen.getByRole('button', { name: 'Switch to dark theme' }));
    expect(document.documentElement.getAttribute('data-theme')).toBe('dark');
    expect(window.localStorage.getItem('aura_ui_theme')).toBe('dark');
  });

  it('renders Settings Hub with grouped 2-column sidebar, always-visible SAFE MODE header badge, and quiet revision metadata', async () => {
    window.history.replaceState({}, '', '/settings/models');
    const client = new AuraWorkspaceClient(createAuthenticatedBridge());
    render(<App initialClient={client} />);

    await waitFor(() => expect(screen.getByTestId('settings-hub')).toBeInTheDocument());
    const nav = screen.getByRole('navigation', { name: 'Control Plane sections' });
    expect(nav).toHaveTextContent('This Device');
    expect(nav).toHaveTextContent('Workspace');
    expect(nav).toHaveTextContent('Connectivity');
    expect(nav).toHaveTextContent('Governance & Safety');
    expect(nav).toHaveTextContent('Fleet & Devices');
    expect(nav).toHaveTextContent('System');

    await waitFor(() => expect(screen.getByTestId('settings-safe-mode-badge')).toBeInTheDocument());
    expect(screen.getByTestId('settings-safe-mode-badge')).toHaveTextContent('SAFE MODE');
    expect(screen.getByTestId('settings-revision-meta')).toHaveTextContent('Rev #6');
  });

  it('enforces WCAG AA (>= 4.5:1) contrast and dark-mode cascade integrity across all 6 palette x mode combinations', async () => {
    const { combinedCss: css } = await loadCombinedTokensCss();
    expect(css.length).toBeGreaterThan(1000);
    const modes: Array<'light' | 'dark'> = ['light', 'dark'];
    const palettes: Array<'graphite' | 'stone' | 'pine'> = ['graphite', 'stone', 'pine'];

    for (const theme of modes) {
      for (const palette of palettes) {
        const t = resolveTokensFor(css, theme, palette);
        const label = `${palette}/${theme}`;

        // Primary, secondary, muted, and semantic inks across primary and attention surfaces
        for (const bgKey of ['--bg-canvas', '--bg-rail', '--bg-surface', '--bg-subtle', '--bg-bubble-user', '--bg-attention']) {
          expect(contrastRatio(t['--ink-primary'], t[bgKey]), `${label} ink-primary on ${bgKey}`).toBeGreaterThanOrEqual(4.5);
          expect(contrastRatio(t['--ink-secondary'], t[bgKey]), `${label} ink-secondary on ${bgKey}`).toBeGreaterThanOrEqual(4.5);
          expect(contrastRatio(t['--ink-muted'], t[bgKey]), `${label} ink-muted on ${bgKey}`).toBeGreaterThanOrEqual(4.5);
        }
        for (const bgKey of ['--bg-canvas', '--bg-rail', '--bg-surface', '--bg-subtle', '--bg-attention']) {
          expect(contrastRatio(t['--success-ink'], t[bgKey]), `${label} success-ink on ${bgKey}`).toBeGreaterThanOrEqual(4.5);
          expect(contrastRatio(t['--warn-ink'], t[bgKey]), `${label} warn-ink on ${bgKey}`).toBeGreaterThanOrEqual(4.5);
          expect(contrastRatio(t['--danger-ink'], t[bgKey]), `${label} danger-ink on ${bgKey}`).toBeGreaterThanOrEqual(4.5);
        }

        // Secondary ink on active/hovered rail surfaces
        expect(
          contrastRatio(t['--ink-secondary'], t['--accent-soft'], t['--bg-rail']),
          `${label} active row meta`,
        ).toBeGreaterThanOrEqual(4.5);

        // Primary & danger CTAs
        expect(contrastRatio(t['--accent-ink'], t['--accent-bg']), `${label} primary CTA`).toBeGreaterThanOrEqual(4.5);
        expect(contrastRatio(t['--accent-ink'], t['--accent-bg-hover']), `${label} primary CTA hover`).toBeGreaterThanOrEqual(4.5);
        expect(contrastRatio('#ffffff', t['--danger-solid']), `${label} danger CTA`).toBeGreaterThanOrEqual(4.5);
        expect(contrastRatio('#ffffff', t['--danger-solid-hover']), `${label} danger CTA hover`).toBeGreaterThanOrEqual(4.5);

        // Semantic tones over canvas & surface (catches light-palette cascade leaks into dark mode!)
        for (const [fgKey, bgKey] of [
          ['--success-ink', '--success-bg'],
          ['--warn-ink', '--warn-bg'],
          ['--danger-ink', '--danger-bg'],
        ]) {
          expect(
            contrastRatio(t[fgKey], t[bgKey], t['--bg-surface']),
            `${label} ${fgKey} on ${bgKey} over surface`,
          ).toBeGreaterThanOrEqual(4.5);
        }
      }
    }
  });

  it('resolves identical 8-bit RGBA channels between design/tokens.json and tokens.generated.css in all 6 combinations', async () => {
    const { generatedCss, combinedCss, tokensJson } = await loadCombinedTokensCss();
    const modes: Array<'light' | 'dark'> = ['light', 'dark'];
    const palettes: Array<'graphite' | 'stone' | 'pine'> = ['graphite', 'stone', 'pine'];

    for (const palette of palettes) {
      for (const mode of modes) {
        const expectedColors = tokensJson.palettes[palette][mode];
        const fromGenerated = resolveTokensFor(generatedCss, mode, palette);
        const fromCombined = resolveTokensFor(combinedCss, mode, palette);
        const label = `${palette}/${mode}`;

        for (const [tokenName, canonicalHex] of Object.entries(expectedColors)) {
          const cssVar = `--${tokenName}`;
          expect(fromGenerated[cssVar], `${label} ${cssVar} present in tokens.generated.css`).toBeDefined();
          expect(fromCombined[cssVar], `${label} ${cssVar} present in combined tokens.css`).toBeDefined();
          expect(parseColor8(fromGenerated[cssVar]), `${label} ${cssVar} generated RGBA8`).toEqual(parseColor8(canonicalHex));
          expect(parseColor8(fromCombined[cssVar]), `${label} ${cssVar} combined RGBA8`).toEqual(parseColor8(canonicalHex));
        }
      }
    }
  });
});
