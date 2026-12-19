package slack

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/anggasct/aura/internal/platform/fault"
)

const (
	socketAckTimeout     = 10 * time.Second
	socketDialTimeout    = 20 * time.Second
	socketBaseBackoff    = time.Second
	socketMaxBackoff     = time.Minute
	socketMaxConcurrency = 8
	socketQueueCapacity  = 64
	socketDrainGrace     = 10 * time.Second
)

type socketConn interface {
	Read(ctx context.Context) (websocket.MessageType, []byte, error)
	Write(ctx context.Context, typ websocket.MessageType, p []byte) error
	Close(code websocket.StatusCode, reason string) error
	CloseNow() error
	SetReadLimit(limit int64)
}

func defaultSocketDial(ctx context.Context, rawURL string) (socketConn, error) {
	dialCtx, cancel := context.WithTimeout(ctx, socketDialTimeout)
	defer cancel()
	conn, resp, err := websocket.Dial(dialCtx, rawURL, nil)
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		return nil, err
	}
	return conn, nil
}

func (a *Adapter) socketLoop(ctx context.Context) {
	attempt := 0
	for {
		if ctx.Err() != nil {
			return
		}
		wasLive, err := a.runSocketSession(ctx)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			a.markDegraded(classifySocketFault(err))
			a.logger.WarnContext(ctx, "slack socket session ended", "component", "slack", "instance", a.cfg.Instance, "error", err)
		}
		if wasLive || err == nil {
			attempt = 0
		}
		delay := a.backoffDelay(attempt)
		if !a.sleep(ctx, delay) {
			return
		}
		if !wasLive && err != nil {
			attempt++
		}
	}
}

func (a *Adapter) runSocketSession(ctx context.Context) (wasLive bool, err error) {
	if err := a.refreshIdentity(ctx); err != nil {
		return false, err
	}
	appToken, ok := a.appToken()
	if !ok {
		return false, fault.New(ErrorCodeUnauthorized, "slack app token is unavailable")
	}
	callCtx, cancel := context.WithTimeout(ctx, apiCallTimeout)
	wsURL, err := a.client.connectionsOpen(callCtx, appToken)
	cancel()
	if err != nil {
		return false, err
	}
	dialFn := a.dialSocket
	if dialFn == nil {
		dialFn = defaultSocketDial
	}
	conn, err := dialFn(ctx, wsURL)
	if err != nil {
		return false, fault.Wrap(ErrorCodeConnectionFailed, "slack socket dial failed", err)
	}
	conn.SetReadLimit(a.cfg.MaxBodyBytes)

	var writeMu sync.Mutex
	sendAck := func(ackCtx context.Context, envelopeID string) error {
		if envelopeID == "" {
			return nil
		}
		raw, err := json.Marshal(socketAck{EnvelopeID: envelopeID})
		if err != nil {
			return err
		}
		wCtx, wCancel := context.WithTimeout(ackCtx, socketAckTimeout)
		defer wCancel()
		writeMu.Lock()
		defer writeMu.Unlock()
		return conn.Write(wCtx, websocket.MessageText, raw)
	}

	queue := make(chan socketEnvelope, socketQueueCapacity)
	workerCtx, cancelWorkers := context.WithCancel(context.WithoutCancel(ctx))
	var workers sync.WaitGroup
	for range socketMaxConcurrency {
		workers.Go(func() {
			for env := range queue {
				if !a.processSocketEnvelope(workerCtx, &env) {
					continue
				}
				if err := sendAck(workerCtx, env.EnvelopeID); err != nil {
					a.logger.WarnContext(workerCtx, "slack socket ack failed", "component", "slack", "instance", a.cfg.Instance, "error", err)
				}
			}
		})
	}

	drainWorkers := func() {
		close(queue)
		done := make(chan struct{})
		go func() {
			workers.Wait()
			close(done)
		}()
		timer := time.NewTimer(socketDrainGrace)
		defer timer.Stop()
		select {
		case <-done:
		case <-timer.C:
			cancelWorkers()
			<-done
		}
		cancelWorkers()
		_ = conn.Close(websocket.StatusNormalClosure, "shutdown")
	}

	a.markLive()
	wasLive = true
	for {
		msgType, raw, err := conn.Read(ctx)
		if err != nil {
			drainWorkers()
			if ctx.Err() != nil {
				return wasLive, ctx.Err()
			}
			return wasLive, fault.Wrap(ErrorCodeConnectionFailed, "slack socket read failed", err)
		}
		if msgType != websocket.MessageText {
			continue
		}
		var env socketEnvelope
		if err := json.Unmarshal(raw, &env); err != nil {
			a.logger.WarnContext(ctx, "slack socket envelope malformed", "component", "slack", "instance", a.cfg.Instance)
			continue
		}
		switch env.Type {
		case "hello":
			a.markLive()
		case "disconnect":
			drainWorkers()
			return wasLive, nil
		case "events_api", "interactive":
			select {
			case queue <- env:
			case <-ctx.Done():
				drainWorkers()
				return wasLive, nil
			default:
				a.logger.WarnContext(ctx, "slack socket queue saturated; skipping ack for retry", "component", "slack", "instance", a.cfg.Instance)
			}
		default:
			if env.EnvelopeID != "" {
				_ = sendAck(ctx, env.EnvelopeID)
			}
		}
	}
}

func (a *Adapter) processSocketEnvelope(ctx context.Context, env *socketEnvelope) bool {
	if env == nil {
		return true
	}
	switch env.Type {
	case "events_api":
		var cb eventCallback
		if err := json.Unmarshal(env.Payload, &cb); err != nil {
			a.recordDrop(ctx, dropReasonMalformed)
			return true
		}
		if err := a.handleEventCallback(ctx, &cb); err != nil {
			a.logger.WarnContext(ctx, "slack socket event failed", "component", "slack", "instance", a.cfg.Instance, "error", err)
			return false
		}
		return true
	case "interactive":
		var payload interactivePayload
		if err := json.Unmarshal(env.Payload, &payload); err != nil {
			return true
		}
		if err := a.handleInteractive(ctx, &payload); err != nil {
			if isTerminalInteractiveError(err) {
				return true
			}
			a.logger.WarnContext(ctx, "slack socket interactive failed", "component", "slack", "instance", a.cfg.Instance, "error", err)
			return false
		}
		return true
	default:
		return true
	}
}

func isTerminalInteractiveError(err error) bool {
	return fault.HasCode(err, ErrorCodeUnauthorized) ||
		fault.HasCode(err, ErrorCodeApprovalRejected) ||
		fault.HasCode(err, ErrorCodeProtocolInvalid)
}

func (a *Adapter) backoffDelay(attempt int) time.Duration {
	shift := min(attempt, 6)
	base := socketBaseBackoff << shift
	if base > socketMaxBackoff {
		base = socketMaxBackoff
	}
	n, err := rand.Int(rand.Reader, big.NewInt(int64(base/2+1)))
	if err != nil {
		return min(base, socketMaxBackoff)
	}
	return min(base+time.Duration(n.Int64()), socketMaxBackoff)
}

func classifySocketFault(err error) string {
	if apiErr, ok := apiErrorOf(err); ok {
		if apiErr.Status == http.StatusUnauthorized {
			return faultUnauthorized
		}
		return faultUnreachable
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return faultUnreachable
	}
	if fault.HasCode(err, ErrorCodeUnauthorized) {
		return faultRefUnresolved
	}
	return faultUnreachable
}
