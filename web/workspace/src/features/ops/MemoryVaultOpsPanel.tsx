import { useCallback, useEffect, useState } from 'react';
import type { AuraWorkspaceClient } from '../../api/client';
import { RefreshIcon, TrashIcon } from '../../components/Icons';
import {
  parseGraphEntities,
  parseMemoryEntries,
  parsePlaybooks,
  parseProfileFacts,
  type GraphEntityView,
  type MemoryEntryView,
  type PlaybookView,
  type ProfileFactView,
} from './operationParsers';

type MemorySubTab = 'search_profile' | 'graph' | 'playbooks' | 'vault';

interface MemoryVaultOpsPanelProps {
  client: AuraWorkspaceClient;
  deviceId?: string;
}

export function MemoryVaultOpsPanel({ client, deviceId }: MemoryVaultOpsPanelProps) {
  const [subTab, setSubTab] = useState<MemorySubTab>('search_profile');
  const [memoryQuery, setMemoryQuery] = useState('');
  const [memories, setMemories] = useState<MemoryEntryView[]>([]);
  const [profileFacts, setProfileFacts] = useState<ProfileFactView[]>([]);
  const [graphQuery, setGraphQuery] = useState('');
  const [graphEntities, setGraphEntities] = useState<GraphEntityView[]>([]);
  const [playbooks, setPlaybooks] = useState<PlaybookView[]>([]);
  const [playbookFilter, setPlaybookFilter] = useState<'all' | 'active' | 'verified' | 'quarantined' | 'retired'>('all');
  const [forgetKind, setForgetKind] = useState<'memory_document' | 'profile_fact' | 'session'>('profile_fact');
  const [selectedForgetId, setSelectedForgetId] = useState('');
  const [loading, setLoading] = useState(false);
  const [busyKey, setBusyKey] = useState<string | null>(null);
  const [notice, setNotice] = useState<{ kind: 'success' | 'danger'; text: string } | null>(null);

  const loadProfile = useCallback(async () => {
    setLoading(true);
    try {
      const res = await client
        .executeOperation('profile.review', { input: {} })
        .catch(() => client.executeOperation('profile.list', { input: {} }));
      setProfileFacts(parseProfileFacts(res.data));
    } catch {
      setProfileFacts([]);
    } finally {
      setLoading(false);
    }
  }, [client]);

  const loadPlaybooks = useCallback(async () => {
    setLoading(true);
    try {
      const input = playbookFilter === 'all' ? {} : { status: playbookFilter };
      const res = await client.executeOperation('memory.playbooks-list', { input });
      setPlaybooks(parsePlaybooks(res.data));
    } catch {
      setPlaybooks([]);
    } finally {
      setLoading(false);
    }
  }, [client, playbookFilter]);

  useEffect(() => {
    if (subTab === 'search_profile' || subTab === 'vault') {
      void loadProfile();
    } else if (subTab === 'playbooks') {
      void loadPlaybooks();
    }
  }, [subTab, loadProfile, loadPlaybooks]);

  const handleSearchMemory = async () => {
    const q = memoryQuery.trim();
    if (!q) return;
    setNotice(null);
    setBusyKey('mem-search');
    try {
      const res = await client.executeOperation('memory.search', { input: { query: q, limit: 20 } });
      setMemories(parseMemoryEntries(res.data));
    } catch (err) {
      setNotice({ kind: 'danger', text: err instanceof Error ? err.message : 'Memory search failed.' });
    } finally {
      setBusyKey(null);
    }
  };

  const handleForgetMemory = async (id: string) => {
    setNotice(null);
    setBusyKey(`mem-forget:${id}`);
    try {
      await client.executeUnlockedOperation('memory.forget', { id }, { deviceId });
      setMemories((prev) => prev.filter((m) => m.id !== id));
      setNotice({ kind: 'success', text: 'Memory entry forgotten.' });
    } catch (err) {
      setNotice({ kind: 'danger', text: err instanceof Error ? err.message : 'Failed to forget memory.' });
    } finally {
      setBusyKey(null);
    }
  };

  const handleProfileAction = async (fact: ProfileFactView, op: 'profile.accept' | 'profile.reject' | 'profile.forget') => {
    setNotice(null);
    setBusyKey(`profile:${fact.id}`);
    try {
      if (op === 'profile.accept' || op === 'profile.forget') {
        await client.executeUnlockedOperation(op, { id: fact.id }, { deviceId });
      } else {
        await client.executeOperation(op, { input: { id: fact.id } });
      }
      setNotice({ kind: 'success', text: `Updated profile fact "${fact.key}".` });
      await loadProfile();
    } catch (err) {
      setNotice({ kind: 'danger', text: err instanceof Error ? err.message : 'Profile action failed.' });
    } finally {
      setBusyKey(null);
    }
  };

  const handleSearchGraph = async () => {
    const q = graphQuery.trim();
    if (!q) return;
    setNotice(null);
    setBusyKey('graph-search');
    try {
      const res = await client.executeOperation('memory.graph-search', { input: { query: q, limit: 25 } });
      setGraphEntities(parseGraphEntities(res.data));
    } catch (err) {
      setNotice({ kind: 'danger', text: err instanceof Error ? err.message : 'Graph search failed.' });
    } finally {
      setBusyKey(null);
    }
  };

  const handleConsolidate = async () => {
    setNotice(null);
    setBusyKey('consolidate');
    try {
      await client.executeOperation('memory.consolidate', { input: {} });
      setNotice({ kind: 'success', text: 'Memory consolidation started.' });
    } catch (err) {
      setNotice({ kind: 'danger', text: err instanceof Error ? err.message : 'Consolidation failed.' });
    } finally {
      setBusyKey(null);
    }
  };

  const handleRebuildGraph = async () => {
    setNotice(null);
    setBusyKey('graph-rebuild');
    try {
      await client.executeUnlockedOperation('memory.graph-rebuild', {}, { deviceId });
      setNotice({ kind: 'success', text: 'Knowledge graph rebuild completed.' });
    } catch (err) {
      setNotice({ kind: 'danger', text: err instanceof Error ? err.message : 'Knowledge graph rebuild failed.' });
    } finally {
      setBusyKey(null);
    }
  };

  const handlePlaybookAction = async (pb: PlaybookView, op: 'memory.playbooks-approve' | 'memory.playbooks-retire') => {
    setNotice(null);
    setBusyKey(`pb:${pb.id}`);
    try {
      await client.executeUnlockedOperation(op, { id: pb.id }, { deviceId });
      setNotice({ kind: 'success', text: `${op.endsWith('approve') ? 'Approved' : 'Retired'} playbook "${pb.title}".` });
      await loadPlaybooks();
    } catch (err) {
      setNotice({ kind: 'danger', text: err instanceof Error ? err.message : 'Playbook update failed.' });
    } finally {
      setBusyKey(null);
    }
  };

  const handleCryptographicForget = async () => {
    if (!selectedForgetId) return;
    setNotice(null);
    setBusyKey('archive-forget');
    try {
      await client.executeUnlockedOperation(
        'archive.forget',
        { target_kind: forgetKind, target_id: selectedForgetId },
        { deviceId },
      );
      setNotice({ kind: 'success', text: 'Cryptographic erasure recorded in sovereign vault.' });
      setSelectedForgetId('');
    } catch (err) {
      setNotice({ kind: 'danger', text: err instanceof Error ? err.message : 'Cryptographic forget failed.' });
    } finally {
      setBusyKey(null);
    }
  };

  const handleRebuildDerivedIndices = async () => {
    setNotice(null);
    setBusyKey('rebuild-indices');
    try {
      await client.executeUnlockedOperation('archive.rebuild-indices', {}, { deviceId });
      setNotice({ kind: 'success', text: 'Rebuilt derived memory and search indices.' });
    } catch (err) {
      setNotice({ kind: 'danger', text: err instanceof Error ? err.message : 'Index rebuild failed.' });
    } finally {
      setBusyKey(null);
    }
  };

  const forgetCandidates =
    forgetKind === 'memory_document'
      ? memories.map((m) => ({ id: m.id, label: m.content.slice(0, 72) || m.id }))
      : profileFacts.map((f) => ({ id: f.id, label: `${f.key}: ${f.value}`.slice(0, 72) }));

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 14 }} data-testid="ops-memory-vault-panel">
      <div className="segmented" role="tablist" aria-label="Memory and Vault views">
        <button type="button" role="tab" className="segmented-btn" aria-selected={subTab === 'search_profile'} onClick={() => setSubTab('search_profile')}>
          Search &amp; Profile
        </button>
        <button type="button" role="tab" className="segmented-btn" aria-selected={subTab === 'graph'} onClick={() => setSubTab('graph')}>
          Knowledge Graph
        </button>
        <button type="button" role="tab" className="segmented-btn" aria-selected={subTab === 'playbooks'} onClick={() => setSubTab('playbooks')}>
          Playbooks
        </button>
        <button type="button" role="tab" className="segmented-btn" aria-selected={subTab === 'vault'} onClick={() => setSubTab('vault')}>
          Sovereign Vault
        </button>
      </div>

      {notice && (
        <div className={`banner ${notice.kind === 'danger' ? 'banner-danger' : 'banner-success'}`} role="status">
          <span>{notice.text}</span>
          <button type="button" className="btn btn-ghost btn-sm" onClick={() => setNotice(null)}>
            Dismiss
          </button>
        </div>
      )}

      {subTab === 'search_profile' && (
        <div style={{ display: 'flex', flexDirection: 'column', gap: 14 }}>
          <div className="card">
            <h3 className="card-title">Search Long-Term Memory</h3>
            <div className="row-actions">
              <input
                className="input input-sm"
                aria-label="Search memory"
                placeholder="Search remembered notes, decisions, or preferences..."
                value={memoryQuery}
                onChange={(e) => setMemoryQuery(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === 'Enter') void handleSearchMemory();
                }}
              />
              <button
                type="button"
                className="btn btn-primary btn-sm"
                disabled={busyKey !== null || !memoryQuery.trim()}
                onClick={() => void handleSearchMemory()}
              >
                Search
              </button>
            </div>
            {memories.length === 0 ? (
              <p className="card-subtitle">Enter a topic above to inspect or forget remembered items.</p>
            ) : (
              memories.map((entry) => (
                <div key={entry.id} className="card card-compact">
                  <div className="card-header">
                    <span className="badge">{entry.kind}</span>
                    <button
                      type="button"
                      className="btn btn-danger btn-sm"
                      disabled={busyKey !== null}
                      onClick={() => void handleForgetMemory(entry.id)}
                    >
                      <TrashIcon size={13} />
                      <span>Forget</span>
                    </button>
                  </div>
                  <p style={{ margin: 0, fontSize: 13 }}>{entry.content}</p>
                </div>
              ))
            )}
          </div>

          <div className="card">
            <div className="card-header">
              <div>
                <h3 className="card-title">Profile Facts ({profileFacts.length})</h3>
                <p className="card-subtitle">Review facts Aura learned about your preferences and workflows.</p>
              </div>
              <button type="button" className="btn btn-sm" onClick={() => void loadProfile()} disabled={loading}>
                <RefreshIcon size={14} />
                <span>Refresh</span>
              </button>
            </div>
            {profileFacts.length === 0 ? (
              <p className="card-subtitle">No profile facts pending review.</p>
            ) : (
              profileFacts.map((fact) => (
                <div key={fact.id} className="card card-compact" data-testid={`profile-fact-${fact.id}`}>
                  <div className="card-header">
                    <div>
                      <strong>{fact.key}</strong>: {fact.value}
                      <div className="field-hint">
                        Status: {fact.status}
                        {fact.conflict ? ' · Needs review' : ''}
                      </div>
                    </div>
                    <div className="row-actions">
                      <button
                        type="button"
                        className="btn btn-primary btn-sm"
                        disabled={busyKey !== null}
                        onClick={() => void handleProfileAction(fact, 'profile.accept')}
                      >
                        Accept
                      </button>
                      <button
                        type="button"
                        className="btn btn-sm"
                        disabled={busyKey !== null}
                        onClick={() => void handleProfileAction(fact, 'profile.reject')}
                      >
                        Reject
                      </button>
                      <button
                        type="button"
                        className="btn btn-danger btn-sm"
                        disabled={busyKey !== null}
                        onClick={() => void handleProfileAction(fact, 'profile.forget')}
                      >
                        Forget
                      </button>
                    </div>
                  </div>
                </div>
              ))
            )}
          </div>
        </div>
      )}

      {subTab === 'graph' && (
        <div className="card">
          <div className="card-header">
            <div>
              <h3 className="card-title">Knowledge Graph</h3>
              <p className="card-subtitle">Explore linked entities, run memory consolidation, or rebuild graph indices.</p>
            </div>
            <div className="row-actions">
              <button type="button" className="btn btn-sm" disabled={busyKey !== null} onClick={() => void handleConsolidate()}>
                Consolidate Now
              </button>
              <button type="button" className="btn btn-sm" disabled={busyKey !== null} onClick={() => void handleRebuildGraph()}>
                Rebuild Graph
              </button>
            </div>
          </div>
          <div className="row-actions">
            <input
              className="input input-sm"
              aria-label="Search knowledge graph"
              placeholder="Search people, projects, or concepts..."
              value={graphQuery}
              onChange={(e) => setGraphQuery(e.target.value)}
            />
            <button
              type="button"
              className="btn btn-primary btn-sm"
              disabled={busyKey !== null || !graphQuery.trim()}
              onClick={() => void handleSearchGraph()}
            >
              Search Graph
            </button>
          </div>
          {graphEntities.length === 0 ? (
            <p className="card-subtitle">Search for an entity to inspect its relationships in your knowledge graph.</p>
          ) : (
            graphEntities.map((ent) => (
              <div key={ent.id} className="card card-compact">
                <div className="row-actions">
                  <strong>{ent.label}</strong>
                  <span className="badge">{ent.kind}</span>
                </div>
                {ent.summary && <div className="field-hint">{ent.summary}</div>}
              </div>
            ))
          )}
        </div>
      )}

      {subTab === 'playbooks' && (
        <div className="card">
          <div className="card-header">
            <div>
              <h3 className="card-title">Learned Playbooks ({playbooks.length})</h3>
              <p className="card-subtitle">Approve reusable procedures Aura distilled from successful runs, or retire outdated ones.</p>
            </div>
            <select
              className="select select-sm"
              aria-label="Filter playbooks"
              value={playbookFilter}
              onChange={(e) =>
                setPlaybookFilter(e.target.value as 'all' | 'active' | 'verified' | 'quarantined' | 'retired')
              }
            >
              <option value="all">All</option>
              <option value="active">Active</option>
              <option value="verified">Verified</option>
              <option value="quarantined">Quarantined</option>
              <option value="retired">Retired</option>
            </select>
          </div>
          {playbooks.length === 0 ? (
            <p className="card-subtitle">No playbooks recorded for this filter yet.</p>
          ) : (
            playbooks.map((pb) => (
              <div key={pb.id} className="card card-compact">
                <div className="card-header">
                  <div>
                    <strong>{pb.title}</strong>
                    {pb.summary && <div className="field-hint">{pb.summary}</div>}
                  </div>
                  <div className="row-actions">
                    <span className="badge">{pb.status}</span>
                    {pb.status.toLowerCase() !== 'active' && (
                      <button
                        type="button"
                        className="btn btn-primary btn-sm"
                        disabled={busyKey !== null}
                        onClick={() => void handlePlaybookAction(pb, 'memory.playbooks-approve')}
                      >
                        Approve
                      </button>
                    )}
                    {pb.status.toLowerCase() !== 'retired' && (
                      <button
                        type="button"
                        className="btn btn-danger btn-sm"
                        disabled={busyKey !== null}
                        onClick={() => void handlePlaybookAction(pb, 'memory.playbooks-retire')}
                      >
                        Retire
                      </button>
                    )}
                  </div>
                </div>
              </div>
            ))
          )}
        </div>
      )}

      {subTab === 'vault' && (
        <div className="card">
          <div className="card-header">
            <div>
              <h3 className="card-title">Sovereign Archive &amp; Erasure</h3>
              <p className="card-subtitle">
                Cryptographically erase selected records from Aura&apos;s archive and rebuild derived search indices.
              </p>
            </div>
            <button
              type="button"
              className="btn btn-sm"
              disabled={busyKey !== null}
              onClick={() => void handleRebuildDerivedIndices()}
            >
              Rebuild Derived Indices
            </button>
          </div>
          <div className="row-actions" style={{ flexWrap: 'wrap' }}>
            <select
              className="select select-sm"
              aria-label="Target record type"
              value={forgetKind}
              onChange={(e) => {
                setForgetKind(e.target.value as 'memory_document' | 'profile_fact' | 'session');
                setSelectedForgetId('');
              }}
            >
              <option value="profile_fact">Profile Fact</option>
              <option value="memory_document">Searched Memory</option>
            </select>
            <select
              className="select select-sm"
              aria-label="Select item to erase"
              value={selectedForgetId}
              onChange={(e) => setSelectedForgetId(e.target.value)}
            >
              <option value="">Select an item…</option>
              {forgetCandidates.map((cand) => (
                <option key={cand.id} value={cand.id}>
                  {cand.label}
                </option>
              ))}
            </select>
            <button
              type="button"
              className="btn btn-danger btn-sm"
              disabled={busyKey !== null || !selectedForgetId}
              onClick={() => void handleCryptographicForget()}
            >
              Cryptographic Forget
            </button>
          </div>
          {forgetCandidates.length === 0 && (
            <p className="field-hint">
              Search memories or load profile facts in the &quot;Search &amp; Profile&quot; tab to pick an item for erasure.
            </p>
          )}
        </div>
      )}
    </div>
  );
}
