package principalops

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"os/user"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

type OperationDeps struct {
	Logger            *slog.Logger
	DB                *sql.DB
	Owners            *principal.Resolver
	Actions           principal.OwnerActionRecorder
	Personas          principal.PersonaChecker
	PersonaNotFound   func(personaID string) error
	Activity          principal.PrincipalActivityReader
	Allowlisted       []principal.AllowlistedPrincipal
	Pairings          principal.PairingStore
	OnPairingApproved func(ctx context.Context, req *principal.PairingRequest)
	BlockVisitor      func(ctx context.Context, botID, principalID, blockedBy string) error
	LiveRuns          principal.LiveRunCanceller
	Erasers           []principal.Eraser
	Rekeyers          []principal.Rekeyer
	RekeyMoves        func(osUser string) ([]principal.OwnerMove, error)
	ArtifactRoot      string
	CollectBlobs      principal.BlobCollector
	Now               func() time.Time
}

type Operations struct {
	logger            *slog.Logger
	db                *sql.DB
	owners            *principal.Resolver
	actions           principal.OwnerActionRecorder
	personas          principal.PersonaChecker
	personaNotFound   func(personaID string) error
	activity          principal.PrincipalActivityReader
	allowlisted       []principal.AllowlistedPrincipal
	pairings          principal.PairingStore
	onPairingApproved func(ctx context.Context, req *principal.PairingRequest)
	blockVisitor      func(ctx context.Context, botID, principalID, blockedBy string) error
	liveRuns          principal.LiveRunCanceller
	erasers           []principal.Eraser
	rekeyers          []principal.Rekeyer
	rekeyMoves        func(osUser string) ([]principal.OwnerMove, error)
	artifactRoot      string
	collectBlobs      principal.BlobCollector
	now               func() time.Time
}

func NewOperations(deps *OperationDeps) (*Operations, error) {
	if deps == nil || deps.DB == nil {
		return nil, fault.New(principal.ErrorCodeInvalidArgument, "principal operations require a database")
	}
	logger := deps.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	now := deps.Now
	if now == nil {
		now = time.Now
	}
	owners := deps.Owners
	if owners == nil {
		var err error
		owners, err = principal.NewResolver(nil)
		if err != nil {
			return nil, err
		}
	}
	return &Operations{
		logger:            logger,
		db:                deps.DB,
		owners:            owners,
		actions:           deps.Actions,
		personas:          deps.Personas,
		personaNotFound:   deps.PersonaNotFound,
		activity:          deps.Activity,
		allowlisted:       deps.Allowlisted,
		pairings:          deps.Pairings,
		onPairingApproved: deps.OnPairingApproved,
		blockVisitor:      deps.BlockVisitor,
		liveRuns:          deps.LiveRuns,
		erasers:           deps.Erasers,
		rekeyers:          deps.Rekeyers,
		rekeyMoves:        deps.RekeyMoves,
		artifactRoot:      deps.ArtifactRoot,
		collectBlobs:      deps.CollectBlobs,
		now:               now,
	}, nil
}

func (o *Operations) Bindings() []operation.Binding {
	return []operation.Binding{
		{ID: operationAPIKeyCreate, Handle: o.apiKeyCreate},
		{ID: operationAPIKeyList, Handle: o.apiKeyList},
		{ID: operationAPIKeyRevoke, Handle: o.apiKeyRevoke},
		{ID: operationGrantsList, Handle: o.grantsList},
		{ID: operationGrantsRevoke, Handle: o.grantsRevoke},
		{ID: operationOwnerRekey, Handle: o.ownerRekey, Preview: o.previewOwnerRekey},
		{ID: operationOwnerWhoami, Handle: o.ownerWhoami},
		{ID: operationPairingApprove, Handle: o.pairingApprove},
		{ID: operationPairingClear, Handle: o.pairingClear},
		{ID: operationPairingDeny, Handle: o.pairingDeny},
		{ID: operationPairingList, Handle: o.pairingList},
		{ID: operationPairingRevoke, Handle: o.pairingRevoke},
		{ID: operationPrincipalForget, Handle: o.principalForget, Preview: o.previewPrincipalForget},
		{ID: operationPrincipalList, Handle: o.principalList},
		{ID: operationPrincipalShow, Handle: o.principalShow},
	}
}

