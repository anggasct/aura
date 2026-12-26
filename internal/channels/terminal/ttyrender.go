package terminal

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	cc "github.com/anggasct/aura/internal/platform/commandcenter"
)

const (
	maxDisplayLines  = 32
	maxProgressLines = 8
	defaultRenderHz  = 20
	maxRenderHz      = 1000
	minPaintWatchdog = 100 * time.Millisecond
)

type TTYOptions struct {
	Out     TTYOutput
	Width   func() int // probe per paint; zero or nil means unknown
	Hz      int        // paint frequency; zero selects the default
	Styling bool       // false (NO_COLOR) disables all escape sequences
	Stdin   *os.File
	Stdout  *os.File
}

type TTYOutput interface {
	WriteContext(context.Context, []byte) (int, error)
	io.Closer
}

type fileOutput struct{ file *os.File }

func NewTTYOutput(file *os.File) TTYOutput {
	if file == nil {
		return nil
	}
	return fileOutput{file: file}
}

func (o fileOutput) WriteContext(ctx context.Context, p []byte) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	type result struct {
		n   int
		err error
	}
	written := make(chan result, 1)
	go func() {
		n, err := o.file.Write(p)
		written <- result{n: n, err: err}
	}()
	select {
	case result := <-written:
		return result.n, result.err
	case <-ctx.Done():
		_ = o.file.Close()
		result := <-written
		if result.err != nil {
			return result.n, result.err
		}
		return 0, ctx.Err()
	}
}

func (o fileOutput) Close() error { return o.file.Close() }

type TTYRenderer struct {
	opt TTYOptions
	hz  time.Duration

	writeMu sync.Mutex // serializes frame writes

	mu              sync.Mutex
	partial         bytes.Buffer
	final           string
	finalSet        bool
	progress        []string
	failureMessage  string
	terminalHit     bool
	dirty           bool
	frameLines      int
	frameEpoch      uint64
	painted         bool
	emitted         int
	emittedPrefix   string
	progressEmitted int
	err             error
}

func NewTTYRenderer(opt TTYOptions) *TTYRenderer {
	hz := opt.Hz
	if hz <= 0 {
		hz = defaultRenderHz
	}
	if hz > maxRenderHz {
		hz = maxRenderHz
	}
	return &TTYRenderer{
		opt: opt,
		hz:  time.Second / time.Duration(hz),
	}
}

func (r *TTYRenderer) Begin() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.partial.Reset()
	r.final = ""
	r.finalSet = false
	r.progress = nil
	r.failureMessage = ""
	r.terminalHit = false
	r.dirty = false
	r.frameLines = 0
	r.painted = false
	r.emitted = 0
	r.emittedPrefix = ""
	r.progressEmitted = 0
}

