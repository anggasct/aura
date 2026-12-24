import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import type { AuraWorkspaceClient } from '../api/client';
import { HealthEvolutionOpsPanel } from '../features/ops/HealthEvolutionOpsPanel';

describe('Station Runtimes & Backup 1-click controls', () => {
  it('displays live runtime status and executes browser.install, interpreter.install all, and storage.backup', async () => {
    const executed: Array<{ opId: string; input: unknown }> = [];
    let browserVerified = false;
    let interpreterInstalled = false;
    let hasBackup = false;

    const client = {
      listClientErrors: vi.fn(async () => ({
        groups: [],
        summary: { open_groups: 0, fatal_groups_24h: 0, events_24h: 0, sentry_forwarding_enabled: false },
        health_findings: hasBackup
          ? []
          : [{ component: 'backup', code: 'backup_missing', status: 'down', detail: 'no backup found' }],
      })),
      executeOperation: vi.fn(async (opId: string, body?: { input?: unknown }) => {
        executed.push({ opId, input: body?.input });
        if (opId === 'aura.doctor') {
          return { lines: ['sandbox: available'] };
        }
        if (opId === 'browser.status') {
          return {
            data: {
              capability_active: true,
              runtime_id: 'chrome-headless-shell',
              installed_version: '158.0.8127.107',
              verified: browserVerified,
            },
          };
        }
        if (opId === 'interpreter.list') {
          const st = interpreterInstalled ? 'installed' : 'absent';
          return {
            data: {
              rows: [
                { runtime: 'python', version: '3.12.16+20261026', state: st },
                { runtime: 'javascript', version: '26.13.0', state: st },
                { runtime: 'go', version: '1.27.3', state: st },
              ],
            },
          };
        }
        if (opId === 'browser.install') {
          browserVerified = true;
          return { kind: 'operation_async', data: {}, lines: ['Browser install queued'] };
        }
        if (opId === 'interpreter.install') {
          interpreterInstalled = true;
          return { kind: 'operation_async', data: {}, lines: ['Interpreter install queued'] };
        }
        if (opId === 'storage.backup') {
          hasBackup = true;
          return { kind: 'operation_result', data: { path: 'backup-1', blobs: 2, verified_blobs: 2, sessions: 3, events: 12, pruned: 0 } };
        }
        return { data: {}, lines: [] };
      }),
    } as unknown as AuraWorkspaceClient;

    render(<HealthEvolutionOpsPanel client={client} />);

    await waitFor(() => {
      expect(screen.getByTestId('station-runtimes-backup-card')).toBeInTheDocument();
      expect(screen.getByText(/Not installed yet/i)).toBeInTheDocument();
      expect(screen.getByText(/Python: Not installed/i)).toBeInTheDocument();
      expect(screen.getByText(/Backup attention needed/i)).toBeInTheDocument();
    });

    fireEvent.click(screen.getByTestId('install-browser-runtime-btn'));
    await waitFor(() => {
      expect(screen.getByText(/Browser Automation runtime install started in background/i)).toBeInTheDocument();
      expect(screen.getByText(/Ready \(158\.0\.8127\.107\)/i)).toBeInTheDocument();
    });

    fireEvent.click(screen.getByTestId('install-interpreter-runtimes-btn'));
    await waitFor(() => {
      expect(screen.getByText(/Code Interpreter runtimes install started in background/i)).toBeInTheDocument();
      expect(screen.getByText(/Python: Ready · JavaScript: Ready · Go: Ready/i)).toBeInTheDocument();
    });

    fireEvent.click(screen.getByTestId('create-station-backup-btn'));
    await waitFor(() => {
      expect(screen.getByText(/Verified backup created \(3 sessions, 2 files verified\)/i)).toBeInTheDocument();
      expect(screen.getByText(/Automatic daily verified snapshots with retention enabled/i)).toBeInTheDocument();
    });

    expect(executed).toContainEqual({ opId: 'browser.install', input: {} });
    expect(executed).toContainEqual({ opId: 'interpreter.install', input: { runtime: 'all' } });
    expect(executed).toContainEqual({ opId: 'storage.backup', input: {} });
  });
});
