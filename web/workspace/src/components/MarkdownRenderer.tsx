import {
  Children,
  cloneElement,
  isValidElement,
  memo,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ComponentPropsWithoutRef,
  type ReactElement,
  type ReactNode,
} from 'react';
import ReactMarkdown, { type Components } from 'react-markdown';
import remarkGfm from 'remark-gfm';
import remarkMath from 'remark-math';
import rehypeKatex from 'rehype-katex';
import {
  AlertTriangleIcon,
  BookOpenIcon,
  CopyIcon,
  ShieldAlertIcon,
  SparklesIcon,
} from './Icons';
import { DiffViewer } from './DiffViewer';
import { MermaidDiagram } from './MermaidDiagram';
import {
  copyTextSafely,
  detectCalloutHeader,
  extractTableCsv,
  extractTableMarkdown,
  hasUnclosedCodeFence,
  preprocessMarkdownForMath,
  type CalloutKind,
} from './markdownPreprocess';
import { highlightCodeToReact, normalizeHighlightLanguage } from './syntaxHighlight';

function isSafeHref(raw?: string): boolean {
  if (!raw) return false;
  const cleaned = raw.trim().toLowerCase();
  return (
    cleaned.startsWith('https://') ||
    cleaned.startsWith('http://') ||
    cleaned.startsWith('mailto:')
  );
}

function isSafeRelativeAttachmentImage(raw?: string): boolean {
  if (!raw) return false;
  const cleaned = raw.trim();
  return cleaned.startsWith('/v1/app/attachments/') && !cleaned.includes('..');
}

function DiffCodeCard({ code }: { code: string }) {
  const [copied, setCopied] = useState(false);
  const timerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  useEffect(() => {
    return () => {
      if (timerRef.current) clearTimeout(timerRef.current);
    };
  }, []);

  const handleCopy = () => {
    void copyTextSafely(code).then((ok) => {
      if (!ok) return;
      setCopied(true);
      if (timerRef.current) clearTimeout(timerRef.current);
      timerRef.current = setTimeout(() => setCopied(false), 1500);
    });
  };

  return (
    <div className="code-block" data-testid="markdown-diff-card">
      <div className="code-block-header">
        <span className="mono">diff</span>
        <div className="code-block-actions">
          <button
            type="button"
            className="btn btn-ghost btn-sm"
            onClick={handleCopy}
            style={{ minHeight: 24 }}
          >
            <CopyIcon size={13} />
            <span>{copied ? 'Copied' : 'Copy'}</span>
          </button>
        </div>
      </div>
      <DiffViewer diff={code} />
    </div>
  );
}

function HighlightedCodeCard({
  lang,
  code,
  deferHighlight,
}: {
  lang: string;
  code: string;
  deferHighlight: boolean;
}) {
  const [copied, setCopied] = useState(false);
  const [wrapped, setWrapped] = useState(false);
  const timerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  useEffect(() => {
    return () => {
      if (timerRef.current) clearTimeout(timerRef.current);
    };
  }, []);

  const displayLang = lang.trim() || 'text';
  const highlighted = useMemo(() => {
    if (deferHighlight) return code;
    return highlightCodeToReact(code, displayLang);
  }, [code, displayLang, deferHighlight]);

  const resolvedLang = normalizeHighlightLanguage(displayLang);

  const handleCopy = () => {
    void copyTextSafely(code).then((ok) => {
      if (!ok) return;
      setCopied(true);
      if (timerRef.current) clearTimeout(timerRef.current);
      timerRef.current = setTimeout(() => setCopied(false), 1500);
    });
  };

  return (
    <div className="code-block" data-testid="markdown-code-block" data-lang={resolvedLang}>
      <div className="code-block-header">
        <span className="mono">{displayLang}</span>
        <div className="code-block-actions">
          <button
            type="button"
            className="btn btn-ghost btn-sm"
            onClick={() => setWrapped((v) => !v)}
            style={{ minHeight: 24 }}
            aria-pressed={wrapped}
          >
            <span>{wrapped ? 'Unwrap' : 'Wrap'}</span>
          </button>
          <button
            type="button"
            className="btn btn-ghost btn-sm"
            onClick={handleCopy}
            style={{ minHeight: 24 }}
          >
            <CopyIcon size={13} />
            <span>{copied ? 'Copied' : 'Copy'}</span>
          </button>
        </div>
      </div>
      <pre className={wrapped ? 'code-block-pre-wrap' : undefined}>
        <code className={resolvedLang !== 'plaintext' ? `hljs language-${resolvedLang}` : undefined}>
          {highlighted}
        </code>
      </pre>
    </div>
  );
}