func moduleFailure(err error) error {
	return operation.ModuleFailure[principal.ErrorCode](err)
}

func apiKeyAction(action string, key *principal.APIKey) *principal.OwnerAction {
	return &principal.OwnerAction{
		Action:    action,
		Principal: principal.Namespaced(principal.ChannelHTTP, key.ID),
		Persona:   key.PersonaID,
		Channel:   principal.ChannelHTTP,
	}
}

func (o *Operations) apiKeyCreate(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		Persona        string   `json:"persona"`
		Class          string   `json:"class"`
		Label          string   `json:"label"`
		ConfirmOwner   bool     `json:"confirm_owner"`
		Scopes         []string `json:"scopes"`
		MaxRPM         int      `json:"max_rpm"`
		DailyBudgetUSD string   `json:"daily_budget_usd"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	if strings.TrimSpace(in.Persona) == "" {
		return operation.Result{}, operation.NewError(operation.ErrorCodeInputInvalid, "persona must not be blank")
	}
	if strings.TrimSpace(in.Label) == "" {
		return operation.Result{}, operation.NewError(operation.ErrorCodeInputInvalid, "label must not be blank")
	}
	if utf8.RuneCountInString(in.Label) > principal.APIKeyLabelMaxLength || strings.ContainsFunc(in.Label, unicode.IsControl) {
		return operation.Result{}, operation.NewError(operation.ErrorCodeInputInvalid, fmt.Sprintf("label must be %d characters or fewer without control characters", principal.APIKeyLabelMaxLength))
	}
	if in.Class == string(principal.ClassOwner) && !in.ConfirmOwner {
		return operation.Result{}, operation.NewError(operation.ErrorCodeInputInvalid, "class owner requires --confirm-owner")
	}
	if in.Class != string(principal.ClassOwner) && in.ConfirmOwner {
		return operation.Result{}, operation.NewError(operation.ErrorCodeInputInvalid, "--confirm-owner only applies to class owner")
	}
	if in.MaxRPM < 0 {
		return operation.Result{}, operation.NewError(operation.ErrorCodeInputInvalid, "max_rpm must not be negative")
	}
	var dailyBudgetMicros int64
	if rawBudget := strings.TrimSpace(in.DailyBudgetUSD); rawBudget != "" {
		usd, err := strconv.ParseFloat(rawBudget, 64)
		if err != nil || math.IsNaN(usd) || math.IsInf(usd, 0) || usd < 0 {
			return operation.Result{}, operation.NewError(operation.ErrorCodeInputInvalid, "daily_budget_usd must be a non-negative number")
		}
		dailyBudgetMicros = int64(math.Round(usd * 1_000_000))
	}
	scopes := make([]string, 0, len(in.Scopes))
	for _, sc := range in.Scopes {
		trimmed := strings.TrimSpace(sc)
		if trimmed == "" {
			return operation.Result{}, operation.NewError(operation.ErrorCodeInputInvalid, "scopes must not contain blank entries")
		}
		if !slices.Contains(scopes, trimmed) {
			scopes = append(scopes, trimmed)
		}
	}
	if o.personas == nil {
		return operation.Result{}, moduleFailure(fault.New(principal.ErrorCodeInvalidArgument, "persona checker must not be nil"))
	}
	if !o.personas.Exists(in.Persona) {
		if o.personaNotFound != nil {
			return operation.Result{}, moduleFailure(o.personaNotFound(in.Persona))
		}
		return operation.Result{}, moduleFailure(fault.New(principal.ErrorCodeAPIKeyInvalid, "agent "+in.Persona+" is not registered"))
	}
	committed, err := call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
		issued, err := principal.NewKey()
		if err != nil {
			return operation.Result{}, err
		}
		now := o.now().UTC()
		record := &principal.APIKey{
			ID:                   issued.ID,
			KeySHA256:            issued.Digest,
			PersonaID:            in.Persona,
			Class:                in.Class,
			Label:                strings.TrimSpace(in.Label),
			Scopes:               scopes,
			MaxRequestsPerMinute: in.MaxRPM,
			DailyBudgetMicros:    dailyBudgetMicros,
			CreatedAt:            now,
		}
		if err := principal.NewAPIKeyStore(o.db).Create(ctx, record); err != nil {
			return operation.Result{}, err
		}
		if o.actions != nil {
			if err := o.actions.RecordOwnerAction(ctx, apiKeyAction(principal.AccessActionAPIKeyCreate, record), issued.ID, now); err != nil {
				return operation.Result{}, err
			}
		}
		return operation.JSONResult(map[string]any{
			"id":                  issued.ID,
			"key":                 issued.Plaintext,
			"persona":             record.PersonaID,
			"class":               record.Class,
			"label":               record.Label,
			"scopes":              record.Scopes,
			"max_rpm":             record.MaxRequestsPerMinute,
			"daily_budget_micros": record.DailyBudgetMicros,
			"note":                "store this key now; it is not shown again",
		})
	})
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return committed, nil
}

func (o *Operations) apiKeyList(ctx context.Context, _ *operation.Call) (operation.Result, error) {
	keys, err := principal.NewAPIKeyStore(o.db).List(ctx)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	rows := make([]map[string]any, 0, len(keys))
	for i := range keys {
		rows = append(rows, map[string]any{
			"id":                  keys[i].ID,
			"persona":             keys[i].PersonaID,
			"class":               keys[i].Class,
			"label":               keys[i].Label,
			"scopes":              strings.Join(keys[i].Scopes, ","),
			"max_rpm":             keys[i].MaxRequestsPerMinute,
			"daily_budget_micros": keys[i].DailyBudgetMicros,
			"created":             keys[i].CreatedAt.UTC().Format(time.RFC3339),
			"revoked":             principal.FormatLastActive(keys[i].RevokedAt),
		})
	}
	return operation.JSONResult(map[string]any{"rows": rows})
}

func (o *Operations) apiKeyRevoke(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		KeyID string `json:"key_id"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	committed, err := call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
		keys := principal.NewAPIKeyStore(o.db)
		now := o.now().UTC()
		changed, err := keys.Revoke(ctx, in.KeyID, now)
		if err != nil {
			return operation.Result{}, err
		}
		if !changed {
			return operation.JSONResult(map[string]any{
				"id":              in.KeyID,
				"revoked":         true,
				"already_revoked": true,
			})
		}
		key, err := keys.GetByID(ctx, in.KeyID)
		if err != nil {
			return operation.Result{}, err
		}
		if o.actions != nil {
			if err := o.actions.RecordOwnerAction(ctx, apiKeyAction(principal.AccessActionAPIKeyRevoke, &key), key.ID, now); err != nil {
				return operation.Result{}, err
			}
		}
		return operation.JSONResult(map[string]any{
			"id":              in.KeyID,
			"revoked":         true,
			"already_revoked": false,
		})
	})
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return committed, nil
}

