import { createElement } from 'react';
import { render } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import type { JsonSchemaNode, SecretMeta } from '../api/types';
import { SchemaFormRenderer, buildMinimalMergePatch } from '../components/SchemaFormRenderer';
import {
  CONFIG_SECTION_TO_DOMAIN,
  SETTINGS_DOMAINS,
  TIER3_BOOTSTRAP_SECTIONS,
  isTier3BootstrapSection,
} from '../features/settings/configDomains';

interface NodeFsMinimal {
  existsSync(filePath: string): boolean;
  readFileSync(filePath: string, encoding: 'utf8'): string;
}

interface NodePathMinimal {
  resolve(...segments: string[]): string;
}

interface NodeProcessMinimal {
  cwd(): string;
}

async function loadGoldenConfigSchema(): Promise<JsonSchemaNode> {
  const fsModName = 'node:fs';
  const pathModName = 'node:path';
  const fs = (await import(fsModName)) as NodeFsMinimal;
  const pathMod = (await import(pathModName)) as NodePathMinimal;
  const proc = (globalThis as unknown as { process?: NodeProcessMinimal }).process;
  const cwd = proc ? proc.cwd() : '.';
  const schemaPath = pathMod.resolve(cwd, '../../testdata/golden/config.schema.json');
  if (fs.existsSync(schemaPath)) {
    return JSON.parse(fs.readFileSync(schemaPath, 'utf8')) as JsonSchemaNode;
  }
  throw new Error(`Golden config.schema.json not found at ${schemaPath}`);
}

const SAMPLE_SECRETS: SecretMeta[] = [
  {
    name: 'anthropic_api_key',
    configured: true,
    fingerprint: 'sha256:aaaa1111',
    key_version: 1,
    mesh_scope: 'global',
    updated_at: '2026-12-20T00:00:00Z',
    updated_by: 'owner',
  },
];

const schema = await loadGoldenConfigSchema();

