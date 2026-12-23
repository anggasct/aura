import { Fragment, type ReactNode } from 'react';
import { createLowlight } from 'lowlight';
import bash from 'highlight.js/lib/languages/bash';
import c from 'highlight.js/lib/languages/c';
import cpp from 'highlight.js/lib/languages/cpp';
import csharp from 'highlight.js/lib/languages/csharp';
import css from 'highlight.js/lib/languages/css';
import diff from 'highlight.js/lib/languages/diff';
import dockerfile from 'highlight.js/lib/languages/dockerfile';
import go from 'highlight.js/lib/languages/go';
import graphql from 'highlight.js/lib/languages/graphql';
import ini from 'highlight.js/lib/languages/ini';
import java from 'highlight.js/lib/languages/java';
import javascript from 'highlight.js/lib/languages/javascript';
import json from 'highlight.js/lib/languages/json';
import kotlin from 'highlight.js/lib/languages/kotlin';
import lua from 'highlight.js/lib/languages/lua';
import makefile from 'highlight.js/lib/languages/makefile';
import markdown from 'highlight.js/lib/languages/markdown';
import php from 'highlight.js/lib/languages/php';
import plaintext from 'highlight.js/lib/languages/plaintext';
import python from 'highlight.js/lib/languages/python';
import ruby from 'highlight.js/lib/languages/ruby';
import rust from 'highlight.js/lib/languages/rust';
import scss from 'highlight.js/lib/languages/scss';
import shell from 'highlight.js/lib/languages/shell';
import sql from 'highlight.js/lib/languages/sql';
import swift from 'highlight.js/lib/languages/swift';
import typescript from 'highlight.js/lib/languages/typescript';
import xml from 'highlight.js/lib/languages/xml';
import yaml from 'highlight.js/lib/languages/yaml';

const lowlight = createLowlight({
  bash,
  c,
  cpp,
  csharp,
  css,
  diff,
  dockerfile,
  go,
  graphql,
  ini,
  java,
  javascript,
  json,
  kotlin,
  lua,
  makefile,
  markdown,
  php,
  plaintext,
  python,
  ruby,
  rust,
  scss,
  shell,
  sql,
  swift,
  typescript,
  xml,
  yaml,
});

const LANG_ALIASES: Record<string, string> = {
  sh: 'bash',
  zsh: 'bash',
  fish: 'bash',
  console: 'shell',
  golang: 'go',
  py: 'python',
  py3: 'python',
  python3: 'python',
  js: 'javascript',
  jsx: 'javascript',
  mjs: 'javascript',
  cjs: 'javascript',
  ts: 'typescript',
  tsx: 'typescript',
  mts: 'typescript',
  cts: 'typescript',
  kt: 'kotlin',
  kts: 'kotlin',
  rs: 'rust',
  rb: 'ruby',
  cs: 'csharp',
  'c#': 'csharp',
  'c++': 'cpp',
  cc: 'cpp',
  cxx: 'cpp',
  hpp: 'cpp',
  h: 'c',
  yml: 'yaml',
  toml: 'ini',
  env: 'ini',
  dotenv: 'ini',
  html: 'xml',
  htm: 'xml',
  svg: 'xml',
  xhtml: 'xml',
  md: 'markdown',
  jsonc: 'json',
  json5: 'json',
  docker: 'dockerfile',
  make: 'makefile',
  mk: 'makefile',
  gql: 'graphql',
  hcl: 'ini',
  tf: 'ini',
  terraform: 'ini',
  txt: 'plaintext',
  text: 'plaintext',
};

export function normalizeHighlightLanguage(raw?: string): string {
  const clean = (raw || '').trim().toLowerCase().split(/\s+/)[0] || '';
  if (!clean) return 'plaintext';
  const mapped = LANG_ALIASES[clean] || clean;
  return lowlight.registered(mapped) ? mapped : 'plaintext';
}

interface HastNodeLike {
  type: string;
  value?: string;
  tagName?: string;
  properties?: { className?: string[] | string };
  children?: HastNodeLike[];
}

function renderHastNodes(nodes: HastNodeLike[], prefix: string): ReactNode[] {
  return nodes.map((node, index) => {
    const key = `${prefix}-${index}`;
    if (node.type === 'text') {
      return <Fragment key={key}>{node.value || ''}</Fragment>;
    }
    if (node.type === 'element') {
      const rawClasses = node.properties?.className;
      const className = Array.isArray(rawClasses)
        ? rawClasses.filter((c) => /^hljs-[a-z0-9_-]+$/i.test(c)).join(' ')
        : typeof rawClasses === 'string' && /^hljs-[a-z0-9_-]+$/i.test(rawClasses)
          ? rawClasses
          : undefined;
      const children = node.children ? renderHastNodes(node.children, key) : null;
      return (
        <span key={key} className={className}>
          {children}
        </span>
      );
    }
    return null;
  });
}

const MAX_HIGHLIGHT_CHARS = 64_000;

export function highlightCodeToReact(code: string, rawLang?: string): ReactNode {
  if (!code) return null;
  if (code.length > MAX_HIGHLIGHT_CHARS) return code;
  const lang = normalizeHighlightLanguage(rawLang);
  if (lang === 'plaintext') return code;
  try {
    const tree = lowlight.highlight(lang, code) as unknown as { children?: HastNodeLike[] };
    if (!tree.children || tree.children.length === 0) return code;
    return renderHastNodes(tree.children, 'hl');
  } catch {
    return code;
  }
}
