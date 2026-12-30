package appchannel

import (
	"context"
	"net/http"
	"slices"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
)

const (
	homePartTimeout = 500 * time.Millisecond
	homeRows        = 3

	HomeFeatureEnabled     = "enabled"
	HomeFeatureDisabled    = "disabled"
	HomeFeatureUnsupported = "unsupported"

	HomeToneProblem = "problem"
	HomeToneRunning = "running"
	HomeToneInfo    = "info"

	HomeSuggestionPairPhone     = appdevice.HomeSuggestionPairPhone
	HomeSuggestionProjectFolder = appdevice.HomeSuggestionProjectFolder
	HomeSuggestionMorningBrief  = appdevice.HomeSuggestionMorningBrief
	HomeSuggestionConnectApp    = appdevice.HomeSuggestionConnectApp
)

type HomeNeedsItem struct {
	ID     string `json:"id"`
	Kind   string `json:"kind"`
	Title  string `json:"title"`
	Detail string `json:"detail"`
}

type HomeNeeds struct {
	Count int            `json:"count"`
	First *HomeNeedsItem `json:"first"`
}

type HomeFinished struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	Detail    string    `json:"detail"`
	SessionID string    `json:"session_id"`
	CreatedAt time.Time `json:"created_at"`
	Unseen    bool      `json:"unseen"`
}

type HomeNext struct {
	Kind   string    `json:"kind"`
	ID     string    `json:"id"`
	Title  string    `json:"title"`
	NextAt time.Time `json:"next_at"`
	Ref    string    `json:"ref"`
}

type HomeFeature struct {
	ID           string `json:"id"`
	Availability string `json:"availability"`
	State        string `json:"state"`
	Tone         string `json:"tone"`
	SettingsPath string `json:"settings_path,omitempty"`
}

// HomeFeatureState is one thing a source can say about a feature. Of several,
// All features shows a problem before something running before a number.
type HomeFeatureState struct {
	ID    string
	State string
	Tone  string
}

type HomeSuggestion struct {
	ID         string `json:"id"`
	Title      string `json:"title"`
	Detail     string `json:"detail"`
	ActionPath string `json:"action_path"`
}

// HomePart is what one source contributes to Home and All features.
type HomePart struct {
	OwnerName string
	Needs     *HomeNeeds
	Finished  []HomeFinished
	Next      []HomeNext
	Features  []HomeFeature
	States    []HomeFeatureState
	// Suggestions names the suggestions whose condition holds.
	Suggestions []string
	HasChats    bool
}

type HomeRequest struct {
	OwnerID string
	Now     time.Time
}

// HomeAdapter reads one part of Home from the module that owns it. Read must
// not reach outside this computer.
type HomeAdapter struct {
	Name string
	Read func(ctx context.Context, req HomeRequest) (HomePart, error)
}

type homeDismissRequest struct {
	Suggestion string `json:"suggestion"`
}

type homeResponse struct {
	OwnerName   string           `json:"owner_name"`
	Needs       *HomeNeeds       `json:"needs,omitempty"`
	Finished    []HomeFinished   `json:"finished"`
	Next        []HomeNext       `json:"next"`
	Features    []HomeFeature    `json:"features"`
	Suggestions []HomeSuggestion `json:"suggestions"`
	HasChats    bool             `json:"has_chats"`
	// AsOf is when this answer was read, for a client that keeps showing it
	// while it cannot reach the server.
	AsOf        time.Time `json:"as_of"`
	Unavailable []string  `json:"unavailable"`
}

var homeSuggestions = []HomeSuggestion{
	{ID: HomeSuggestionPairPhone, Title: "Take Aura with you", Detail: "Connect your phone to get answers and approvals anywhere.", ActionPath: "/settings/sessions_devices"},
	{ID: HomeSuggestionProjectFolder, Title: "Let Aura work on your files", Detail: "Give a project a folder on this computer.", ActionPath: "/settings/projects"},
	{ID: HomeSuggestionMorningBrief, Title: "Wake up to a morning brief", Detail: "Aura tells you each morning what needs you.", ActionPath: "/settings/proactive_broadcast"},
	{ID: HomeSuggestionConnectApp, Title: "Connect Gmail or Calendar", Detail: "Aura can then read and prepare things for you.", ActionPath: "/apps"},
}

type homeAnswer struct {
	index int
	part  HomePart
	err   error
}