func (o *Operations) grantsList(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		Principal string `json:"principal"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	active, err := principal.NewStandingGrantStore(o.db).List(ctx, in.Principal, o.now().UTC())
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	rows := make([]map[string]any, 0, len(active))
	for i := range active {
		grant := &active[i]
		rows = append(rows, map[string]any{
			"id":        grant.ID,
			"principal": grant.PrincipalID,
			"persona":   grant.AgentID,
			"tool":      grant.ToolName,
			"expires":   grant.ExpiresAt.UTC().Format(time.RFC3339),
		})
	}
	return operation.JSONResult(map[string]any{"rows": rows})
}

func (o *Operations) grantsRevoke(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		ID string `json:"id"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	committed, err := call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
		grants := principal.NewStandingGrantStore(o.db)
		now := o.now().UTC()
		active, err := grants.List(ctx, "", now)
		if err != nil {
			return operation.Result{}, err
		}
		index := slices.IndexFunc(active, func(grant principal.StandingGrant) bool { return grant.ID == in.ID })
		if index < 0 {
			return operation.Result{}, fault.New(principal.ErrorCodeStandingGrantNotFound, "no active standing grant has this id")
		}
		revoked, err := grants.Revoke(ctx, in.ID, now)
		if err != nil {
			return operation.Result{}, err
		}
		if !revoked {
			return operation.Result{}, fault.New(principal.ErrorCodeStandingGrantNotFound, "no active standing grant has this id")
		}
		if err := principal.RecordStandingGrantAction(ctx, o.actions, principal.AccessActionStandingGrantRevoke, &active[index], now); err != nil {
			return operation.Result{}, err
		}
		return operation.JSONResult(map[string]any{
			"id":      in.ID,
			"revoked": true,
		})
	})
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return committed, nil
}