func (r *TTYRenderer) Observe(ev Event) {
	r.mu.Lock()
	defer r.mu.Unlock()
	switch ev.Kind {
	case "model.delta":
		if !r.finalSet {
			r.partial.Write(decodeDelta(ev.Payload))
			r.capLocked()
		}
	case "message.completed":
		r.finalSet = true
		r.final = limitText(string(decodeDelta(ev.Payload)))
	case "turn.message":
		msg, ok := decodeMessageEvent(ev.Payload)
		if !ok {
			return
		}
		text, present, emptyAssistant := messageEventText(msg)
		if msg.Content != nil {
			for _, part := range msg.Content.Parts {
				if part.FunctionCall != nil && part.FunctionCall.Name != "" {
					r.appendProgress("tool requested: " + part.FunctionCall.Name)
				}
				if part.FunctionResponse != nil && part.FunctionResponse.Name != "" {
					r.appendProgress("tool completed: " + part.FunctionResponse.Name)
				}
			}
		}
		if msg.Actions != nil {
			if msg.Actions.TransferToAgent != "" {
				r.appendProgress("agent transfer requested: " + msg.Actions.TransferToAgent)
			}
			if msg.Actions.Escalate {
				r.appendProgress("agent escalation requested")
			}
		}
		if len(msg.LongRunningToolIDs) > 0 {
			r.appendProgress("long-running tool active")
		}
		if !present {
			if emptyAssistant && !msg.Partial {
				r.final = ""
				r.finalSet = true
			}
			r.dirty = true
			return
		}
		if msg.Partial {
			if !r.finalSet {
				r.partial.Write(text)
				r.capLocked()
			}
		} else {
			r.final = limitText(string(text))
			r.finalSet = true
		}
	case "tool.requested":
		var request struct {
			Operation string `json:"operation"`
		}
		if err := json.Unmarshal(ev.Payload, &request); err != nil {
			return
		}
		if request.Operation == "" {
			request.Operation = "unknown"
		}
		r.appendProgress("tool requested: " + request.Operation)
	case "tool.started":
		r.appendProgress("tool started: " + ev.Author)
	case "tool.completed":
		r.appendProgress("tool completed: " + ev.Author)
	case "approval.required":
		r.appendProgress("approval required but denied")
	case "commandcenter.snapshot":
		var snap cc.CommandCenterSnapshot
		if err := json.Unmarshal(ev.Payload, &snap); err != nil {
			return
		}
		r.applyCommandCenterSnapshot(&snap)
	case "team.checklist":
		var snap TeamChecklistSnapshot
		if err := json.Unmarshal(ev.Payload, &snap); err != nil {
			return
		}
		r.applyTeamChecklist(&snap)
	case "turn.failed":
		r.failureMessage = failedTurnMessage(ev.Payload)
		r.terminalHit = true
	case "turn.completed", "turn.cancelled":
		r.terminalHit = true
	default:
		return
	}
	r.dirty = true
}

func (r *TTYRenderer) applyCommandCenterSnapshot(snap *cc.CommandCenterSnapshot) {
	if snap == nil {
		return
	}
	lines := make([]string, 0, maxProgressLines)
	if focus := strings.Join(strings.Fields(sanitizeText(snap.Focus)), " "); focus != "" {
		lines = append(lines, limitText("focus: "+focus))
	}
	stepCap := maxProgressLines - len(lines)
	steps := selectTerminalChecklistSteps(snap.Steps, stepCap)
	for i := range steps {
		if len(lines) >= maxProgressLines {
			break
		}
		step := &steps[i]
		glyph := "○"
		switch step.Status {
		case cc.StepInProgress:
			glyph = "⏳"
		case cc.StepDone:
			glyph = "✓"
		case cc.StepFailed:
			glyph = "✗"
		case cc.StepSkipped:
			glyph = "⊘"
		case cc.StepPending:
			glyph = "○"
		}
		entry := glyph + " " + strings.Join(strings.Fields(sanitizeText(step.Title)), " ")
		if owner := strings.Join(strings.Fields(sanitizeText(step.OwnerWorker)), " "); owner != "" {
			entry += " [" + owner + "]"
		}
		lines = append(lines, limitText(strings.TrimSpace(entry)))
	}
	if len(lines) == 0 {
		return
	}
	r.progress = lines
	r.progressEmitted = 0
}

func (r *TTYRenderer) applyTeamChecklist(snap *TeamChecklistSnapshot) {
	if snap == nil {
		return
	}
	lines := make([]string, 0, maxProgressLines)
	if focus := strings.Join(strings.Fields(sanitizeText(snap.Focus)), " "); focus != "" {
		lines = append(lines, limitText("focus: "+focus))
	}
	stepCap := maxProgressLines - len(lines)
	steps := selectTeamChecklistSteps(snap.Steps, stepCap)
	for i := range steps {
		if len(lines) >= maxProgressLines {
			break
		}
		step := &steps[i]
		glyph := "○"
		switch strings.ToLower(strings.TrimSpace(step.Status)) {
		case "in_progress":
			glyph = "⏳"
		case "done":
			glyph = "✓"
		case "failed":
			glyph = "✗"
		case "skipped":
			glyph = "⊘"
		}
		entry := glyph + " " + strings.Join(strings.Fields(sanitizeText(step.Title)), " ")
		if owner := strings.Join(strings.Fields(sanitizeText(step.OwnerWorker)), " "); owner != "" {
			entry += " [" + owner + "]"
		}
		lines = append(lines, limitText(strings.TrimSpace(entry)))
	}
	if len(lines) == 0 {
		return
	}
	r.progress = lines
	r.progressEmitted = 0
}