// readHome asks every source at once and waits no longer than
// homePartTimeout; a source that failed or is late is named, not waited for.
func (h *Handler) readHome(ctx context.Context, req HomeRequest) (parts []HomePart, unavailable []string) {
	ctx, cancel := context.WithTimeout(ctx, homePartTimeout)
	defer cancel()
	answers := make(chan homeAnswer, len(h.homeAdapters))
	for i, adapter := range h.homeAdapters {
		go func() {
			part, err := adapter.Read(ctx, req)
			answers <- homeAnswer{index: i, part: part, err: err}
		}()
	}
	got := make([]*HomePart, len(h.homeAdapters))
	failed := make([]bool, len(h.homeAdapters))
wait:
	for range h.homeAdapters {
		select {
		case answer := <-answers:
			if answer.err != nil {
				failed[answer.index] = true
				h.logger.WarnContext(ctx, "home source failed", "component", "app", "source", h.homeAdapters[answer.index].Name, "error", answer.err)
				continue
			}
			got[answer.index] = &answer.part
		case <-ctx.Done():
			break wait
		}
	}
	unavailable = []string{}
	for i, part := range got {
		if part != nil {
			parts = append(parts, *part)
			continue
		}
		unavailable = append(unavailable, h.homeAdapters[i].Name)
		if !failed[i] {
			h.logger.WarnContext(ctx, "home source did not answer in time", "component", "app", "source", h.homeAdapters[i].Name)
		}
	}
	return parts, unavailable
}

func homeToneRank(tone string) int {
	switch tone {
	case HomeToneProblem:
		return 3
	case HomeToneRunning:
		return 2
	case HomeToneInfo:
		return 1
	default:
		return 0
	}
}

func mergeHome(parts []HomePart) (response homeResponse, suggested []string) {
	response = homeResponse{Finished: []HomeFinished{}, Next: []HomeNext{}, Features: []HomeFeature{}, Suggestions: []HomeSuggestion{}}
	states := map[string]HomeFeatureState{}
	for i := range parts {
		part := &parts[i]
		if part.OwnerName != "" {
			response.OwnerName = part.OwnerName
		}
		if part.Needs != nil {
			response.Needs = part.Needs
		}
		response.Finished = append(response.Finished, part.Finished...)
		response.Next = append(response.Next, part.Next...)
		response.Features = append(response.Features, part.Features...)
		response.HasChats = response.HasChats || part.HasChats
		suggested = append(suggested, part.Suggestions...)
		for _, state := range part.States {
			if homeToneRank(state.Tone) > homeToneRank(states[state.ID].Tone) {
				states[state.ID] = state
			}
		}
	}
	for i := range response.Features {
		feature := &response.Features[i]
		if state, ok := states[feature.ID]; ok && feature.Availability == HomeFeatureEnabled {
			feature.State, feature.Tone = state.State, state.Tone
		}
	}
	slices.SortStableFunc(response.Next, func(a, b HomeNext) int { return a.NextAt.Compare(b.NextAt) })
	response.Next = response.Next[:min(len(response.Next), homeRows)]
	response.Finished = response.Finished[:min(len(response.Finished), homeRows)]
	return response, suggested
}

func (h *Handler) handleGetHome(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	now := h.clock().UTC()
	parts, unavailable := h.readHome(r.Context(), HomeRequest{OwnerID: dev.OwnerID, Now: now})
	response, suggested := mergeHome(parts)
	response.AsOf = now
	response.Unavailable = unavailable
	if !dev.HasCapability(appdevice.CapabilityApprovals) {
		response.Needs = nil
	}
	if !dev.HasCapability(appdevice.CapabilityConfigAdmin) {
		for i := range response.Features {
			response.Features[i].SettingsPath = ""
		}
	}
	if len(suggested) > 0 && h.store != nil {
		dismissed, err := h.store.DismissedHomeSuggestions(r.Context(), dev.OwnerID)
		if err != nil {
			response.Unavailable = append(response.Unavailable, "suggestions")
		} else {
			phone := dev.Platform == appdevice.PlatformIOS || dev.Platform == appdevice.PlatformAndroid
			for _, suggestion := range homeSuggestions {
				if len(response.Suggestions) == homeRows || !slices.Contains(suggested, suggestion.ID) ||
					slices.Contains(dismissed, suggestion.ID) || phone && suggestion.ID == HomeSuggestionPairPhone {
					continue
				}
				response.Suggestions = append(response.Suggestions, suggestion)
			}
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, response)
}

func (h *Handler) handleDismissHomeSuggestion(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	if h.store == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "device store is unavailable")
		return
	}
	var body homeDismissRequest
	if !decodeJSONBody(w, r, &body) {
		return
	}
	if err := h.store.DismissHomeSuggestion(r.Context(), dev.OwnerID, body.Suggestion, h.clock()); err != nil {
		writeFaultError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