func (o *Operations) ownerWhoami(ctx context.Context, _ *operation.Call) (operation.Result, error) {
	if err := ctx.Err(); err != nil {
		return operation.Result{}, err
	}
	var counts []string
	for _, channel := range []string{principal.ChannelDiscord, principal.ChannelTelegram, principal.ChannelEmail} {
		if n := o.owners.Count(channel); n > 0 {
			counts = append(counts, fmt.Sprintf("%s=%d", channel, n))
		}
	}
	identities := "none"
	if len(counts) > 0 {
		identities = strings.Join(counts, " ")
	}
	return operation.JSONResult(map[string]any{
		"owner":      principal.OwnerID,
		"terminal":   "owner",
		"identities": identities,
	})
}

func rekeyDigest(report principal.RekeyReport) string {
	raw := fmt.Sprintf("owner.rekey:%d:%d:%d:%d",
		report.Count(principal.RekeyLineSessions),
		report.Count(principal.RekeyLineMemoryDocuments),
		report.Count(principal.RekeyLineProfileFacts),
		report.Count(principal.RekeyLineProfileFactConflicts),
	)
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func rekeyEmpty(report principal.RekeyReport) bool {
	return report.Count(principal.RekeyLineSessions) == 0 &&
		report.Count(principal.RekeyLineMemoryDocuments) == 0 &&
		report.Count(principal.RekeyLineProfileFacts) == 0 &&
		report.Count(principal.RekeyLineProfileFactConflicts) == 0
}

func (o *Operations) currentRekeyMoves(ctx context.Context) ([]principal.OwnerMove, error) {
	if o.rekeyMoves == nil {
		return nil, fault.New(principal.ErrorCodeInvalidArgument, "owner rekey moves must not be nil")
	}
	osUser := ""
	if current, err := user.Current(); err == nil {
		osUser = current.Username
	} else {
		o.logger.WarnContext(ctx, "os user unavailable; terminal history is not rekeyed", "component", "owner", "error", err)
	}
	return o.rekeyMoves(osUser)
}

func (o *Operations) previewOwnerRekey(ctx context.Context, _ *operation.Call) (operation.Preview, error) {
	moves, err := o.currentRekeyMoves(ctx)
	if err != nil {
		return operation.Preview{}, moduleFailure(err)
	}
	report, err := principal.Rekey(ctx, o.db, moves, false, o.rekeyers)
	if err != nil {
		return operation.Preview{}, moduleFailure(err)
	}
	if rekeyEmpty(report) {
		return operation.Preview{
			Empty: true,
			Lines: []string{"nothing to rekey"},
		}, nil
	}
	lines := append(principal.OwnerRekeyLines(report, false), "this cannot be undone")
	return operation.Preview{
		Lines:  lines,
		Digest: rekeyDigest(report),
	}, nil
}

func (o *Operations) ownerRekey(ctx context.Context, call *operation.Call) (operation.Result, error) {
	moves, err := o.currentRekeyMoves(ctx)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	committed, err := call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
		report, err := principal.Rekey(ctx, o.db, moves, true, o.rekeyers)
		if err != nil {
			return operation.Result{}, err
		}
		if call.PreviewDigest != "" && rekeyDigest(report) != call.PreviewDigest {
			return operation.Result{}, operation.NewError(operation.ErrorCodePreviewStale, "owner rows changed after the preview")
		}
		if o.actions != nil {
			if err := o.actions.RecordOwnerRekey(ctx, report, o.now().UTC()); err != nil {
				return operation.Result{}, err
			}
		}
		o.logger.InfoContext(ctx, "owner rekey applied",
			"component", "owner",
			"sessions", report.Count(principal.RekeyLineSessions),
			"memory_documents", report.Count(principal.RekeyLineMemoryDocuments),
			"profile_facts", report.Count(principal.RekeyLineProfileFacts),
			"profile_fact_conflicts", report.Count(principal.RekeyLineProfileFactConflicts),
		)
		return operation.JSONResult(map[string]any{
			"sessions":               report.Count(principal.RekeyLineSessions),
			"memory_documents":       report.Count(principal.RekeyLineMemoryDocuments),
			"profile_facts":          report.Count(principal.RekeyLineProfileFacts),
			"profile_fact_conflicts": report.Count(principal.RekeyLineProfileFactConflicts),
		})
	})
	if err != nil {
		if fault.HasCode(err, operation.ErrorCodePreviewStale) {
			return operation.Result{}, err
		}
		return operation.Result{}, moduleFailure(err)
	}
	return committed, nil
}

