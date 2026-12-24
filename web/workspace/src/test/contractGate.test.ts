/// <reference types="vite/client" />
import { describe, expect, it } from 'vitest';
import manifestRaw from '../../../../testdata/golden/app-contracts.json?raw';

type ParamContract = {
  name: string;
  kind: string;
  required: boolean;
  surfaces?: string[];
  enum?: string[];
};

type OperationContract = {
  id: string;
  group: string;
  exposure: string;
  risk: string;
  preview: boolean;
  confirmation: string;
  fresh_approval: boolean;
  surfaces: string[];
  params: ParamContract[];
  output: {
    kind: string;
    fields?: string[];
    header?: string[];
  };
};

type RestEndpointContract = {
  method: string;
  path: string;
  auth: string;
  request_fields?: string[];
  response_fields?: string[];
};

type ContractManifest = {
  schema_version: number;
  operations: OperationContract[];
  rest_endpoints: RestEndpointContract[];
  ws_frames: {
    streams: string[];
    server_types: string[];
    client_types: string[];
  };
  approval_resolve_actions: string[];
  error_codes: string[];
};

const SOURCE_MODULES = import.meta.glob<string>(
  ['../**/*.ts', '../**/*.tsx', '!../test/**'],
  { query: '?raw', import: 'default', eager: true },
);

function loadManifest(): ContractManifest {
  return JSON.parse(manifestRaw) as ContractManifest;
}

function extractBalanced(src: string, openIdx: number, openChar: string, closeChar: string): string | null {
  let depth = 0;
  let quote: string | null = null;
  for (let i = openIdx; i < src.length; i++) {
    const ch = src[i];
    if (quote) {
      if (ch === '\\') {
        i++;
        continue;
      }
      if (ch === quote) {
        quote = null;
      }
      continue;
    }
    if (ch === '\'' || ch === '"' || ch === '`') {
      quote = ch;
      continue;
    }
    if (ch === openChar) {
      depth++;
    } else if (ch === closeChar) {
      depth--;
      if (depth === 0) {
        return src.slice(openIdx + 1, i);
      }
    }
  }
  return null;
}

