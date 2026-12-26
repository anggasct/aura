import { useCallback, useEffect, useMemo, useRef, useState, type FormEvent } from 'react';
import { AuraApiError, type AuraWorkspaceClient } from '../../api/client';
import type {
  WebAuthnRequestOptions,
  WebLoginOptionsResponse,
  WebQrLoginStartResponse,
  WebSessionResponse,
} from '../../api/types';
import {
  AuraBrandMark,
  CheckCircleIcon,
  CopyIcon,
  FingerprintIcon,
  QrCodeIcon,
  RefreshIcon,
  SmartphoneIcon,
  TerminalIcon,
} from '../../components/Icons';
import { Skeleton } from '../../components/ui';
import { encodeQrMatrix } from '../../platform/qrcode';
import {
  createWebAuthnCredential,
  getWebAuthnAssertion,
  isConditionalMediationAvailable,
  isWebAuthnSupported,
} from '../../platform/webauthn';
import { hasStoredEncryptedDraft } from './draftStorage';
import {
  clearAuthNotice,
  computeSkewSafeDurationSeconds,
  consumeReturnUrl,
  dismissPasskeyPrompt,
  formatRetryDuration,
  formatRevokedNotice,
  hasPasskeyHint,
  isPasskeyPromptDismissed,
  readAuthNotice,
  sanitizeAuthError,
  setPasskeyHint,
  type StoredAuthNotice,
} from './returnUrl';

interface LoginScreenProps {
  client: AuraWorkspaceClient;
  onAuthenticated: (returnTo?: string) => Promise<void>;
  onNavigate: (path: string) => void;
  mobileViewportOverride?: boolean;
}

type LoginSubView = 'main' | 'help' | 'key';
type QrUiState = 'loading' | 'pending' | 'paused' | 'expired' | 'rejected' | 'cancelled' | 'locked' | 'error';

interface ActiveQrAttempt {
  loginId: string;
  pollToken: string;
  qrUri: string;
  verificationCode: string;
  stay: boolean;
  deadlineMs: number;
  renewAtMs: number;
}

const QR_QUIET_ZONE = 4;
const DEFAULT_QR_TTL_SECONDS = 180;
const QR_POLL_INTERVAL_MS = 1_500;
const QR_RENEW_LEAD_SECONDS = 15;
const MAX_AUTO_RENEWALS = 10;
const SERVER_AWAY_RETRY_MS = 5_000;

function readInitialSubView(): LoginSubView {
  if (typeof window === 'undefined') {
    return 'main';
  }
  const params = new URLSearchParams(window.location.search);
  if (params.has('help') || params.get('mode') === 'recovery') {
    return 'help';
  }
  return 'main';
}

function detectMobileBrowser(): boolean {
  if (typeof window === 'undefined') {
    return false;
  }
  if (typeof window.matchMedia === 'function') {
    try {
      if (window.matchMedia('(max-width: 640px) and (pointer: coarse)').matches) {
        return true;
      }
    } catch {
    }
  }
  if (typeof navigator !== 'undefined') {
    return /Android|iPhone|iPod|Mobile/i.test(navigator.userAgent || '');
  }
  return false;
}

function formatCountdown(remainingSeconds: number): string {
  const totalSeconds = Math.max(0, Math.ceil(remainingSeconds));
  const minutes = Math.floor(totalSeconds / 60);
  const seconds = totalSeconds % 60;
  return `${minutes}:${String(seconds).padStart(2, '0')}`;
}

function extractRetryAfterSeconds(err: unknown, fallback = 600): number {
  if (err instanceof AuraApiError && err.details) {
    const raw = err.details.retry_after_seconds;
    if (typeof raw === 'number' && Number.isFinite(raw) && raw > 0) {
      return Math.ceil(raw);
    }
  }
  return fallback;
}

function isNetworkFailure(err: unknown): boolean {
  if (err instanceof AuraApiError) {
    return err.status === 0 || err.status === 502 || err.status === 503 || err.status === 504;
  }
  return err instanceof TypeError || (err instanceof Error && /network|fetch|offline|timed out|refused/i.test(err.message));
}

function formatCodeRedeemError(err: unknown): string {
  if (err instanceof AuraApiError) {
    if (err.status === 429 || err.code === 'cli_login_locked' || err.code === 'rate_limited') {
      const wait = formatRetryDuration(extractRetryAfterSeconds(err, 600));
      return `Too many tries. Wait ${wait} before trying another code, or use your phone.`;
    }
    if (err.code === 'cli_login_expired') {
      return 'This code expired. Create a fresh code and try again.';
    }
    if (err.code === 'cli_login_invalid') {
      return 'That code did not match. Check the letters and numbers and try again.';
    }
    return sanitizeAuthError(err, 'Could not sign in with that code.');
  }
  return sanitizeAuthError(err, 'Could not sign in with that code.');
}

function buildQrAttempt(started: WebQrLoginStartResponse, stay: boolean, capturedAtMs: number): ActiveQrAttempt {
  const ttlSeconds = computeSkewSafeDurationSeconds(
    started.expires_in_seconds,
    started.expires_at,
    started.server_time,
    DEFAULT_QR_TTL_SECONDS,
    capturedAtMs,
  );
  const deadlineMs = capturedAtMs + ttlSeconds * 1000;
  const renewLeadMs = Math.min(QR_RENEW_LEAD_SECONDS * 1000, Math.max(1000, Math.floor((ttlSeconds * 1000) / 3)));
  return {
    loginId: started.login_id,
    pollToken: started.poll_token,
    qrUri: started.qr_uri,
    verificationCode: started.verification_code,
    stay: typeof started.stay === 'boolean' ? started.stay : stay,
    deadlineMs,
    renewAtMs: Math.max(capturedAtMs + 1000, deadlineMs - renewLeadMs),
  };
}