func selectTeamChecklistSteps(steps []TeamChecklistStep, capLimit int) []TeamChecklistStep {
	if capLimit <= 0 || len(steps) <= capLimit {
		return steps
	}
	selected := make([]bool, len(steps))
	chosen := 0
	for i := range steps {
		if strings.EqualFold(strings.TrimSpace(steps[i].Status), "in_progress") && chosen < capLimit {
			selected[i] = true
			chosen++
		}
	}
	for i := len(steps) - 1; i >= 0 && chosen < capLimit; i-- {
		if !selected[i] {
			selected[i] = true
			chosen++
		}
	}
	out := make([]TeamChecklistStep, 0, chosen)
	for i := range steps {
		if selected[i] {
			out = append(out, steps[i])
		}
	}
	return out
}

func selectTerminalChecklistSteps(steps []cc.RunStep, capLimit int) []cc.RunStep {
	if capLimit <= 0 || len(steps) <= capLimit {
		return steps
	}
	selected := make([]bool, len(steps))
	chosen := 0
	for i := range steps {
		if steps[i].Status == cc.StepInProgress && chosen < capLimit {
			selected[i] = true
			chosen++
		}
	}
	for i := len(steps) - 1; i >= 0 && chosen < capLimit; i-- {
		if !selected[i] {
			selected[i] = true
			chosen++
		}
	}
	out := make([]cc.RunStep, 0, chosen)
	for i := range steps {
		if selected[i] {
			out = append(out, steps[i])
		}
	}
	return out
}

func (r *TTYRenderer) appendProgress(line string) {
	r.progress = append(r.progress, limitText(sanitizeText(line)))
	if len(r.progress) > maxProgressLines {
		r.progress = r.progress[len(r.progress)-maxProgressLines:]
		if r.progressEmitted > 0 {
			r.progressEmitted--
		}
	}
}

func (r *TTYRenderer) capLocked() {
	if r.partial.Len() > maxRenderBytes {
		trimmed := limitText(r.partial.String())
		r.partial.Reset()
		r.partial.WriteString(trimmed)
	}
}

func (r *TTYRenderer) StartPump(ctx context.Context, onError func(error)) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(r.hz)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				paintCtx, cancelPaint := context.WithCancel(ctx)
				written := make(chan error, 1)
				go func() { written <- r.paint(paintCtx) }()
				select {
				case err := <-written:
					cancelPaint()
					if err != nil {
						r.setErr(err)
						if onError != nil {
							onError(err)
						}
						return
					}
				case <-ctx.Done():
					cancelPaint()
					<-written
					return
				case <-time.After(paintWatchdog(r.hz)):
					err := errors.New("terminal: paint stalled: output is closed or too slow")
					r.setErr(err)
					cancelPaint()
					if r.closeOutput() {
						<-written
					}
					if onError != nil {
						onError(err)
					}
					return
				}
			}
		}
	}()
	return done
}

func paintWatchdog(interval time.Duration) time.Duration {
	return max(2*interval, minPaintWatchdog)
}

func (r *TTYRenderer) Err() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.err
}

func (r *TTYRenderer) setErr(err error) {
	r.mu.Lock()
	if r.err == nil {
		r.err = err
	}
	r.mu.Unlock()
}

func (r *TTYRenderer) closeOutput() bool {
	if r.opt.Out == nil {
		return false
	}
	_ = r.opt.Out.Close()
	return true
}

func (r *TTYRenderer) Paint() error {
	return r.paint(context.Background())
}

