export type CalloutKind = 'note' | 'tip' | 'important' | 'warning' | 'caution';

export interface CalloutMatch {
  kind: CalloutKind;
  title: string;
  remainder: string;
}

const CALLOUT_TITLES: Record<CalloutKind, string> = {
  note: 'Note',
  tip: 'Tip',
  important: 'Important',
  warning: 'Warning',
  caution: 'Caution',
};

const CALLOUT_HEADER_RE = /^\s*\[!(NOTE|TIP|IMPORTANT|WARNING|CAUTION)\](?:[ \t]+([^\n]*))?(?:\n([\s\S]*))?$/i;

export function detectCalloutHeader(text: string): CalloutMatch | null {
  const match = CALLOUT_HEADER_RE.exec(text);
  if (!match) return null;
  const kind = match[1].toLowerCase() as CalloutKind;
  const customTitle = (match[2] || '').trim();
  const remainder = match[3] ?? '';
  return {
    kind,
    title: customTitle || CALLOUT_TITLES[kind],
    remainder,
  };
}

export function hasUnclosedCodeFence(markdown: string): boolean {
  let openChar: string | null = null;
  let openLen = 0;
  for (const rawLine of markdown.split(/\r?\n/)) {
    const trimmed = rawLine.trimStart();
    if (trimmed.length < 3) continue;
    const first = trimmed[0];
    if (first !== '`' && first !== '~') continue;
    let run = 0;
    while (run < trimmed.length && trimmed[run] === first) {
      run += 1;
    }
    if (run < 3) continue;
    const rest = trimmed.slice(run).trim();
    if (openChar === null) {
      if (first === '`' && rest.includes('`')) continue;
      openChar = first;
      openLen = run;
    } else if (first === openChar && run >= openLen && rest.length === 0) {
      openChar = null;
      openLen = 0;
    }
  }
  return openChar !== null;
}

export function hasUnclosedDisplayMath(markdown: string): boolean {
  let inFenceChar: string | null = null;
  let inFenceLen = 0;
  let displayOpen = false;
  for (const rawLine of markdown.split(/\r?\n/)) {
    const trimmed = rawLine.trimStart();
    if (trimmed.length >= 3 && (trimmed[0] === '`' || trimmed[0] === '~')) {
      const ch = trimmed[0];
      let run = 0;
      while (run < trimmed.length && trimmed[run] === ch) run += 1;
      const rest = trimmed.slice(run).trim();
      if (run >= 3) {
        if (inFenceChar === null && !(ch === '`' && rest.includes('`'))) {
          inFenceChar = ch;
          inFenceLen = run;
          continue;
        }
        if (inFenceChar === ch && run >= inFenceLen && rest.length === 0) {
          inFenceChar = null;
          inFenceLen = 0;
          continue;
        }
      }
    }
    if (inFenceChar !== null) continue;
    let idx = 0;
    while (idx < rawLine.length) {
      if (rawLine[idx] === '\\') {
        idx += 2;
        continue;
      }
      if (rawLine[idx] === '$' && rawLine[idx + 1] === '$') {
        displayOpen = !displayOpen;
        idx += 2;
        continue;
      }
      idx += 1;
    }
  }
  return displayOpen;
}

const MATH_SIGNAL_RE = /[\\^_{}=+\-*/<>|()[\]]/;
const CURRENCY_START_RE = /^\d+(?:[.,]\d+)?(?:\s*[kKmMbB])?(?:\s|$|[.,;:!?)])/;
const PURE_PROSE_BETWEEN_DOLLARS_RE = /^[0-9.,]+(?:\s+[a-zA-Z]{2,})+\s*$/;

