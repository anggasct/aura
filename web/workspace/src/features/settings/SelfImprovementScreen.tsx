import { useMemo, useState } from 'react';
import type { ConfigDocumentResponse, JsonSchemaNode, PatchPlan, SecretMeta } from '../../api/types';
import { FingerprintIcon, ShieldLockIcon, SparklesIcon } from '../../components/Icons';
import { PhaseProgress } from '../../components/PhaseProgress';
import {
  SchemaFormRenderer,
  buildMinimalMergePatch,
  extractBroadcastAliasOptions,
  extractModelRouteOptions,
} from '../../components/SchemaFormRenderer';

interface SelfImprovementScreenProps {
  doc: ConfigDocumentResponse;
  schema: JsonSchemaNode | null;
  secrets: SecretMeta[];
  onValidatePatch: (patch: Record<string, unknown>) => Promise<PatchPlan>;
  onApplyPatch: (patch: Record<string, unknown>, reason: string) => Promise<boolean | void>;
  onOpenSecretMigration?: () => void;
}

type StandardZoneLevel = 'off' | 'propose_only' | 'build_and_approve' | 'auto_if_proven';
type ConfigZoneLevel = 'off' | 'propose_only';

const STANDARD_ZONE_OPTIONS: Array<{ value: StandardZoneLevel; label: string }> = [
  { value: 'off', label: 'Off' },
  { value: 'propose_only', label: 'Propose Only' },
  { value: 'build_and_approve', label: 'Build & Approve' },
  { value: 'auto_if_proven', label: 'Auto If Proven' },
];

const CONFIG_ZONE_OPTIONS: Array<{ value: ConfigZoneLevel; label: string }> = [
  { value: 'off', label: 'Off' },
  { value: 'propose_only', label: 'Propose Only' },
];

const ZONE_DESCRIPTIONS: Record<string, { label: string; help: string; capped?: boolean }> = {
  skills: {
    label: 'Skills Zone',
    help: 'Autonomy level for creating and updating reusable skills.',
  },
  routines: {
    label: 'Routines Zone',
    help: 'Autonomy level for creating and updating workflow routines.',
  },
  instructions: {
    label: 'Instructions Zone',
    help: 'Autonomy level for persona instruction overlays.',
  },
  curation: {
    label: 'Curation Zone',
    help: 'Autonomy level for retiring stale skills and routines.',
  },
  configuration: {
    label: 'Configuration Zone',
    help: 'Autonomy level for config patch proposals (hard-capped at propose_only).',
    capped: true,
  },
};