func (r *TTYRenderer) paint(ctx context.Context) error {
	r.mu.Lock()
	if r.err != nil {
		err := r.err
		r.mu.Unlock()
		return err
	}
	if !r.dirty {
		r.mu.Unlock()
		return nil
	}
	frame, lines := r.buildFrame(false, false)
	epoch := r.frameEpoch
	r.dirty = false
	r.mu.Unlock()
	return r.writeFrame(ctx, frame, lines, epoch)
}

func (r *TTYRenderer) Finalize(failed, cancelled bool) error {
	return r.finalize(context.Background(), failed, cancelled)
}

func (r *TTYRenderer) finalize(ctx context.Context, failed, cancelled bool) error {
	r.mu.Lock()
	frame, lines := r.buildFrame(failed, cancelled)
	epoch := r.frameEpoch
	r.mu.Unlock()
	return r.writeFrame(ctx, frame, lines, epoch)
}

func (r *TTYRenderer) buildFrame(failed, cancelled bool) (frame string, lines int) {
	width := 0
	if r.opt.Width != nil {
		width = r.opt.Width()
		if width > 4096 {
			width = 4096
		}
	}
	var body string
	switch {
	case failed:
		body = cmp.Or(r.failureMessage, "turn failed")
	case cancelled:
		body = "turn cancelled"
	case r.finalSet:
		body = r.final
	default:
		body = r.partial.String()
	}
	text := sanitizeText(body)

	// Without styling there is no cursor control, so frames append
	// incrementally: only body bytes not yet emitted are printed, and each
	// assistant segment reaches the output exactly once.
	if !r.opt.Styling {
		var b strings.Builder
		for _, p := range r.progress[r.progressEmitted:] {
			b.WriteString(p)
			b.WriteByte('\n')
			lines++
		}
		r.progressEmitted = len(r.progress)
		if failed || cancelled {
			if r.emitted > 0 {
				b.WriteString("\n")
				lines++
			}
			r.emitted = 0
			r.emittedPrefix = ""
		} else {
			diverged := r.emitted > 0 && (!strings.HasPrefix(text, r.emittedPrefix) || len(text) < r.emitted)
			if diverged && r.finalSet {
				// The completed message revises what was streamed and cannot
				// extend it. Close the partial line and print the authoritative
				// text whole; the completed message wins.
				b.WriteString("\n")
				lines++
				r.emitted = 0
				r.emittedPrefix = ""
			} else if r.emitted > 0 && len(text) >= r.emitted {
				text = text[r.emitted:]
			}
		}
		if text != "" {
			physical := truncateLines(wrapText(text, width), maxDisplayLines)
			for _, line := range physical {
				b.WriteString(line.text)
				b.WriteByte('\n')
				lines++
			}
			r.emitted += len(text)
			r.emittedPrefix += text
		}
		if b.Len() == 0 {
			return "", 0
		}
		if len(r.emittedPrefix) > maxRenderBytes {
			r.emittedPrefix = r.emittedPrefix[len(r.emittedPrefix)-maxRenderBytes:]
			r.emitted = len(r.emittedPrefix)
		}
		return b.String(), lines
	}

	physical := truncateLines(wrapText(text, width), maxDisplayLines)
	progress := r.progress

	var b strings.Builder
	if r.painted && r.frameLines > 0 {
		fmt.Fprintf(&b, "\x1b[%dA\r\x1b[J", r.frameLines)
	}
	for _, p := range progress {
		writeStyled(&b, true, dim, p)
		lines++
	}
	for _, line := range physical {
		writeStyled(&b, true, bold, line.text)
		lines++
	}
	return b.String(), lines
}

func writeStyled(b *strings.Builder, styling bool, attr, text string) {
	if text == "" {
		b.WriteByte('\n')
		return
	}
	if styling {
		b.WriteString(attr)
	}
	b.WriteString(text)
	if styling {
		b.WriteString(reset)
	}
	b.WriteByte('\n')
}

const (
	dim   = "\x1b[2m"
	bold  = "\x1b[1m"
	reset = "\x1b[0m"
)

