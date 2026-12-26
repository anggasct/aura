package smarthome

import (
	"context"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/secret"
)

const (
	ruleTickInterval         = 15 * time.Second
	hygieneSweepInterval     = 24 * time.Hour
	disconnectRetentionDays  = 30 * 24 * time.Hour
	missingRetentionDays     = 30 * 24 * time.Hour
	smarthomeVaultSecretName = "smarthome_token"
)

func (s *Service) RunSupervisor(ctx context.Context) error {
	if s == nil {
		return errorf(ErrorCodeInvalidArgument, "smarthome service is not initialized")
	}
	pruneTicker := time.NewTicker(defaultPruneInterval)
	defer pruneTicker.Stop()
	ruleTicker := time.NewTicker(ruleTickInterval)
	defer ruleTicker.Stop()
	hygieneTicker := time.NewTicker(hygieneSweepInterval)
	defer hygieneTicker.Stop()

	var (
		childCancel context.CancelFunc
		childDone   chan error
	)
	stopChild := func() {
		if childCancel != nil {
			childCancel()
			if childDone != nil {
				<-childDone
			}
			childCancel = nil
			childDone = nil
		}
	}
	defer stopChild()
	defer s.cancelPendingCommands()

	startChild := func() {
		stopChild()
		bridge := s.Bridge()
		cfg := s.Config()
		if !cfg.Enabled || bridge == nil {
			return
		}
		childCtx, cancel := context.WithCancel(ctx)
		childCancel = cancel
		childDone = make(chan error, 1)
		go func(b HomeBridge, runCtx context.Context, doneCancel context.CancelFunc) {
			defer doneCancel()
			childDone <- b.Subscribe(runCtx, func(evCtx context.Context, evt *StateChangeEvent) {
				if _, err := s.HandleStateChange(evCtx, evt); err != nil {
					s.logger.WarnContext(evCtx, "smarthome event handling failed", "component", "smarthome", "error", err.Error())
				}
			}, func(online bool, reason string) {
				s.SetBridgeOnline(online, reason)
				if !online {
					_ = s.store.DeleteAllPendingTimers(runCtx)
				} else {
					if info, err := b.Probe(runCtx); err == nil {
						s.stateMu.Lock()
						s.bridgeStatus.HAVersion = info.Version
						s.stateMu.Unlock()
						_ = s.store.UpsertConnectionMeta(runCtx, &ConnectionMeta{
							HAVersion:      info.Version,
							HALocationName: info.LocationName,
							HAUnitSystem:   info.UnitSystem,
							HATimezone:     info.Timezone,
							HALatitude:     info.Latitude,
							HALongitude:    info.Longitude,
							LastSyncAt:     s.now().UTC(),
						}, s.now().UTC())
					}
					_, _, _, _ = s.SyncDevices(runCtx)
				}
			})
		}(bridge, childCtx, cancel)
	}

	startChild()
	_ = s.RunHygieneSweep(ctx)

	for {
		select {
		case <-ctx.Done():
			stopChild()
			return ctx.Err()
		case <-s.reloadCh:
			startChild()
		case err := <-childDone:
			childCancel = nil
			childDone = nil
			if err != nil && fault.HasCode(err, ErrorCodeAuthFailed) {
				s.SetBridgeOnline(false, "auth_failed")
				s.notifyAuthFailed(ctx)
			}
		case <-ruleTicker.C:
			_ = s.TickRules(ctx, s.now().UTC())
		case <-pruneTicker.C:
			retention := time.Duration(s.Config().EventLogRetention)
			if retention > 0 {
				_, _ = s.store.PruneExpired(ctx, retention, s.now().UTC())
			}
		case <-hygieneTicker.C:
			_ = s.RunHygieneSweep(ctx)
		}
	}
}

func (s *Service) signalReload() {
	select {
	case s.reloadCh <- struct{}{}:
	default:
	}
}

func (s *Service) ApplyConfig(ctx context.Context, nextCfgPtr *Config) error {
	if s == nil || nextCfgPtr == nil {
		return errorf(ErrorCodeInvalidArgument, "smarthome service is not initialized")
	}
	nextCfg := *nextCfgPtr
	var newBridge HomeBridge
	if nextCfg.Enabled && strings.TrimSpace(nextCfg.BaseURL) != "" {
		if s.bridgeFactory != nil {
			b, err := s.bridgeFactory(nextCfg)
			if err != nil {
				return err
			}
			newBridge = b
		} else {
			b, err := NewHomeAssistantBridge(&HomeAssistantBridgeConfig{
				Config:   nextCfg,
				Resolver: s.resolver,
				Vault:    s.vault,
				Logger:   s.logger,
				Now:      s.now,
			})
			if err != nil {
				return err
			}
			newBridge = b
		}
	}

	s.cfgMu.Lock()
	s.cfg = nextCfg
	s.cfgMu.Unlock()

	s.bridgeMu.Lock()
	s.bridge = newBridge
	s.bridgeMu.Unlock()

	if !nextCfg.Enabled || newBridge == nil {
		_ = s.store.DeleteAllPendingTimers(ctx)
		s.SetBridgeOnline(false, "disconnected")
	} else {
		s.SetBridgeOnline(false, "not_connected")
	}

	s.signalReload()
	return nil
}