func (o *Operations) pairingList(ctx context.Context, _ *operation.Call) (operation.Result, error) {
	if o.pairings == nil {
		return operation.Result{}, moduleFailure(fault.New(principal.ErrorCodeInvalidArgument, "pairing store must not be nil"))
	}
	pending, err := o.pairings.Pending(ctx, o.now().UTC())
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	rows := make([]map[string]any, 0, len(pending))
	for i := range pending {
		rows = append(rows, map[string]any{
			"account":       pending[i].Account,
			"principal":     pending[i].PrincipalID,
			"expires":       pending[i].ExpiresAt.UTC().Format(time.RFC3339),
			"id":            pending[i].ID,
			"bot":           pending[i].BotID,
			"display_name":  pending[i].DisplayName,
			"username":      pending[i].Username,
			"first_message": principal.TruncatePreview(pending[i].FirstMessage, principal.MaxPairingPreviewRunes),
		})
	}
	return operation.JSONResult(map[string]any{"rows": rows})
}

func (o *Operations) pairingApprove(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if o.pairings == nil {
		return operation.Result{}, moduleFailure(fault.New(principal.ErrorCodeInvalidArgument, "pairing store must not be nil"))
	}
	var in struct {
		Channel string `json:"channel"`
		Code    string `json:"code"`
		ID      string `json:"id"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	trimmedID := strings.TrimSpace(in.ID)
	trimmedChannel := strings.TrimSpace(in.Channel)
	trimmedCode := strings.TrimSpace(in.Code)
	byID := trimmedID != ""
	if byID {
		if trimmedChannel != "" || trimmedCode != "" {
			return operation.Result{}, operation.NewError(operation.ErrorCodeInputInvalid, "use either id or channel and code, not both")
		}
	} else {
		if trimmedChannel == "" || trimmedCode == "" {
			return operation.Result{}, operation.NewError(operation.ErrorCodeInputInvalid, "provide either id or both channel and code")
		}
	}
	now := o.now().UTC()
	var notFound bool
	var approved principal.PairingRequest
	var didApprove bool
	committed, err := call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
		var (
			request principal.PairingRequest
			found   bool
			err     error
		)
		if byID {
			request, found, err = o.pairings.ApproveByID(ctx, trimmedID, principal.OwnerID, now)
			if err != nil {
				return operation.Result{}, err
			}
			if !found {
				return operation.Result{}, fault.New(principal.ErrorCodePairingInvalid, "no pending pairing request has this id")
			}
		} else {
			if until, locked, lockErr := principal.PairingLock(ctx, o.pairings, trimmedChannel, now); lockErr != nil {
				return operation.Result{}, lockErr
			} else if locked {
				return operation.Result{}, fault.New(principal.ErrorCodePairingLocked, fmt.Sprintf("too many wrong codes; approvals for %s reopen at %s", trimmedChannel, until.Format(time.RFC3339)))
			}
			request, found, err = o.pairings.Approve(ctx, trimmedChannel, principal.PairingCodeDigest(trimmedCode), principal.OwnerID, now)
			if err != nil {
				return operation.Result{}, err
			}
			if !found {
				notFound = true
				return operation.Result{}, fault.New(principal.ErrorCodePairingInvalid, "no pending pairing request has this code")
			}
		}
		channel := trimmedChannel
		if channel == "" {
			channel, _, _ = strings.Cut(request.PrincipalID, ":")
		}
		if o.actions != nil {
			if err := o.actions.RecordOwnerAction(ctx, &principal.OwnerAction{
				Action:    principal.AccessActionPrincipalGrant,
				Principal: request.PrincipalID,
				Persona:   request.BotID,
				Account:   request.Account,
				Channel:   channel,
			}, request.PrincipalID, now); err != nil {
				return operation.Result{}, err
			}
		}
		approved = request
		didApprove = true
		return operation.JSONResult(map[string]any{
			"principal": request.PrincipalID,
			"account":   request.Account,
			"channel":   channel,
			"bot":       request.BotID,
		})
	})
	if err != nil {
		if notFound && !byID && o.actions != nil {
			_ = o.actions.RecordOwnerAction(ctx, &principal.OwnerAction{
				Action:  principal.AccessActionPairingInvalid,
				Channel: trimmedChannel,
			}, trimmedChannel, now)
		}
		return operation.Result{}, moduleFailure(err)
	}
	if didApprove && o.onPairingApproved != nil && strings.TrimSpace(approved.FirstMessage) != "" {
		o.onPairingApproved(ctx, &approved)
	}
	return committed, nil
}

func (o *Operations) pairingDeny(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if o.pairings == nil {
		return operation.Result{}, moduleFailure(fault.New(principal.ErrorCodeInvalidArgument, "pairing store must not be nil"))
	}
	var in struct {
		ID    string `json:"id"`
		Block bool   `json:"block"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	trimmedID := strings.TrimSpace(in.ID)
	if trimmedID == "" {
		return operation.Result{}, operation.NewError(operation.ErrorCodeInputInvalid, "id must not be blank")
	}
	now := o.now().UTC()
	committed, err := call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
		request, found, err := o.pairings.DenyByID(ctx, trimmedID)
		if err != nil {
			return operation.Result{}, err
		}
		if !found {
			return operation.Result{}, fault.New(principal.ErrorCodePairingInvalid, "no pending pairing request has this id")
		}
		blocked := false
		if in.Block {
			if o.blockVisitor == nil {
				return operation.Result{}, fault.New(principal.ErrorCodeInvalidArgument, "visitor blocking is not configured")
			}
			scope := request.BotID
			if scope == "" {
				scope = "*"
			}
			if err := o.blockVisitor(ctx, scope, request.PrincipalID, principal.OwnerID); err != nil {
				return operation.Result{}, err
			}
			blocked = true
		}
		channel, _, _ := strings.Cut(request.PrincipalID, ":")
		if o.actions != nil {
			if err := o.actions.RecordOwnerAction(ctx, &principal.OwnerAction{
				Action:  principal.AccessActionPairingDeny,
				Persona: request.BotID,
				Account: request.Account,
				Channel: channel,
			}, trimmedID, now); err != nil {
				return operation.Result{}, err
			}
		}
		return operation.JSONResult(map[string]any{
			"id":        request.ID,
			"principal": request.PrincipalID,
			"account":   request.Account,
			"bot":       request.BotID,
			"blocked":   blocked,
		})
	})
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return committed, nil
}

