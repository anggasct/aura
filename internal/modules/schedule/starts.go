package schedule

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

const (
	operationAutoStartsSet = "automation.starts.set"
	maxAutomationStarts    = 5
)

const startsParamSchemaJSON = `{
	"type": "array",
	"maxItems": 5,
	"items": {
		"type": "object",
		"properties": {
			"kind": {"type": "string", "enum": ["time", "app", "ask"]},
			"when": {"type": "object"},
			"timezone": {"type": "string", "maxLength": 64},
			"trigger_id": {"type": "string", "maxLength": 128}
		},
		"required": ["kind"],
		"additionalProperties": false
	}
}`

type PromotedRoutineInfo struct {
	DefinitionID string
	OriginJobID  string
	Name         string
	Version      int64
	NeedsCheck   bool
	Tainted      bool
	TaintSource  string
	Context      string
	Access       string
	Tell         string
	Places       []string
	ProjectID    string
}

type RoutinePort interface {
	ResolveRoutine(ctx context.Context, idOrOriginJobID string) (*PromotedRoutineInfo, bool, error)
	PromoteJob(ctx context.Context, job *Job, agentID string, nextVersion int64) (*PromotedRoutineInfo, error)
	BumpRoutineVersionCAS(ctx context.Context, defID string, expectVersion int64, markTainted bool, taintSource string) (int64, error)
	ConfirmRoutine(ctx context.Context, defID, newContext string) error
}

type startSpecInput struct {
	Kind      string          `json:"kind"`
	When      json.RawMessage `json:"when,omitempty"`
	Timezone  string          `json:"timezone,omitempty"`
	TriggerID string          `json:"trigger_id,omitempty"`
}

type resolvedTimeStart struct {
	When     When
	WhenJSON string
	CronExpr string
	Timezone string
}

type parsedStartsSet struct {
	ID         string
	Version    int64
	TimeStarts []resolvedTimeStart
}

func (o *Operations) parseStartsSet(call *operation.Call) (*parsedStartsSet, error) {
	var in struct {
		ID      string          `json:"id"`
		Version int64           `json:"version"`
		Starts  json.RawMessage `json:"starts"`
	}
	if err := decodeInput(call, &in); err != nil {
		return nil, err
	}
	id := strings.TrimSpace(in.ID)
	if id == "" {
		return nil, usage("id must not be blank")
	}
	if in.Version <= 0 {
		return nil, usage("version must be positive")
	}
	rawStarts := bytes.TrimSpace(in.Starts)
	if len(rawStarts) == 0 {
		return nil, usage("starts is required")
	}
	var specs []startSpecInput
	dec := json.NewDecoder(bytes.NewReader(rawStarts))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&specs); err != nil {
		return nil, usage("starts must be a JSON array of start objects")
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, usage("starts must contain a single JSON array")
	}
	if len(specs) > maxAutomationStarts {
		return nil, usage(fmt.Sprintf("an automation may have at most %d starts", maxAutomationStarts))
	}
	cfg := o.currentConfig()
	now := o.now().UTC()
	ownerTZ := o.ownerTimezone()

	var timeStarts []resolvedTimeStart
	hasAsk := false
	for idx := range specs {
		st := &specs[idx]
		kind := strings.ToLower(strings.TrimSpace(st.Kind))
		switch kind {
		case "app":
			return nil, operation.ModuleFailure[ErrorCode](fault.New(ErrorCodeInvalidArgument, "app starts are not available yet"))
		case "ask":
			hasAsk = true
		case "time":
			if len(bytes.TrimSpace(st.When)) == 0 {
				return nil, usage(fmt.Sprintf("starts[%d].when is required for time starts", idx))
			}
			parsedWhen, err := ParseWhenJSON(string(st.When))
			if err != nil {
				return nil, operation.ModuleFailure[ErrorCode](err)
			}
			tz := strings.TrimSpace(st.Timezone)
			if tz != "" {
				if _, lerr := time.LoadLocation(tz); lerr != nil {
					return nil, usage(fmt.Sprintf("starts[%d].timezone is not a valid IANA timezone", idx))
				}
			}
			_, loc, lerr := ResolveJobLocation(&Job{Timezone: tz}, ownerTZ, cfg.DefaultTimezone)
			if lerr != nil {
				loc = time.UTC
			}
			norm, _, nerr := ResolveWhen(&parsedWhen, loc, now, cfg.EffectiveDayReminderTime())
			if nerr != nil {
				return nil, operation.ModuleFailure[ErrorCode](nerr)
			}
			whenJSON, eerr := EncodeWhenJSON(&norm)
			if eerr != nil {
				return nil, operation.ModuleFailure[ErrorCode](eerr)
			}
			cronExpr := DeriveCronExpression(&norm)
			timeStarts = append(timeStarts, resolvedTimeStart{
				When:     norm,
				WhenJSON: whenJSON,
				CronExpr: cronExpr,
				Timezone: tz,
			})
		default:
			return nil, operation.ModuleFailure[ErrorCode](fault.New(ErrorCodeInvalidArgument, fmt.Sprintf("unsupported start kind %q", st.Kind)))
		}
	}
	if hasAsk && len(timeStarts) > 0 {
		return nil, operation.ModuleFailure[ErrorCode](fault.New(ErrorCodeInvalidArgument, "ask start cannot be combined with time starts"))
	}
	return &parsedStartsSet{
		ID:         id,
		Version:    in.Version,
		TimeStarts: timeStarts,
	}, nil
}

