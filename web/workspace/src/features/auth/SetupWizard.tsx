import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { AuraApiError, DEFAULT_WEB_CAPABILITIES, type AuraWorkspaceClient } from '../../api/client';
import type {
  AICheckRequest,
  AICheckResponse,
  AILocalResponse,
  SetupFinishRequest,
  SetupProgressResponse,
  SetupStatusResponse,
  UnlockProof,
} from '../../api/types';
import {
  AlertTriangleIcon,
  AuraBrandMark,
  CheckCircleIcon,
  ClockBellIcon,
  CopyIcon,
  FolderIcon,
  GlobeIcon,
  KeyVaultIcon,
  PlusIcon,
  PuzzleIcon,
  RefreshIcon,
  ServerNodeIcon,
  SmartphoneIcon,
} from '../../components/Icons';
import { Button, ListRow, Skeleton } from '../../components/ui';
import { generateAndStoreDeviceKey } from '../../platform/crypto';
import { isPrivateOrLoopbackUrl } from '../../platform/probeDigest';
import {
  RESTART_LATE_MESSAGE,
  fetchCurrentBootId,
  probeServerBootId,
  waitForServerRestart,
} from '../../platform/restartWait';
import {
  computeAICheckUnlockPayloadSha256,
  computeSetupFinishUnlockPayloadSha256,
} from '../../platform/setupDigest';
import { setPasskeyHint } from './returnUrl';
import { createWebAuthnCredential, isWebAuthnSupported } from '../../platform/webauthn';
import {
  CUSTOM_PROTOCOL_OPTIONS,
  DEFAULT_DAILY_LIMIT_DOLLARS,
  MAX_DAILY_LIMIT_DOLLARS,
  MICROS_PER_DOLLAR,
  MIN_DAILY_LIMIT_DOLLARS,
  SETUP_PROVIDERS,
  describeAICheckProblem,
  detectBrowserDeviceName,
  detectDeviceTimeZone,
  extractSetupSecretFromInput,
  formatTimeZoneSummary,
  getCommonTimeZones,
  getProviderMeta,
  isFieldLocked,
  isModelSettingLocked,
  type ProblemAction,
  type SetupProviderId,
} from './setupConfig';

export type SetupInitialMode = 'auto' | 'desktop_choice' | 'resume_ai' | 'no_config_admin';
export type SetupReadyTarget = 'devices' | 'plugins' | 'projects' | 'security';

export interface SetupWizardProps {
  client: AuraWorkspaceClient;
  initialMode?: SetupInitialMode;
  initialProgress?: SetupProgressResponse | null;
  passkeyEnrolled?: boolean;
  onComplete: () => Promise<void>;
  onAlreadyClaimed: () => void;
  onOpenDesktopConnect?: () => void;
  onNavigateToTarget?: (target: SetupReadyTarget) => Promise<void> | void;
}

type WizardView =
  | 'loading'
  | 'desktop_choice'
  | 'desktop_starting'
  | 'desktop_start_failed'
  | 'step1'
  | 'link_needed'
  | 'already_claimed'
  | 'no_config_admin'
  | 'managed_file'
  | 'step2_choose'
  | 'step2_test'
  | 'step3_basics'
  | 'restarting'
  | 'step4_ready';

const AI_CHECK_TIMEOUT_MS = 200_000;
const LOCAL_POLL_INTERVAL_MS = 3_000;
const RATE_LIMIT_WAIT_SECONDS = 60;
const CONNECTION_RETRY_MS = 4_000;