function CodeBlock({
  lang,
  code,
  deferHighlight,
}: {
  lang: string;
  code: string;
  deferHighlight: boolean;
}) {
  const normalized = lang.trim().toLowerCase();
  if (normalized === 'mermaid') {
    return <MermaidDiagram code={code} deferred={deferHighlight} />;
  }
  if (normalized === 'diff') {
    return <DiffCodeCard code={code} />;
  }
  return <HighlightedCodeCard lang={lang} code={code} deferHighlight={deferHighlight} />;
}

function MarkdownTableCard({ children }: { children?: ReactNode }) {
  const tableRef = useRef<HTMLTableElement | null>(null);
  const [copyMode, setCopyMode] = useState<'idle' | 'md' | 'csv'>('idle');
  const timerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  useEffect(() => {
    return () => {
      if (timerRef.current) clearTimeout(timerRef.current);
    };
  }, []);

  const handleCopy = (mode: 'md' | 'csv') => {
    const el = tableRef.current;
    if (!el) return;
    const payload = mode === 'csv' ? extractTableCsv(el) : extractTableMarkdown(el);
    if (!payload) return;
    void copyTextSafely(payload).then((ok) => {
      if (!ok) return;
      setCopyMode(mode);
      if (timerRef.current) clearTimeout(timerRef.current);
      timerRef.current = setTimeout(() => setCopyMode('idle'), 1500);
    });
  };

  return (
    <div className="markdown-table-card" data-testid="markdown-table-card">
      <div className="markdown-table-toolbar">
        <span className="markdown-table-label">Table</span>
        <div className="code-block-actions">
          <button
            type="button"
            className="btn btn-ghost btn-sm"
            style={{ minHeight: 24 }}
            onClick={() => handleCopy('md')}
          >
            <CopyIcon size={12} />
            <span>{copyMode === 'md' ? 'Copied' : 'Copy'}</span>
          </button>
          <button
            type="button"
            className="btn btn-ghost btn-sm"
            style={{ minHeight: 24 }}
            onClick={() => handleCopy('csv')}
          >
            <span>{copyMode === 'csv' ? 'Copied CSV' : 'CSV'}</span>
          </button>
        </div>
      </div>
      <div className="markdown-table-scroll">
        <table ref={tableRef} className="markdown-table">
          {children}
        </table>
      </div>
    </div>
  );
}

function extractLeadingText(node: ReactNode): { text: string; rest: ReactNode[] } | null {
  const arr = Children.toArray(node);
  for (let i = 0; i < arr.length; i += 1) {
    const child = arr[i];
    if (typeof child === 'string' && child.trim() === '') continue;
    if (isValidElement<{ children?: ReactNode }>(child) && child.type === 'p') {
      const pChildren = Children.toArray(child.props.children);
      const firstTextIdx = pChildren.findIndex((c) => typeof c === 'string' && c.trim().length > 0);
      if (firstTextIdx === 0 && typeof pChildren[0] === 'string') {
        const match = detectCalloutHeader(pChildren[0]);
        if (!match) return null;
        const remainingInP: ReactNode[] = [];
        if (match.remainder) remainingInP.push(match.remainder);
        const afterFirst = pChildren.slice(1);
        if (afterFirst.length > 0) {
          if (remainingInP.length === 0 && isValidElement(afterFirst[0]) && afterFirst[0].type === 'br') {
            remainingInP.push(...afterFirst.slice(1));
          } else {
            remainingInP.push(...afterFirst);
          }
        }
        const rest: ReactNode[] = [];
        if (remainingInP.length > 0) {
          rest.push(cloneElement(child as ReactElement<{ children?: ReactNode }>, { key: 'callout-p0' }, remainingInP));
        }
        rest.push(...arr.slice(i + 1));
        return { text: pChildren[0], rest };
      }
      return null;
    }
    return null;
  }
  return null;
}

function CalloutIcon({ kind }: { kind: CalloutKind }) {
  if (kind === 'warning') return <AlertTriangleIcon size={14} />;
  if (kind === 'caution') return <ShieldAlertIcon size={14} />;
  if (kind === 'tip' || kind === 'important') return <SparklesIcon size={14} />;
  return <BookOpenIcon size={14} />;
}