func parsePrincipalArg(channel, raw string) (string, error) {
	if !principal.PairingChannel(channel) {
		return "", operation.NewError(operation.ErrorCodeInputInvalid, "channel must be discord or telegram")
	}
	externalID := strings.TrimPrefix(raw, channel+":")
	if _, _, err := principal.ParseIdentity(channel + ":" + externalID); err != nil {
		return "", operation.NewError(operation.ErrorCodeInputInvalid, fmt.Sprintf("principal must be a %s user id", channel))
	}
	return principal.Namespaced(channel, externalID), nil
}

func (o *Operations) pairingRevoke(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		Channel   string `json:"channel"`
		Principal string `json:"principal"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	principalID, err := parsePrincipalArg(in.Channel, in.Principal)
	if err != nil {
		return operation.Result{}, err
	}
	committed, err := call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
		grants := principal.NewPrincipalGrantStore(o.db)
		now := o.now().UTC()
		accounts, err := grants.Revoke(ctx, principalID, now)
		if err != nil {
			return operation.Result{}, err
		}
		if len(accounts) == 0 {
			return operation.Result{}, fault.New(principal.ErrorCodeGrantNotFound, "principal has no paired access; allowlisted users are removed from the config")
		}
		for _, account := range accounts {
			if o.actions != nil {
				if err := o.actions.RecordOwnerAction(ctx, &principal.OwnerAction{
					Action:    principal.AccessActionPrincipalRevoke,
					Principal: principalID,
					Account:   account,
					Channel:   in.Channel,
				}, principalID+"-"+account, now); err != nil {
					return operation.Result{}, err
				}
			}
		}
		return operation.JSONResult(map[string]any{
			"principal": principalID,
			"accounts":  accounts,
		})
	})
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return committed, nil
}

func (o *Operations) pairingClear(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if o.pairings == nil {
		return operation.Result{}, moduleFailure(fault.New(principal.ErrorCodeInvalidArgument, "pairing store must not be nil"))
	}
	var in struct {
		Principal string `json:"principal"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	committed, err := call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
		var (
			cleared int64
			err     error
		)
		if trimmed := strings.TrimSpace(in.Principal); trimmed != "" {
			cleared, err = o.pairings.ClearPendingForPrincipal(ctx, trimmed)
		} else {
			cleared, err = o.pairings.ClearPending(ctx)
		}
		if err != nil {
			return operation.Result{}, err
		}
		return operation.JSONResult(map[string]any{
			"cleared": cleared,
		})
	})
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return committed, nil
}