func (o *Operations) previewStartsSet(ctx context.Context, call *operation.Call) (operation.Preview, error) {
	parsed, err := o.parseStartsSet(call)
	if err != nil {
		return operation.Preview{}, err
	}
	lines, digest, err := o.buildStartsSetPreview(ctx, parsed)
	if err != nil {
		return operation.Preview{}, err
	}
	return operation.Preview{Lines: lines, Digest: digest}, nil
}

func (o *Operations) buildStartsSetPreview(ctx context.Context, parsed *parsedStartsSet) (lines []string, digest string, err error) {
	var title string
	var currentVersion int64
	var promoted bool
	job, foundJob, gerr := o.store.Job(ctx, parsed.ID)
	if gerr != nil {
		return nil, "", operation.ModuleFailure[ErrorCode](gerr)
	}
	switch {
	case foundJob && job.State != JobDeleted && job.WorkflowID == "":
		if job.IsRemind() {
			return nil, "", operation.ModuleFailure[ErrorCode](fault.New(ErrorCodeInvalidArgument, "reminders do not support multiple starts"))
		}
		if job.Version != parsed.Version {
			return nil, "", operation.ModuleFailure[ErrorCode](fault.New(ErrorCodeScheduleChanged, "automation changed since it was loaded"))
		}
		title = cmp.Or(job.Name, job.ID)
		currentVersion = job.Version
		promoted = len(parsed.TimeStarts) != 1
	case o.routines != nil:
		info, foundRoutine, rerr := o.routines.ResolveRoutine(ctx, parsed.ID)
		if rerr != nil {
			return nil, "", operation.ModuleFailure[ErrorCode](rerr)
		}
		if !foundRoutine {
			return nil, "", operation.ModuleFailure[ErrorCode](fault.New(ErrorCodeJobNotFound, "automation not found"))
		}
		if info.Version != parsed.Version {
			return nil, "", operation.ModuleFailure[ErrorCode](fault.New(ErrorCodeScheduleChanged, "automation changed since it was loaded"))
		}
		title = cmp.Or(info.Name, info.DefinitionID)
		currentVersion = info.Version
	default:
		return nil, "", operation.ModuleFailure[ErrorCode](fault.New(ErrorCodeJobNotFound, "automation not found"))
	}
	lines = []string{
		fmt.Sprintf("Update starts for: %s (v%d)", title, currentVersion),
	}
	if promoted {
		lines = append(lines, "Turns this automation into a multi-start routine while keeping its access, places, and history")
	}
	if len(parsed.TimeStarts) == 0 {
		lines = append(lines, "Starts: When you ask")
	} else {
		for i := range parsed.TimeStarts {
			lines = append(lines, fmt.Sprintf("Start %d: %s", i+1, parsed.TimeStarts[i].WhenJSON))
		}
	}
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	return lines, hex.EncodeToString(sum[:]), nil
}

