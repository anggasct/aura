package schedule

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/trigger"
)

type confirmation struct {
	job     Job
	routine *PromotedRoutineInfo
	context string
}

func (o *Operations) confirmation(ctx context.Context, call *operation.Call) (*confirmation, error) {
	var in jobInput
	if err := decodeInput(call, &in); err != nil {
		return nil, err
	}
	if strings.TrimSpace(in.ID) == "" {
		return nil, usage("the job id must not be blank")
	}
	job, err := o.service.Get(ctx, in.ID)
	if err == nil && job.State != JobDeleted {
		if in.Context != "" && job.WorkflowID != "" {
			return nil, usage("context applies to a prompt, not to a workflow")
		}
		if in.Context != "" && job.TriggerMode == trigger.ModeDirectBroadcast {
			return nil, usage("context applies to a prompt, not to a direct_broadcast trigger job")
		}
		if in.Context == job.Context {
			in.Context = ""
		}
		return &confirmation{job: job, context: in.Context}, nil
	}
	if o.routines != nil {
		info, found, rerr := o.routines.ResolveRoutine(ctx, in.ID)
		if rerr != nil {
			return nil, operation.ModuleFailure[ErrorCode](rerr)
		}
		if found {
			ctxChange := in.Context
			if ctxChange == info.Context {
				ctxChange = ""
			}
			return &confirmation{routine: info, context: ctxChange}, nil
		}
	}
	if err != nil {
		return nil, operation.ModuleFailure[ErrorCode](err)
	}
	return nil, usage("the job is deleted")
}

func (c *confirmation) runSpec() *JobSpec {
	return &JobSpec{WorkflowID: c.job.WorkflowID, Context: cmp.Or(c.context, c.job.Context)}
}

func (c *confirmation) nothingToDo() bool {
	if c.routine != nil {
		return !c.routine.Tainted && !c.routine.NeedsCheck && c.context == ""
	}
	return !c.job.Tainted && c.job.State != JobNeedsCheck && c.context == ""
}

func (c *confirmation) lines(route string) []string {
	if c.routine != nil {
		r := c.routine
		lines := []string{
			"Automation: " + cmp.Or(r.OriginJobID, r.DefinitionID),
			"Name: " + cmp.Or(r.Name, r.DefinitionID),
			"Context: " + cmp.Or(r.Context, ContextFull),
		}
		if r.Tainted || r.NeedsCheck {
			lines = append(lines,
				"Marked as created in a conversation with untrusted content: "+cmp.Or(r.TaintSource, unknownTaintLabel),
				"Confirming clears the mark and activates the automation.")
		}
		if c.context != "" {
			lines = append(lines, "Context changes to: "+c.context)
		}
		return lines
	}
	job := &c.job
	tzDisplay := job.Timezone
	if tzDisplay == "" {
		tzDisplay = "owner timezone"
	}
	lines := []string{
		"Job: " + job.ID,
		"Name: " + job.Name,
		"State: " + job.State,
		fmt.Sprintf("Schedule: %s (%s)", job.CronExpression, tzDisplay),
	}
	if job.HasTrigger() {
		lines = append(lines, triggerPreviewLine(job.TriggerSkillID, job.TriggerScript, job.TriggerScriptSHA256, job.TriggerMode, job.TriggerTimeoutSeconds))
	}
	switch {
	case job.IsRemind():
		lines = append(lines, "Mode: remind (no AI call)", "Reminder text: "+job.Prompt)
	case job.WorkflowID != "":
		lines = append(lines, "Starts workflow: "+job.WorkflowID)
		if job.WorkflowInput != "" {
			lines = append(lines, "Workflow input: "+job.WorkflowInput)
		}
	case job.TriggerMode == trigger.ModeDirectBroadcast:
		lines = append(lines, "Mode: direct_broadcast (no LLM turn)")
	default:
		lines = append(lines, "Runs prompt: "+job.Prompt)
		lines = append(lines, contextLines(job.Context)...)
	}
	lines = append(lines, "Channel: "+job.OriginChannel, "Destination alias: "+job.OriginDestination)
	if route != "" {
		lines = append(lines, "Delivers to: "+route)
	}
	return append(lines, c.changes()...)
}

func (c *confirmation) changes() []string {
	var lines []string
	if c.job.Tainted || c.job.State == JobNeedsCheck {
		lines = append(lines,
			"Marked as created in a conversation with untrusted content: "+cmp.Or(c.job.TaintSource, unknownTaintLabel),
			"Confirming clears the mark and activates the job: the next runs are no longer tainted.")
	}
	if c.context != "" {
		lines = append(lines, "Context changes to: "+c.context)
		lines = append(lines, contextLines(c.context)...)
	}
	return lines
}