func (o *Operations) principalList(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		Class string `json:"class"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	summaries, err := principal.CollectPrincipals(ctx, o.db, o.allowlisted, o.activity)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	rows := make([]map[string]any, 0, len(summaries))
	for _, id := range slices.Sorted(maps.Keys(summaries)) {
		summary := summaries[id]
		if in.Class != "" && string(summary.Class) != in.Class {
			continue
		}
		rows = append(rows, map[string]any{
			"principal":   summary.ID,
			"class":       string(summary.Class),
			"access":      principal.FormatAccess(summary.Access),
			"sessions":    summary.Sessions,
			"last_active": principal.FormatLastActive(summary.LastActive),
		})
	}
	return operation.JSONResult(map[string]any{"rows": rows})
}

func (o *Operations) principalShow(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if o.pairings == nil {
		return operation.Result{}, moduleFailure(fault.New(principal.ErrorCodeInvalidArgument, "pairing store must not be nil"))
	}
	var in struct {
		ID string `json:"id"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	summaries, err := principal.CollectPrincipals(ctx, o.db, o.allowlisted, o.activity)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	summary, ok := summaries[in.ID]
	if !ok {
		return operation.Result{}, moduleFailure(fault.New(principal.ErrorCodePrincipalNotFound, "no trusted or public principal has this id"))
	}
	now := o.now().UTC()
	standing, err := principal.NewStandingGrantStore(o.db).List(ctx, summary.ID, now)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	pending, err := o.pairings.Pending(ctx, now)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	pairingCount := 0
	for i := range pending {
		if pending[i].PrincipalID == summary.ID {
			pairingCount++
		}
	}
	return operation.JSONResult(map[string]any{
		"principal":       summary.ID,
		"class":           string(summary.Class),
		"access":          principal.FormatAccess(summary.Access),
		"standing_grants": len(standing),
		"pending_pairing": pairingCount,
		"sessions":        summary.Sessions,
		"last_active":     principal.FormatLastActive(summary.LastActive),
	})
}

func forgetDigest(principalID string, report principal.ErasureReport) string {
	sum := sha256.Sum256([]byte("principal.forget:" + principalID + "\n" + strings.Join(report.Lines(), "\n")))
	return hex.EncodeToString(sum[:])
}

func forgetDataDigest(principalID string, report principal.ErasureReport) string {
	lines := make([]string, 0, len(report.Lines()))
	prefix := principal.ErasureLineLiveWorkflowRuns + ":"
	for _, line := range report.Lines() {
		if strings.HasPrefix(line, prefix) {
			continue
		}
		lines = append(lines, line)
	}
	sum := sha256.Sum256([]byte("principal.forget.data:" + principalID + "\n" + strings.Join(lines, "\n")))
	return hex.EncodeToString(sum[:])
}

func forgetEmpty(report principal.ErasureReport) bool {
	return report.Empty()
}