func (r *TTYRenderer) writeFrame(ctx context.Context, frame string, lines int, epoch uint64) error {
	r.writeMu.Lock()
	defer r.writeMu.Unlock()
	r.mu.Lock()
	if r.frameEpoch != epoch {
		r.dirty = true
		r.mu.Unlock()
		return nil
	}
	r.frameLines = lines
	r.painted = true
	r.mu.Unlock()
	if err := r.writeOutput(ctx, []byte(frame)); err != nil {
		return fmt.Errorf("terminal: paint: %w", err)
	}
	return nil
}

func (r *TTYRenderer) writeOutput(ctx context.Context, p []byte) error {
	if r.opt.Out == nil {
		return errors.New("terminal: output is not configured")
	}
	_, err := r.opt.Out.WriteContext(ctx, p)
	return err
}

func (r *TTYRenderer) DirectWrite(ctx context.Context, text string) error {
	r.writeMu.Lock()
	defer r.writeMu.Unlock()
	r.mu.Lock()
	r.frameEpoch++
	r.frameLines = 0
	r.painted = false
	r.mu.Unlock()
	if err := r.writeOutput(ctx, []byte(text)); err != nil {
		return fmt.Errorf("terminal: direct write: %w", err)
	}
	return nil
}

func (r *TTYRenderer) ClearScreen() error {
	return r.clearScreen(context.Background())
}

func (r *TTYRenderer) clearScreen(ctx context.Context) error {
	r.writeMu.Lock()
	defer r.writeMu.Unlock()
	r.mu.Lock()
	r.frameLines = 0
	r.mu.Unlock()
	if !r.opt.Styling {
		err := r.writeOutput(ctx, []byte("\n"))
		if err != nil {
			return fmt.Errorf("terminal: clear: %w", err)
		}
		return nil
	}
	if err := r.writeOutput(ctx, []byte("\x1b[2J\x1b[H")); err != nil {
		return fmt.Errorf("terminal: clear: %w", err)
	}
	return nil
}

func (r *TTYRenderer) Compose(ctx context.Context, maxBytes int) (text string, ok bool, err error) {
	if maxBytes <= 0 {
		return "", false, errors.New("terminal: multiline input is unbounded by configuration")
	}
	editor := os.Getenv("EDITOR")
	if editor == "" {
		editor = "vi"
	}
	if r.opt.Stdin == nil || r.opt.Stdout == nil {
		return "", false, errors.New("terminal: multiline editing needs an interactive terminal")
	}
	tmp, err := os.CreateTemp("", "aura-prompt-*.md")
	if err != nil {
		return "", false, fmt.Errorf("terminal: create draft: %w", err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if err := tmp.Close(); err != nil {
		return "", false, fmt.Errorf("terminal: close draft: %w", err)
	}
	if err := os.Chmod(tmp.Name(), 0o600); err != nil {
		return "", false, fmt.Errorf("terminal: secure draft: %w", err)
	}
	cmd := exec.CommandContext(ctx, editor, tmp.Name())
	cmd.Stdin = r.opt.Stdin
	cmd.Stdout = r.opt.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return "", false, fmt.Errorf("terminal: editor: %w", err)
	}
	draftFile, err := os.Open(tmp.Name())
	if err != nil {
		return "", false, fmt.Errorf("terminal: read draft: %w", err)
	}
	draft, err := io.ReadAll(io.LimitReader(draftFile, int64(maxBytes)+1))
	closeErr := draftFile.Close()
	if err != nil {
		return "", false, fmt.Errorf("terminal: read draft: %w", err)
	}
	if closeErr != nil {
		return "", false, fmt.Errorf("terminal: close draft: %w", closeErr)
	}
	if len(draft) > maxBytes {
		return "", false, errors.New("terminal: multiline input exceeds the configured maximum")
	}
	composed := strings.TrimRight(string(draft), "\n")
	if composed == "" {
		return "", false, nil
	}
	return composed, true, nil
}