func (s *Service) TestConnection(ctx context.Context, baseURL, token, tlsCAPEM string) ConnectionProbeResult {
	cfg := s.Config()
	tok := strings.TrimSpace(token)
	if tok == "" && !cfg.TokenRef.IsZero() {
		if resolved, err := resolveBearerToken(cfg.TokenRef); err == nil {
			tok = resolved
		}
	}
	info, count, cleartext, err := ProbeCandidateConnection(
		ctx,
		baseURL,
		tok,
		tlsCAPEM,
		cfg.TLSCAFile,
		cfg.AllowPrivateEndpoint,
		s.resolver,
		time.Duration(cfg.RequestTimeout),
	)
	if err != nil {
		errCode := "ha_unreachable"
		msg := "Home Assistant could not be reached at that address."
		switch {
		case fault.HasCode(err, ErrorCodeInvalidEndpoint):
			errCode = "invalid_endpoint"
			msg = "That address is not allowed by your network settings."
		case fault.HasCode(err, ErrorCodeInvalidTLSCA):
			errCode = "invalid_tls_ca"
			msg = "The TLS certificate is not trusted. Paste your CA certificate PEM to trust it."
		case fault.HasCode(err, ErrorCodeAuthFailed):
			errCode = "ha_auth_failed"
			msg = "Home Assistant rejected that key."
		}
		return ConnectionProbeResult{
			OK:               false,
			CleartextWarning: cleartext,
			ErrorCode:        errCode,
			Message:          msg,
		}
	}
	return ConnectionProbeResult{
		OK:               true,
		HAVersion:        info.Version,
		LocationName:     info.LocationName,
		UnitSystem:       info.UnitSystem,
		Timezone:         info.Timezone,
		EntityCount:      count,
		CleartextWarning: cleartext,
	}
}

func (s *Service) Connect(ctx context.Context, req *ConnectRequest) (ConnectResult, error) {
	if s == nil || s.store == nil {
		return ConnectResult{}, errorf(ErrorCodeUnavailable, "smarthome service is unavailable")
	}
	if req == nil || strings.TrimSpace(req.BaseURL) == "" {
		return ConnectResult{}, errorf(ErrorCodeInvalidArgument, "base_url is required")
	}
	cfg := s.Config()
	tok := strings.TrimSpace(req.Token)
	if tok == "" && !cfg.TokenRef.IsZero() {
		resolved, err := resolveBearerToken(cfg.TokenRef)
		if err != nil {
			return ConnectResult{}, errorf(ErrorCodeAuthFailed, "a Home Assistant key is required")
		}
		tok = resolved
	}
	if tok == "" {
		return ConnectResult{}, errorf(ErrorCodeAuthFailed, "a Home Assistant key is required")
	}

	var caFile string
	if strings.TrimSpace(req.TLSCAPEM) != "" {
		if _, err := ParseTLSCAPEM(req.TLSCAPEM); err != nil {
			return ConnectResult{}, err
		}
	} else {
		caFile = cfg.TLSCAFile
	}

	info, _, _, err := ProbeCandidateConnection(
		ctx,
		req.BaseURL,
		tok,
		req.TLSCAPEM,
		caFile,
		cfg.AllowPrivateEndpoint,
		s.resolver,
		time.Duration(cfg.RequestTimeout),
	)
	if err != nil {
		return ConnectResult{}, err
	}

	if strings.TrimSpace(req.TLSCAPEM) != "" {
		writtenPath, writeErr := WritePinnedCAFile(s.stateDir, req.TLSCAPEM)
		if writeErr != nil {
			return ConnectResult{}, writeErr
		}
		caFile = writtenPath
	}

	if s.secretPersist != nil {
		if err := s.secretPersist.SetSecret(ctx, smarthomeVaultSecretName, tok); err != nil {
			return ConnectResult{}, wrapError(ErrorCodeStorageFailed, "store Home Assistant key in vault", err)
		}
	}
	if s.vault != nil {
		s.vault.Set(smarthomeVaultSecretName, tok)
	}

	tokenRef, refErr := secret.ParseRef("vault://" + smarthomeVaultSecretName)
	if refErr != nil {
		return ConnectResult{}, wrapError(ErrorCodeInvalidArgument, "parse vault token ref", refErr)
	}

	nextCfg := cfg
	nextCfg.Enabled = true
	nextCfg.BaseURL = strings.TrimSpace(req.BaseURL)
	nextCfg.TokenRef = tokenRef
	nextCfg.TLSCAFile = caFile

	if s.configPersist != nil {
		if err := s.configPersist.PersistSmartHomeConnection(ctx, true, nextCfg.BaseURL, tokenRef.String(), nextCfg.TLSCAFile); err != nil {
			return ConnectResult{}, wrapError(ErrorCodeStorageFailed, "persist smarthome configuration", err)
		}
	}

	now := s.now().UTC()
	if err := s.store.UpsertConnectionMeta(ctx, &ConnectionMeta{
		HAVersion:         info.Version,
		HALocationName:    info.LocationName,
		HAUnitSystem:      info.UnitSystem,
		OwnerUnitOverride: req.OwnerUnitOverride,
		HATimezone:        info.Timezone,
		HALatitude:        info.Latitude,
		HALongitude:       info.Longitude,
		DisconnectedAt:    time.Time{},
		LastSyncAt:        now,
	}, now); err != nil {
		return ConnectResult{}, err
	}

	if err := s.ApplyConfig(ctx, &nextCfg); err != nil {
		return ConnectResult{}, err
	}

	_, _, total, syncErr := s.SyncDevices(ctx)
	if syncErr != nil {
		s.logger.WarnContext(ctx, "initial smarthome sync after connect failed", "component", "smarthome", "error", syncErr.Error())
	}

	return ConnectResult{
		Connected:    true,
		HAVersion:    info.Version,
		LocationName: info.LocationName,
		UnitSystem:   info.UnitSystem,
		SyncedCount:  total,
	}, nil
}