func (o *Operations) validateForgetID(principalID string) (string, error) {
	channel, externalID, err := principal.ParseIdentity(principalID)
	if err != nil {
		return "", operation.NewError(operation.ErrorCodeInputInvalid, "principal must be a channel identity such as discord:<user id>")
	}
	if o.owners.IsOwnerIdentity(channel, externalID) {
		return "", operation.NewError(operation.ErrorCodeInputInvalid, "the owner is not a principal; use aura memory forget for owner data")
	}
	return channel, nil
}

func (o *Operations) previewPrincipalForget(ctx context.Context, call *operation.Call) (operation.Preview, error) {
	var in struct {
		ID string `json:"id"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Preview{}, err
	}
	if _, err := o.validateForgetID(in.ID); err != nil {
		return operation.Preview{}, err
	}
	report, err := principal.Erase(ctx, o.db, principal.ErasureScope{PrincipalID: in.ID, Apply: false}, o.erasers)
	if err != nil {
		return operation.Preview{}, moduleFailure(err)
	}
	if forgetEmpty(report) {
		return operation.Preview{
			Empty: true,
			Lines: []string{"nothing to erase for " + in.ID},
		}, nil
	}
	lines := append(report.Lines(), "this cannot be undone")
	return operation.Preview{
		Lines:  lines,
		Digest: forgetDigest(in.ID, report),
	}, nil
}

func (o *Operations) principalForget(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		ID string `json:"id"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	channel, err := o.validateForgetID(in.ID)
	if err != nil {
		return operation.Result{}, err
	}
	_, replayed, err := call.CheckReceipt(ctx)
	if err != nil {
		return operation.Result{}, err
	}
	var preCancelDataDigest string
	if !replayed && call.PreviewDigest != "" {
		dry, err := principal.Erase(ctx, o.db, principal.ErasureScope{PrincipalID: in.ID, Apply: false}, o.erasers)
		if err != nil {
			return operation.Result{}, moduleFailure(err)
		}
		if forgetDigest(in.ID, dry) != call.PreviewDigest {
			return operation.Result{}, operation.NewError(operation.ErrorCodePreviewStale, "principal data changed after the preview")
		}
		preCancelDataDigest = forgetDataDigest(in.ID, dry)
	}
	var cancelled []string
	if !replayed && o.liveRuns != nil {
		cancelled, err = o.liveRuns.CancelForPrincipal(ctx, in.ID)
		if err != nil {
			return operation.Result{}, moduleFailure(err)
		}
	}
	committed, err := call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
		report, err := principal.Erase(ctx, o.db, principal.ErasureScope{PrincipalID: in.ID, Apply: true}, o.erasers)
		if err != nil {
			return operation.Result{}, err
		}
		if preCancelDataDigest != "" && forgetDataDigest(in.ID, report) != preCancelDataDigest {
			return operation.Result{}, operation.NewError(operation.ErrorCodePreviewStale, "principal data changed after the preview")
		}
		if o.actions != nil {
			if err := o.actions.RecordOwnerAction(ctx, &principal.OwnerAction{
				Action:  principal.AccessActionPrincipalForget,
				Channel: channel,
			}, "forget-"+channel+"-"+strings.ToLower(rand.Text()), o.now().UTC()); err != nil {
				return operation.Result{}, err
			}
		}
		if o.artifactRoot != "" && o.collectBlobs != nil &&
			(report.Count(principal.ErasureLineSessions) > 0 ||
				report.Count(principal.ErasureLineRunSessions) > 0 ||
				report.Count(principal.ErasureLineLegacyStepSessions) > 0) {
			collectCtx := context.WithoutCancel(ctx)
			cutoff := o.now().UTC().Add(time.Second)
			sqlite.AfterCommit(ctx, o.db, func() {
				_, _ = o.collectBlobs(collectCtx, o.db, o.artifactRoot, cutoff)
			})
		}
		cancelledList := cancelled
		if cancelledList == nil {
			cancelledList = []string{}
		}
		return operation.JSONResult(map[string]any{
			"principal":      in.ID,
			"cancelled_runs": cancelledList,
			"lines":          report.Lines(),
		})
	})
	if err != nil {
		if fault.HasCode(err, operation.ErrorCodePreviewStale) {
			return operation.Result{}, err
		}
		return operation.Result{}, moduleFailure(err)
	}
	return committed, nil
}