export function LoginScreen({
  client,
  onAuthenticated,
  onNavigate,
  mobileViewportOverride,
}: LoginScreenProps) {
  const [subView, setSubView] = useState<LoginSubView>(readInitialSubView);
  const [optionsLoading, setOptionsLoading] = useState(true);
  const [loginOptions, setLoginOptions] = useState<WebLoginOptionsResponse | null>(null);
  const [serverAway, setServerAway] = useState(false);

  const [stay, setStay] = useState<boolean>(() => hasPasskeyHint());
  const [preferFingerprint] = useState<boolean>(() => hasPasskeyHint());
  const [isMobileBrowser] = useState<boolean>(() =>
    typeof mobileViewportOverride === 'boolean' ? mobileViewportOverride : detectMobileBrowser(),
  );
  const [mobileInlineOpen, setMobileInlineOpen] = useState(false);
  const [showInsecureHelp, setShowInsecureHelp] = useState(false);

  const [authNotice] = useState<StoredAuthNotice | null>(() => readAuthNotice());
  const [hasDraft] = useState<boolean>(() => hasStoredEncryptedDraft());

  const [fingerprintBusy, setFingerprintBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const [qrState, setQrState] = useState<QrUiState>('loading');
  const [qrSession, setQrSession] = useState<ActiveQrAttempt | null>(null);
  const [qrRemainingSeconds, setQrRemainingSeconds] = useState(0);
  const [qrError, setQrError] = useState<string | null>(null);
  const [qrLockoutSeconds, setQrLockoutSeconds] = useState(0);
  const [qrUriCopied, setQrUriCopied] = useState(false);
  const [showQrUriFallback, setShowQrUriFallback] = useState(false);

  const [codeInput, setCodeInput] = useState('');
  const [codeBusy, setCodeBusy] = useState(false);
  const [codeError, setCodeError] = useState<string | null>(null);
  const [commandCopied, setCommandCopied] = useState(false);
  const [browserPending, setBrowserPending] = useState<{
    loginId: string;
    pollToken: string;
    verificationCode: string;
    deadlineMs: number;
  } | null>(null);
  const [browserPendingSeconds, setBrowserPendingSeconds] = useState(0);
  const [browserPendingOutcome, setBrowserPendingOutcome] = useState<'pending' | 'rejected' | 'cancelled' | 'expired'>('pending');

  const [pendingKeySession, setPendingKeySession] = useState<WebSessionResponse | null>(null);
  const [enrollingKey, setEnrollingKey] = useState(false);

  const onAuthenticatedRef = useRef(onAuthenticated);
  onAuthenticatedRef.current = onAuthenticated;
  const unmountedRef = useRef(false);
  const stayRef = useRef(stay);
  stayRef.current = stay;
  const qrStateRef = useRef<QrUiState>(qrState);
  qrStateRef.current = qrState;

  const activeQrRef = useRef<ActiveQrAttempt | null>(null);
  const outgoingQrRef = useRef<ActiveQrAttempt | null>(null);
  const autoRenewalsRef = useRef(0);
  const qrStartingRef = useRef(false);
  const qrGenRef = useRef(0);
  const conditionalAbortRef = useRef<AbortController | null>(null);
  const copyTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  const webAuthnSupported = isWebAuthnSupported();
  const fingerprintPossible = Boolean(loginOptions?.fingerprint_possible && webAuthnSupported);
  const stayDays = loginOptions?.stay_days || 30;

  const updateSubView = useCallback((next: LoginSubView) => {
    setSubView(next);
    if (typeof window !== 'undefined' && window.location.pathname.startsWith('/login')) {
      const nextUrl = next === 'help' ? '/login?help' : next === 'key' ? '/login?key' : '/login';
      window.history.replaceState({}, '', nextUrl);
    }
  }, []);

  const clearCopyTimer = useCallback(() => {
    if (copyTimerRef.current !== null) {
      clearTimeout(copyTimerRef.current);
      copyTimerRef.current = null;
    }
  }, []);

  const abortConditional = useCallback(() => {
    if (conditionalAbortRef.current) {
      conditionalAbortRef.current.abort();
      conditionalAbortRef.current = null;
    }
  }, []);

  const cancelAllPendingQr = useCallback(
    (options?: { keepalive?: boolean }) => {
      const toCancel = [activeQrRef.current, outgoingQrRef.current].filter(
        (item): item is ActiveQrAttempt => item !== null,
      );
      activeQrRef.current = null;
      outgoingQrRef.current = null;
      for (const item of toCancel) {
        void client.cancelWebQrLogin(item.loginId, item.pollToken, options).catch(() => undefined);
      }
    },
    [client],
  );

  const finishAndReturn = useCallback(async () => {
    clearAuthNotice();
    const target = consumeReturnUrl();
    await onAuthenticatedRef.current(target);
  }, []);

  const handleSignedIn = useCallback(
    async (session: WebSessionResponse, method: 'fingerprint' | 'qr' | 'code') => {
      abortConditional();
      qrGenRef.current += 1;
      cancelAllPendingQr({ keepalive: true });
      setBrowserPending(null);
      if (method === 'fingerprint' || session.passkey_enrolled) {
        setPasskeyHint();
      }
      const effectiveStay = typeof session.stay === 'boolean' ? session.stay : stayRef.current;
      const shouldOfferFingerprint =
        effectiveStay &&
        fingerprintPossible &&
        !session.passkey_enrolled &&
        !isPasskeyPromptDismissed();
      if (shouldOfferFingerprint) {
        setPendingKeySession(session);
        updateSubView('key');
        return;
      }
      await finishAndReturn();
    },
    [abortConditional, cancelAllPendingQr, fingerprintPossible, finishAndReturn, updateSubView],
  );

  const loadOptions = useCallback(async () => {
    try {
      const opts = await client.getWebLoginOptions();
      if (unmountedRef.current) {
        return;
      }
      setLoginOptions({
        initialized: opts.initialized !== false,
        fingerprint_possible: Boolean(opts.fingerprint_possible),
        stay_days: typeof opts.stay_days === 'number' && opts.stay_days > 0 ? opts.stay_days : 30,
        max_days: typeof opts.max_days === 'number' && opts.max_days > 0 ? opts.max_days : 180,
        server_time: opts.server_time || new Date().toISOString(),
      });
      setServerAway(false);
    } catch (err) {
      if (unmountedRef.current) {
        return;
      }
      if (isNetworkFailure(err)) {
        setServerAway(true);
      } else {
        setLoginOptions({
          initialized: true,
          fingerprint_possible: webAuthnSupported,
          stay_days: 30,
          max_days: 180,
          server_time: new Date().toISOString(),
        });
        setServerAway(false);
      }
    } finally {
      if (!unmountedRef.current) {
        setOptionsLoading(false);
      }
    }
  }, [client, webAuthnSupported]);

  useEffect(() => {
    unmountedRef.current = false;
    if (typeof window !== 'undefined') {
      const params = new URLSearchParams(window.location.search);
      if (params.get('mode') === 'recovery') {
        window.history.replaceState({}, '', '/login?help');
      } else if (params.has('key')) {
        window.history.replaceState({}, '', '/login');
      }
    }
    void loadOptions();
    return () => {
      unmountedRef.current = true;
    };
  }, [loadOptions]);

  useEffect(() => {
    if (!serverAway) {
      return;
    }
    const timer = setInterval(() => {
      void loadOptions();
    }, SERVER_AWAY_RETRY_MS);
    return () => clearInterval(timer);
  }, [loadOptions, serverAway]);

  const startQrAttempt = useCallback(
    async (opts?: { isAutoRenewal?: boolean; resetRenewals?: boolean }) => {
      if (qrStartingRef.current) {
        return;
      }
      if (opts?.resetRenewals) {
        autoRenewalsRef.current = 0;
      }
      const isAutoRenewal = Boolean(opts?.isAutoRenewal);
      if (isAutoRenewal) {
        if (autoRenewalsRef.current >= MAX_AUTO_RENEWALS) {
          cancelAllPendingQr({ keepalive: true });
          setQrSession(null);
          setQrState('paused');
          return;
        }
        autoRenewalsRef.current += 1;
      }

      qrStartingRef.current = true;
      const gen = isAutoRenewal ? qrGenRef.current : qrGenRef.current + 1;
      if (!isAutoRenewal) {
        qrGenRef.current = gen;
        cancelAllPendingQr({ keepalive: true });
        setQrState('loading');
      }
      setQrError(null);
      setQrUriCopied(false);
      setShowQrUriFallback(false);

      try {
        const started = await client.startWebQrLogin(stayRef.current);
        if (unmountedRef.current || qrGenRef.current !== gen) {
          void client
            .cancelWebQrLogin(started.login_id, started.poll_token, { keepalive: true })
            .catch(() => undefined);
          return;
        }
        const now = Date.now();
        const attempt = buildQrAttempt(started, stayRef.current, now);
        if (isAutoRenewal && activeQrRef.current) {
          if (outgoingQrRef.current) {
            void client
              .cancelWebQrLogin(outgoingQrRef.current.loginId, outgoingQrRef.current.pollToken, { keepalive: true })
              .catch(() => undefined);
          }
          outgoingQrRef.current = activeQrRef.current;
        }
        activeQrRef.current = attempt;
        setQrSession(attempt);
        setQrRemainingSeconds(Math.max(0, Math.ceil((attempt.deadlineMs - now) / 1000)));
        setQrState('pending');
      } catch (err) {
        if (unmountedRef.current || qrGenRef.current !== gen) {
          return;
        }
        if (isNetworkFailure(err)) {
          setServerAway(true);
          return;
        }
        if (err instanceof AuraApiError && (err.status === 429 || err.code === 'qr_login_locked')) {
          const waitSec = extractRetryAfterSeconds(err, 600);
          setQrLockoutSeconds(waitSec);
          setQrState('locked');
          return;
        }
        setQrState('error');
        setQrError(sanitizeAuthError(err, 'Could not prepare a sign-in code.'));
      } finally {
        qrStartingRef.current = false;
      }
    },
    [cancelAllPendingQr, client],
  );

  const shouldRunQr =
    !optionsLoading &&
    !serverAway &&
    Boolean(loginOptions?.initialized) &&
    subView === 'main' &&
    !pendingKeySession &&
    !isMobileBrowser;

  useEffect(() => {
    if (!shouldRunQr) {
      return;
    }
    void startQrAttempt({ resetRenewals: true });
    return () => {
      qrGenRef.current += 1;
      cancelAllPendingQr({ keepalive: true });
    };
  }, [shouldRunQr, stay, startQrAttempt, cancelAllPendingQr]);

  useEffect(() => {
    const handlePageHide = () => {
      unmountedRef.current = true;
      qrGenRef.current += 1;
      abortConditional();
      cancelAllPendingQr({ keepalive: true });
    };
    window.addEventListener('pagehide', handlePageHide);
    return () => {
      window.removeEventListener('pagehide', handlePageHide);
      clearCopyTimer();
      abortConditional();
      cancelAllPendingQr({ keepalive: true });
    };
  }, [abortConditional, cancelAllPendingQr, clearCopyTimer]);

  useEffect(() => {
    if (!shouldRunQr || qrState !== 'pending') {
      return;
    }
    let stopped = false;
    const pollOne = async (attempt: ActiveQrAttempt, isOutgoing: boolean) => {
      try {
        const status = await client.pollWebQrLoginStatus(attempt.loginId, attempt.pollToken);
        if (stopped || unmountedRef.current) {
          return;
        }
        if (status.state === 'claimed' || (status.state === 'approved' && status.session)) {
          if (isOutgoing) {
            outgoingQrRef.current = null;
          } else {
            activeQrRef.current = null;
          }
          if (status.session) {
            await handleSignedIn(status.session, 'qr');
          } else {
            await finishAndReturn();
          }
          return;
        }
        if (status.state === 'rejected' || status.state === 'cancelled' || status.state === 'expired') {
          if (isOutgoing) {
            outgoingQrRef.current = null;
            return;
          }
          activeQrRef.current = null;
          if (status.state === 'expired' && document.visibilityState === 'visible') {
            void startQrAttempt({ isAutoRenewal: true });
            return;
          }
          setQrState(status.state);
        }
      } catch (err) {
        if (stopped || unmountedRef.current) {
          return;
        }
        if (isOutgoing) {
          outgoingQrRef.current = null;
          return;
        }
        if (err instanceof AuraApiError && err.status === 429) {
          return;
        }
        if (isNetworkFailure(err)) {
          setServerAway(true);
          return;
        }
        activeQrRef.current = null;
        if (err instanceof AuraApiError && (err.status === 404 || err.status === 410)) {
          setQrState('expired');
        } else {
          setQrState('error');
          setQrError(sanitizeAuthError(err, 'Sign-in code ended. Show a new code to try again.'));
        }
      }
    };

    const pollTimer = setInterval(() => {
      if (stopped || unmountedRef.current || document.visibilityState !== 'visible') {
        return;
      }
      const now = Date.now();
      const outgoing = outgoingQrRef.current;
      if (outgoing) {
        if (now >= outgoing.deadlineMs) {
          outgoingQrRef.current = null;
        } else {
          void pollOne(outgoing, true);
        }
      }
      const current = activeQrRef.current;
      if (current && now < current.deadlineMs) {
        void pollOne(current, false);
      }
    }, QR_POLL_INTERVAL_MS);

    const tickTimer = setInterval(() => {
      if (stopped || unmountedRef.current) {
        return;
      }
      const now = Date.now();
      const current = activeQrRef.current;
      if (!current) {
        return;
      }
      const rem = Math.max(0, Math.ceil((current.deadlineMs - now) / 1000));
      setQrRemainingSeconds(rem);

      if (document.visibilityState === 'visible') {
        if (now >= current.renewAtMs) {
          if (autoRenewalsRef.current >= MAX_AUTO_RENEWALS) {
            if (now >= current.deadlineMs) {
              cancelAllPendingQr({ keepalive: true });
              setQrSession(null);
              setQrState('paused');
            }
          } else {
            void startQrAttempt({ isAutoRenewal: true });
          }
        }
      } else if (now >= current.deadlineMs) {
        activeQrRef.current = null;
        setQrState('expired');
      }
    }, 1000);

    return () => {
      stopped = true;
      clearInterval(pollTimer);
      clearInterval(tickTimer);
    };
  }, [cancelAllPendingQr, client, finishAndReturn, handleSignedIn, qrState, shouldRunQr, startQrAttempt]);

  useEffect(() => {
    if (!shouldRunQr) {
      return;
    }
    const handleVisibility = () => {
      if (document.visibilityState !== 'visible' || unmountedRef.current) {
        return;
      }
      if (qrStateRef.current !== 'pending' && qrStateRef.current !== 'expired') {
        return;
      }
      const now = Date.now();
      const current = activeQrRef.current;
      if (qrStateRef.current === 'expired' || !current || now >= current.renewAtMs || now >= current.deadlineMs) {
        void startQrAttempt({ isAutoRenewal: true });
      }
    };
    document.addEventListener('visibilitychange', handleVisibility);
    return () => {
      document.removeEventListener('visibilitychange', handleVisibility);
    };
  }, [shouldRunQr, startQrAttempt]);

  useEffect(() => {
    if (qrState !== 'locked' || qrLockoutSeconds <= 0) {
      return;
    }
    const timer = setInterval(() => {
      setQrLockoutSeconds((prev) => (prev <= 1 ? 0 : prev - 1));
    }, 1000);
    return () => clearInterval(timer);
  }, [qrLockoutSeconds, qrState]);

  useEffect(() => {
    if (
      optionsLoading ||
      serverAway ||
      !loginOptions?.initialized ||
      subView !== 'main' ||
      pendingKeySession ||
      !fingerprintPossible ||
      !preferFingerprint
    ) {
      return;
    }
    let active = true;
    const runConditional = async () => {
      const available = await isConditionalMediationAvailable();
      if (!active || !available) {
        return;
      }
      const controller = new AbortController();
      conditionalAbortRef.current = controller;
      try {
        const begin = await client.beginPasskeyLogin();
        if (!active || controller.signal.aborted) {
          return;
        }
        const opts: WebAuthnRequestOptions = {
          challenge: begin.challenge || '',
          rpId: begin.rpId || window.location.hostname,
          userVerification: begin.userVerification || 'required',
          timeout: begin.timeout || 120000,
          allowCredentials: begin.allowCredentials,
        };
        const assertion = await getWebAuthnAssertion(opts, {
          mediation: 'conditional',
          signal: controller.signal,
        });
        if (!active || controller.signal.aborted) {
          return;
        }
        const session = await client.finishPasskeyLogin(assertion, begin.challenge, stayRef.current);
        await handleSignedIn(session, 'fingerprint');
      } catch {
        return;
      } finally {
        if (conditionalAbortRef.current === controller) {
          conditionalAbortRef.current = null;
        }
      }
    };
    void runConditional();
    return () => {
      active = false;
      abortConditional();
    };
  }, [
    abortConditional,
    client,
    fingerprintPossible,
    handleSignedIn,
    loginOptions?.initialized,
    optionsLoading,
    pendingKeySession,
    preferFingerprint,
    serverAway,
    subView,
  ]);

  useEffect(() => {
    if (!browserPending || browserPendingOutcome !== 'pending') {
      return;
    }
    let stopped = false;
    const tickTimer = setInterval(() => {
      const rem = Math.max(0, Math.ceil((browserPending.deadlineMs - Date.now()) / 1000));
      setBrowserPendingSeconds(rem);
      if (rem === 0) {
        setBrowserPendingOutcome('expired');
      }
    }, 1000);
    const pollTimer = setInterval(() => {
      if (stopped || unmountedRef.current || Date.now() >= browserPending.deadlineMs) {
        return;
      }
      void client
        .pollWebQrLoginStatus(browserPending.loginId, browserPending.pollToken)
        .then(async (status) => {
          if (stopped || unmountedRef.current) {
            return;
          }
          if (status.state === 'claimed' || (status.state === 'approved' && status.session)) {
            if (status.session) {
              await handleSignedIn(status.session, 'code');
            } else {
              await finishAndReturn();
            }
            return;
          }
          if (status.state === 'rejected' || status.state === 'cancelled' || status.state === 'expired') {
            setBrowserPendingOutcome(status.state);
          }
        })
        .catch(() => undefined);
    }, QR_POLL_INTERVAL_MS);
    return () => {
      stopped = true;
      clearInterval(tickTimer);
      clearInterval(pollTimer);
    };
  }, [browserPending, browserPendingOutcome, client, finishAndReturn, handleSignedIn]);

  const qrMatrix = useMemo(() => {
    if (!qrSession?.qrUri) {
      return null;
    }
    try {
      return encodeQrMatrix(qrSession.qrUri);
    } catch {
      return null;
    }
  }, [qrSession]);

  const handleFingerprintLogin = async () => {
    setError(null);
    if (!fingerprintPossible) {
      setError('Fingerprint sign-in is not available here. Use your phone instead.');
      return;
    }
    abortConditional();
    setFingerprintBusy(true);
    try {
      const begin = await client.beginPasskeyLogin();
      const opts: WebAuthnRequestOptions = {
        challenge: begin.challenge || '',
        rpId: begin.rpId || window.location.hostname,
        userVerification: begin.userVerification || 'required',
        timeout: begin.timeout || 120000,
        allowCredentials: begin.allowCredentials,
      };
      const assertion = await getWebAuthnAssertion(opts);
      const session = await client.finishPasskeyLogin(assertion, begin.challenge, stayRef.current);
      await handleSignedIn(session, 'fingerprint');
    } catch (err) {
      if (isNetworkFailure(err)) {
        setServerAway(true);
        return;
      }
      setError('Fingerprint sign-in did not complete. Try again or use your phone.');
    } finally {
      setFingerprintBusy(false);
    }
  };

  const handleRedeemCode = async (event: FormEvent) => {
    event.preventDefault();
    const trimmed = codeInput.trim();
    if (!trimmed) {
      return;
    }
    setCodeError(null);
    setCodeBusy(true);
    try {
      const res = await client.redeemWebCliLogin(trimmed, stayRef.current);
      setCodeInput('');
      if (res.kind === 'browser_pending' && res.login_id && res.poll_token && res.verification_code) {
        const now = Date.now();
        const dur = computeSkewSafeDurationSeconds(
          res.expires_in_seconds,
          res.expires_at,
          res.server_time,
          120,
          now,
        );
        setBrowserPending({
          loginId: res.login_id,
          pollToken: res.poll_token,
          verificationCode: res.verification_code,
          deadlineMs: now + dur * 1000,
        });
        setBrowserPendingSeconds(dur);
        setBrowserPendingOutcome('pending');
        return;
      }
      if (res.session) {
        await handleSignedIn(res.session, 'code');
      } else {
        await finishAndReturn();
      }
    } catch (err) {
      if (isNetworkFailure(err)) {
        setServerAway(true);
        return;
      }
      setCodeError(formatCodeRedeemError(err));
    } finally {
      setCodeBusy(false);
    }
  };

  const handleEnrollFingerprint = async () => {
    setError(null);
    setEnrollingKey(true);
    try {
      const creation = await client.beginWebAuthnRegistration();
      const attestation = await createWebAuthnCredential(creation);
      await client.finishWebAuthnRegistration(attestation);
      setPasskeyHint();
      await finishAndReturn();
    } catch (err) {
      setError(sanitizeAuthError(err, 'Could not set up fingerprint sign-in.'));
    } finally {
      setEnrollingKey(false);
    }
  };

  const handleSkipFingerprintOffer = async () => {
    dismissPasskeyPrompt();
    await finishAndReturn();
  };

  const handleCopyCommand = async () => {
    if (typeof navigator === 'undefined' || !navigator.clipboard?.writeText) {
      return;
    }
    try {
      await navigator.clipboard.writeText('aura web login');
      setCommandCopied(true);
      setTimeout(() => setCommandCopied(false), 1800);
    } catch {
    }
  };

  const revokedBannerText = formatRevokedNotice(authNotice);

  if (optionsLoading) {
    return (
      <div className="signin-shell">
        <div className="signin-card" data-testid="login-loading-skeleton">
          <div className="signin-header">
            <AuraBrandMark size={32} />
            <div>
              <h1 className="signin-title">Aura</h1>
              <p className="signin-subtitle">Preparing sign-in…</p>
            </div>
          </div>
          <Skeleton rows={4} showAvatar={false} label="Preparing sign-in" />
        </div>
      </div>
    );
  }

  if (serverAway) {
    return (
      <div className="signin-shell">
        <div className="signin-card" data-testid="login-server-away">
          <div className="signin-header">
            <AuraBrandMark size={32} />
            <div>
              <h1 className="signin-title">Aura is away</h1>
              <p className="signin-subtitle">Checking again every 5 seconds.</p>
            </div>
          </div>
          <div className="signin-banner" role="status">
            <span>Cannot reach your Aura right now. Make sure the computer running Aura is on.</span>
          </div>
          <div className="signin-row-end">
            <button
              type="button"
              className="btn btn-primary"
              onClick={() => void loadOptions()}
              data-testid="login-try-now-btn"
            >
              <RefreshIcon size={16} />
              <span>Try now</span>
            </button>
          </div>
        </div>
      </div>
    );
  }

  if (loginOptions && !loginOptions.initialized) {
    return (
      <div className="signin-shell">
        <div className="signin-card" data-testid="login-uninitialized">
          <div className="signin-header">
            <AuraBrandMark size={32} />
            <div>
              <h1 className="signin-title">Nobody owns this Aura yet</h1>
              <p className="signin-subtitle">Finish first-time setup before signing in.</p>
            </div>
          </div>
          <button
            type="button"
            className="btn btn-primary signin-primary-btn"
            onClick={() => onNavigate('/setup')}
            data-testid="login-open-setup-btn"
          >
            Show me where
          </button>
        </div>
      </div>
    );
  }

  if (subView === 'key' && pendingKeySession) {
    return (
      <div className="signin-shell">
        <div className="signin-card" data-testid="post-login-fingerprint-prompt">
          <div className="signin-header">
            <AuraBrandMark size={32} />
            <div>
              <h1 className="signin-title">Next time with your fingerprint?</h1>
              <p className="signin-subtitle">Sign back in on this browser with one tap, without reaching for your phone.</p>
            </div>
          </div>

          <div className="signin-banner signin-banner-success" role="status">
            <span className="signin-row-tight">
              <CheckCircleIcon size={16} />
              <span>You&apos;re signed in.</span>
            </span>
          </div>

          {error && (
            <div className="signin-banner signin-banner-danger" role="alert">
              <span>{error}</span>
            </div>
          )}

          <div className="signin-row">
            <button
              type="button"
              className="btn btn-ghost"
              disabled={enrollingKey}
              onClick={() => void handleSkipFingerprintOffer()}
              data-testid="skip-fingerprint-btn"
            >
              Not now
            </button>
            <button
              type="button"
              className="btn btn-primary"
              disabled={enrollingKey}
              onClick={() => void handleEnrollFingerprint()}
              data-testid="enable-fingerprint-btn"
            >
              <FingerprintIcon size={18} />
              <span>{enrollingKey ? 'Setting up…' : 'Use fingerprint'}</span>
            </button>
          </div>
        </div>
      </div>
    );
  }

  const stayToggle = (
    <label className="signin-stay-toggle" data-testid="stay-signed-in-toggle">
      <input
        type="checkbox"
        className="signin-stay-checkbox"
        checked={stay}
        onChange={(e) => setStay(e.target.checked)}
        data-testid="stay-signed-in-checkbox"
      />
      <span className="signin-stay-copy">
        <span className="signin-stay-label">This is my own computer</span>
        <span className="signin-stay-hint">
          {stay
            ? `Stays signed in for up to ${stayDays} days when you use Aura.`
            : 'Signs you out when you close this browser.'}
        </span>
      </span>
    </label>
  );

  if (subView === 'help') {
    return (
      <div className="signin-shell">
        <div className="signin-card signin-card-wide" data-testid="login-help-screen">
          <div className="signin-header">
            <AuraBrandMark size={32} />
            <div>
              <h1 className="signin-title">Other ways to sign in</h1>
              <p className="signin-subtitle">Choose whichever device you have with you right now.</p>
            </div>
          </div>

          {stayToggle}

          <section className="signin-help-option" aria-label="Sign in with a code">
            <strong className="signin-stay-label">Use another browser</strong>
            <span className="signin-stay-hint">
              On a browser where you&apos;re already signed in, open Settings and choose &ldquo;Let another browser
              in&rdquo; to get an 8-character code.
            </span>

            {browserPending ? (
              <div className="signin-stack" data-testid="browser-login-pending-panel">
                {browserPendingOutcome === 'pending' ? (
                  <>
                    <div className="signin-row">
                      <span className="signin-stay-label">Tap this number on your other browser:</span>
                      <span className="badge mono" data-testid="browser-pending-countdown">
                        {formatCountdown(browserPendingSeconds)}
                      </span>
                    </div>
                    <div className="signin-number-badge" data-testid="browser-pending-number">
                      {browserPending.verificationCode.split('').map((digit, idx) => (
                        <span key={`${idx}-${digit}`} className="signin-number-digit">
                          {digit}
                        </span>
                      ))}
                    </div>
                  </>
                ) : (
                  <div className="signin-banner signin-banner-danger" role="alert">
                    <span>
                      {browserPendingOutcome === 'rejected'
                        ? 'Not signed in. The other browser refused this request.'
                        : browserPendingOutcome === 'cancelled'
                          ? 'Wrong number. Nobody was let in.'
                          : 'That code expired. Try again with a fresh code.'}
                    </span>
                  </div>
                )}
                <div className="signin-row-end">
                  <button
                    type="button"
                    className="btn btn-sm"
                    onClick={() => {
                      setBrowserPending(null);
                      setBrowserPendingOutcome('pending');
                    }}
                  >
                    Enter another code
                  </button>
                </div>
              </div>
            ) : (
              <form className="signin-stack" onSubmit={(e) => void handleRedeemCode(e)} data-testid="help-code-form">
                <label className="field-label" htmlFor="help-signin-code-input">
                  Code from another browser or from your computer
                </label>
                <input
                  id="help-signin-code-input"
                  className="input mono"
                  value={codeInput}
                  onChange={(e) => setCodeInput(e.target.value)}
                  placeholder="XXXX-XXXX"
                  autoComplete="one-time-code"
                  aria-invalid={Boolean(codeError)}
                  disabled={codeBusy}
                  data-testid="help-signin-code-input"
                />
                {codeError && (
                  <div className="signin-banner signin-banner-danger" role="alert" data-testid="help-code-error">
                    <span>{codeError}</span>
                  </div>
                )}
                <div className="signin-row-end">
                  <button
                    type="submit"
                    className="btn btn-primary"
                    disabled={!codeInput.trim() || codeBusy}
                    data-testid="help-code-submit-btn"
                  >
                    {codeBusy ? 'Checking…' : 'Continue'}
                  </button>
                </div>
              </form>
            )}
          </section>

          <section className="signin-help-option" aria-label="Use the computer where Aura runs">
            <span className="signin-row-tight">
              <TerminalIcon size={16} />
              <strong className="signin-stay-label">Use the computer where Aura runs</strong>
            </span>
            <span className="signin-stay-hint">
              Run this command on that computer, then paste the 16-character code above.
            </span>
            <div className="signin-command-box">
              <code>aura web login</code>
              <button
                type="button"
                className="btn btn-ghost btn-sm"
                onClick={() => void handleCopyCommand()}
                data-testid="copy-host-login-cmd-btn"
              >
                <CopyIcon size={14} />
                <span>{commandCopied ? 'Copied' : 'Copy'}</span>
              </button>
            </div>
          </section>

          <div className="signin-footer">
            <button
              type="button"
              className="btn btn-ghost"
              onClick={() => {
                setBrowserPending(null);
                setCodeError(null);
                updateSubView('main');
              }}
              data-testid="help-back-to-phone-btn"
            >
              Use my phone
            </button>
          </div>
        </div>
      </div>
    );
  }

  if (isMobileBrowser) {
    return (
      <div className="signin-shell">
        <div className="signin-card" data-testid="login-mobile-browser-screen">
          <div className="signin-header">
            <AuraBrandMark size={32} />
            <div>
              <h1 className="signin-title">Sign in to Aura</h1>
              <p className="signin-subtitle">Use the Aura app on this phone for the smoothest experience.</p>
            </div>
          </div>

          {revokedBannerText && (
            <div className="signin-banner signin-banner-warn" role="status" data-testid="login-auth-notice">
              <span>{revokedBannerText}</span>
            </div>
          )}

          {hasDraft && (
            <div className="signin-banner" role="status" data-testid="login-draft-kept-notice">
              <span>Your unsent message is kept and will return once you sign in.</span>
            </div>
          )}

          <div className="signin-stack">
            <a href="aura://web-login" className="btn btn-primary signin-primary-btn" data-testid="open-aura-app-btn">
              <SmartphoneIcon size={18} />
              <span>Open in the Aura app</span>
            </a>
            <button
              type="button"
              className="btn signin-primary-btn"
              onClick={() => setMobileInlineOpen((v) => !v)}
              data-testid="mobile-signin-here-btn"
            >
              Sign in here instead
            </button>
            <span className="signin-stay-hint">
              Don&apos;t have the app yet?{' '}
              <a
                href="https://github.com/anggasct/aura/releases/latest"
                target="_blank"
                rel="noreferrer"
                data-testid="get-aura-app-link"
              >
                Get the Aura app
              </a>
            </span>
          </div>

          {mobileInlineOpen && (
            <div className="signin-stack" data-testid="mobile-inline-signin">
              {stayToggle}
              {fingerprintPossible ? (
                <button
                  type="button"
                  className="btn btn-primary signin-primary-btn"
                  disabled={fingerprintBusy}
                  onClick={() => void handleFingerprintLogin()}
                  data-testid="fingerprint-login-btn"
                >
                  <FingerprintIcon size={18} />
                  <span>{fingerprintBusy ? 'Checking fingerprint…' : 'Sign in with fingerprint'}</span>
                </button>
              ) : (
                <div className="signin-banner" role="status" data-testid="insecure-origin-notice">
                  <div className="signin-stack">
                    <span>
                      Fingerprint sign-in isn&apos;t available on this address. Use the Aura app or another way to sign
                      in.
                    </span>
                    {showInsecureHelp && (
                      <span className="signin-stay-hint">
                        Browsers only allow fingerprint sign-in over HTTPS or directly on this computer (localhost).
                      </span>
                    )}
                    <div className="signin-row-tight">
                      <button
                        type="button"
                        className="btn btn-ghost btn-sm"
                        onClick={() => setShowInsecureHelp((v) => !v)}
                        data-testid="insecure-show-me-how-btn"
                      >
                        {showInsecureHelp ? 'Hide details' : 'Show me how'}
                      </button>
                    </div>
                  </div>
                </div>
              )}
              {error && (
                <div className="signin-banner signin-banner-danger" role="alert">
                  <span>{error}</span>
                </div>
              )}
              <button
                type="button"
                className="btn btn-ghost"
                onClick={() => updateSubView('help')}
                data-testid="cant-sign-in-btn"
              >
                I can&apos;t sign in
              </button>
            </div>
          )}
        </div>
      </div>
    );
  }

  const fingerprintBlock = fingerprintPossible ? (
    <div className="signin-stack" data-testid="fingerprint-login-block">
      <button
        type="button"
        className={`btn ${preferFingerprint ? 'btn-primary' : ''} signin-primary-btn`}
        disabled={fingerprintBusy}
        onClick={() => void handleFingerprintLogin()}
        data-testid="fingerprint-login-btn"
      >
        <FingerprintIcon size={18} />
        <span>{fingerprintBusy ? 'Checking fingerprint…' : 'Sign in with fingerprint'}</span>
      </button>
    </div>
  ) : !loginOptions?.fingerprint_possible ? (
    <div className="signin-banner" role="status" data-testid="insecure-origin-notice">
      <div className="signin-stack">
        <span>Fingerprint sign-in isn&apos;t available on this address. Use your phone instead.</span>
        {showInsecureHelp && (
          <span className="signin-stay-hint">
            Browsers only allow fingerprint sign-in over HTTPS or directly on this computer (localhost).
          </span>
        )}
        <div className="signin-row-tight">
          <button
            type="button"
            className="btn btn-ghost btn-sm"
            onClick={() => setShowInsecureHelp((v) => !v)}
            data-testid="insecure-show-me-how-btn"
          >
            {showInsecureHelp ? 'Hide details' : 'Show me how'}
          </button>
        </div>
      </div>
    </div>
  ) : null;

  const qrBlock = (
    <section className="signin-qr-panel" aria-label="Sign in with your phone" data-testid="login-qr-panel">
      <div className="signin-row">
        <span className="signin-row-tight">
          <QrCodeIcon size={16} />
          <strong className="signin-stay-label">Use your phone</strong>
        </span>
        {qrState === 'pending' && (
          <span className="badge mono" data-testid="qr-login-countdown">
            {formatCountdown(qrRemainingSeconds)}
          </span>
        )}
      </div>

      {qrState === 'loading' && <Skeleton rows={3} showAvatar={false} label="Preparing sign-in code" />}

      {qrState === 'pending' && qrSession && qrMatrix && (
        <div className="signin-qr-body">
          <div className="signin-qr-frame">
            <svg
              viewBox={`0 0 ${qrMatrix.size + QR_QUIET_ZONE * 2} ${qrMatrix.size + QR_QUIET_ZONE * 2}`}
              width={148}
              height={148}
              shapeRendering="crispEdges"
              role="img"
              aria-label="QR code to sign in with your phone"
              data-testid="login-qr-svg"
              data-qr-version={qrMatrix.version}
              data-qr-size={qrMatrix.size}
            >
              <rect
                width={qrMatrix.size + QR_QUIET_ZONE * 2}
                height={qrMatrix.size + QR_QUIET_ZONE * 2}
                fill="var(--qr-bg)"
              />
              {qrMatrix.modules.map((row, r) =>
                row.map((cell, c) =>
                  cell ? (
                    <rect
                      key={`${r}-${c}`}
                      x={c + QR_QUIET_ZONE}
                      y={r + QR_QUIET_ZONE}
                      width={1}
                      height={1}
                      fill="var(--qr-fg)"
                    />
                  ) : null,
                ),
              )}
            </svg>
          </div>

          <div className="signin-qr-info">
            <span className="signin-stay-hint">Tap this number on your phone:</span>
            <div
              className="signin-number-badge"
              data-testid="qr-verification-code"
              aria-label={`Verification number ${qrSession.verificationCode}`}
            >
              {qrSession.verificationCode.split('').map((digit, idx) => (
                <span key={`${idx}-${digit}`} className="signin-number-digit">
                  {digit}
                </span>
              ))}
            </div>
            <span className="signin-stay-hint">Scan the code with the Aura app on your phone.</span>

            <details className="signin-details">
              <summary className="signin-details-summary">Technical details</summary>
              <div className="signin-details-body">
                <div className="signin-row-tight">
                  <button
                    type="button"
                    className="btn btn-sm"
                    data-testid="copy-qr-uri-btn"
                    onClick={() => {
                      const uri = qrSession.qrUri;
                      if (typeof navigator !== 'undefined' && navigator.clipboard?.writeText) {
                        void navigator.clipboard
                          .writeText(uri)
                          .then(() => {
                            setShowQrUriFallback(false);
                            setQrUriCopied(true);
                            clearCopyTimer();
                            copyTimerRef.current = setTimeout(() => {
                              copyTimerRef.current = null;
                              setQrUriCopied(false);
                            }, 1800);
                          })
                          .catch(() => setShowQrUriFallback(true));
                      } else {
                        setShowQrUriFallback(true);
                      }
                    }}
                  >
                    <CopyIcon size={14} />
                    <span>{qrUriCopied ? 'Copied' : 'Copy sign-in link'}</span>
                  </button>
                </div>
                {showQrUriFallback && (
                  <input
                    type="text"
                    readOnly
                    className="input input-sm mono"
                    aria-label="Sign-in link"
                    data-testid="qr-uri-fallback-input"
                    value={qrSession.qrUri}
                    onFocus={(e) => e.currentTarget.select()}
                  />
                )}
              </div>
            </details>
          </div>
        </div>
      )}

      {qrState === 'paused' && (
        <div className="signin-row" data-testid="qr-paused-state">
          <span className="signin-stay-hint" role="status">
            Auto-refresh paused to keep things quiet.
          </span>
          <button
            type="button"
            className="btn btn-primary btn-sm"
            onClick={() => void startQrAttempt({ resetRenewals: true })}
            data-testid="show-new-code-btn"
          >
            <RefreshIcon size={14} />
            <span>Show a new code</span>
          </button>
        </div>
      )}

      {qrState === 'locked' && (
        <div className="signin-row" data-testid="qr-locked-state">
          <span className="signin-stay-hint" role="alert">
            {qrLockoutSeconds > 0
              ? `Too many tries. Wait ${formatRetryDuration(qrLockoutSeconds)} before trying again.`
              : 'You can try again now.'}
          </span>
          {qrLockoutSeconds === 0 && (
            <button
              type="button"
              className="btn btn-primary btn-sm"
              onClick={() => void startQrAttempt({ resetRenewals: true })}
              data-testid="qr-lockout-retry-btn"
            >
              Try again
            </button>
          )}
        </div>
      )}

      {(qrState === 'rejected' || qrState === 'cancelled' || qrState === 'expired' || qrState === 'error') && (
        <div className="signin-row" data-testid={`qr-${qrState}-state`}>
          <span
            className="signin-stay-hint"
            role={qrState === 'rejected' || qrState === 'cancelled' || qrState === 'error' ? 'alert' : 'status'}
          >
            {qrError ||
              (qrState === 'rejected'
                ? 'Not signed in. Refused on your phone.'
                : qrState === 'cancelled'
                  ? 'Wrong number. Nobody was let in.'
                  : 'That code expired.')}
          </span>
          <button
            type="button"
            className="btn btn-primary btn-sm"
            onClick={() => void startQrAttempt({ resetRenewals: true })}
            data-testid="refresh-qr-btn"
          >
            <RefreshIcon size={14} />
            <span>{qrState === 'cancelled' ? 'Scan again' : qrState === 'rejected' ? 'Try again' : 'Show a new code'}</span>
          </button>
        </div>
      )}
    </section>
  );

  return (
    <div className="signin-shell">
      <div className="signin-card signin-card-wide" data-testid="login-screen">
        <div className="signin-header">
          <AuraBrandMark size={32} />
          <div>
            <h1 className="signin-title">Sign in to Aura</h1>
            <p className="signin-subtitle">
              {preferFingerprint && fingerprintPossible
                ? 'Use your fingerprint or scan with your phone.'
                : 'Scan with your phone to sign in.'}
            </p>
          </div>
        </div>

        <input
          type="text"
          name="username"
          autoComplete="username webauthn"
          aria-hidden="true"
          tabIndex={-1}
          className="signin-sr-input"
          readOnly
          value=""
        />

        {revokedBannerText && (
          <div className="signin-banner signin-banner-warn" role="status" data-testid="login-auth-notice">
            <span>{revokedBannerText}</span>
          </div>
        )}

        {hasDraft && (
          <div className="signin-banner" role="status" data-testid="login-draft-kept-notice">
            <span>Your unsent message is kept and will return once you sign in.</span>
          </div>
        )}

        {error && (
          <div className="signin-banner signin-banner-danger" role="alert" data-testid="login-error-banner">
            <span>{error}</span>
          </div>
        )}

        {stayToggle}

        {preferFingerprint && fingerprintPossible ? (
          <>
            {fingerprintBlock}
            {qrBlock}
          </>
        ) : (
          <>
            {qrBlock}
            {fingerprintBlock}
          </>
        )}

        <div className="signin-footer">
          <button
            type="button"
            className="btn btn-ghost btn-sm"
            onClick={() => updateSubView('help')}
            data-testid="cant-sign-in-btn"
          >
            I can&apos;t sign in
          </button>
          <button
            type="button"
            className="btn btn-ghost btn-sm"
            onClick={() => onNavigate('/setup')}
            data-testid="first-setup-link-btn"
          >
            First-time setup
          </button>
        </div>
      </div>
    </div>
  );
}