export function SelfImprovementScreen({
  doc,
  schema,
  secrets,
  onValidatePatch,
  onApplyPatch,
  onOpenSecretMigration,
}: SelfImprovementScreenProps) {
  const initialSI = (doc.config.self_improvement as Record<string, unknown> | undefined) || {};
  const initialZones = (initialSI.zones as Record<string, string> | undefined) || {};
  const initialLimitations = (doc.config.limitations as Record<string, unknown> | undefined) || {};

  const [enabled, setEnabled] = useState(Boolean(initialSI.enabled));
  const [cycleInterval, setCycleInterval] = useState(String(initialSI.cycle_interval || '24h'));
  const [curationInterval, setCurationInterval] = useState(String(initialSI.curation_interval || '168h'));
  const [passInterval, setPassInterval] = useState(String(initialSI.pass_interval || '5m'));
  const [approvalTtl, setApprovalTtl] = useState(String(initialSI.approval_ttl || '72h'));
  const [logRetention, setLogRetention] = useState(String(initialSI.log_retention || '720h'));
  const [maxProposals, setMaxProposals] = useState(
    String(typeof initialSI.max_proposals_per_cycle === 'number' ? initialSI.max_proposals_per_cycle : 2),
  );
  const [budgetUsd, setBudgetUsd] = useState(
    String(
      typeof initialSI.per_proposal_budget_micros === 'number'
        ? Number((initialSI.per_proposal_budget_micros / 1_000_000).toFixed(4))
        : 0.5,
    ),
  );
  const [staleSkillDays, setStaleSkillDays] = useState(
    String(typeof initialSI.stale_skill_days === 'number' ? initialSI.stale_skill_days : 30),
  );
  const [staleRoutineDays, setStaleRoutineDays] = useState(
    String(typeof initialSI.stale_routine_days === 'number' ? initialSI.stale_routine_days : 30),
  );
  const [rejectCooldown, setRejectCooldown] = useState(
    String(typeof initialSI.reject_cooldown_occurrences === 'number' ? initialSI.reject_cooldown_occurrences : 3),
  );
  const [proposerRoute, setProposerRoute] = useState(String(initialSI.proposer_model_route || ''));
  const [reviewerRoute, setReviewerRoute] = useState(String(initialSI.reviewer_model_route || ''));
  const [destinationAlias, setDestinationAlias] = useState(String(initialSI.destination_alias || ''));
  const [benchmarkGate, setBenchmarkGate] = useState(
    typeof initialSI.benchmark_gate_enabled === 'boolean' ? initialSI.benchmark_gate_enabled : true,
  );
  const [zones, setZones] = useState<{
    skills: StandardZoneLevel;
    routines: StandardZoneLevel;
    instructions: StandardZoneLevel;
    curation: StandardZoneLevel;
    configuration: ConfigZoneLevel;
  }>({
    skills: (initialZones.skills as StandardZoneLevel) || 'propose_only',
    routines: (initialZones.routines as StandardZoneLevel) || 'propose_only',
    instructions: (initialZones.instructions as StandardZoneLevel) || 'propose_only',
    curation: (initialZones.curation as StandardZoneLevel) || 'propose_only',
    configuration: initialZones.configuration === 'propose_only' ? 'propose_only' : 'off',
  });

  const [limitationsDraft, setLimitationsDraft] = useState<unknown>(initialLimitations);
  const [plan, setPlan] = useState<PatchPlan | null>(null);
  const [phase, setPhase] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);

  const modelRoutes = useMemo(() => extractModelRouteOptions(doc.config), [doc.config]);
  const broadcastAliases = useMemo(() => extractBroadcastAliasOptions(doc.config), [doc.config]);
  const limitationsSchema = schema?.properties?.limitations;

  const proposedSI = useMemo<Record<string, unknown>>(
    () => ({
      enabled,
      cycle_interval: cycleInterval.trim(),
      curation_interval: curationInterval.trim(),
      pass_interval: passInterval.trim(),
      approval_ttl: approvalTtl.trim(),
      log_retention: logRetention.trim(),
      max_proposals_per_cycle: Math.min(5, Math.max(1, Number.parseInt(maxProposals, 10) || 1)),
      per_proposal_budget_micros: Math.min(
        5_000_000,
        Math.max(50_000, Math.round((Number.parseFloat(budgetUsd) || 0.05) * 1_000_000)),
      ),
      stale_skill_days: Math.min(365, Math.max(7, Number.parseInt(staleSkillDays, 10) || 30)),
      stale_routine_days: Math.min(365, Math.max(7, Number.parseInt(staleRoutineDays, 10) || 30)),
      reject_cooldown_occurrences: Math.min(1000, Math.max(1, Number.parseInt(rejectCooldown, 10) || 3)),
      proposer_model_route: proposerRoute.trim(),
      reviewer_model_route: reviewerRoute.trim(),
      destination_alias: destinationAlias.trim(),
      benchmark_gate_enabled: benchmarkGate,
      zones: {
        skills: zones.skills,
        routines: zones.routines,
        instructions: zones.instructions,
        curation: zones.curation,
        configuration: zones.configuration,
      },
    }),
    [
      enabled,
      cycleInterval,
      curationInterval,
      passInterval,
      approvalTtl,
      logRetention,
      maxProposals,
      budgetUsd,
      staleSkillDays,
      staleRoutineDays,
      rejectCooldown,
      proposerRoute,
      reviewerRoute,
      destinationAlias,
      benchmarkGate,
      zones,
    ],
  );

  const buildPatch = (): Record<string, unknown> => {
    const patch: Record<string, unknown> = {};
    const siDiff = buildMinimalMergePatch(initialSI, proposedSI);
    if (siDiff !== undefined) {
      patch.self_improvement = siDiff;
    } else {
      patch.self_improvement = proposedSI;
    }
    const limDiff = buildMinimalMergePatch(initialLimitations, limitationsDraft);
    if (limDiff !== undefined) {
      patch.limitations = limDiff;
    }
    return patch;
  };

  const handlePreview = async () => {
    setError(null);
    setPlan(null);
    setPhase('Validating Self-Improvement policy and guardrails');
    try {
      const res = await onValidatePatch(buildPatch());
      setPlan(res);
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Validation failed');
    } finally {
      setPhase(null);
    }
  };

  const handleSave = async () => {
    setError(null);
    setPhase('Validating → Applying Self-Improvement policy → Live hot-reload');
    try {
      await onApplyPatch(buildPatch(), 'update self-improvement policy and zone autonomy');
      setPlan(null);
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to save Self-Improvement settings');
    } finally {
      setPhase(null);
    }
  };

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 18 }} data-testid="self-improvement-screen">
      <div className="card">
        <div className="card-header">
          <div className="row-actions">
            <SparklesIcon size={18} />
            <div>
              <h1 className="card-title">Self-Improvement</h1>
              <p className="card-subtitle">
                Configure autonomous skill/routine proposals, benchmark gating, and per-zone autonomy with live
                hot-reload.
              </p>
            </div>
          </div>
          <div className="row-actions">
            <span className="badge badge-success">Live Hot-Reload · Tier 1</span>
            <span className="badge badge-warn">
              <FingerprintIcon size={12} /> Passkey on Widening
            </span>
          </div>
        </div>

        {phase && <PhaseProgress label={phase} />}
        {error && (
          <div className="banner banner-danger" role="alert">
            <span>{error}</span>
          </div>
        )}

        <div className="toggle-row">
          <div>
            <strong>Enable Self-Improvement Engine</strong>
            <div className="field-hint">
              Runs scheduled improvement and curation cycles. Enabling triggers Passkey confirmation.
            </div>
          </div>
          <button
            type="button"
            role="switch"
            aria-checked={enabled}
            aria-label="Enable Self-Improvement"
            className="switch"
            onClick={() => setEnabled((v) => !v)}
          >
            <span className="switch-thumb" />
          </button>
        </div>

        <div className="toggle-row">
          <div>
            <strong>Benchmark Gate</strong>
            <div className="field-hint">
              Requires benchmark verification before promoting proposals. Disabling requires Passkey confirmation.
            </div>
          </div>
          <button
            type="button"
            role="switch"
            aria-checked={benchmarkGate}
            aria-label="Enable Benchmark Gate"
            className="switch"
            onClick={() => setBenchmarkGate((v) => !v)}
          >
            <span className="switch-thumb" />
          </button>
        </div>

        <div className="card card-compact" style={{ background: 'var(--bg-subtle)' }}>
          <div className="row-actions" style={{ justifyContent: 'space-between', flexWrap: 'wrap' }}>
            <strong style={{ fontSize: 14 }}>Per-Zone Autonomy Levels</strong>
            <span className="badge badge-warn">
              <ShieldLockIcon size={12} /> Configuration hard-capped at Propose Only
            </span>
          </div>

          {(['skills', 'routines', 'instructions', 'curation'] as const).map((zoneKey) => {
            const meta = ZONE_DESCRIPTIONS[zoneKey];
            return (
              <div key={zoneKey} className="field" data-testid={`si-zone-${zoneKey}`}>
                <span className="field-label">{meta.label}</span>
                <div className="row-actions" role="group" aria-label={meta.label} style={{ flexWrap: 'wrap', gap: 6 }}>
                  {STANDARD_ZONE_OPTIONS.map((opt) => {
                    const active = zones[zoneKey] === opt.value;
                    return (
                      <button
                        key={opt.value}
                        type="button"
                        aria-pressed={active}
                        className={`btn btn-sm ${active ? 'btn-primary' : ''}`}
                        onClick={() => setZones((prev) => ({ ...prev, [zoneKey]: opt.value }))}
                      >
                        {opt.label}
                      </button>
                    );
                  })}
                </div>
                <div className="field-hint">{meta.help}</div>
              </div>
            );
          })}

          <div className="field" data-testid="si-zone-configuration">
            <span className="field-label">{ZONE_DESCRIPTIONS.configuration.label}</span>
            <div
              className="row-actions"
              role="group"
              aria-label={ZONE_DESCRIPTIONS.configuration.label}
              style={{ flexWrap: 'wrap', gap: 6 }}
            >
              {CONFIG_ZONE_OPTIONS.map((opt) => {
                const active = zones.configuration === opt.value;
                return (
                  <button
                    key={opt.value}
                    type="button"
                    aria-pressed={active}
                    className={`btn btn-sm ${active ? 'btn-primary' : ''}`}
                    onClick={() => setZones((prev) => ({ ...prev, configuration: opt.value }))}
                  >
                    {opt.label}
                  </button>
                );
              })}
            </div>
            <div className="field-hint">{ZONE_DESCRIPTIONS.configuration.help}</div>
          </div>
        </div>

        <div className="grid-2">
          <div className="field">
            <label className="field-label" htmlFor="si-cycle-interval">
              Cycle Interval
            </label>
            <input
              id="si-cycle-interval"
              className="input mono"
              value={cycleInterval}
              onChange={(e) => setCycleInterval(e.target.value)}
            />
          </div>
          <div className="field">
            <label className="field-label" htmlFor="si-curation-interval">
              Curation Interval
            </label>
            <input
              id="si-curation-interval"
              className="input mono"
              value={curationInterval}
              onChange={(e) => setCurationInterval(e.target.value)}
            />
          </div>
          <div className="field">
            <label className="field-label" htmlFor="si-pass-interval">
              Pass Interval
            </label>
            <input
              id="si-pass-interval"
              className="input mono"
              value={passInterval}
              onChange={(e) => setPassInterval(e.target.value)}
            />
          </div>
          <div className="field">
            <label className="field-label" htmlFor="si-approval-ttl">
              Approval TTL
            </label>
            <input
              id="si-approval-ttl"
              className="input mono"
              value={approvalTtl}
              onChange={(e) => setApprovalTtl(e.target.value)}
            />
          </div>
          <div className="field">
            <label className="field-label" htmlFor="si-max-proposals">
              Max Proposals / Cycle (1..5)
            </label>
            <input
              id="si-max-proposals"
              type="number"
              min={1}
              max={5}
              className="input mono"
              value={maxProposals}
              onChange={(e) => setMaxProposals(e.target.value)}
            />
          </div>
          <div className="field">
            <label className="field-label" htmlFor="si-proposal-budget">
              Per-Proposal Budget (USD, $0.05..$5.00)
            </label>
            <input
              id="si-proposal-budget"
              type="number"
              step="0.05"
              min={0.05}
              max={5}
              className="input mono"
              value={budgetUsd}
              onChange={(e) => setBudgetUsd(e.target.value)}
            />
          </div>
          <div className="field">
            <label className="field-label" htmlFor="si-proposer-route">
              Proposer Model Route
            </label>
            <select
              id="si-proposer-route"
              className="select mono"
              value={proposerRoute}
              onChange={(e) => setProposerRoute(e.target.value)}
            >
              <option value="">Default route</option>
              {Array.from(new Set([...modelRoutes, ...(proposerRoute ? [proposerRoute] : [])])).map((r) => (
                <option key={r} value={r}>
                  {r}
                </option>
              ))}
            </select>
          </div>
          <div className="field">
            <label className="field-label" htmlFor="si-reviewer-route">
              Reviewer Model Route
            </label>
            <select
              id="si-reviewer-route"
              className="select mono"
              value={reviewerRoute}
              onChange={(e) => setReviewerRoute(e.target.value)}
            >
              <option value="">Default route</option>
              {Array.from(new Set([...modelRoutes, ...(reviewerRoute ? [reviewerRoute] : [])])).map((r) => (
                <option key={r} value={r}>
                  {r}
                </option>
              ))}
            </select>
          </div>
          <div className="field">
            <label className="field-label" htmlFor="si-destination-alias">
              Destination Broadcast Alias
            </label>
            {broadcastAliases.length > 0 ? (
              <select
                id="si-destination-alias"
                className="select mono"
                value={destinationAlias}
                onChange={(e) => setDestinationAlias(e.target.value)}
              >
                <option value="">Default destination</option>
                {Array.from(new Set([...broadcastAliases, ...(destinationAlias ? [destinationAlias] : [])])).map((a) => (
                  <option key={a} value={a}>
                    {a}
                  </option>
                ))}
              </select>
            ) : (
              <input
                id="si-destination-alias"
                className="input mono"
                value={destinationAlias}
                onChange={(e) => setDestinationAlias(e.target.value)}
                placeholder="primary_chat"
              />
            )}
          </div>
          <div className="field">
            <label className="field-label" htmlFor="si-log-retention">
              Log Retention
            </label>
            <input
              id="si-log-retention"
              className="input mono"
              value={logRetention}
              onChange={(e) => setLogRetention(e.target.value)}
            />
          </div>
          <div className="field">
            <label className="field-label" htmlFor="si-stale-skill-days">
              Stale Skill Days (7..365)
            </label>
            <input
              id="si-stale-skill-days"
              type="number"
              min={7}
              max={365}
              className="input mono"
              value={staleSkillDays}
              onChange={(e) => setStaleSkillDays(e.target.value)}
            />
          </div>
          <div className="field">
            <label className="field-label" htmlFor="si-stale-routine-days">
              Stale Routine Days (7..365)
            </label>
            <input
              id="si-stale-routine-days"
              type="number"
              min={7}
              max={365}
              className="input mono"
              value={staleRoutineDays}
              onChange={(e) => setStaleRoutineDays(e.target.value)}
            />
          </div>
          <div className="field">
            <label className="field-label" htmlFor="si-reject-cooldown">
              Reject Cooldown Occurrences (1..1000)
            </label>
            <input
              id="si-reject-cooldown"
              type="number"
              min={1}
              max={1000}
              className="input mono"
              value={rejectCooldown}
              onChange={(e) => setRejectCooldown(e.target.value)}
            />
          </div>
        </div>

        <div className="row-actions" style={{ justifyContent: 'flex-end', flexWrap: 'wrap' }}>
          <button type="button" className="btn btn-sm" onClick={() => void handlePreview()} disabled={phase !== null}>
            Dry-Run Diff Preview
          </button>
          <button type="button" className="btn btn-primary" onClick={() => void handleSave()} disabled={phase !== null}>
            Save Self-Improvement Policy
          </button>
        </div>

        {plan && (
          <div className="diff-list" aria-label="Dry-run diff preview">
            <div className="row-actions">
              <span className={`badge ${plan.valid ? 'badge-success' : 'badge-danger'}`}>
                {plan.valid ? 'Valid' : 'Validation Failed'}
              </span>
              {plan.biometric_required && <span className="badge badge-warn">Passkey Required</span>}
            </div>
            {plan.diff.map((d) => (
              <div key={d.path} className="diff-row">
                <code className="mono" style={{ fontWeight: 600 }}>
                  {d.path}
                </code>
                <span className="mono" style={{ fontSize: 12 }}>
                  {JSON.stringify(d.before)} → {JSON.stringify(d.after)}
                </span>
              </div>
            ))}
          </div>
        )}
      </div>

      {limitationsSchema && (
        <div className="card">
          <div className="card-header">
            <div>
              <h2 className="card-title">Limitation Journal &amp; Evals</h2>
              <p className="card-subtitle">
                Controls observed failure capture feeding Self-Improvement proposals.
              </p>
            </div>
          </div>
          <SchemaFormRenderer
            schema={limitationsSchema}
            value={limitationsDraft}
            pointerPrefix="/limitations"
            provenance={doc.provenance}
            secrets={secrets}
            modelRoutes={modelRoutes}
            broadcastAliases={broadcastAliases}
            onChange={setLimitationsDraft}
            onOpenSecretMigration={onOpenSecretMigration}
          />
        </div>
      )}
    </div>
  );
}