function extractTopLevelObjectEntries(objBody: string): Array<{ key: string; literalValue: string | null }> {
  const entries: Array<{ key: string; literalValue: string | null }> = [];
  let depth = 0;
  let quote: string | null = null;
  let start = 0;

  const pushPart = (rawPart: string) => {
    const part = rawPart.trim();
    if (!part || part.startsWith('...')) {
      return;
    }
    const colon = part.indexOf(':');
    if (colon === -1) {
      if (/^[A-Za-z_$][A-Za-z0-9_$]*$/.test(part)) {
        entries.push({ key: part, literalValue: null });
      }
      return;
    }
    const key = part.slice(0, colon).trim().replace(/^['"]|['"]$/g, '');
    const valRaw = part.slice(colon + 1).trim();
    const strMatch = /^['"]([^'"]*)['"]$/.exec(valRaw);
    entries.push({ key, literalValue: strMatch ? strMatch[1] : null });
  };

  for (let i = 0; i < objBody.length; i++) {
    const ch = objBody[i];
    if (quote) {
      if (ch === '\\') {
        i++;
        continue;
      }
      if (ch === quote) {
        quote = null;
      }
      continue;
    }
    if (ch === '\'' || ch === '"' || ch === '`') {
      quote = ch;
      continue;
    }
    if (ch === '{' || ch === '[' || ch === '(') {
      depth++;
    } else if (ch === '}' || ch === ']' || ch === ')') {
      depth--;
    } else if (ch === ',' && depth === 0) {
      pushPart(objBody.slice(start, i));
      start = i + 1;
    }
  }
  pushPart(objBody.slice(start));
  return entries;
}

function extractTemplateLiteral(src: string, startQuoteIdx: number): string | null {
  const quote = src[startQuoteIdx];
  if (quote === '\'' || quote === '"') {
    for (let i = startQuoteIdx + 1; i < src.length; i++) {
      if (src[i] === '\\') {
        i++;
        continue;
      }
      if (src[i] === quote) {
        return src.slice(startQuoteIdx + 1, i);
      }
    }
    return null;
  }
  if (quote === '`') {
    let i = startQuoteIdx + 1;
    let out = '';
    while (i < src.length) {
      if (src[i] === '\\') {
        out += src.slice(i, i + 2);
        i += 2;
        continue;
      }
      if (src[i] === '$' && src[i + 1] === '{') {
        const expr = extractBalanced(src, i + 1, '{', '}');
        if (expr === null) {
          return null;
        }
        out += '${' + expr + '}';
        i = i + 2 + expr.length + 1;
        continue;
      }
      if (src[i] === '`') {
        return out;
      }
      out += src[i];
      i++;
    }
  }
  return null;
}

function normalizeClientPath(rawPath: string): string {
  const withoutTrailingQueryExpr = rawPath
    .replace(/\$\{\s*(?:q|qs|query)\s*(?:\?[^}]*)?\}\s*$/g, '')
    .replace(/\$\{[^}]*\?\s*`\?[^`]*`[^}]*\}\s*$/g, '');
  const withoutQuery = withoutTrailingQueryExpr.split('?')[0] ?? withoutTrailingQueryExpr;
  const replaced = withoutQuery.replace(/\$\{[^}]+\}/g, ':param');
  return replaced.replace(/\/+$/, '');
}

function endpointPatternMatches(contractPath: string, normalizedClientPath: string): boolean {
  const contractSegs = contractPath.split('/').filter(Boolean);
  const clientSegs = normalizedClientPath.split('/').filter(Boolean);
  if (contractSegs.length !== clientSegs.length) {
    return false;
  }
  for (let i = 0; i < contractSegs.length; i++) {
    if (contractSegs[i]?.startsWith(':') || clientSegs[i] === ':param') {
      continue;
    }
    if (contractSegs[i] !== clientSegs[i]) {
      return false;
    }
  }
  return true;
}

describe('Cross-surface contract gate (Web <-> Go app-contracts.json)', () => {
  const manifest = loadManifest();
  const operationsById = new Map<string, OperationContract>(manifest.operations.map((op) => [op.id, op]));

  it('loads a valid, non-empty canonical contract manifest', () => {
    expect(manifest.schema_version).toBe(1);
    expect(manifest.operations.length).toBeGreaterThan(50);
    expect(manifest.rest_endpoints.length).toBeGreaterThan(50);
    expect(manifest.ws_frames.streams.length).toBeGreaterThan(0);
    expect(manifest.approval_resolve_actions).toEqual(['allow_scoped', 'allow_standing', 'approve', 'reject']);
    expect(manifest.error_codes.length).toBeGreaterThan(10);
  });

  it('verifies every Web approval resolve action matches canonical Go approval_resolve_actions', () => {
    const allowed = new Set(manifest.approval_resolve_actions);
    const violations: string[] = [];
    let verifiedCalls = 0;

    for (const [modPath, content] of Object.entries(SOURCE_MODULES)) {
      const rel = `web/workspace/src/${modPath.replace(/^\.\.\//, '')}`;
      const callPattern = /\b(runApproval|onResolveApproval|handleResolveApproval)\s*\(\s*[^,]+,\s*['"]([a-z0-9_-]+)['"]/g;
      let m: RegExpExecArray | null;
      while ((m = callPattern.exec(content)) !== null) {
        verifiedCalls++;
        if (!allowed.has(m[2])) {
          violations.push(`${rel}: ${m[1]}() passes invalid approval action '${m[2]}' (allowed: ${manifest.approval_resolve_actions.join(', ')})`);
        }
      }

      const resolveObjPattern = /\bresolveApproval\s*\([^,]+,\s*\{/g;
      while ((m = resolveObjPattern.exec(content)) !== null) {
        const braceIdx = m.index + m[0].length - 1;
        const body = extractBalanced(content, braceIdx, '{', '}');
        if (!body) continue;
        const entries = extractTopLevelObjectEntries(body);
        const actionEntry = entries.find((e) => e.key === 'action');
        if (actionEntry?.literalValue) {
          verifiedCalls++;
          if (!allowed.has(actionEntry.literalValue)) {
            violations.push(`${rel}: resolveApproval() passes invalid action '${actionEntry.literalValue}' (allowed: ${manifest.approval_resolve_actions.join(', ')})`);
          }
        }
      }

      const typePattern = /\btype\s+ApprovalResolveAction\s*=\s*([^;]+);/g;
      while ((m = typePattern.exec(content)) !== null) {
        const litPattern = /['"]([a-z0-9_-]+)['"]/g;
        let lm: RegExpExecArray | null;
        while ((lm = litPattern.exec(m[1])) !== null) {
          verifiedCalls++;
          if (!allowed.has(lm[1])) {
            violations.push(`${rel}: ApprovalResolveAction includes invalid action '${lm[1]}' (allowed: ${manifest.approval_resolve_actions.join(', ')})`);
          }
        }
      }
    }

    expect(verifiedCalls).toBeGreaterThanOrEqual(4);
    expect(violations).toEqual([]);
  });

  it('verifies every Web operation call ID, exposure, input key, required param, and enum literal', () => {
    const callPattern = /\b(executeOperation|previewOperation|challengeOperation)\s*\(\s*['"]([a-z0-9._-]+)['"]/g;
    const violations: string[] = [];
    let verifiedCalls = 0;

    for (const [modPath, content] of Object.entries(SOURCE_MODULES)) {
      if (modPath === '../api/client.ts') {
        continue;
      }
      const rel = `web/workspace/src/${modPath.replace(/^\.\.\//, '')}`;
      let match: RegExpExecArray | null;
      while ((match = callPattern.exec(content)) !== null) {
        const fnName = match[1];
        const opId = match[2];
        verifiedCalls++;

        const spec = operationsById.get(opId);
        if (!spec) {
          violations.push(`${rel}: ${fnName}('${opId}') references unknown operation ID`);
          continue;
        }
        if (spec.exposure === 'host') {
          violations.push(`${rel}: ${fnName}('${opId}') invokes host-only operation from Web surface`);
          continue;
        }
        if (fnName === 'challengeOperation') {
          continue;
        }

        const openParen = content.indexOf('(', match.index);
        const argsBody = openParen >= 0 ? extractBalanced(content, openParen, '(', ')') : null;
        if (!argsBody) {
          continue;
        }

        let inputObjBody: string | null = null;
        if (fnName === 'previewOperation') {
          const commaIdx = argsBody.indexOf(',');
          if (commaIdx >= 0) {
            const afterComma = argsBody.slice(commaIdx + 1).trimStart();
            if (afterComma.startsWith('{')) {
              inputObjBody = extractBalanced(afterComma, 0, '{', '}');
            }
          }
        } else if (fnName === 'executeOperation') {
          const inputMatch = /\binput\s*:\s*\{/.exec(argsBody);
          if (inputMatch) {
            const braceIdx = inputMatch.index + inputMatch[0].length - 1;
            inputObjBody = extractBalanced(argsBody, braceIdx, '{', '}');
          }
        }

        if (inputObjBody !== null) {
          const paramsByName = new Map(spec.params.map((p) => [p.name, p]));
          const entries = extractTopLevelObjectEntries(inputObjBody);
          const providedKeys = new Set(entries.map((e) => e.key));

          for (const entry of entries) {
            const param = paramsByName.get(entry.key);
            if (!param) {
              violations.push(`${rel}: ${fnName}('${opId}') passes undeclared param '${entry.key}'`);
              continue;
            }
            if (param.enum && param.enum.length > 0 && entry.literalValue !== null) {
              if (!param.enum.includes(entry.literalValue)) {
                violations.push(
                  `${rel}: ${fnName}('${opId}') passes invalid enum literal '${entry.literalValue}' for '${entry.key}' (allowed: ${param.enum.join(', ')})`,
                );
              }
            }
          }

          for (const param of spec.params) {
            const appliesToChat = !param.surfaces || param.surfaces.length === 0 || param.surfaces.includes('chat');
            if (param.required && appliesToChat && !providedKeys.has(param.name)) {
              violations.push(`${rel}: ${fnName}('${opId}') omits required param '${param.name}'`);
            }
          }
        }
      }
    }

    expect(verifiedCalls).toBeGreaterThan(0);
    expect(violations).toEqual([]);
  });

  it('verifies every /v1/app/... REST route and HTTP method in api/client.ts matches app-contracts.json', () => {
    const content = SOURCE_MODULES['../api/client.ts'];
    expect(content).toBeDefined();
    if (!content) {
      return;
    }
    const callPattern = /this\.bridge\.(request|requestRaw)(?:<[^>]*>)?\s*\(\s*(['"`])(?=\/v1\/app\/)/g;
    const violations: string[] = [];
    let verifiedRoutes = 0;

    let match: RegExpExecArray | null;
    while ((match = callPattern.exec(content)) !== null) {
      const quoteIdx = match.index + match[0].length - 1;
      const rawPath = extractTemplateLiteral(content, quoteIdx);
      if (!rawPath) {
        continue;
      }
      const normalized = normalizeClientPath(rawPath);
      const openParen = content.indexOf('(', match.index);
      const argsBody = openParen >= 0 ? extractBalanced(content, openParen, '(', ')') : null;
      const methodMatch = argsBody ? /\bmethod\s*:\s*['"]([A-Z]+)['"]/.exec(argsBody) : null;
      const method = methodMatch ? methodMatch[1] : 'GET';
      verifiedRoutes++;

      const matched = manifest.rest_endpoints.some(
        (ep) => ep.method === method && endpointPatternMatches(ep.path, normalized),
      );
      if (!matched) {
        violations.push(`api/client.ts: ${method} ${normalized} (from ${rawPath}) not found in app-contracts.json`);
      }
    }

    expect(verifiedRoutes).toBeGreaterThan(20);
    expect(violations).toEqual([]);
  });
});
