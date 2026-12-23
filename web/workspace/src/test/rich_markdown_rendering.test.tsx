import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import { MarkdownRenderer } from '../components/MarkdownRenderer';
import { hasUnclosedCodeFence, hasUnclosedDisplayMath } from '../components/markdownPreprocess';
import { parseMermaidDiagram } from '../components/mermaid';

interface GoldenFixtures {
  version: number;
  cases: Array<Record<string, unknown>>;
}

async function loadGoldenFixtures(): Promise<GoldenFixtures> {
  const fsSpec = 'node:' + 'fs';
  const pathSpec = 'node:' + 'path';
  const fsMod = (await import(/* @vite-ignore */ fsSpec)) as {
    readFileSync: (p: string, enc: 'utf8') => string;
  };
  const pathMod = (await import(/* @vite-ignore */ pathSpec)) as {
    resolve: (...parts: string[]) => string;
  };
  const raw = fsMod.readFileSync(
    pathMod.resolve('..', '..', 'testdata', 'golden', 'chat-markdown-fixtures.json'),
    'utf8',
  );
  return JSON.parse(raw) as GoldenFixtures;
}

describe('Cross-Surface Rich Chat Rendering (Web & Desktop)', () => {
  it('renders GFM aligned tables with horizontal scroll wrapper and Copy / CSV export', async () => {
    const fixtures = await loadGoldenFixtures();
    const tableCase = fixtures.cases.find((c) => c.id === 'gfm-aligned-table') as {
      markdown: string;
      expectedHeaders: string[];
      expectedAlignments: string[];
      expectedRowCount: number;
    };
    const writeText = vi.fn().mockResolvedValue(undefined);
    const origClipboard = navigator.clipboard;
    Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true });

    try {
      const { container } = render(<MarkdownRenderer content={tableCase.markdown} />);
      expect(screen.getByTestId('markdown-table-card')).toBeInTheDocument();

      const headers = Array.from(container.querySelectorAll<HTMLTableCellElement>('thead th'));
      expect(headers.map((h) => h.textContent?.trim())).toEqual(tableCase.expectedHeaders);
      headers.forEach((th, idx) => {
        expect(th.style.textAlign || th.getAttribute('align') || 'left').toBe(tableCase.expectedAlignments[idx]);
      });

      const bodyRows = Array.from(container.querySelectorAll('tbody tr'));
      expect(bodyRows).toHaveLength(tableCase.expectedRowCount);
      expect(container.querySelector('tbody strong')?.textContent).toBe('Ready');
      expect(container.querySelector('tbody code')?.textContent).toBe('12ms');
      expect(container.querySelector('tbody a')?.getAttribute('href')).toBe('https://aura.example.com/docs');

      fireEvent.click(screen.getByRole('button', { name: 'CSV' }));
      await waitFor(() => expect(writeText).toHaveBeenCalledTimes(1));
      expect(writeText.mock.calls[0][0]).toContain('Component,Status,Latency');
      expect(writeText.mock.calls[0][0]).toContain('Web Workspace,Ready,12ms');

      fireEvent.click(screen.getByRole('button', { name: 'Copy' }));
      await waitFor(() => expect(writeText).toHaveBeenCalledTimes(2));
      expect(writeText.mock.calls[1][0]).toContain('| Component | Status | Latency |');
    } finally {
      Object.defineProperty(navigator, 'clipboard', { value: origClipboard, configurable: true });
    }
  });

  it('renders headings H1-H6, ordered/nested lists, task checkboxes, strikethrough, nested inline, autolinks, and HR', async () => {
    const fixtures = await loadGoldenFixtures();
    const listCase = fixtures.cases.find((c) => c.id === 'lists-tasks-and-rules') as {
      markdown: string;
    };
    const { container } = render(<MarkdownRenderer content={listCase.markdown} />);

    expect(container.querySelector('h1')?.textContent).toBe('Heading 1');
    expect(container.querySelector('h5')?.textContent).toBe('Heading 5');
    expect(container.querySelectorAll('ul ul li').length).toBeGreaterThanOrEqual(1);
    expect(container.querySelectorAll('ol li')).toHaveLength(2);

    const checkboxes = Array.from(container.querySelectorAll('input[type="checkbox"]')) as HTMLInputElement[];
    expect(checkboxes).toHaveLength(2);
    expect(checkboxes[0].checked).toBe(true);
    expect(checkboxes[1].checked).toBe(false);
    expect(checkboxes[0].disabled).toBe(true);

    expect(container.querySelector('del')?.textContent).toBe('Deprecated');
    expect(container.querySelector('strong code')?.textContent).toBe('inline.go');
    expect(container.querySelector('strong a')?.getAttribute('href')).toBe('https://example.com/a');
    expect(container.querySelector('a[href="https://example.com/auto"]')).toBeInTheDocument();
    expect(container.querySelector('hr')).toBeInTheDocument();
  });

  it('highlights code blocks safely via HAST tokens with Wrap toggle and renders diff blocks via DiffViewer', async () => {
    const fixtures = await loadGoldenFixtures();
    const codeCase = fixtures.cases.find((c) => c.id === 'code-highlight-languages') as {
      languages: Array<{ lang: string; code: string }>;
    };
    const diffCase = fixtures.cases.find((c) => c.id === 'unified-diff') as {
      markdown: string;
      expectedAdded: string;
      expectedRemoved: string;
      expectedHunk: string;
    };

    const md = codeCase.languages.map((l) => `\`\`\`${l.lang}\n${l.code}\n\`\`\``).join('\n\n') + `\n\n${diffCase.markdown}`;
    render(<MarkdownRenderer content={md} />);

    const codeBlocks = screen.getAllByTestId('markdown-code-block');
    expect(codeBlocks).toHaveLength(codeCase.languages.length);
    codeBlocks.forEach((block) => {
      expect(block.querySelectorAll('span[class^="hljs-"]').length).toBeGreaterThan(0);
    });

    const wrapBtn = codeBlocks[0].querySelector('button[aria-pressed]') as HTMLButtonElement;
    expect(wrapBtn).toBeTruthy();
    expect(wrapBtn.getAttribute('aria-pressed')).toBe('false');
    fireEvent.click(wrapBtn);
    expect(wrapBtn.getAttribute('aria-pressed')).toBe('true');
    expect(codeBlocks[0].querySelector('pre')?.className).toContain('code-block-pre-wrap');

    const diffCard = screen.getByTestId('markdown-diff-card');
    expect(diffCard.querySelector('.diff-line.add')?.textContent).toBe(diffCase.expectedAdded);
    expect(diffCard.querySelector('.diff-line.del')?.textContent).toBe(diffCase.expectedRemoved);
    const hunkTexts = Array.from(diffCard.querySelectorAll('.diff-line.hunk')).map((el) => el.textContent);
    expect(hunkTexts).toContain(diffCase.expectedHunk);
  });

  it('renders GFM callouts for NOTE, TIP, IMPORTANT, WARNING, and CAUTION', async () => {
    const fixtures = await loadGoldenFixtures();
    const calloutCase = fixtures.cases.find((c) => c.id === 'callouts') as {
      items: Array<{ calloutKind: string; markdown: string }>;
    };
    const combined = calloutCase.items.map((item) => item.markdown).join('\n\n');
    render(<MarkdownRenderer content={combined} />);

    for (const item of calloutCase.items) {
      expect(screen.getByTestId(`markdown-callout-${item.calloutKind}`)).toBeInTheDocument();
    }
    expect(screen.getByText('Quick Shortcut')).toBeInTheDocument();
    expect(screen.getByText('Saved to encrypted storage.')).toBeInTheDocument();
  });

  it('renders inline and display LaTeX math via KaTeX without misparsing currency prices', async () => {
    const fixtures = await loadGoldenFixtures();
    const mathCase = fixtures.cases.find((c) => c.id === 'latex-math-and-currency') as {
      inlineMarkdown: string;
      displayMarkdown: string;
      currencyMarkdown: string;
    };

    const { container: inlineContainer } = render(<MarkdownRenderer content={mathCase.inlineMarkdown} />);
    expect(inlineContainer.querySelectorAll('.katex').length).toBeGreaterThanOrEqual(2);

    const { container: displayContainer } = render(<MarkdownRenderer content={mathCase.displayMarkdown} />);
    expect(displayContainer.querySelector('.katex-display')).toBeInTheDocument();

    const { container: currencyContainer } = render(<MarkdownRenderer content={mathCase.currencyMarkdown} />);
    expect(currencyContainer.querySelector('.katex')).toBeNull();
    expect(currencyContainer.textContent).toContain('$100');
    expect(currencyContainer.textContent).toContain('$50');
    expect(currencyContainer.textContent).toContain('$75');
    expect(currencyContainer.textContent).toContain('$200');
  });

  it('renders flowchart, sequence, state, and pie Mermaid diagrams as pure JSX SVGs with Source toggle and safe fallback', async () => {
    const fixtures = await loadGoldenFixtures();
    const mermaidCase = fixtures.cases.find((c) => c.id === 'mermaid-diagrams') as {
      diagrams: Array<{ expectedKind: string; code: string }>;
      unsupportedCode: string;
    };

    for (const d of mermaidCase.diagrams) {
      const parsed = parseMermaidDiagram(d.code);
      expect(parsed.ok).toBe(true);
      if (parsed.ok) {
        expect(parsed.diagram.kind).toBe(d.expectedKind);
      }

      const { unmount } = render(<MarkdownRenderer content={`\`\`\`mermaid\n${d.code}\n\`\`\``} />);
      const viewport = screen.getByTestId('mermaid-svg-viewport');
      expect(viewport.querySelector('svg')).toBeInTheDocument();

      fireEvent.click(screen.getByRole('button', { name: 'Source' }));
      expect(screen.queryByTestId('mermaid-svg-viewport')).not.toBeInTheDocument();
      fireEvent.click(screen.getByRole('button', { name: 'Diagram' }));
      expect(screen.getByTestId('mermaid-svg-viewport')).toBeInTheDocument();
      unmount();
    }

    const unsupportedParsed = parseMermaidDiagram(mermaidCase.unsupportedCode);
    expect(unsupportedParsed.ok).toBe(false);
    render(<MarkdownRenderer content={`\`\`\`mermaid\n${mermaidCase.unsupportedCode}\n\`\`\``} />);
    expect(screen.getByTestId('mermaid-card')).toBeInTheDocument();
    expect(screen.queryByTestId('mermaid-svg-viewport')).not.toBeInTheDocument();
  });

  it('defers heavy syntax/mermaid rendering on unclosed streaming blocks and neutralizes hostile XSS/external images', async () => {
    const fixtures = await loadGoldenFixtures();
    const streamCase = fixtures.cases.find((c) => c.id === 'streaming-unclosed') as {
      unclosedCode: string;
      unclosedMath: string;
    };
    const secCase = fixtures.cases.find((c) => c.id === 'hostile-untrusted') as {
      markdown: string;
    };

    expect(hasUnclosedCodeFence(streamCase.unclosedCode)).toBe(true);
    expect(hasUnclosedDisplayMath(streamCase.unclosedMath)).toBe(true);

    const { container: streamContainer } = render(
      <MarkdownRenderer content={streamCase.unclosedCode} streaming={true} />,
    );
    expect(streamContainer.querySelectorAll('span[class^="hljs-"]')).toHaveLength(0);

    const { container: mathStreamContainer } = render(
      <MarkdownRenderer content={streamCase.unclosedMath} streaming={true} />,
    );
    expect(mathStreamContainer.querySelector('.katex-display')).toBeNull();

    const { container: secContainer } = render(<MarkdownRenderer content={secCase.markdown} />);
    expect(secContainer.querySelector('script')).toBeNull();
    expect(secContainer.querySelector('img')).toBeNull();
    const links = Array.from(secContainer.querySelectorAll('a'));
    links.forEach((a) => {
      const href = a.getAttribute('href') || '';
      expect(href.startsWith('javascript:')).toBe(false);
      expect(href.startsWith('data:')).toBe(false);
    });
    const extImgLink = screen.getByTestId('markdown-external-image-link');
    expect(extImgLink.getAttribute('href')).toBe('https://evil.example.com/pixel.png');
  });

  it('survives streaming fence language transitions (d -> diff, m -> mermaid) and preserves dollar signs inside URLs', () => {
    const { rerender } = render(<MarkdownRenderer content={'```d\n+added\n```'} streaming={true} />);
    expect(screen.getByTestId('markdown-code-block')).toBeInTheDocument();

    rerender(<MarkdownRenderer content={'```diff\n+added\n```'} streaming={true} />);
    expect(screen.getByTestId('markdown-diff-card')).toBeInTheDocument();

    rerender(<MarkdownRenderer content={'```m\nflowchart TD\nA --> B'} streaming={true} />);
    expect(screen.getByTestId('markdown-code-block')).toBeInTheDocument();

    rerender(<MarkdownRenderer content={'```mermaid\nflowchart TD\nA --> B\n```'} streaming={false} />);
    expect(screen.getByTestId('mermaid-svg-viewport')).toBeInTheDocument();

    const { container } = render(
      <MarkdownRenderer content={'See https://example.com/item?$100 and single-line $$\\frac{1}{2}'} streaming={true} />,
    );
    const link = container.querySelector('a');
    expect(link?.getAttribute('href')).toBe('https://example.com/item?$100');
    expect(container.querySelector('.katex-display')).toBeNull();
  });
});