function readInitialSecretFromUrl(): string {
  if (typeof window === 'undefined') return '';
  const params = new URLSearchParams(window.location.search);
  const fromQuery = params.get('token')?.trim() ?? '';
  let secret = fromQuery;
  if (!secret && window.location.hash) {
    const hashParams = new URLSearchParams(window.location.hash.replace(/^#/, ''));
    secret = hashParams.get('token')?.trim() ?? '';
  }
  if (fromQuery || (window.location.hash && window.location.hash.includes('token='))) {
    window.history.replaceState({}, '', '/setup');
  }
  return secret;
}

function isAbortError(err: unknown): boolean {
  if (err instanceof DOMException && err.name === 'AbortError') return true;
  if (err instanceof Error && (err.name === 'AbortError' || /cancelled|aborted/i.test(err.message))) {
    return true;
  }
  return false;
}

function isUserCancelledConfirmation(err: unknown): boolean {
  if (err instanceof DOMException && err.name === 'NotAllowedError') return true;
  if (err instanceof Error) {
    if (err.name === 'NotAllowedError' || err.name === 'AbortError') return true;
    if (/cancel|dismiss|denied by user|user presence|aborted/i.test(err.message)) return true;
  }
  return false;
}

function isNetworkFailure(err: unknown): boolean {
  if (err instanceof AuraApiError) return false;
  if (isAbortError(err)) return false;
  if (err instanceof TypeError) return true;
  if (err instanceof Error && /failed to fetch|network|unreachable|connection|econnrefused/i.test(err.message)) {
    return true;
  }
  return false;
}

function StepHeader({ step }: { step: 1 | 2 | 3 | 4 }) {
  return (
    <div className="setup-progress" aria-label={`Step ${step} of 4`}>
      <div className="setup-progress-label">Step {step} of 4</div>
      <div className="setup-progress-bars" aria-hidden="true">
        {[1, 2, 3, 4].map((n) => (
          <span
            key={n}
            className={n <= step ? 'setup-progress-segment setup-progress-segment-done' : 'setup-progress-segment'}
          />
        ))}
      </div>
    </div>
  );
}

function BrandBar() {
  return (
    <div className="setup-brand">
      <AuraBrandMark size={32} />
      <span className="setup-brand-name">Aura</span>
    </div>
  );
}

export function SetupWizard({
  client,
  initialMode = 'auto',
  initialProgress = null,
  passkeyEnrolled = false,
  onComplete,
  onAlreadyClaimed,
  onOpenDesktopConnect,
  onNavigateToTarget,
}: SetupWizardProps) {
  const isDesktop = client.bridge.mode === 'tauri';
  const computerPhrase = isDesktop ? 'this computer' : 'your computer';

  const [setupSecret, setSetupSecret] = useState<string>(() => readInitialSecretFromUrl());
  const setupSecretRef = useRef<string>(setupSecret);
  setupSecretRef.current = setupSecret;
  const [view, setView] = useState<WizardView>(() => {
    if (initialMode === 'desktop_choice' && isDesktop) return 'desktop_choice';
    if (initialMode === 'no_config_admin') return 'no_config_admin';
    if (initialMode === 'resume_ai' && initialProgress) {
      if (initialProgress.config_file || isModelSettingLocked(initialProgress.locked)) {
        return 'managed_file';
      }
      return initialProgress.needs_ai ? 'step2_choose' : 'step4_ready';
    }
    return 'loading';
  });

  const [status, setStatus] = useState<SetupStatusResponse | null>(null);
  const [progress, setProgress] = useState<SetupProgressResponse | null>(initialProgress);
  const [hasClaimedSession, setHasClaimedSession] = useState<boolean>(initialMode === 'resume_ai');
  const [passkeyRegistered, setPasskeyRegistered] = useState<boolean>(passkeyEnrolled);
  const [finishedWithoutPasskey, setFinishedWithoutPasskey] = useState<boolean>(false);
  const [passkeyCancelled, setPasskeyCancelled] = useState<boolean>(false);
  const [passkeySupported] = useState<boolean>(() => !isDesktop && isWebAuthnSupported());
  const [claiming, setClaiming] = useState<boolean>(false);
  const [enrollingReadyPasskey, setEnrollingReadyPasskey] = useState<boolean>(false);

  const [desktopChoice, setDesktopChoice] = useState<'local' | 'remote'>('local');
  const [desktopStartError, setDesktopStartError] = useState<string>('');

  const [showPasteLink, setShowPasteLink] = useState<boolean>(false);
  const [pastedLinkInput, setPastedLinkInput] = useState<string>('');
  const [copiedCommand, setCopiedCommand] = useState<boolean>(false);

  const [rateLimitSeconds, setRateLimitSeconds] = useState<number>(0);
  const [connectionLost, setConnectionLost] = useState<boolean>(false);
  const [step1Error, setStep1Error] = useState<string | null>(null);

  const [localInfo, setLocalInfo] = useState<AILocalResponse | null>(null);
  const [localLoading, setLocalLoading] = useState<boolean>(false);
  const [selectedProvider, setSelectedProvider] = useState<SetupProviderId | null>(null);
  const [userPickedProvider, setUserPickedProvider] = useState<boolean>(false);
  const [showMoreProviders, setShowMoreProviders] = useState<boolean>(false);
  const [apiKey, setApiKey] = useState<string>('');
  const [customProtocol, setCustomProtocol] = useState<string>('openai_chat_compat');
  const [customBaseUrl, setCustomBaseUrl] = useState<string>('');
  const [customModelId, setCustomModelId] = useState<string>('');
  const [checkingAI, setCheckingAI] = useState<boolean>(false);
  const [checkingLabel, setCheckingLabel] = useState<string>('');
  const [checkResult, setCheckResult] = useState<AICheckResponse | null>(null);
  const [selectedModel, setSelectedModel] = useState<string>('');
  const [showModelPicker, setShowModelPicker] = useState<boolean>(false);
  const [privateConfirmNeeded, setPrivateConfirmNeeded] = useState<boolean>(false);
  const [allowPrivateConfirmed, setAllowPrivateConfirmed] = useState<boolean>(false);
  const [step2Error, setStep2Error] = useState<string | null>(null);

  const [dailyLimitDollars, setDailyLimitDollars] = useState<number>(DEFAULT_DAILY_LIMIT_DOLLARS);
  const [editingLimit, setEditingLimit] = useState<boolean>(false);
  const [limitDraft, setLimitDraft] = useState<string>(String(DEFAULT_DAILY_LIMIT_DOLLARS));
  const [limitError, setLimitError] = useState<string | null>(null);

  const [ownerName, setOwnerName] = useState<string>(initialProgress?.owner_name ?? '');
  const [approvalMode, setApprovalMode] = useState<'auto_safe' | 'strict'>(
    initialProgress?.approval_mode === 'strict' ? 'strict' : 'auto_safe',
  );
  const [timeZone, setTimeZone] = useState<string>(
    () => initialProgress?.time_zone?.trim() || detectDeviceTimeZone(),
  );
  const [editingTimeZone, setEditingTimeZone] = useState<boolean>(false);
  const [finishing, setFinishing] = useState<boolean>(false);
  const [finishBanner, setFinishBanner] = useState<string | null>(null);
  const [finishError, setFinishError] = useState<string | null>(null);

  const [restartLate, setRestartLate] = useState<{ previousBootId: string | null } | null>(null);
  const [showManagedHelp, setShowManagedHelp] = useState<boolean>(false);

  const checkAbortRef = useRef<AbortController | null>(null);
  const restartAbortRef = useRef<AbortController | null>(null);
  const keyInputRef = useRef<HTMLInputElement | null>(null);
  const addressInputRef = useRef<HTMLInputElement | null>(null);
  const unmountedRef = useRef<boolean>(false);

  useEffect(() => {
    unmountedRef.current = false;
    return () => {
      unmountedRef.current = true;
      checkAbortRef.current?.abort();
      checkAbortRef.current = null;
      restartAbortRef.current?.abort();
      restartAbortRef.current = null;
    };
  }, []);

  const applyProgressAndRoute = useCallback(
    (prog: SetupProgressResponse, enrolled?: boolean) => {
      setProgress(prog);
      if (prog.owner_name) setOwnerName(prog.owner_name);
      if (prog.time_zone) setTimeZone(prog.time_zone);
      if (prog.approval_mode === 'strict' || prog.approval_mode === 'auto_safe') {
        setApprovalMode(prog.approval_mode);
      }
      if (enrolled !== undefined) {
        setPasskeyRegistered(enrolled);
      }
      if (!prog.needs_ai) {
        setView('step4_ready');
        return;
      }
      if (prog.config_file || isModelSettingLocked(prog.locked)) {
        setView('managed_file');
        return;
      }
      setView('step2_choose');
    },
    [],
  );

  const loadInitialState = useCallback(async () => {
    if (initialMode === 'desktop_choice' && isDesktop) {
      setView('desktop_choice');
      return;
    }
    if (initialMode === 'no_config_admin') {
      setView('no_config_admin');
      return;
    }
    if (initialMode === 'resume_ai' && initialProgress) {
      applyProgressAndRoute(initialProgress, passkeyEnrolled);
      return;
    }

    setConnectionLost(false);
    setStep1Error(null);
    setView('loading');

    try {
      const me = await client.getMe();
      if (unmountedRef.current) return;
      setHasClaimedSession(true);
      const hasConfigAdmin = Array.isArray(me.capabilities) && me.capabilities.includes('config_admin');
      if (!hasConfigAdmin) {
        setView('no_config_admin');
        return;
      }
      const prog = await client.getSetupProgress();
      if (unmountedRef.current) return;
      applyProgressAndRoute(prog, Boolean(me.passkey_enrolled));
      return;
    } catch (meErr) {
      if (unmountedRef.current) return;
      if (isNetworkFailure(meErr)) {
        setConnectionLost(true);
        setView('step1');
        return;
      }
    }

    if (isDesktop && client.bridge.listProfiles) {
      try {
        const profiles = await client.bridge.listProfiles();
        if (unmountedRef.current) return;
        if (profiles.length === 0) {
          setView('desktop_choice');
          return;
        }
      } catch {
      }
    }

    try {
      const res = await client.getSetupStatus();
      if (unmountedRef.current) return;
      setStatus(res);
      if (!res.unclaimed) {
        setView('already_claimed');
        return;
      }
      if (!isDesktop && !setupSecretRef.current.trim()) {
        setView('link_needed');
        return;
      }
      setView('step1');
    } catch (err) {
      if (unmountedRef.current) return;
      if (err instanceof AuraApiError) {
        if (err.status === 410 || err.code === 'setup_already_claimed') {
          setView('already_claimed');
          return;
        }
        if (err.status === 429 || err.code === 'rate_limited') {
          setRateLimitSeconds(RATE_LIMIT_WAIT_SECONDS);
          setView('step1');
          return;
        }
      }
      if (isNetworkFailure(err)) {
        setConnectionLost(true);
        setView('step1');
        return;
      }
      setStep1Error(err instanceof Error ? err.message : 'Unable to check setup status.');
      setView('step1');
    }
  }, [applyProgressAndRoute, client, initialMode, initialProgress, isDesktop, passkeyEnrolled]);

  useEffect(() => {
    if (
      (initialMode === 'desktop_choice' && isDesktop) ||
      initialMode === 'no_config_admin' ||
      (initialMode === 'resume_ai' && initialProgress)
    ) {
      return;
    }
    void loadInitialState();
  }, [initialMode, initialProgress, isDesktop, loadInitialState]);

  useEffect(() => {
    if (rateLimitSeconds <= 0) return;
    const timer = setTimeout(() => {
      setRateLimitSeconds((prev) => {
        if (prev <= 1) {
          if (view === 'step1' && !hasClaimedSession) {
            void loadInitialState();
          }
          return 0;
        }
        return prev - 1;
      });
    }, 1000);
    return () => clearTimeout(timer);
  }, [rateLimitSeconds, view, hasClaimedSession, loadInitialState]);

  useEffect(() => {
    if (!connectionLost) return;
    const timer = setTimeout(() => {
      if (view === 'step1' || view === 'loading') {
        void loadInitialState();
      } else {
        setConnectionLost(false);
      }
    }, CONNECTION_RETRY_MS);
    return () => clearTimeout(timer);
  }, [connectionLost, view, loadInitialState]);

  const pollLocalAI = useCallback(
    async (signal?: AbortSignal) => {
      try {
        const res = await client.getAILocal(signal);
        if (signal?.aborted || unmountedRef.current) return;
        setLocalInfo(res);
        setLocalLoading(false);
        setConnectionLost(false);
        if (res.state === 'running' && res.recommended && !userPickedProvider) {
          setSelectedProvider((curr) => curr ?? 'ollama');
        }
      } catch (err) {
        if (signal?.aborted || unmountedRef.current || isAbortError(err)) return;
        setLocalLoading(false);
        if (isNetworkFailure(err)) {
          setConnectionLost(true);
        }
      }
    },
    [client, userPickedProvider],
  );

  useEffect(() => {
    if (view !== 'step2_choose') return;
    const controller = new AbortController();
    if (!localInfo) {
      setLocalLoading(true);
    }
    void pollLocalAI(controller.signal);
    return () => {
      controller.abort();
    };
  }, [view, pollLocalAI, localInfo === null]);

  useEffect(() => {
    if (view !== 'step2_choose') return;
    if (localInfo?.state === 'running') return;
    const timer = setInterval(() => {
      void pollLocalAI();
    }, LOCAL_POLL_INTERVAL_MS);
    return () => clearInterval(timer);
  }, [view, localInfo?.state, pollLocalAI]);

  const handleDesktopLocalStart = useCallback(async () => {
    setDesktopStartError('');
    setView('desktop_starting');
    try {
      const profileId = 'local';
      if (client.bridge.upsertProfile) {
        await client.bridge.upsertProfile({
          id: profileId,
          name: 'This computer',
          mode: 'local',
          base_url: 'http://127.0.0.1:0',
        });
      }
      if (client.bridge.startLocalDaemon) {
        await client.bridge.startLocalDaemon({
          profile_id: profileId,
          bind_address: '127.0.0.1:0',
        });
      }
      if (client.bridge.switchProfile) {
        await client.bridge.switchProfile(profileId);
      }
      if (client.bridge.setupLocalDaemon) {
        await client.bridge.setupLocalDaemon({
          profile_id: profileId,
          device_name: detectBrowserDeviceName(true),
        });
      }
      if (unmountedRef.current) return;
      setHasClaimedSession(true);
      const prog = await client.getSetupProgress();
      if (unmountedRef.current) return;
      applyProgressAndRoute(prog, true);
    } catch (err) {
      if (unmountedRef.current) return;
      setDesktopStartError(err instanceof Error ? err.message : 'Unable to start Aura locally.');
      setView('desktop_start_failed');
    }
  }, [applyProgressAndRoute, client]);

  const enrollPasskeyNow = useCallback(async (): Promise<boolean> => {
    const creationOpts = await client.beginWebAuthnRegistration();
    const attestation = await createWebAuthnCredential(creationOpts);
    await client.finishWebAuthnRegistration(attestation);
    setPasskeyHint();
    setPasskeyRegistered(true);
    setFinishedWithoutPasskey(false);
    setPasskeyCancelled(false);
    return true;
  }, [client]);

  const handleStep1Continue = async () => {
    if (claiming || rateLimitSeconds > 0) return;
    setStep1Error(null);
    setConnectionLost(false);
    setPasskeyCancelled(false);
    setClaiming(true);
    try {
      if (!hasClaimedSession) {
        if (!isDesktop) {
          const trimmedSecret = setupSecret.trim();
          if (!trimmedSecret) {
            setView('link_needed');
            return;
          }
          const key = await generateAndStoreDeviceKey();
          const claimRes = await client.claimSetup({
            setup_token: trimmedSecret,
            device_name: detectBrowserDeviceName(false),
            platform: 'web',
            public_key_alg: key.alg,
            public_key_b64: key.publicKeyB64,
            requested_capabilities: [...DEFAULT_WEB_CAPABILITIES],
          });
          await client.exchangeWebSession(claimRes.credential);
          setSetupSecret('');
          setHasClaimedSession(true);
        } else {
          if (client.bridge.setupLocalDaemon) {
            const active = await client.bridge.getActiveProfile?.();
            await client.bridge.setupLocalDaemon({
              profile_id: active?.id || 'local',
              device_name: detectBrowserDeviceName(true),
            });
          }
          setHasClaimedSession(true);
        }
      }

      if (!isDesktop && passkeySupported) {
        try {
          await enrollPasskeyNow();
        } catch {
          if (unmountedRef.current) return;
          setPasskeyRegistered(false);
          setPasskeyCancelled(true);
          return;
        }
      } else if (!isDesktop && !passkeySupported) {
        setFinishedWithoutPasskey(true);
      }

      const prog = await client.getSetupProgress();
      if (unmountedRef.current) return;
      applyProgressAndRoute(prog, isDesktop ? true : passkeySupported);
    } catch (err) {
      if (unmountedRef.current) return;
      if (err instanceof AuraApiError) {
        if (err.status === 410 || err.code === 'setup_already_claimed') {
          setView('already_claimed');
          return;
        }
        if (err.status === 401 || err.code === 'setup_token_invalid' || err.code === 'setup_token_expired') {
          setSetupSecret('');
          setView('link_needed');
          return;
        }
        if (err.status === 429 || err.code === 'rate_limited') {
          setRateLimitSeconds(RATE_LIMIT_WAIT_SECONDS);
          return;
        }
        setStep1Error(err.message);
        return;
      }
      if (isNetworkFailure(err)) {
        setConnectionLost(true);
        return;
      }
      setStep1Error(err instanceof Error ? err.message : 'Could not finish this step.');
    } finally {
      if (!unmountedRef.current) {
        setClaiming(false);
      }
    }
  };

  const handleContinueWithoutPasskey = async () => {
    setPasskeyCancelled(false);
    setFinishedWithoutPasskey(true);
    setClaiming(true);
    try {
      const prog = await client.getSetupProgress();
      if (unmountedRef.current) return;
      applyProgressAndRoute(prog, false);
    } catch (err) {
      if (unmountedRef.current) return;
      if (isNetworkFailure(err)) {
        setConnectionLost(true);
      } else {
        setStep1Error(err instanceof Error ? err.message : 'Unable to continue setup.');
      }
    } finally {
      if (!unmountedRef.current) {
        setClaiming(false);
      }
    }
  };

  const handleApplyPastedLink = () => {
    const extracted = extractSetupSecretFromInput(pastedLinkInput);
    if (!extracted) return;
    setSetupSecret(extracted);
    setPastedLinkInput('');
    setShowPasteLink(false);
    setStep1Error(null);
    setView('step1');
  };

  const handleCopyLinkCommand = async () => {
    try {
      if (typeof navigator !== 'undefined' && navigator.clipboard?.writeText) {
        await navigator.clipboard.writeText('aura setup link');
      }
      setCopiedCommand(true);
      setTimeout(() => {
        if (!unmountedRef.current) setCopiedCommand(false);
      }, 2000);
    } catch {
    }
  };

  const fetchBaseRevision = useCallback(async (): Promise<number> => {
    try {
      const doc = await client.getConfig();
      if (typeof doc?.active_revision === 'number') {
        return doc.active_revision;
      }
    } catch {
    }
    return 0;
  }, [client]);

  const buildCheckRequestPayload = useCallback(
    (opts?: {
      modelOverride?: string;
      giveMoreRoom?: boolean;
      allowPrivate?: boolean;
      unlockProof?: UnlockProof;
    }): AICheckRequest => {
      const providerId = selectedProvider || 'ollama';
      const req: AICheckRequest = {
        provider: providerId,
      };
      if (providerId === 'custom') {
        req.protocol = customProtocol;
        req.base_url = customBaseUrl.trim();
      }
      if (providerId !== 'ollama' && apiKey.trim()) {
        req.api_key = apiKey.trim();
      }
      const modelToUse =
        opts?.modelOverride !== undefined
          ? opts.modelOverride
          : selectedModel || (providerId === 'custom' ? customModelId.trim() : '');
      if (modelToUse) {
        req.model = modelToUse;
      }
      if (providerId === 'ollama' && opts?.giveMoreRoom) {
        req.give_more_room = true;
      }
      if (opts?.allowPrivate) {
        req.allow_private_endpoint = true;
      }
      if (opts?.unlockProof) {
        req.unlock_proof = opts.unlockProof;
      }
      return req;
    },
    [apiKey, customBaseUrl, customModelId, customProtocol, selectedModel, selectedProvider],
  );

  const runAICheck = useCallback(
    async (opts?: {
      modelOverride?: string;
      giveMoreRoom?: boolean;
      withPrivateConfirm?: boolean;
      keepViewOnSuccess?: boolean;
    }): Promise<AICheckResponse | null> => {
      if (!selectedProvider) return null;
      setStep2Error(null);
      setConnectionLost(false);
      setPrivateConfirmNeeded(false);

      const isPrivateCustom =
        selectedProvider === 'custom' &&
        customBaseUrl.trim().length > 0 &&
        isPrivateOrLoopbackUrl(customBaseUrl.trim());

      if (isPrivateCustom && !opts?.withPrivateConfirm) {
        setPrivateConfirmNeeded(true);
        setView('step2_choose');
        return null;
      }

      let unlockProof: UnlockProof | undefined;
      let allowPrivate = false;
      if (opts?.withPrivateConfirm) {
        try {
          const baseRevision = await fetchBaseRevision();
          const payloadSha = await computeAICheckUnlockPayloadSha256({
            provider: selectedProvider,
            protocol: selectedProvider === 'custom' ? customProtocol : '',
            baseUrl: selectedProvider === 'custom' ? customBaseUrl.trim() : '',
            allowPrivateEndpoint: true,
          });
          const ch = await client.issueChallenge('config_apply', baseRevision, payloadSha);
          unlockProof = await client.bridge.signUnlockChallenge({
            domain: 'config',
            nonce: ch.nonce,
            deviceId: ch.device_id,
            baseRevision: ch.base_revision,
            payloadSha256: ch.payload_sha256,
            webauthnOptions: ch.webauthn_options,
          });
          allowPrivate = true;
          setAllowPrivateConfirmed(true);
        } catch (err) {
          if (isUserCancelledConfirmation(err)) {
            if (opts?.keepViewOnSuccess) {
              setFinishBanner('Nothing was saved yet');
            } else {
              setPrivateConfirmNeeded(true);
              setView('step2_choose');
            }
            return null;
          }
          const msg = err instanceof Error ? err.message : 'Unable to confirm home-network address.';
          if (opts?.keepViewOnSuccess) {
            setFinishError(msg);
          } else {
            setStep2Error(msg);
            setView('step2_choose');
          }
          return null;
        }
      }

      checkAbortRef.current?.abort();
      const controller = new AbortController();
      checkAbortRef.current = controller;

      const modelLabel =
        opts?.modelOverride ||
        selectedModel ||
        (selectedProvider === 'ollama' ? localInfo?.recommended || 'local model' : customModelId.trim());
      setCheckingAI(true);
      setCheckingLabel(
        selectedProvider === 'ollama'
          ? `Loading ${modelLabel}. The first time can take a few minutes.`
          : 'Checking your key',
      );

      try {
        const req = buildCheckRequestPayload({
          modelOverride: opts?.modelOverride,
          giveMoreRoom: opts?.giveMoreRoom,
          allowPrivate,
          unlockProof,
        });
        const res = await client.checkAI(req, {
          signal: controller.signal,
          timeoutMs: AI_CHECK_TIMEOUT_MS,
        });
        if (controller.signal.aborted || unmountedRef.current) {
          return null;
        }
        setCheckResult(res);
        if (res.model) {
          setSelectedModel(res.model);
        }
        if (res.ok) {
          setShowModelPicker(false);
          if (!opts?.keepViewOnSuccess) {
            setView('step2_test');
          }
          return res;
        }
        if (res.problem === 'choose_model') {
          setShowModelPicker(true);
          setView('step2_choose');
          return res;
        }
        const presentation = describeAICheckProblem({
          problem: res.problem,
          provider: selectedProvider,
          model: res.model || modelLabel,
          providerMessage: res.provider_message,
          canGiveMoreRoom: res.can_give_more_room,
          isDesktop,
        });
        if (presentation?.keepKeyFocus) {
          setTimeout(() => keyInputRef.current?.focus(), 0);
        }
        setView('step2_choose');
        return res;
      } catch (err) {
        if (controller.signal.aborted || unmountedRef.current || isAbortError(err)) {
          return null;
        }
        if (err instanceof AuraApiError) {
          if (err.status === 403 && (err.code === 'unlock_required' || err.code === 'unlock_proof_required')) {
            setPrivateConfirmNeeded(true);
            setView('step2_choose');
            return null;
          }
          if (err.status === 429 || err.code === 'rate_limited') {
            setRateLimitSeconds(RATE_LIMIT_WAIT_SECONDS);
            if (!opts?.keepViewOnSuccess) {
              setView('step2_choose');
            }
            return null;
          }
          if (opts?.keepViewOnSuccess) {
            setFinishError(err.message);
          } else {
            setStep2Error(err.message);
            setView('step2_choose');
          }
          return null;
        }
        if (isNetworkFailure(err)) {
          setConnectionLost(true);
          if (!opts?.keepViewOnSuccess) {
            setView('step2_choose');
          }
          return null;
        }
        const msg = err instanceof Error ? err.message : 'Unable to check AI.';
        if (opts?.keepViewOnSuccess) {
          setFinishError(msg);
        } else {
          setStep2Error(msg);
          setView('step2_choose');
        }
        return null;
      } finally {
        if (checkAbortRef.current === controller) {
          checkAbortRef.current = null;
        }
        if (!unmountedRef.current) {
          setCheckingAI(false);
          setCheckingLabel('');
        }
      }
    },
    [
      buildCheckRequestPayload,
      client,
      customBaseUrl,
      customModelId,
      customProtocol,
      fetchBaseRevision,
      isDesktop,
      localInfo?.recommended,
      selectedModel,
      selectedProvider,
    ],
  );

  const handleCancelCheck = () => {
    checkAbortRef.current?.abort();
    checkAbortRef.current = null;
    setCheckingAI(false);
    setCheckingLabel('');
  };

  const handleProblemAction = (action: ProblemAction) => {
    switch (action.kind) {
      case 'focus_key':
        setApiKey('');
        setCheckResult(null);
        setTimeout(() => keyInputRef.current?.focus(), 0);
        break;
      case 'open_key_url':
      case 'open_billing_url':
      case 'open_ollama_library':
        if (action.href && typeof window !== 'undefined') {
          window.open(action.href, '_blank', 'noopener,noreferrer');
        }
        break;
      case 'check_again':
        void runAICheck({ withPrivateConfirm: allowPrivateConfirmed });
        break;
      case 'change_address':
        setCheckResult(null);
        setTimeout(() => addressInputRef.current?.focus(), 0);
        break;
      case 'use_another_ai':
        setCheckResult(null);
        setSelectedModel('');
        setShowModelPicker(false);
        setSelectedProvider(null);
        setUserPickedProvider(true);
        setView('step2_choose');
        break;
      case 'pick_another_model':
        setShowModelPicker(true);
        break;
      case 'give_more_room':
        void runAICheck({ giveMoreRoom: true });
        break;
    }
  };

  const waitAndFinalizeRestart = useCallback(
    async (previousBootId: string | null) => {
      restartAbortRef.current?.abort();
      const controller = new AbortController();
      restartAbortRef.current = controller;
      setRestartLate(null);
      setView('restarting');

      const outcome = await waitForServerRestart({
        previousBootId,
        probe: () => probeServerBootId(client),
        signal: controller.signal,
      });
      if (controller.signal.aborted || unmountedRef.current || outcome.status === 'cancelled') {
        return;
      }
      if (outcome.status === 'timed_out') {
        setRestartLate({ previousBootId });
        return;
      }
      try {
        const latestProgress = await client.getSetupProgress();
        if (unmountedRef.current) return;
        setProgress(latestProgress);
      } catch {
      }
      if (!unmountedRef.current) {
        setView('step4_ready');
      }
    },
    [client],
  );

  const handleFinish = async () => {
    if (finishing || !selectedProvider || !checkResult?.ok) return;
    setFinishError(null);
    setFinishBanner(null);
    setConnectionLost(false);
    setFinishing(true);

    const locked = progress?.locked ?? [];
    const ownerNameLocked = isFieldLocked(locked, 'owner.name');
    const timeZoneLocked = isFieldLocked(locked, 'owner.timezone');
    const approvalLocked = isFieldLocked(locked, 'security.approval_mode');
    const limitLocked = isFieldLocked(locked, 'usage.daily_budget_micros');

    const submitWithFreshProof = async (modelId: string, priceKnown: boolean, isLocal: boolean) => {
      const baseRevision = await fetchBaseRevision();
      const dailyLimitMicros =
        !isLocal && priceKnown && !limitLocked
          ? Math.round(dailyLimitDollars * MICROS_PER_DOLLAR)
          : undefined;

      const reqBody: Omit<SetupFinishRequest, 'unlock_proof'> = {
        provider: selectedProvider,
        ...(selectedProvider === 'custom'
          ? { protocol: customProtocol, base_url: customBaseUrl.trim() }
          : {}),
        model: modelId,
        ...(selectedProvider !== 'ollama' && apiKey.trim() ? { api_key: apiKey.trim() } : {}),
        ...(allowPrivateConfirmed ? { allow_private_endpoint: true } : {}),
        ...(dailyLimitMicros !== undefined ? { daily_limit_micros: dailyLimitMicros } : {}),
        owner_name: ownerNameLocked ? '' : ownerName.trim(),
        time_zone: timeZoneLocked ? '' : timeZone.trim() || detectDeviceTimeZone(),
        approval_mode: approvalLocked ? '' : approvalMode,
        base_revision: baseRevision,
      };

      const payloadSha = await computeSetupFinishUnlockPayloadSha256({
        provider: reqBody.provider,
        protocol: reqBody.protocol,
        baseUrl: reqBody.base_url,
        model: reqBody.model,
        apiKey: reqBody.api_key,
        allowPrivateEndpoint: reqBody.allow_private_endpoint,
        dailyLimitMicros: reqBody.daily_limit_micros,
        ownerName: reqBody.owner_name,
        timeZone: reqBody.time_zone,
        approvalMode: reqBody.approval_mode,
        baseRevision: reqBody.base_revision,
      });

      const challenge = await client.issueChallenge('config_apply', baseRevision, payloadSha);
      const proof = await client.bridge.signUnlockChallenge({
        domain: 'config',
        nonce: challenge.nonce,
        deviceId: challenge.device_id,
        baseRevision: challenge.base_revision,
        payloadSha256: challenge.payload_sha256,
        webauthnOptions: challenge.webauthn_options,
      });

      const previousBootId = await fetchCurrentBootId(client);
      const finished = await client.finishSetup({
        ...reqBody,
        unlock_proof: proof,
      });
      return { finished, previousBootId };
    };

    try {
      const currentModel = selectedModel || checkResult.model;
      let outcome: { finished: { restarting: boolean }; previousBootId: string | null };
      try {
        outcome = await submitWithFreshProof(currentModel, checkResult.price_known, checkResult.local);
      } catch (firstErr) {
        if (
          firstErr instanceof AuraApiError &&
          firstErr.status === 409 &&
          firstErr.code === 'setup_check_required'
        ) {
          setFinishBanner('Checking your AI once more');
          const rechecked = await runAICheck({
            modelOverride: currentModel,
            withPrivateConfirm: allowPrivateConfirmed,
            keepViewOnSuccess: true,
          });
          setFinishBanner(null);
          if (!rechecked || !rechecked.ok) {
            return;
          }
          outcome = await submitWithFreshProof(
            rechecked.model || currentModel,
            rechecked.price_known,
            rechecked.local,
          );
        } else {
          throw firstErr;
        }
      }

      if (unmountedRef.current) return;
      setApiKey('');
      if (outcome.finished.restarting) {
        await waitAndFinalizeRestart(outcome.previousBootId);
      } else {
        setView('step4_ready');
      }
    } catch (err) {
      if (unmountedRef.current) return;
      if (isUserCancelledConfirmation(err)) {
        setFinishBanner('Nothing was saved yet');
        return;
      }
      if (err instanceof AuraApiError) {
        if (err.status === 409 && err.code === 'setup_already_finished') {
          setView('step4_ready');
          return;
        }
        if (err.status === 409 && err.code === 'config_locked') {
          const lockedFile = typeof err.details?.file === 'string' ? err.details.file : '';
          setProgress((prev) => ({
            needs_ai: true,
            owner_name: prev?.owner_name ?? '',
            time_zone: prev?.time_zone ?? '',
            approval_mode: prev?.approval_mode ?? 'auto_safe',
            config_file: lockedFile || prev?.config_file || 'config.yaml',
            locked: prev?.locked ?? [],
          }));
          setView('managed_file');
          return;
        }
        if (err.status === 429 || err.code === 'rate_limited') {
          setRateLimitSeconds(RATE_LIMIT_WAIT_SECONDS);
          return;
        }
        setFinishError(err.message);
        return;
      }
      if (isNetworkFailure(err)) {
        setConnectionLost(true);
        return;
      }
      setFinishError(err instanceof Error ? err.message : 'Unable to save your settings.');
    } finally {
      if (!unmountedRef.current) {
        setFinishing(false);
      }
    }
  };

  const handleReadyAddPasskey = async () => {
    setEnrollingReadyPasskey(true);
    try {
      await enrollPasskeyNow();
    } catch {
      if (onNavigateToTarget) {
        await onNavigateToTarget('security');
      }
    } finally {
      if (!unmountedRef.current) {
        setEnrollingReadyPasskey(false);
      }
    }
  };

  const problemPresentation = useMemo(() => {
    if (!checkResult || checkResult.ok || !selectedProvider) return null;
    return describeAICheckProblem({
      problem: checkResult.problem,
      provider: selectedProvider,
      model: checkResult.model || selectedModel,
      providerMessage: checkResult.provider_message,
      canGiveMoreRoom: checkResult.can_give_more_room,
      isDesktop,
    });
  }, [checkResult, isDesktop, selectedModel, selectedProvider]);

  const timeZoneOptions = useMemo(() => getCommonTimeZones(timeZone), [timeZone]);
  const lockedList = progress?.locked ?? [];
  const ownerNameLocked = isFieldLocked(lockedList, 'owner.name');
  const timeZoneLocked = isFieldLocked(lockedList, 'owner.timezone');
  const approvalLocked = isFieldLocked(lockedList, 'security.approval_mode');
  const limitLocked = isFieldLocked(lockedList, 'usage.daily_budget_micros');

  const modelChoices = useMemo(() => {
    const items: Array<{ id: string; label: string }> = [];
    const seen = new Set<string>();
    const add = (id: string, displayName?: string) => {
      const clean = id.trim();
      if (!clean || seen.has(clean)) return;
      seen.add(clean);
      items.push({ id: clean, label: displayName?.trim() || clean });
    };
    if (checkResult?.model) add(checkResult.model);
    for (const m of checkResult?.models ?? []) {
      add(m.id, m.display_name);
    }
    if (selectedProvider === 'ollama') {
      for (const m of localInfo?.models ?? []) {
        add(m.id);
      }
    }
    return items;
  }, [checkResult, localInfo, selectedProvider]);

  const connectionLostCard = connectionLost ? (
    <section className="setup-card setup-card-warn" role="alert" data-testid="setup-connection-lost">
      <div className="setup-card-header">
        <span className="setup-card-icon-warn" aria-hidden="true">
          <AlertTriangleIcon size={18} />
        </span>
        <h2 className="setup-card-title">Can&apos;t reach Aura. What you typed is still here.</h2>
      </div>
      <div className="setup-actions">
        <Button
          variant="line"
          size="md"
          onClick={() => {
            setConnectionLost(false);
            if (view === 'step1') {
              void loadInitialState();
            }
          }}
        >
          Try again
        </Button>
      </div>
    </section>
  ) : null;

  const rateLimitCard =
    rateLimitSeconds > 0 ? (
      <section className="setup-card setup-card-warn" role="status" data-testid="setup-rate-limited">
        <div className="setup-card-header">
          <span className="setup-card-icon-warn" aria-hidden="true">
            <ClockBellIcon size={18} />
          </span>
          <h2 className="setup-card-title">Too many tries. Wait a minute.</h2>
        </div>
        <p className="setup-card-body">Trying again in {rateLimitSeconds} seconds.</p>
      </section>
    ) : null;

  if (view === 'loading') {
    return (
      <main className="setup-page" data-testid="setup-loading">
        <div className="setup-container">
          <Skeleton rows={3} />
        </div>
      </main>
    );
  }

  if (view === 'desktop_choice') {
    return (
      <main className="setup-page" data-testid="setup-desktop-choice">
        <div className="setup-container">
          <BrandBar />
          <div className="setup-heading-group">
            <h1 className="setup-title">Where should Aura live?</h1>
            <p className="setup-subtitle">
              Aura needs one computer that stays on while it works for you.
            </p>
          </div>
          <fieldset className="setup-radio-group">
            <label
              className={
                desktopChoice === 'local'
                  ? 'setup-radio-card setup-radio-card-selected'
                  : 'setup-radio-card'
              }
            >
              <span className="setup-radio-icon" aria-hidden="true">
                <ServerNodeIcon size={20} />
              </span>
              <span className="setup-radio-copy">
                <span className="setup-radio-title">On this computer</span>
                <span className="setup-radio-desc">
                  New here? Pick this. Works while the Aura app is open
                </span>
              </span>
              <input
                type="radio"
                name="where"
                className="setup-radio-input"
                checked={desktopChoice === 'local'}
                onChange={() => setDesktopChoice('local')}
              />
            </label>
            <label
              className={
                desktopChoice === 'remote'
                  ? 'setup-radio-card setup-radio-card-selected'
                  : 'setup-radio-card'
              }
            >
              <span className="setup-radio-icon" aria-hidden="true">
                <GlobeIcon size={20} />
              </span>
              <span className="setup-radio-copy">
                <span className="setup-radio-title">I already have Aura</span>
                <span className="setup-radio-desc">
                  Connect to it on another computer or server
                </span>
              </span>
              <input
                type="radio"
                name="where"
                className="setup-radio-input"
                checked={desktopChoice === 'remote'}
                onChange={() => setDesktopChoice('remote')}
              />
            </label>
          </fieldset>
          <p className="setup-helper">
            You can use Aura from your phone and other computers either way.
          </p>
          <div className="setup-actions">
            <Button
              variant="solid"
              size="md"
              onClick={() => {
                if (desktopChoice === 'remote') {
                  onOpenDesktopConnect?.();
                } else {
                  void handleDesktopLocalStart();
                }
              }}
            >
              Continue
            </Button>
          </div>
        </div>
      </main>
    );
  }

  if (view === 'desktop_starting') {
    return (
      <main className="setup-page" data-testid="setup-desktop-starting">
        <div className="setup-container">
          <BrandBar />
          <section className="setup-card" role="status">
            <div className="setup-card-header">
              <span className="setup-spinner" aria-hidden="true" />
              <h1 className="setup-card-title">Aura is starting</h1>
            </div>
            <p className="setup-card-body">
              Getting Aura ready on this computer. This only takes a moment.
            </p>
          </section>
        </div>
      </main>
    );
  }

  if (view === 'desktop_start_failed') {
    return (
      <main className="setup-page" data-testid="setup-desktop-start-failed">
        <div className="setup-container">
          <BrandBar />
          <section className="setup-card setup-card-danger" role="alert">
            <div className="setup-card-header">
              <span className="setup-card-icon-danger" aria-hidden="true">
                <AlertTriangleIcon size={20} />
              </span>
              <h1 className="setup-card-title">Aura couldn&apos;t start on this computer</h1>
            </div>
            <p className="setup-card-body">
              Try starting Aura again, or connect to Aura on another computer.
            </p>
            {desktopStartError ? (
              <details className="setup-details">
                <summary className="setup-details-summary">Technical details</summary>
                <div className="setup-details-body">{desktopStartError}</div>
              </details>
            ) : null}
            <div className="setup-actions">
              <Button variant="solid" size="md" onClick={() => void handleDesktopLocalStart()}>
                Try again
              </Button>
              <Button variant="line" size="md" onClick={() => onOpenDesktopConnect?.()}>
                I already have Aura
              </Button>
            </div>
          </section>
        </div>
      </main>
    );
  }

  if (view === 'already_claimed') {
    return (
      <main className="setup-page" data-testid="setup-already-claimed">
        <div className="setup-container">
          <BrandBar />
          <section className="setup-card">
            <h1 className="setup-title">This Aura already has an owner</h1>
            <p className="setup-subtitle">
              Sign in with your passkey or pair this browser from an existing device.
            </p>
            <div className="setup-actions">
              <Button variant="solid" size="md" onClick={onAlreadyClaimed}>
                Sign in
              </Button>
            </div>
          </section>
        </div>
      </main>
    );
  }

  if (view === 'no_config_admin') {
    return (
      <main className="setup-page" data-testid="setup-no-config-admin">
        <div className="setup-container">
          <BrandBar />
          <section className="setup-card">
            <h1 className="setup-title">Aura has no AI yet. Finish setup on the device that owns it.</h1>
            <p className="setup-subtitle">
              This device can chat once the owner connects an AI.
            </p>
          </section>
        </div>
      </main>
    );
  }

  if (view === 'managed_file') {
    return (
      <main className="setup-page" data-testid="setup-managed-file">
        <div className="setup-container">
          <BrandBar />
          <section className="setup-card setup-card-warn">
            <div className="setup-card-header">
              <span className="setup-card-icon-warn" aria-hidden="true">
                <AlertTriangleIcon size={20} />
              </span>
              <h1 className="setup-card-title">Your settings are managed by a file</h1>
            </div>
            <p className="setup-card-body">
              Setup cannot save changes while this configuration is locked.
            </p>
            {progress?.config_file ? (
              <code className="setup-code-block">{progress.config_file}</code>
            ) : null}
            {showManagedHelp ? (
              <p className="setup-card-body">
                Add your AI provider directly to that configuration file or remove the read-only lock, then restart Aura.
              </p>
            ) : null}
            <div className="setup-actions">
              <Button
                variant="solid"
                size="md"
                onClick={() => setShowManagedHelp((prev) => !prev)}
              >
                Show me how
              </Button>
            </div>
          </section>
        </div>
      </main>
    );
  }

  if (view === 'link_needed') {
    return (
      <main className="setup-page" data-testid="setup-link-needed">
        <div className="setup-container">
          <BrandBar />
          <StepHeader step={1} />
          <section className="setup-card setup-card-warn">
            <div className="setup-card-header">
              <span className="setup-card-icon-warn" aria-hidden="true">
                <ClockBellIcon size={20} />
              </span>
              <h1 className="setup-card-title">You need a new setup link</h1>
            </div>
            <p className="setup-card-body">
              Links last 15 minutes, so nobody else can claim your Aura. Run this on the computer where Aura is installed:
            </p>
            <code className="setup-code-block">aura setup link</code>
            <div className="setup-actions">
              <Button
                variant="solid"
                size="md"
                icon={<CopyIcon size={14} />}
                onClick={() => void handleCopyLinkCommand()}
              >
                {copiedCommand ? 'Copied' : 'Copy command'}
              </Button>
              <Button
                variant="line"
                size="md"
                onClick={() => setShowPasteLink((prev) => !prev)}
              >
                I have a link
              </Button>
            </div>
            {showPasteLink ? (
              <div className="setup-field-stack">
                <div className="setup-field">
                  <label className="setup-field-label" htmlFor="setup-link-input">
                    Paste your setup link
                  </label>
                  <input
                    id="setup-link-input"
                    className="setup-input"
                    value={pastedLinkInput}
                    onChange={(e) => setPastedLinkInput(e.target.value)}
                    placeholder="Paste the link from your terminal"
                    autoComplete="off"
                  />
                </div>
                <div className="setup-actions">
                  <Button
                    variant="solid"
                    size="md"
                    disabled={!pastedLinkInput.trim()}
                    onClick={handleApplyPastedLink}
                  >
                    Continue
                  </Button>
                </div>
              </div>
            ) : null}
          </section>
        </div>
      </main>
    );
  }

  if (view === 'step1') {
    return (
      <main className="setup-page" data-testid="setup-step-1">
        <div className="setup-container">
          <BrandBar />
          <StepHeader step={1} />

          <div className="setup-heading-group">
            <h1 className="setup-title">Let&apos;s set up your Aura</h1>
            <p className="setup-subtitle">
              First, make it yours. This {isDesktop ? 'app' : 'browser'} becomes the owner.
            </p>
          </div>

          {connectionLostCard}
          {rateLimitCard}

          {!isDesktop && !passkeySupported ? (
            <section className="setup-card setup-card-warn" role="status" data-testid="setup-passkey-unsupported">
              <p className="setup-card-body">
                This browser can&apos;t make a passkey. You can add one later in Settings.
              </p>
            </section>
          ) : null}

          {passkeyCancelled ? (
            <section className="setup-card setup-card-warn" role="status" data-testid="setup-passkey-cancelled">
              <h2 className="setup-card-title">The passkey wasn&apos;t created</h2>
              <p className="setup-card-body">
                You can try creating a passkey again, or continue without one and add it later.
              </p>
              <div className="setup-actions">
                <Button variant="solid" size="md" busy={claiming} onClick={() => void handleStep1Continue()}>
                  Try again
                </Button>
                <Button
                  variant="line"
                  size="md"
                  disabled={claiming}
                  onClick={() => void handleContinueWithoutPasskey()}
                >
                  Continue without
                </Button>
              </div>
            </section>
          ) : null}

          {step1Error ? (
            <section className="setup-card setup-card-danger" role="alert">
              <p className="setup-card-body">{step1Error}</p>
            </section>
          ) : null}

          <div className="setup-info-list">
            <div className="setup-info-row">
              <span className="setup-info-icon" aria-hidden="true">
                <KeyVaultIcon size={20} />
              </span>
              <div className="setup-info-copy">
                <span className="setup-info-title">Only you can open it</span>
                <span className="setup-info-meta">
                  You sign in with your fingerprint, face, or device PIN
                </span>
              </div>
            </div>
            <div className="setup-info-row">
              <span className="setup-info-icon" aria-hidden="true">
                <ServerNodeIcon size={20} />
              </span>
              <div className="setup-info-copy">
                <span className="setup-info-title">It runs on {computerPhrase}</span>
                <span className="setup-info-meta">Your chats and memory stay there</span>
              </div>
            </div>
            <div className="setup-info-row">
              <span className="setup-info-icon" aria-hidden="true">
                <ClockBellIcon size={20} />
              </span>
              <div className="setup-info-copy">
                <span className="setup-info-title">About 3 minutes</span>
                <span className="setup-info-meta">Connect an AI, answer two questions, done</span>
              </div>
            </div>
          </div>

          {status?.server_fingerprint ? (
            <details className="setup-details">
              <summary className="setup-details-summary">Technical details</summary>
              <div className="setup-details-body">Server fingerprint: {status.server_fingerprint}</div>
            </details>
          ) : null}

          {!passkeyCancelled ? (
            <div className="setup-actions">
              <Button
                variant="solid"
                size="md"
                busy={claiming}
                busyLabel="Setting up..."
                disabled={rateLimitSeconds > 0}
                onClick={() => void handleStep1Continue()}
              >
                {!isDesktop && passkeySupported ? 'Continue with a passkey' : 'Continue'}
              </Button>
            </div>
          ) : null}
        </div>
      </main>
    );
  }

  if (view === 'step2_choose') {
    const primaryProviders = SETUP_PROVIDERS.filter((p) => !p.secondary);
    const extraProviders = SETUP_PROVIDERS.filter((p) => p.secondary);
    const visibleProviders = showMoreProviders ? [...primaryProviders, ...extraProviders] : primaryProviders;
    const selectedMeta = selectedProvider ? getProviderMeta(selectedProvider) : null;

    const localSubtitle = (() => {
      if (localLoading && !localInfo) {
        return `Looking for an AI on ${computerPhrase}`;
      }
      if (localInfo?.state === 'running') {
        const count = localInfo.models.length;
        if (count > 0) {
          return `Ollama is running, ${count} ${count === 1 ? 'model' : 'models'} found. Free and private`;
        }
        return 'Ollama is running, no models yet';
      }
      if (localInfo?.state === 'installed') {
        return 'Ollama is installed, not started yet';
      }
      return "Ollama isn't installed yet";
    })();

    const canConnect = (() => {
      if (!selectedProvider || checkingAI || rateLimitSeconds > 0) return false;
      if (selectedProvider === 'ollama') return true;
      if (selectedProvider === 'custom') return customBaseUrl.trim().length > 0;
      return apiKey.trim().length > 0;
    })();

    return (
      <main className="setup-page" data-testid="setup-step-2">
        <div className="setup-container">
          <BrandBar />
          <StepHeader step={2} />

          <div className="setup-heading-group">
            <h1 className="setup-title">
              {selectedProvider && selectedProvider !== 'ollama' && selectedMeta
                ? `Connect ${selectedMeta.label}`
                : 'Which AI should Aura use?'}
            </h1>
            <p className="setup-subtitle">
              {selectedProvider && selectedProvider !== 'ollama'
                ? 'Paste your key and Aura checks that it works.'
                : 'Aura needs an AI model to think. You can change or add more later.'}
            </p>
          </div>

          {connectionLostCard}
          {rateLimitCard}

          <fieldset className="setup-radio-group" aria-label="Choose an AI provider">
            <label
              className={
                selectedProvider === 'ollama'
                  ? 'setup-radio-card setup-radio-card-selected'
                  : 'setup-radio-card'
              }
            >
              <span className="setup-radio-icon" aria-hidden="true">
                <ServerNodeIcon size={20} />
              </span>
              <span className="setup-radio-copy">
                <span className="setup-radio-title">
                  {isDesktop ? 'On this computer' : 'On your computer'}
                </span>
                <span className="setup-radio-desc">{localSubtitle}</span>
              </span>
              {localInfo?.state === 'running' && localInfo.models.length > 0 ? (
                <span className="setup-found-pill">Found</span>
              ) : null}
              <input
                type="radio"
                name="ai"
                className="setup-radio-input"
                checked={selectedProvider === 'ollama'}
                onChange={() => {
                  setSelectedProvider('ollama');
                  setUserPickedProvider(true);
                  setCheckResult(null);
                  setSelectedModel(localInfo?.recommended ?? '');
                  setShowModelPicker(false);
                  setPrivateConfirmNeeded(false);
                  setStep2Error(null);
                }}
              />
            </label>

            {visibleProviders.map((prov) => (
              <label
                key={prov.id}
                className={
                  selectedProvider === prov.id
                    ? 'setup-radio-card setup-radio-card-selected'
                    : 'setup-radio-card'
                }
              >
                <span className="setup-radio-icon" aria-hidden="true">
                  <GlobeIcon size={20} />
                </span>
                <span className="setup-radio-copy">
                  <span className="setup-radio-title">{prov.label}</span>
                  <span className="setup-radio-desc">
                    {prov.id === 'custom'
                      ? 'Connect to another AI service by web address'
                      : `Needs an API key, you pay ${prov.paidBy}`}
                  </span>
                </span>
                <input
                  type="radio"
                  name="ai"
                  className="setup-radio-input"
                  checked={selectedProvider === prov.id}
                  onChange={() => {
                    setSelectedProvider(prov.id);
                    setUserPickedProvider(true);
                    setCheckResult(null);
                    setSelectedModel('');
                    setShowModelPicker(false);
                    setPrivateConfirmNeeded(false);
                    setAllowPrivateConfirmed(false);
                    setStep2Error(null);
                  }}
                />
              </label>
            ))}
          </fieldset>

          {!showMoreProviders ? (
            <div className="setup-actions">
              <Button
                variant="ghost"
                size="sm"
                icon={<PlusIcon size={16} />}
                onClick={() => setShowMoreProviders(true)}
              >
                Another provider
              </Button>
            </div>
          ) : null}

          {selectedProvider === 'custom' ? (
            <div className="setup-field-stack" data-testid="setup-custom-address-form">
              <div className="setup-field">
                <label className="setup-field-label" htmlFor="setup-custom-url">
                  Web address
                </label>
                <input
                  ref={addressInputRef}
                  id="setup-custom-url"
                  className="setup-input"
                  value={customBaseUrl}
                  onChange={(e) => {
                    setCustomBaseUrl(e.target.value);
                    setAllowPrivateConfirmed(false);
                    setPrivateConfirmNeeded(false);
                  }}
                  placeholder="https://api.example.com/v1"
                  autoComplete="off"
                />
              </div>
              <div className="setup-field">
                <label className="setup-field-label" htmlFor="setup-custom-protocol">
                  Protocol
                </label>
                <select
                  id="setup-custom-protocol"
                  className="setup-select"
                  value={customProtocol}
                  onChange={(e) => setCustomProtocol(e.target.value)}
                >
                  {CUSTOM_PROTOCOL_OPTIONS.map((opt) => (
                    <option key={opt.id} value={opt.id}>
                      {opt.label}
                    </option>
                  ))}
                </select>
              </div>
              <div className="setup-field">
                <label className="setup-field-label" htmlFor="setup-custom-model">
                  Model (optional)
                </label>
                <input
                  id="setup-custom-model"
                  className="setup-input"
                  value={customModelId}
                  onChange={(e) => setCustomModelId(e.target.value)}
                  placeholder="Leave blank to pick automatically"
                  autoComplete="off"
                />
              </div>
            </div>
          ) : null}

          {selectedProvider && selectedProvider !== 'ollama' && selectedMeta ? (
            <div className="setup-field-stack">
              <div className="setup-field">
                <label className="setup-field-label" htmlFor="setup-provider-key">
                  {selectedMeta.id === 'custom' ? 'API key (optional)' : `${selectedMeta.label} key`}
                </label>
                <input
                  ref={keyInputRef}
                  id="setup-provider-key"
                  type="password"
                  className="setup-input"
                  value={apiKey}
                  onChange={(e) => setApiKey(e.target.value)}
                  placeholder="Paste it here"
                  autoComplete="off"
                />
                {selectedMeta.keyUrl ? (
                  <a
                    href={selectedMeta.keyUrl}
                    target="_blank"
                    rel="noopener noreferrer"
                    className="setup-link"
                  >
                    Get a key from {selectedMeta.label}
                  </a>
                ) : null}
              </div>
              <p className="setup-helper">
                Your key is stored encrypted on {computerPhrase}.
              </p>
            </div>
          ) : null}

          {privateConfirmNeeded ? (
            <section className="setup-card setup-card-warn" role="status" data-testid="setup-private-confirm">
              <h2 className="setup-card-title">
                This address is in your own network. Confirm that Aura may use it.
              </h2>
              <div className="setup-actions">
                <Button
                  variant="solid"
                  size="md"
                  onClick={() => void runAICheck({ withPrivateConfirm: true })}
                >
                  Confirm
                </Button>
                <Button variant="ghost" size="md" onClick={() => setPrivateConfirmNeeded(false)}>
                  Cancel
                </Button>
              </div>
            </section>
          ) : null}

          {checkingAI ? (
            <section className="setup-card" role="status" data-testid="setup-checking-card">
              <div className="setup-card-header">
                <span className="setup-spinner" aria-hidden="true" />
                <span className="setup-card-title">{checkingLabel}</span>
              </div>
              <div className="setup-actions">
                <Button variant="line" size="md" onClick={handleCancelCheck}>
                  Cancel
                </Button>
              </div>
            </section>
          ) : null}

          {showModelPicker && modelChoices.length > 0 ? (
            <section className="setup-card" data-testid="setup-model-picker">
              <h2 className="setup-card-title">Choose a model</h2>
              <div className="setup-model-list">
                {modelChoices.map((item) => (
                  <ListRow
                    key={item.id}
                    title={item.label}
                    meta={item.label !== item.id ? item.id : undefined}
                    onClick={() => {
                      setSelectedModel(item.id);
                      void runAICheck({
                        modelOverride: item.id,
                        withPrivateConfirm: allowPrivateConfirmed,
                      });
                    }}
                  />
                ))}
              </div>
            </section>
          ) : null}

          {showModelPicker && modelChoices.length === 0 ? (
            <section className="setup-card" data-testid="setup-model-manual">
              <div className="setup-field">
                <label className="setup-field-label" htmlFor="setup-manual-model">
                  Model name
                </label>
                <input
                  id="setup-manual-model"
                  className="setup-input"
                  value={selectedModel}
                  onChange={(e) => setSelectedModel(e.target.value)}
                  placeholder="Enter a model name"
                  autoComplete="off"
                />
              </div>
              <div className="setup-actions">
                <Button
                  variant="solid"
                  size="md"
                  disabled={!selectedModel.trim()}
                  onClick={() =>
                    void runAICheck({
                      modelOverride: selectedModel.trim(),
                      withPrivateConfirm: allowPrivateConfirmed,
                    })
                  }
                >
                  Check model
                </Button>
              </div>
            </section>
          ) : null}

          {problemPresentation ? (
            <section
              className={
                problemPresentation.severity === 'danger'
                  ? 'setup-card setup-card-danger'
                  : 'setup-card setup-card-warn'
              }
              role="alert"
              data-testid="setup-problem-card"
            >
              <div className="setup-card-header">
                <span
                  className={
                    problemPresentation.severity === 'danger'
                      ? 'setup-card-icon-danger'
                      : 'setup-card-icon-warn'
                  }
                  aria-hidden="true"
                >
                  <AlertTriangleIcon size={18} />
                </span>
                <h2 className="setup-card-title">{problemPresentation.title}</h2>
              </div>
              <p className="setup-card-body">{problemPresentation.body}</p>
              {problemPresentation.technicalDetail ? (
                <details className="setup-details">
                  <summary className="setup-details-summary">Technical details</summary>
                  <div className="setup-details-body">{problemPresentation.technicalDetail}</div>
                </details>
              ) : null}
              <div className="setup-actions">
                <Button
                  variant="solid"
                  size="md"
                  onClick={() => handleProblemAction(problemPresentation.primary)}
                >
                  {problemPresentation.primary.label}
                </Button>
                {(() => {
                  const secondaryAction = problemPresentation.secondary;
                  if (!secondaryAction) return null;
                  return (
                    <Button
                      variant="line"
                      size="md"
                      onClick={() => handleProblemAction(secondaryAction)}
                    >
                      {secondaryAction.label}
                    </Button>
                  );
                })()}
              </div>
            </section>
          ) : null}

          {step2Error ? (
            <section className="setup-card setup-card-danger" role="alert">
              <p className="setup-card-body">{step2Error}</p>
            </section>
          ) : null}

          <div className="setup-actions">
            <Button
              variant="solid"
              size="md"
              busy={checkingAI}
              busyLabel={selectedProvider === 'ollama' ? 'Checking...' : 'Checking your key'}
              disabled={!canConnect}
              onClick={() => void runAICheck()}
            >
              Connect
            </Button>
            {!hasClaimedSession ? (
              <Button variant="ghost" size="md" onClick={() => setView('step1')}>
                Back
              </Button>
            ) : null}
          </div>
        </div>
      </main>
    );
  }

  if (view === 'step2_test' && checkResult?.ok && selectedProvider) {
    const providerMeta = getProviderMeta(selectedProvider);
    const replySeconds = (Math.max(100, checkResult.first_reply_ms) / 1000).toFixed(1);
    const safeReply = checkResult.reply.slice(0, 500);
    const currentModel = selectedModel || checkResult.model;

    return (
      <main className="setup-page" data-testid="setup-step-2-test">
        <div className="setup-container">
          <BrandBar />
          <StepHeader step={2} />

          <div className="setup-heading-group">
            <h1 className="setup-title">It works</h1>
            <p className="setup-subtitle">This is a real answer from your AI, not a demo.</p>
          </div>

          <div className="setup-checks">
            <div className="setup-check-row">
              <span className="setup-card-icon-ok" aria-hidden="true">
                <CheckCircleIcon size={20} />
              </span>
              <div className="setup-info-copy">
                <span className="setup-info-title">Connected to {providerMeta.label}</span>
                <span className="setup-info-meta">
                  {checkResult.local ? `On ${computerPhrase}, no cost` : 'Your key works'}
                </span>
              </div>
            </div>
            <div className="setup-check-row">
              <span className="setup-card-icon-ok" aria-hidden="true">
                <CheckCircleIcon size={20} />
              </span>
              <div className="setup-info-copy">
                <span className="setup-info-title">Aura can answer</span>
                <span className="setup-info-meta">First reply in {replySeconds} seconds</span>
              </div>
            </div>
            <div className="setup-check-row">
              <span className="setup-card-icon-ok" aria-hidden="true">
                <CheckCircleIcon size={20} />
              </span>
              <div className="setup-info-copy">
                <span className="setup-info-title">Aura can use tools</span>
                <span className="setup-info-meta">Needed for searching, files, and tasks</span>
              </div>
            </div>
          </div>

          <div className="setup-reply-box" data-testid="setup-live-reply">
            <div className="setup-reply-prompt">Say hello in one sentence.</div>
            <p className="setup-reply-answer">{safeReply}</p>
          </div>

          {checkingAI ? (
            <section className="setup-card" role="status">
              <div className="setup-card-header">
                <span className="setup-spinner" aria-hidden="true" />
                <span className="setup-card-title">{checkingLabel}</span>
              </div>
              <div className="setup-actions">
                <Button variant="line" size="md" onClick={handleCancelCheck}>
                  Cancel
                </Button>
              </div>
            </section>
          ) : null}

          <div>
            <div className="setup-setting-row">
              <label className="setup-setting-title" htmlFor="setup-test-model-select">
                Model
              </label>
              <select
                id="setup-test-model-select"
                className="setup-select"
                aria-label="Model"
                value={currentModel}
                disabled={checkingAI}
                onChange={(e) => {
                  const next = e.target.value;
                  setSelectedModel(next);
                  void runAICheck({
                    modelOverride: next,
                    withPrivateConfirm: allowPrivateConfirmed,
                  });
                }}
              >
                {modelChoices.map((item) => (
                  <option key={item.id} value={item.id}>
                    {item.label}
                  </option>
                ))}
              </select>
            </div>

            {!checkResult.local ? (
              checkResult.price_known ? (
                <div className="setup-setting-row setup-setting-row-bordered" data-testid="setup-daily-limit-row">
                  <div className="setup-setting-copy">
                    <span className="setup-setting-title">Stop at ${dailyLimitDollars} a day</span>
                    <span className="setup-setting-meta">
                      {limitLocked
                        ? 'Set on the server'
                        : 'Estimated from public prices. Aura stops and asks you first'}
                    </span>
                  </div>
                  {!limitLocked ? (
                    editingLimit ? (
                      <div className="setup-limit-editor-wrap">
                        <div className="setup-limit-editor">
                          <input
                            type="number"
                            min={MIN_DAILY_LIMIT_DOLLARS}
                            max={MAX_DAILY_LIMIT_DOLLARS}
                            aria-label="Daily limit in dollars"
                            className="setup-input setup-limit-input"
                            value={limitDraft}
                            onChange={(e) => {
                              setLimitDraft(e.target.value);
                              if (limitError) setLimitError(null);
                            }}
                          />
                          <Button
                            variant="solid"
                            size="sm"
                            onClick={() => {
                              const parsed = Number(limitDraft);
                              if (
                                Number.isFinite(parsed) &&
                                parsed >= MIN_DAILY_LIMIT_DOLLARS &&
                                parsed <= MAX_DAILY_LIMIT_DOLLARS
                              ) {
                                setDailyLimitDollars(Math.round(parsed));
                                setLimitError(null);
                                setEditingLimit(false);
                              } else {
                                setLimitError('Enter an amount between $1 and $1,000.');
                              }
                            }}
                          >
                            Save
                          </Button>
                        </div>
                        {limitError ? (
                          <p className="setup-field-error" role="alert">
                            {limitError}
                          </p>
                        ) : null}
                      </div>
                    ) : (
                      <Button
                        variant="ghost"
                        size="sm"
                        onClick={() => {
                          setLimitDraft(String(dailyLimitDollars));
                          setLimitError(null);
                          setEditingLimit(true);
                        }}
                      >
                        Change
                      </Button>
                    )
                  ) : null}
                </div>
              ) : (
                <section className="setup-card" data-testid="setup-price-unknown-card">
                  <div className="setup-card-header">
                    <span className="setup-card-icon-muted" aria-hidden="true">
                      <AlertTriangleIcon size={18} />
                    </span>
                    <h2 className="setup-card-title">No daily limit for this model</h2>
                  </div>
                  <p className="setup-card-body">
                    Aura doesn&apos;t know what this model costs, so it can&apos;t stop at an amount. Set a limit in your {providerMeta.label} account instead.
                  </p>
                  {providerMeta.limitsUrl ? (
                    <div className="setup-actions">
                      <Button
                        variant="solid"
                        size="md"
                        onClick={() => {
                          if (typeof window !== 'undefined') {
                            window.open(providerMeta.limitsUrl, '_blank', 'noopener,noreferrer');
                          }
                        }}
                      >
                        Open {providerMeta.label} limits
                      </Button>
                    </div>
                  ) : null}
                </section>
              )
            ) : null}
          </div>

          <div className="setup-actions">
            <Button
              variant="solid"
              size="md"
              disabled={checkingAI || !checkResult.ok}
              onClick={() => setView('step3_basics')}
            >
              Continue
            </Button>
            <Button
              variant="ghost"
              size="md"
              disabled={checkingAI}
              onClick={() => setView('step2_choose')}
            >
              Back
            </Button>
          </div>
        </div>
      </main>
    );
  }

  if (view === 'step3_basics') {
    const tzSummary = formatTimeZoneSummary(timeZone);
    return (
      <main className="setup-page" data-testid="setup-step-3">
        <div className="setup-container">
          <BrandBar />
          <StepHeader step={3} />

          <div className="setup-heading-group">
            <h1 className="setup-title">Two quick questions</h1>
            <p className="setup-subtitle">So Aura knows how to work with you.</p>
          </div>

          {connectionLostCard}
          {rateLimitCard}

          {finishBanner ? (
            <section className="setup-card setup-card-warn" role="status" data-testid="setup-finish-banner">
              <p className="setup-card-body">{finishBanner}</p>
            </section>
          ) : null}

          {finishError ? (
            <section className="setup-card setup-card-danger" role="alert" data-testid="setup-finish-error">
              <p className="setup-card-body">{finishError}</p>
            </section>
          ) : null}

          <div className="setup-field">
            <label className="setup-field-label" htmlFor="setup-owner-name">
              What should Aura call you?
            </label>
            {ownerNameLocked ? (
              <div className="setup-setting-row">
                <span className="setup-setting-title">{ownerName || 'Configured'}</span>
                <span className="setup-setting-meta">Set on the server</span>
              </div>
            ) : (
              <input
                id="setup-owner-name"
                className="setup-input"
                value={ownerName}
                onChange={(e) => setOwnerName(e.target.value)}
                placeholder="Your name"
                disabled={finishing}
              />
            )}
          </div>

          <div className="setup-field">
            <h2 className="setup-section-title">When should Aura ask you first?</h2>
            {approvalLocked ? (
              <div className="setup-setting-row">
                <span className="setup-setting-title">
                  {approvalMode === 'strict' ? 'Ask about everything' : 'Ask about risky things'}
                </span>
                <span className="setup-setting-meta">Set on the server</span>
              </div>
            ) : (
              <fieldset className="setup-radio-group">
                <label
                  className={
                    approvalMode === 'strict'
                      ? 'setup-radio-card setup-radio-card-selected'
                      : 'setup-radio-card'
                  }
                >
                  <input
                    type="radio"
                    name="safety"
                    className="setup-radio-input"
                    checked={approvalMode === 'strict'}
                    disabled={finishing}
                    onChange={() => setApprovalMode('strict')}
                  />
                  <span className="setup-radio-copy">
                    <span className="setup-radio-title">Ask about everything</span>
                    <span className="setup-radio-desc">Safest, but slow.</span>
                  </span>
                </label>
                <label
                  className={
                    approvalMode === 'auto_safe'
                      ? 'setup-radio-card setup-radio-card-selected'
                      : 'setup-radio-card'
                  }
                >
                  <input
                    type="radio"
                    name="safety"
                    className="setup-radio-input"
                    checked={approvalMode === 'auto_safe'}
                    disabled={finishing}
                    onChange={() => setApprovalMode('auto_safe')}
                  />
                  <span className="setup-radio-copy">
                    <span className="setup-radio-title">Ask about risky things</span>
                    <span className="setup-radio-desc">
                      Reading and searching is free. Changing, sending, or deleting needs your OK.
                    </span>
                  </span>
                </label>
              </fieldset>
            )}
          </div>

          <div className="setup-setting-row setup-setting-row-bordered" data-testid="setup-timezone-row">
            <span className="setup-info-icon" aria-hidden="true">
              <ClockBellIcon size={18} />
            </span>
            <div className="setup-setting-copy">
              <span className="setup-setting-title">{tzSummary}</span>
              {timeZoneLocked ? <span className="setup-setting-meta">Set on the server</span> : null}
            </div>
            {!timeZoneLocked ? (
              editingTimeZone ? (
                <select
                  aria-label="Time zone"
                  className="setup-select"
                  value={timeZone}
                  disabled={finishing}
                  onChange={(e) => {
                    setTimeZone(e.target.value);
                    setEditingTimeZone(false);
                  }}
                >
                  {timeZoneOptions.map((tz) => (
                    <option key={tz} value={tz}>
                      {tz}
                    </option>
                  ))}
                </select>
              ) : (
                <Button
                  variant="ghost"
                  size="sm"
                  disabled={finishing}
                  onClick={() => setEditingTimeZone(true)}
                >
                  Change
                </Button>
              )
            ) : null}
          </div>

          <div className="setup-actions">
            <Button
              variant="solid"
              size="md"
              busy={finishing}
              busyLabel="Saving..."
              disabled={rateLimitSeconds > 0}
              onClick={() => void handleFinish()}
            >
              Finish
            </Button>
            <Button
              variant="ghost"
              size="md"
              disabled={finishing}
              onClick={() => setView('step2_test')}
            >
              Back
            </Button>
          </div>
        </div>
      </main>
    );
  }

  if (view === 'restarting') {
    return (
      <main className="setup-page" data-testid="setup-restarting">
        <div className="setup-container">
          <BrandBar />
          <section className="setup-card" role="status">
            <div className="setup-card-header">
              <span className="setup-spinner" aria-hidden="true" />
              <h1 className="setup-card-title">Aura is starting</h1>
            </div>
            <p className="setup-card-body">
              Everything is saved. This usually takes 10 seconds, and this page continues by itself.
            </p>
            {restartLate ? (
              <div className="setup-field-stack" data-testid="setup-restart-late">
                <p className="setup-card-body">
                  {RESTART_LATE_MESSAGE}. Check that the computer running Aura is on.
                </p>
                <div className="setup-actions">
                  <Button
                    variant="line"
                    size="md"
                    icon={<RefreshIcon size={14} />}
                    onClick={() => void waitAndFinalizeRestart(restartLate.previousBootId)}
                  >
                    Try again
                  </Button>
                </div>
              </div>
            ) : null}
          </section>
        </div>
      </main>
    );
  }

  const needsPasskeyNextStep = !isDesktop && !passkeyRegistered && (finishedWithoutPasskey || !passkeyEnrolled);

  return (
    <main className="setup-page" data-testid="setup-step-4-ready">
      <div className="setup-container">
        <BrandBar />
        <StepHeader step={4} />

        <div className="setup-heading-group">
          <h1 className="setup-title">Aura is ready</h1>
          <p className="setup-subtitle">
            You can start chatting now. These can wait until you need them.
          </p>
        </div>

        <div className="setup-actions">
          <Button variant="solid" size="md" onClick={() => void onComplete()}>
            Start chatting
          </Button>
        </div>

        <section className="setup-next-steps" aria-label="Good next steps">
          <h2 className="setup-section-title">Good next steps</h2>
          <div className="setup-next-list">
            {needsPasskeyNextStep ? (
              <ListRow
                icon={<KeyVaultIcon size={18} />}
                title="Add a passkey, so you can get back in"
                meta="Sign in with your fingerprint, face, or device PIN"
                action={
                  <Button
                    variant="line"
                    size="sm"
                    busy={enrollingReadyPasskey}
                    onClick={() => void handleReadyAddPasskey()}
                  >
                    Add
                  </Button>
                }
                testId="ready-add-passkey-row"
              />
            ) : null}
            <ListRow
              icon={<SmartphoneIcon size={18} />}
              title="Connect your phone"
              meta="Get questions and results anywhere, 1 minute"
              onClick={() => void onNavigateToTarget?.('devices')}
              testId="ready-connect-phone-row"
            />
            <ListRow
              icon={<PuzzleIcon size={18} />}
              title="Connect Gmail or Calendar"
              meta="So Aura can find and plan things for you"
              onClick={() => void onNavigateToTarget?.('plugins')}
              testId="ready-connect-plugins-row"
            />
            <ListRow
              icon={<FolderIcon size={18} />}
              title="Let Aura work in a folder"
              meta="You approve every risky step"
              onClick={() => void onNavigateToTarget?.('projects')}
              testId="ready-connect-folder-row"
            />
          </div>
        </section>
      </div>
    </main>
  );
}
