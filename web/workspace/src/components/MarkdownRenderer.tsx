import { Fragment, useState, type ReactNode } from 'react';
import { CopyIcon } from './Icons';
import { DiffViewer } from './DiffViewer';

function isSafeHref(raw: string): boolean {
  const cleaned = raw.trim().toLowerCase();
  return cleaned.startsWith('https://') || cleaned.startsWith('http://') || cleaned.startsWith('mailto:');
}

function renderInline(text: string): ReactNode[] {
  const nodes: ReactNode[] = [];
  const tokenRe = /(`[^`]+`|\*\*[^*]+\*\*|\*[^*]+\*|\[([^\]]+)\]\(([^)]+)\))/g;
  let lastIndex = 0;
  let match: RegExpExecArray | null;
  let keyIdx = 0;

  while ((match = tokenRe.exec(text)) !== null) {
    if (match.index > lastIndex) {
      nodes.push(text.slice(lastIndex, match.index));
    }
    const token = match[0];
    if (token.startsWith('`')) {
      nodes.push(
        <code
          key={`c-${keyIdx++}`}
          className="mono"
          style={{
            background: 'var(--bg-subtle)',
            padding: '1px 5px',
            borderRadius: 4,
            fontSize: '0.9em',
          }}
        >
          {token.slice(1, -1)}
        </code>,
      );
    } else if (token.startsWith('**')) {
      nodes.push(<strong key={`b-${keyIdx++}`}>{token.slice(2, -2)}</strong>);
    } else if (token.startsWith('*')) {
      nodes.push(<em key={`i-${keyIdx++}`}>{token.slice(1, -1)}</em>);
    } else if (match[2] !== undefined && match[3] !== undefined) {
      const label = match[2];
      const href = match[3];
      if (isSafeHref(href)) {
        nodes.push(
          <a
            key={`a-${keyIdx++}`}
            href={href}
            target="_blank"
            rel="noopener noreferrer"
            style={{ color: 'var(--accent-soft-ink)', textDecoration: 'underline' }}
          >
            {label}
          </a>,
        );
      } else {
        nodes.push(<span key={`s-${keyIdx++}`}>{label}</span>);
      }
    }
    lastIndex = tokenRe.lastIndex;
  }

  if (lastIndex < text.length) {
    nodes.push(text.slice(lastIndex));
  }
  return nodes;
}

function CodeBlock({ lang, code }: { lang: string; code: string }) {
  const [copied, setCopied] = useState(false);

  if (lang.toLowerCase() === 'diff') {
    return <DiffViewer diff={code} />;
  }

  const handleCopy = () => {
    if (navigator.clipboard) {
      void navigator.clipboard.writeText(code).then(() => {
        setCopied(true);
        setTimeout(() => setCopied(false), 1500);
      });
    }
  };

  return (
    <div className="code-block">
      <div className="code-block-header">
        <span className="mono">{lang || 'text'}</span>
        <button type="button" className="btn btn-ghost btn-sm" onClick={handleCopy} style={{ minHeight: 24 }}>
          <CopyIcon size={13} />
          <span>{copied ? 'Copied' : 'Copy'}</span>
        </button>
      </div>
      <pre>
        <code>{code}</code>
      </pre>
    </div>
  );
}

interface Block {
  kind: 'code' | 'heading' | 'list' | 'blockquote' | 'paragraph';
  lang?: string;
  level?: number;
  lines: string[];
}

function parseBlocks(markdown: string): Block[] {
  const rawLines = markdown.replace(/\r\n/g, '\n').split('\n');
  const blocks: Block[] = [];
  let i = 0;

  while (i < rawLines.length) {
    const line = rawLines[i];
    if (line.trim() === '') {
      i += 1;
      continue;
    }
    if (line.startsWith('```')) {
      const lang = line.slice(3).trim();
      const codeLines: string[] = [];
      i += 1;
      while (i < rawLines.length && !rawLines[i].startsWith('```')) {
        codeLines.push(rawLines[i]);
        i += 1;
      }
      i += 1;
      blocks.push({ kind: 'code', lang, lines: codeLines });
      continue;
    }
    const headingMatch = /^(#{1,4})\s+(.*)$/.exec(line);
    if (headingMatch) {
      blocks.push({ kind: 'heading', level: headingMatch[1].length, lines: [headingMatch[2]] });
      i += 1;
      continue;
    }
    if (/^\s*[-*]\s+/.test(line)) {
      const items: string[] = [];
      while (i < rawLines.length && /^\s*[-*]\s+/.test(rawLines[i])) {
        items.push(rawLines[i].replace(/^\s*[-*]\s+/, ''));
        i += 1;
      }
      blocks.push({ kind: 'list', lines: items });
      continue;
    }
    if (line.startsWith('> ')) {
      const qLines: string[] = [];
      while (i < rawLines.length && rawLines[i].startsWith('> ')) {
        qLines.push(rawLines[i].slice(2));
        i += 1;
      }
      blocks.push({ kind: 'blockquote', lines: qLines });
      continue;
    }
    const paraLines: string[] = [];
    while (
      i < rawLines.length &&
      rawLines[i].trim() !== '' &&
      !rawLines[i].startsWith('```') &&
      !/^#{1,4}\s+/.test(rawLines[i]) &&
      !/^\s*[-*]\s+/.test(rawLines[i]) &&
      !rawLines[i].startsWith('> ')
    ) {
      paraLines.push(rawLines[i]);
      i += 1;
    }
    blocks.push({ kind: 'paragraph', lines: paraLines });
  }
  return blocks;
}

export function MarkdownRenderer({ content }: { content: string }) {
  const blocks = parseBlocks(content || '');
  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
      {blocks.map((block, idx) => {
        if (block.kind === 'code') {
          return <CodeBlock key={idx} lang={block.lang || ''} code={block.lines.join('\n')} />;
        }
        if (block.kind === 'heading') {
          const size = block.level === 1 ? 18 : block.level === 2 ? 16 : 14.5;
          return (
            <div key={idx} style={{ fontWeight: 700, fontSize: size, marginTop: 4 }}>
              {renderInline(block.lines[0])}
            </div>
          );
        }
        if (block.kind === 'list') {
          return (
            <ul key={idx} style={{ margin: 0, paddingLeft: 20, display: 'flex', flexDirection: 'column', gap: 4 }}>
              {block.lines.map((item, j) => (
                <li key={j}>{renderInline(item)}</li>
              ))}
            </ul>
          );
        }
        if (block.kind === 'blockquote') {
          return (
            <blockquote
              key={idx}
              style={{
                margin: 0,
                padding: '6px 12px',
                borderLeft: '3px solid var(--accent-bg)',
                background: 'var(--bg-subtle)',
                borderRadius: 4,
              }}
            >
              {block.lines.map((l, j) => (
                <Fragment key={j}>
                  {renderInline(l)}
                  {j < block.lines.length - 1 && <br />}
                </Fragment>
              ))}
            </blockquote>
          );
        }
        return (
          <p key={idx} style={{ margin: 0 }}>
            {block.lines.map((l, j) => (
              <Fragment key={j}>
                {renderInline(l)}
                {j < block.lines.length - 1 && <br />}
              </Fragment>
            ))}
          </p>
        );
      })}
    </div>
  );
}