func (c *confirmation) digest(lines []string) string {
	ver := c.job.Version
	if c.routine != nil {
		ver = c.routine.Version
	}
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n") + "\nversion=" + strconv.FormatInt(ver, 10) + "\ncontext=" + c.context))
	return hex.EncodeToString(sum[:])
}

func (o *Operations) previewConfirm(ctx context.Context, call *operation.Call) (operation.Preview, error) {
	pending, err := o.confirmation(ctx, call)
	if err != nil {
		return operation.Preview{}, err
	}
	if pending.routine == nil && !pending.job.IsRemind() {
		if err := o.checkRun(ctx, pending.runSpec()); err != nil {
			return operation.Preview{}, err
		}
	}
	lines := pending.lines(o.routeOf(pending.job.OriginDestination))
	if pending.nothingToDo() {
		return operation.Preview{Lines: []string{"nothing to confirm: the job carries no taint mark and the context is unchanged"}, Empty: true}, nil
	}
	return operation.Preview{Lines: lines, Digest: pending.digest(lines)}, nil
}

func (o *Operations) confirm(ctx context.Context, call *operation.Call) (operation.Result, error) {
	pending, err := o.confirmation(ctx, call)
	if err != nil {
		return operation.Result{}, err
	}
	if pending.routine == nil && !pending.job.IsRemind() {
		if err := o.checkRun(ctx, pending.runSpec()); err != nil {
			return operation.Result{}, err
		}
	}
	return call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
		if pending.nothingToDo() || pending.digest(pending.lines(o.routeOf(pending.job.OriginDestination))) != call.PreviewDigest {
			return operation.Result{}, stalePreview("the job changed after the preview")
		}
		if pending.routine != nil {
			newCtx := cmp.Or(pending.context, pending.routine.Context, ContextFull)
			if err := o.routines.ConfirmRoutine(ctx, pending.routine.DefinitionID, newCtx); err != nil {
				return operation.Result{}, operation.ModuleFailure[ErrorCode](err)
			}
			linkedJobs, lerr := o.store.ListJobsByWorkflowID(ctx, pending.routine.DefinitionID)
			if lerr != nil {
				return operation.Result{}, operation.ModuleFailure[ErrorCode](lerr)
			}
			cfg := o.currentConfig()
			for i := range linkedJobs {
				if linkedJobs[i].State == JobNeedsCheck || linkedJobs[i].Tainted {
					confirmedJob, cerr := o.service.Confirm(ctx, linkedJobs[i].ID, &JobConfirmation{
						ExpectedVersion: linkedJobs[i].Version,
						ExpectedState:   linkedJobs[i].State,
					})
					if cerr != nil {
						return operation.Result{}, operation.ModuleFailure[ErrorCode](cerr)
					}
					if confirmedJob.State == JobActive && o.starter != nil {
						if serr := StartNext(ctx, &NextRequest{
							Starter:         o.starter,
							Job:             &confirmedJob,
							After:           o.now().UTC(),
							OwnerTimezone:   o.ownerTimezone(),
							DefaultTimezone: cfg.DefaultTimezone,
						}); serr != nil && !isNoNextFire(serr) {
							return operation.Result{}, operation.ModuleFailure[ErrorCode](serr)
						}
					}
				}
			}
			idOut := cmp.Or(pending.routine.OriginJobID, pending.routine.DefinitionID)
			o.notifyChanged(ctx, pending.routine.DefinitionID)
			return encodeResult(map[string]any{
				"id":      idOut,
				"state":   JobActive,
				"context": newCtx,
				"tainted": false,
			})
		}
		wasNeedsCheck := pending.job.State == JobNeedsCheck
		confirmed, err := o.service.Confirm(ctx, pending.job.ID, &JobConfirmation{
			ExpectedVersion: pending.job.Version,
			ExpectedState:   pending.job.State,
			Context:         pending.context,
		})
		if fault.HasCode(err, ErrorCodeOccurrenceConflict) {
			return operation.Result{}, stalePreview("the job changed after the preview")
		}
		if err != nil {
			return operation.Result{}, operation.ModuleFailure[ErrorCode](err)
		}
		if wasNeedsCheck && confirmed.State == JobActive && o.starter != nil {
			if err := StartNext(ctx, &NextRequest{
				Starter:         o.starter,
				Job:             &confirmed,
				After:           o.now().UTC(),
				OwnerTimezone:   o.ownerTimezone(),
				DefaultTimezone: o.config.DefaultTimezone,
			}); err != nil && !isNoNextFire(err) {
				return operation.Result{}, err
			}
		}
		o.notifyChanged(ctx, confirmed.ID)
		return encodeResult(map[string]any{
			"id":      confirmed.ID,
			"state":   confirmed.State,
			"context": listedContext(&confirmed),
			"tainted": confirmed.Tainted,
		})
	})
}

func stalePreview(detail string) error {
	return operation.NotPerformed(operation.ErrorCodePreviewStale, operation.NewError(operation.ErrorCodePreviewStale, detail))
}