describe('Zero-YAML Full Config Parity Gate (All Mutable + 4 Tier-3 Bootstrap Sections)', () => {
  const topProps = schema.properties || {};
  const allSectionNames = Object.keys(topProps).sort();
  const tier3Sections = allSectionNames.filter((name) => topProps[name]?.['x-aura-tier'] === 3);
  const mutableSections = allSectionNames.filter((name) => topProps[name]?.['x-aura-tier'] !== 3);

  it('reaches 100% of all mutable sections across SettingsHub domains and separates all 4 Tier-3 bootstrap sections', () => {
    expect(allSectionNames.length).toBe(71);
    expect(tier3Sections.sort()).toEqual([...TIER3_BOOTSTRAP_SECTIONS].sort());
    expect(mutableSections.length).toBe(67);
    expect(mutableSections).toContain('diagnostics');

    const validDomainIds = new Set(SETTINGS_DOMAINS.map((d) => d.id));
    const unmapped: string[] = [];
    for (const sec of mutableSections) {
      const domainId = CONFIG_SECTION_TO_DOMAIN[sec];
      if (!domainId || !validDomainIds.has(domainId)) {
        unmapped.push(sec);
      }
    }
    expect(unmapped).toEqual([]);

    for (const t3 of tier3Sections) {
      expect(isTier3BootstrapSection(t3)).toBe(true);
      expect(CONFIG_SECTION_TO_DOMAIN[t3]).toBeUndefined();
    }
  });

  it('renders native typed controls (never raw JSON textareas) for every one of the 66 mutable sections', () => {
    for (const sec of mutableSections) {
      const node = topProps[sec];
      const { container, unmount } = render(
        createElement(SchemaFormRenderer, {
          schema: node,
          value: {},
          pointerPrefix: `/${sec}`,
          secrets: SAMPLE_SECRETS,
          modelRoutes: ['default', 'auxiliary'],
          broadcastAliases: ['primary_chat'],
          onChange: vi.fn(),
        }),
      );
      expect(container.querySelectorAll('textarea').length).toBe(0);
      const interactiveCount = container.querySelectorAll('input, select, button').length;
      expect(interactiveCount, `section /${sec} must render native interactive controls`).toBeGreaterThan(0);
      unmount();
    }
  });

  it('enforces strictly read-only disabled controls with Tier 3 Bootstrap badges for all 4 bootstrap sections', () => {
    for (const sec of tier3Sections) {
      const node = topProps[sec];
      const { container, unmount } = render(
        createElement(SchemaFormRenderer, {
          schema: node,
          value: 'bootstrap-val',
          pointerPrefix: `/${sec}`,
          secrets: SAMPLE_SECRETS,
          onChange: vi.fn(),
        }),
      );
      const inputs = Array.from(container.querySelectorAll('input, select, button'));
      expect(inputs.length).toBeGreaterThan(0);
      for (const el of inputs) {
        expect(el).toBeDisabled();
      }
      expect(container.textContent).toContain('Tier 3 Bootstrap');
      unmount();
    }
  });

  it('renders deep nested depth-3+ sections (self_improvement.zones, channels.email.accounts, knowledge.embedding) and builds minimal RFC 7396 patches without clobbering siblings', () => {
    const siNode = topProps.self_improvement;
    const { container: siContainer, unmount: unmountSI } = render(
      createElement(SchemaFormRenderer, {
        schema: siNode,
        value: {
          enabled: false,
          zones: {
            skills: 'propose_only',
            configuration: 'off',
          },
        },
        pointerPrefix: '/self_improvement',
        secrets: SAMPLE_SECRETS,
        modelRoutes: ['default'],
        broadcastAliases: ['ops'],
        onChange: vi.fn(),
      }),
    );
    expect(siContainer.querySelector('[data-testid="schema-field-/self_improvement/zones/skills"]')).toBeTruthy();
    expect(siContainer.querySelector('[data-testid="schema-field-/self_improvement/zones/configuration"]')).toBeTruthy();
    unmountSI();

    const knowledgeNode = topProps.knowledge;
    const { container: kContainer, unmount: unmountK } = render(
      createElement(SchemaFormRenderer, {
        schema: knowledgeNode,
        value: {
          embedding: {
            provider: 'openai',
            model: 'text-embedding-3-small',
            credential_ref: 'file:///etc/aura/legacy.key',
          },
        },
        pointerPrefix: '/knowledge',
        secrets: SAMPLE_SECRETS,
        onChange: vi.fn(),
      }),
    );
    expect(kContainer.querySelector('[data-testid="schema-field-/knowledge/embedding/model"]')).toBeTruthy();
    unmountK();

    const before = {
      self_improvement: {
        enabled: false,
        cycle_interval: '24h',
        zones: {
          skills: 'propose_only',
          routines: 'propose_only',
          configuration: 'off',
        },
      },
      knowledge: {
        embedding: {
          provider: 'openai',
          model: 'text-embedding-3-small',
        },
        rerank: {
          enabled: true,
        },
      },
    };
    const after = {
      ...before,
      self_improvement: {
        ...before.self_improvement,
        zones: {
          ...before.self_improvement.zones,
          skills: 'auto_if_proven',
        },
      },
      knowledge: {
        ...before.knowledge,
        embedding: {
          ...before.knowledge.embedding,
          model: 'text-embedding-3-large',
        },
      },
    };

    const minimalPatch = buildMinimalMergePatch(before, after);
    expect(minimalPatch).toEqual({
      self_improvement: {
        zones: {
          skills: 'auto_if_proven',
        },
      },
      knowledge: {
        embedding: {
          model: 'text-embedding-3-large',
        },
      },
    });
  });

  it('enforces vault://-only secret pickers and flags legacy file:// references with a Migrate action', () => {
    const onMigrate = vi.fn();
    const secretNode: JsonSchemaNode = {
      type: 'string',
      'x-aura-secret-ref': true,
      'x-aura-widget': 'secret_ref',
      'x-aura-label': 'API Key Ref',
    };
    const { container } = render(
      createElement(SchemaFormRenderer, {
        schema: secretNode,
        value: 'file:///home/operator/secret.key',
        pointerPrefix: '/models/providers/router9/api_key_ref',
        secrets: SAMPLE_SECRETS,
        onChange: vi.fn(),
        onOpenSecretMigration: onMigrate,
      }),
    );
    const options = Array.from(container.querySelectorAll('option')).map((o) => o.value);
    expect(options.some((v) => v.startsWith('file://'))).toBe(false);
    expect(options).toContain('vault://anthropic_api_key');
    expect(container.textContent).toContain('Legacy file://');
  });
});