func (o *Operations) setStarts(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if o.starter == nil {
		return operation.Result{}, fault.New(ErrorCodeInvalidArgument, "schedule starter must not be nil")
	}
	parsed, err := o.parseStartsSet(call)
	if err != nil {
		return operation.Result{}, err
	}
	if call.PreviewDigest != "" {
		_, digest, perr := o.buildStartsSetPreview(ctx, parsed)
		if perr != nil {
			return operation.Result{}, perr
		}
		if digest != call.PreviewDigest {
			return operation.Result{}, stalePreview("the automation changed after the preview")
		}
	}
	cfg := o.currentConfig()
	now := o.now().UTC()
	ownerTZ := o.ownerTimezone()
	taintSrc := callerTaintSource(&call.Caller)
	callerTainted := call.Caller.Tainted || taintSrc != ""
	agentID := cmp.Or(strings.TrimSpace(call.Caller.AgentID), "main")

	return call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		var resultID, defID string
		var promoted bool
		var nextVersion int64
		var jobsToStart []Job

		if err := sqlite.RunInTx(txCtx, o.store.db, func(innerCtx context.Context) error {
			job, foundJob, gerr := o.store.Job(innerCtx, parsed.ID)
			if gerr != nil {
				return gerr
			}
			if foundJob && job.State != JobDeleted && job.WorkflowID == "" {
				if job.IsRemind() {
					return fault.New(ErrorCodeInvalidArgument, "reminders do not support multiple starts")
				}
				if job.Version != parsed.Version {
					return fault.New(ErrorCodeScheduleChanged, "automation changed since it was loaded")
				}
				if len(parsed.TimeStarts) == 1 {
					st := parsed.TimeStarts[0]
					whenCopy := st.When
					upd := &JobUpdate{
						When:           &whenCopy,
						CronExpression: &st.CronExpr,
						Timezone:       &st.Timezone,
					}
					updated, uerr := o.store.UpdateJob(innerCtx, job.ID, upd, parsed.Version, callerTainted, taintSrc, now)
					if uerr != nil {
						return uerr
					}
					resultID = updated.ID
					nextVersion = updated.Version
					if updated.State == JobActive {
						jobsToStart = append(jobsToStart, updated)
					}
					return nil
				}
				if o.routines == nil {
					return fault.New(ErrorCodeCapabilityUnavailable, "routine promotion is not configured")
				}
				jobToPromote := job
				if callerTainted {
					jobToPromote.Tainted = true
					jobToPromote.TaintSource = cmp.Or(taintSrc, "content from outside your control")
					jobToPromote.State = JobNeedsCheck
				}
				info, perr := o.routines.PromoteJob(innerCtx, &jobToPromote, agentID, job.Version+1)
				if perr != nil {
					return perr
				}
				if derr := o.store.SetJobState(innerCtx, job.ID, JobDeleted, now); derr != nil {
					return derr
				}
				promoted = true
				resultID = job.ID
				defID = info.DefinitionID
				nextVersion = info.Version

				targetState := JobActive
				switch {
				case info.NeedsCheck:
					targetState = JobNeedsCheck
				case job.State == JobPaused:
					targetState = JobPaused
				}
				for idx := range parsed.TimeStarts {
					st := &parsed.TimeStarts[idx]
					jid, jerr := newJobID()
					if jerr != nil {
						return fault.New(ErrorCodeUnavailable, "job identity is unavailable")
					}
					newJob := Job{
						ID:                  jid,
						Name:                cmp.Or(job.Name, info.Name),
						CronExpression:      st.CronExpr,
						Timezone:            st.Timezone,
						OriginChannel:       cmp.Or(job.OriginChannel, PlaceApp),
						OriginDestination:   cmp.Or(job.OriginDestination, "owner"),
						OverlapPolicy:       cmp.Or(job.OverlapPolicy, OverlapSkip),
						CatchUpGraceSeconds: job.CatchUpGraceSeconds,
						State:               targetState,
						Version:             1,
						CreatedAt:           now,
						UpdatedAt:           now,
						WorkflowID:          info.DefinitionID,
						Context:             ContextFull,
						Tainted:             info.Tainted,
						TaintSource:         info.TaintSource,
						WhenJSON:            st.WhenJSON,
						Access:              info.Access,
						Tell:                info.Tell,
						Places:              info.Places,
						MaxCostMicros:       job.MaxCostMicros,
						Mode:                JobModeRun,
					}
					if cerr := o.store.InsertJob(innerCtx, &newJob); cerr != nil {
						return cerr
					}
					if newJob.State == JobActive {
						jobsToStart = append(jobsToStart, newJob)
					}
				}
				return nil
			}

			if o.routines == nil {
				return fault.New(ErrorCodeJobNotFound, "automation not found")
			}
			info, foundRoutine, rerr := o.routines.ResolveRoutine(innerCtx, parsed.ID)
			if rerr != nil {
				return rerr
			}
			if !foundRoutine {
				return fault.New(ErrorCodeJobNotFound, "automation not found")
			}
			bumped, berr := o.routines.BumpRoutineVersionCAS(innerCtx, info.DefinitionID, parsed.Version, callerTainted, taintSrc)
			if berr != nil {
				return berr
			}
			existingJobs, lerr := o.store.ListJobsByWorkflowID(innerCtx, info.DefinitionID)
			if lerr != nil {
				return lerr
			}
			wasPaused := len(existingJobs) > 0
			for i := range existingJobs {
				if existingJobs[i].State != JobPaused {
					wasPaused = false
				}
				if derr := o.store.SetJobState(innerCtx, existingJobs[i].ID, JobDeleted, now); derr != nil {
					return derr
				}
			}
			jobTainted := info.Tainted || callerTainted
			jobTaintSource := info.TaintSource
			if jobTainted && jobTaintSource == "" {
				jobTaintSource = cmp.Or(taintSrc, "content from outside your control")
			}
			targetState := JobActive
			switch {
			case info.NeedsCheck || callerTainted:
				targetState = JobNeedsCheck
			case wasPaused:
				targetState = JobPaused
			}
			for idx := range parsed.TimeStarts {
				st := &parsed.TimeStarts[idx]
				jid, jerr := newJobID()
				if jerr != nil {
					return fault.New(ErrorCodeUnavailable, "job identity is unavailable")
				}
				newJob := Job{
					ID:                  jid,
					Name:                cmp.Or(info.Name, info.DefinitionID),
					CronExpression:      st.CronExpr,
					Timezone:            st.Timezone,
					OriginChannel:       PlaceApp,
					OriginDestination:   "owner",
					OverlapPolicy:       OverlapSkip,
					CatchUpGraceSeconds: int64(time.Duration(cfg.DefaultCatchUpGrace) / time.Second),
					State:               targetState,
					Version:             1,
					CreatedAt:           now,
					UpdatedAt:           now,
					WorkflowID:          info.DefinitionID,
					Context:             ContextFull,
					Tainted:             jobTainted,
					TaintSource:         jobTaintSource,
					WhenJSON:            st.WhenJSON,
					Access:              cmp.Or(info.Access, AccessLook),
					Tell:                cmp.Or(info.Tell, TellMatters),
					Places:              info.Places,
					Mode:                JobModeRun,
				}
				if cerr := o.store.InsertJob(innerCtx, &newJob); cerr != nil {
					return cerr
				}
				if newJob.State == JobActive {
					jobsToStart = append(jobsToStart, newJob)
				}
			}
			resultID = parsed.ID
			defID = info.DefinitionID
			nextVersion = bumped
			return nil
		}); err != nil {
			return operation.Result{}, operation.ModuleFailure[ErrorCode](err)
		}
		for i := range jobsToStart {
			if err := StartNext(txCtx, &NextRequest{
				Starter:         o.starter,
				Job:             &jobsToStart[i],
				After:           now,
				OwnerTimezone:   ownerTZ,
				DefaultTimezone: cfg.DefaultTimezone,
			}); err != nil && !isNoNextFire(err) {
				return operation.Result{}, err
			}
		}
		o.notifyChanged(txCtx, cmp.Or(defID, resultID))
		return encodeResult(map[string]any{
			"id":            resultID,
			"definition_id": defID,
			"promoted":      promoted,
			"version":       nextVersion,
			"starts_count":  len(parsed.TimeStarts),
		})
	})
}