function MarkdownBlockquote({ children }: { children?: ReactNode }) {
  const leading = extractLeadingText(children);
  if (leading) {
    const callout = detectCalloutHeader(leading.text);
    if (callout) {
      return (
        <aside
          className={`markdown-callout markdown-callout-${callout.kind}`}
          data-testid={`markdown-callout-${callout.kind}`}
        >
          <div className="markdown-callout-title">
            <CalloutIcon kind={callout.kind} />
            <span>{callout.title}</span>
          </div>
          {leading.rest.length > 0 && <div className="markdown-callout-body">{leading.rest}</div>}
        </aside>
      );
    }
  }
  return <blockquote className="markdown-blockquote">{children}</blockquote>;
}

const REMARK_PLUGINS = [
  remarkGfm,
  [remarkMath, { singleDollarTextMath: true }] as [typeof remarkMath, { singleDollarTextMath: boolean }],
];

const REHYPE_PLUGINS = [
  [rehypeKatex, { strict: 'ignore', throwOnError: false, trust: false }] as [
    typeof rehypeKatex,
    { strict: string; throwOnError: boolean; trust: boolean },
  ],
];

export const MarkdownRenderer = memo(function MarkdownRenderer({
  content,
  streaming = false,
}: {
  content: string;
  streaming?: boolean;
}) {
  const prepared = useMemo(
    () => preprocessMarkdownForMath(content || '', streaming),
    [content, streaming],
  );
  const deferHeavyBlocks = useMemo(
    () => streaming && hasUnclosedCodeFence(content || ''),
    [content, streaming],
  );

  const components = useMemo<Components>(
    () => ({
      a({ href, children }) {
        if (isSafeHref(href)) {
          return (
            <a
              href={href}
              target="_blank"
              rel="noopener noreferrer"
              className="markdown-link"
            >
              {children}
            </a>
          );
        }
        return <span className="markdown-unsafe-link">{children}</span>;
      },
      img({ src, alt }) {
        const label = (alt || 'Image').trim();
        if (isSafeRelativeAttachmentImage(src)) {
          return <img src={src} alt={label} loading="lazy" className="markdown-inline-img" />;
        }
        if (isSafeHref(src)) {
          return (
            <a
              href={src}
              target="_blank"
              rel="noopener noreferrer"
              className="markdown-external-img-link"
              data-testid="markdown-external-image-link"
            >
              {label}
            </a>
          );
        }
        return <span className="markdown-unsafe-link">{label}</span>;
      },
      pre({ children }) {
        const arr = Children.toArray(children);
        const first = arr[0];
        if (isValidElement<ComponentPropsWithoutRef<'code'>>(first)) {
          const className = first.props.className || '';
          const match = /language-([^\s]+)/.exec(className);
          const lang = match ? match[1] : '';
          const rawCode = String(first.props.children ?? '').replace(/\n$/, '');
          return <CodeBlock lang={lang} code={rawCode} deferHighlight={deferHeavyBlocks} />;
        }
        return <pre className="code-block-fallback">{children}</pre>;
      },
      code({ className, children, ...rest }) {
        const isMathClass = Boolean(className && /\bmath\b/.test(className));
        if (isMathClass) {
          return (
            <code className={className} {...rest}>
              {children}
            </code>
          );
        }
        return (
          <code className="mono markdown-inline-code" {...rest}>
            {children}
          </code>
        );
      },
      table({ children }) {
        return <MarkdownTableCard>{children}</MarkdownTableCard>;
      },
      blockquote({ children }) {
        return <MarkdownBlockquote>{children}</MarkdownBlockquote>;
      },
      hr() {
        return <hr className="markdown-hr" />;
      },
      input({ type, checked, ...rest }) {
        if (type === 'checkbox') {
          return (
            <input
              type="checkbox"
              checked={Boolean(checked)}
              disabled
              readOnly
              className="markdown-task-checkbox"
              aria-label={checked ? 'Completed task' : 'Incomplete task'}
            />
          );
        }
        return <input type={type} checked={checked} {...rest} />;
      },
    }),
    [deferHeavyBlocks],
  );

  return (
    <div className="markdown-prose">
      <ReactMarkdown
        remarkPlugins={REMARK_PLUGINS}
        rehypePlugins={REHYPE_PLUGINS}
        components={components}
      >
        {prepared}
      </ReactMarkdown>
    </div>
  );
});