function isLikelyInlineMath(inner: string): boolean {
  const trimmed = inner.trim();
  if (!trimmed || trimmed.length > 240) return false;
  if (inner.startsWith(' ') || inner.endsWith(' ')) return false;
  if (CURRENCY_START_RE.test(trimmed) && !MATH_SIGNAL_RE.test(trimmed.replace(/^[0-9.,]+/, ''))) {
    return false;
  }
  if (PURE_PROSE_BETWEEN_DOLLARS_RE.test(trimmed)) return false;
  if (MATH_SIGNAL_RE.test(trimmed)) return true;
  if (/^[a-zA-Z][a-zA-Z0-9]*$/.test(trimmed) && trimmed.length <= 4) return true;
  return false;
}

function guardInlineDollarsInLine(line: string): string {
  let out = '';
  let i = 0;
  let inCodeTicks = 0;

  while (i < line.length) {
    const ch = line[i];

    if (ch === '`') {
      let run = 0;
      while (i + run < line.length && line[i + run] === '`') run += 1;
      if (inCodeTicks === 0) {
        inCodeTicks = run;
      } else if (inCodeTicks === run) {
        inCodeTicks = 0;
      }
      out += line.slice(i, i + run);
      i += run;
      continue;
    }

    if (inCodeTicks > 0) {
      out += ch;
      i += 1;
      continue;
    }

    if (
      (ch === 'h' || ch === 'H') &&
      (line.slice(i, i + 8).toLowerCase() === 'https://' || line.slice(i, i + 7).toLowerCase() === 'http://')
    ) {
      let end = i;
      while (end < line.length && !/[\s<>)"'`]/.test(line[end])) {
        end += 1;
      }
      out += line.slice(i, end);
      i = end;
      continue;
    }

    if (ch === '\\' && i + 1 < line.length) {
      out += line.slice(i, i + 2);
      i += 2;
      continue;
    }

    if (ch === '$' && line[i + 1] === '$') {
      out += '$$';
      i += 2;
      continue;
    }

    if (ch === '$') {
      const prev = i > 0 ? line[i - 1] : '';
      if (prev && /[a-zA-Z0-9]/.test(prev)) {
        out += '\\$';
        i += 1;
        continue;
      }
      let close = -1;
      let scan = i + 1;
      while (scan < line.length) {
        if (line[scan] === '\\') {
          scan += 2;
          continue;
        }
        if (line[scan] === '`') break;
        if (line[scan] === '$') {
          if (line[scan + 1] === '$') break;
          close = scan;
          break;
        }
        scan += 1;
      }
      if (close > i + 1) {
        const inner = line.slice(i + 1, close);
        const afterClose = close + 1 < line.length ? line[close + 1] : '';
        if (!(/[0-9]/.test(afterClose)) && isLikelyInlineMath(inner)) {
          out += `$${inner}$`;
          i = close + 1;
          continue;
        }
      }
      out += '\\$';
      i += 1;
      continue;
    }

    out += ch;
    i += 1;
  }

  return out;
}

export async function copyTextSafely(text: string): Promise<boolean> {
  try {
    if (typeof navigator !== 'undefined' && navigator.clipboard?.writeText) {
      await navigator.clipboard.writeText(text);
      return true;
    }
  } catch {
  }
  try {
    if (typeof document !== 'undefined' && typeof document.execCommand === 'function') {
      const textarea = document.createElement('textarea');
      textarea.value = text;
      textarea.setAttribute('readonly', '');
      textarea.style.position = 'fixed';
      textarea.style.opacity = '0';
      document.body.appendChild(textarea);
      textarea.select();
      const ok = document.execCommand('copy');
      document.body.removeChild(textarea);
      return ok;
    }
  } catch {
  }
  return false;
}

function toggleDisplayMathDelimiters(line: string, currentlyOpen: boolean): boolean {
  let open = currentlyOpen;
  let idx = 0;
  let inCodeTicks = 0;
  while (idx < line.length) {
    const ch = line[idx];
    if (ch === '`') {
      let run = 0;
      while (idx + run < line.length && line[idx + run] === '`') run += 1;
      if (inCodeTicks === 0) inCodeTicks = run;
      else if (inCodeTicks === run) inCodeTicks = 0;
      idx += run;
      continue;
    }
    if (inCodeTicks > 0) {
      idx += 1;
      continue;
    }
    if (ch === '\\') {
      idx += 2;
      continue;
    }
    if (ch === '$' && line[idx + 1] === '$') {
      open = !open;
      idx += 2;
      continue;
    }
    idx += 1;
  }
  return open;
}

