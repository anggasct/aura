package discord

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/fault"
	runtimechannelhost "github.com/anggasct/aura/internal/platform/turn/channelhost"
)

type startedPost struct {
	req       *runtimechannelhost.DeliveryRequest
	channelID string
}

func (f *fakeEffectRunner) seedStartedPost(t *testing.T, post startedPost) {
	t.Helper()
	text := post.req.Parts[0].Text
	request, err := marshalOperation(SendOperation{ChannelID: post.channelID, Text: text, Previews: !post.req.Tainted})
	if err != nil {
		t.Fatalf("marshal the send: %v", err)
	}
	digest := sha256.Sum256(request)
	key := "discord|" + OpSendMessage + "|" + idempotencyKey(keyBase(post.req), post.channelID, "c0", text)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.intents[key] = &fakeIntent{state: effect.StateStarted, digest: string(digest[:])}
}

func (f *fakeEffectRunner) invocationCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.invocations
}

func TestDeliver_StartedSendIsAmbiguous(t *testing.T) {
	stub := newRestStub(t, func(call int, w http.ResponseWriter, r *http.Request) {
		writeMessage(t, w, "m1")
	})
	adapter, doubles := newSendTestAdapter(t, stub, nil)
	req := deliverTestRequest("turn-started", "discord", "possibly sent")
	req.ReplyContext = json.RawMessage(`{"channel_id":"333","thread_id":"777006","message_id":"999"}`)
	doubles.effects.seedStartedPost(t, startedPost{req: req, channelID: "777006"})

	_, err := adapter.Deliver(t.Context(), req)
	if !fault.HasCode(err, ErrorCodeDeliveryAmbiguous) {
		t.Fatalf("Deliver error = %v, want %s", err, ErrorCodeDeliveryAmbiguous)
	}
	if !errors.Is(err, runtimechannelhost.ErrDeliveryAmbiguous) {
		t.Errorf("Deliver error = %v, want it to fulfil the port's ambiguous contract", err)
	}
	if refused := fault.New(ErrorCodeDeliveryFailed, "delivery settled without success"); errors.Is(refused, runtimechannelhost.ErrDeliveryAmbiguous) {
		t.Errorf("%v fulfils the port's ambiguous contract, want a definitive failure", refused)
	}
	if posts := stub.postCount(); posts != 0 {
		t.Fatalf("posts = %d, want none into the thread or its parent channel", posts)
	}
	if got := doubles.effects.invocationCount(); got != 0 {
		t.Errorf("provider invocations = %d, want none", got)
	}
}

func TestDeliver_PartialThreadFailureDoesNotDuplicateIntoParent(t *testing.T) {
	cases := []struct {
		name            string
		body            string
		failAtCall      int
		wantThreadPosts int
	}{
		{
			name:            "later text chunk fails definitively",
			body:            strings.Repeat("a", discordMessageLimit+100),
			failAtCall:      2,
			wantThreadPosts: 2,
		},
		{
			name:            "upload chunk fails definitively after text chunks succeed",
			body:            strings.Repeat("b", discordMessageLimit*maxTextMessages+100),
			failAtCall:      maxTextMessages + 1,
			wantThreadPosts: maxTextMessages + 1,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stub := newRestStub(t, func(call int, w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPost && r.URL.Path == "/channels/777006/messages" {
					if call == tc.failAtCall {
						w.WriteHeader(http.StatusForbidden)
						return
					}
					writeMessage(t, w, "m-thread-"+strconv.Itoa(call))
					return
				}
				writeMessage(t, w, "m-parent-"+strconv.Itoa(call))
			})
			adapter, _ := newSendTestAdapter(t, stub, nil)
			req := deliverTestRequest("turn-partial-"+strconv.Itoa(tc.failAtCall), "discord", tc.body)
			req.ReplyContext = json.RawMessage(`{"channel_id":"333","thread_id":"777006","message_id":"999"}`)

			_, err := adapter.Deliver(t.Context(), req)
			if !fault.HasCode(err, ErrorCodeDeliveryFailed) {
				t.Fatalf("Deliver error = %v, want %s", err, ErrorCodeDeliveryFailed)
			}

			stub.mu.Lock()
			defer stub.mu.Unlock()
			var threadPosts, parentPosts int
			for _, call := range stub.calls {
				if call.method != http.MethodPost {
					continue
				}
				switch call.path {
				case "/channels/777006/messages":
					threadPosts++
				case "/channels/333/messages":
					parentPosts++
				}
			}
			if threadPosts != tc.wantThreadPosts {
				t.Errorf("thread POSTs = %d, want %d", threadPosts, tc.wantThreadPosts)
			}
			if parentPosts != 0 {
				t.Errorf("parent channel POSTs = %d, want 0 after partial thread delivery", parentPosts)
			}
		})
	}
}

func TestDeliver_RestartReplayAfterStatusMessageDoesNotDuplicate(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		firstAdapter, api := newMemoryDiscordAdapter(t, nil)
		turnID := "turn-dc-restart-replay"
		presenceReq := presenceTestRequest(turnID)
		deliverReq := &runtimechannelhost.DeliveryRequest{
			EffectID:       turnID,
			Channel:        "discord:owner",
			ConversationID: "channel:333",
			ReplyContext:   discordRefJSON(t, replyReference{ChannelID: "333", MessageID: "999", GuildID: "222", AuthorID: "111"}),
			Parts:          []runtimechannelhost.OutputPart{{Text: "final answer after long turn"}},
			IdempotencyKey: turnID,
		}

		if err := firstAdapter.PresenceStarted(t.Context(), presenceReq); err != nil {
			t.Fatalf("PresenceStarted: %v", err)
		}
		time.Sleep(statusPostAfter)
		synctest.Wait()

		firstReceipt, err := firstAdapter.Deliver(t.Context(), deliverReq)
		if err != nil {
			t.Fatalf("first Deliver: %v", err)
		}
		if err := firstAdapter.PresenceEnded(t.Context(), turnID, runtimechannelhost.PresenceEnd{}); err != nil {
			t.Fatalf("PresenceEnded: %v", err)
		}

		postsBefore := len(api.messagePosts())
		editsBefore := len(api.messageEdits())
		if postsBefore != 2 {
			t.Fatalf("POST /messages before restart = %d, want 2 (status and answer)", postsBefore)
		}
		if editsBefore != 0 {
			t.Fatalf("PATCH calls before restart = %d, want 0", editsBefore)
		}

		restartedAdapter, _ := newMemoryDiscordAdapter(t, nil)
		restartedAdapter.effects = firstAdapter.effects
		restartedAdapter.httpClient.Transport = firstAdapter.httpClient.Transport

		secondReceipt, err := restartedAdapter.Deliver(t.Context(), deliverReq)
		if err != nil {
			t.Fatalf("restarted Deliver: %v", err)
		}
		if secondReceipt.ExternalID != firstReceipt.ExternalID {
			t.Errorf("restarted receipt = %q, want %q", secondReceipt.ExternalID, firstReceipt.ExternalID)
		}
		if got := len(api.messagePosts()); got != postsBefore {
			t.Errorf("POST /messages after restart replay = %d, want %d (no duplicate post)", got, postsBefore)
		}
		if got := len(api.messageEdits()); got != editsBefore {
			t.Errorf("PATCH calls after restart replay = %d, want %d", got, editsBefore)
		}
	})
}