func (s *Service) Disconnect(ctx context.Context) (DisconnectResult, error) {
	if s == nil || s.store == nil {
		return DisconnectResult{}, errorf(ErrorCodeUnavailable, "smarthome service is unavailable")
	}
	now := s.now().UTC()
	cfg := s.Config()
	nextCfg := cfg
	nextCfg.Enabled = false
	nextCfg.TokenRef = secret.Ref{}

	s.cancelPendingCommands()
	if err := s.ApplyConfig(ctx, &nextCfg); err != nil {
		return DisconnectResult{}, err
	}
	if err := s.store.DeleteAllPendingTimers(ctx); err != nil {
		return DisconnectResult{}, err
	}
	if s.secretPersist != nil {
		if delErr := s.secretPersist.DeleteSecret(ctx, smarthomeVaultSecretName); delErr != nil {
			code, _ := fault.CodeString(delErr)
			if code != "not_found" && code != "secret_not_found" && code != string(ErrorCodeNotFound) {
				return DisconnectResult{}, wrapError(ErrorCodeStorageFailed, "delete Home Assistant key from vault", delErr)
			}
		}
	}
	if s.vault != nil {
		s.vault.Delete(smarthomeVaultSecretName)
	}
	if err := s.store.ClearLiveStatesOnDisconnect(ctx, now); err != nil {
		return DisconnectResult{}, err
	}
	if s.configPersist != nil {
		if err := s.configPersist.PersistSmartHomeConnection(ctx, false, nextCfg.BaseURL, "", nextCfg.TLSCAFile); err != nil {
			return DisconnectResult{}, wrapError(ErrorCodeStorageFailed, "persist disconnected smarthome configuration", err)
		}
	}
	if err := s.store.StampDisconnectedAt(ctx, now); err != nil {
		return DisconnectResult{}, err
	}
	return DisconnectResult{
		Disconnected:   true,
		RetentionUntil: now.Add(disconnectRetentionDays),
	}, nil
}

func (s *Service) RunHygieneSweep(ctx context.Context) error {
	if s == nil || s.store == nil {
		return errorf(ErrorCodeUnavailable, "smarthome service is unavailable")
	}
	now := s.now().UTC()
	_, _ = s.store.PurgeExpiredMissingEntities(ctx, now.Add(-missingRetentionDays))

	meta, ok, err := s.store.GetConnectionMeta(ctx)
	if err != nil {
		return err
	}
	if !ok || meta.DisconnectedAt.IsZero() {
		return nil
	}
	if now.Sub(meta.DisconnectedAt) >= disconnectRetentionDays {
		_, _ = s.store.PurgeDisconnectedHAState(ctx)
	}
	return nil
}

func (s *Service) DiscoverLocal(ctx context.Context) ([]DiscoveryCandidate, error) {
	if s == nil {
		return nil, errorf(ErrorCodeUnavailable, "smarthome service is unavailable")
	}
	cfg := s.Config()
	if !cfg.AllowPrivateEndpoint {
		return nil, errorf(ErrorCodePrivateEndpointDisabled, "private network discovery is disabled")
	}
	now := s.now().UTC()
	s.findMu.Lock()
	if !s.lastFindAt.IsZero() && now.Sub(s.lastFindAt) < 10*time.Second {
		s.findMu.Unlock()
		return nil, errorf(ErrorCodeRateLimited, "discovery can only run once every 10 seconds")
	}
	s.lastFindAt = now
	s.findMu.Unlock()

	if s.discoverFn != nil {
		return s.discoverFn(ctx)
	}
	return DiscoverHomeAssistant(ctx, s.resolver)
}