export function preprocessMarkdownForMath(markdown: string, streaming = false): string {
  if (!markdown) return '';
  const normalized = markdown.replace(/\r\n/g, '\n');
  const lines = normalized.split('\n');
  const result: string[] = [];
  let inFenceChar: string | null = null;
  let inFenceLen = 0;
  let inDisplayMath = false;

  for (const line of lines) {
    const trimmed = line.trimStart();
    if (trimmed.length >= 3 && (trimmed[0] === '`' || trimmed[0] === '~')) {
      const ch = trimmed[0];
      let run = 0;
      while (run < trimmed.length && trimmed[run] === ch) run += 1;
      const rest = trimmed.slice(run).trim();
      if (run >= 3) {
        if (inFenceChar === null && !(ch === '`' && rest.includes('`'))) {
          inFenceChar = ch;
          inFenceLen = run;
          result.push(line);
          continue;
        }
        if (inFenceChar === ch && run >= inFenceLen && rest.length === 0) {
          inFenceChar = null;
          inFenceLen = 0;
          result.push(line);
          continue;
        }
      }
    }

    if (inFenceChar !== null) {
      result.push(line);
      continue;
    }

    if (line.includes('$$')) {
      const wasOpen = inDisplayMath;
      inDisplayMath = toggleDisplayMathDelimiters(line, inDisplayMath);
      result.push(wasOpen || inDisplayMath ? line : guardInlineDollarsInLine(line));
      continue;
    }

    if (inDisplayMath) {
      result.push(line);
      continue;
    }

    if (!line.includes('$')) {
      result.push(line);
      continue;
    }

    result.push(guardInlineDollarsInLine(line));
  }

  if (streaming && inDisplayMath) {
    const joined = result.join('\n');
    const lastIdx = joined.lastIndexOf('$$');
    if (lastIdx >= 0) {
      return `${joined.slice(0, lastIdx)}\\$\\$${joined.slice(lastIdx + 2)}`;
    }
  }

  return result.join('\n');
}

function escapeCsvCell(value: string): string {
  const cleaned = value.replace(/\r?\n/g, ' ').trim();
  if (/[",]/.test(cleaned)) {
    return `"${cleaned.replace(/"/g, '""')}"`;
  }
  return cleaned;
}

export function extractTableCsv(tableEl: HTMLTableElement): string {
  const rows = Array.from(tableEl.querySelectorAll('tr'));
  return rows
    .map((tr) =>
      Array.from(tr.querySelectorAll('th, td'))
        .map((cell) => escapeCsvCell(cell.textContent || ''))
        .join(','),
    )
    .join('\n');
}

export function extractTableMarkdown(tableEl: HTMLTableElement): string {
  const rows = Array.from(tableEl.querySelectorAll('tr')).map((tr) =>
    Array.from(tr.querySelectorAll('th, td')).map((cell) =>
      (cell.textContent || '').replace(/\r?\n/g, ' ').replace(/\|/g, '\\|').trim(),
    ),
  );
  if (rows.length === 0) return '';
  const colCount = Math.max(...rows.map((r) => r.length));
  if (colCount === 0) return '';
  const padRow = (r: string[]) =>
    `| ${Array.from({ length: colCount }, (_, idx) => r[idx] || '').join(' | ')} |`;
  const sep = `| ${Array.from({ length: colCount }, () => '---').join(' | ')} |`;
  if (rows.length === 1) {
    return `${padRow(rows[0])}\n${sep}`;
  }
  return [padRow(rows[0]), sep, ...rows.slice(1).map(padRow)].join('\n');
}
