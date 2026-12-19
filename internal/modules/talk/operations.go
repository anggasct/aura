package talk

import (
	"cmp"
	"context"
	"strings"

	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
)

type Operations struct {
	manager *Manager
}

func NewOperations(manager *Manager) (*Operations, error) {
	if manager == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "talk manager must not be nil")
	}
	return &Operations{manager: manager}, nil
}

func UnavailableOperations() *Operations {
	return &Operations{}
}

func (o *Operations) Bindings() []operation.Binding {
	return []operation.Binding{
		{ID: operationStatus, Handle: o.status},
		{ID: operationConfigure, Handle: o.configure},
		{ID: operationSessions, Handle: o.sessions},
	}
}

func moduleFailure(err error) error {
	return operation.ModuleFailure[ErrorCode](err)
}

func callerOwnerID(call *operation.Call) (string, error) {
	if call == nil {
		return "", errorf(ErrorCodeForbidden, "talk caller is required")
	}
	if call.Caller.Surface != operation.SurfaceCLI && call.Caller.Class != principal.ClassOwner {
		return "", errorf(ErrorCodeForbidden, "talk operations are owner-only")
	}
	return cmp.Or(strings.TrimSpace(call.Caller.PrincipalID), principal.OwnerID), nil
}

func (o *Operations) ready(call *operation.Call, into any) (string, error) {
	if o == nil || o.manager == nil {
		return "", moduleFailure(errorf(ErrorCodeUnavailable, "talk module is unavailable"))
	}
	ownerID, err := callerOwnerID(call)
	if err != nil {
		return "", moduleFailure(err)
	}
	if into != nil {
		if err := call.Decode(into); err != nil {
			return "", err
		}
	}
	return ownerID, nil
}

func (o *Operations) status(ctx context.Context, call *operation.Call) (operation.Result, error) {
	ownerID, err := o.ready(call, nil)
	if err != nil {
		return operation.Result{}, err
	}
	st, err := o.manager.Status(ctx, ownerID)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return operation.JSONResult(map[string]any{
		"active_sessions":        st.ActiveSessions,
		"stt_provider":           st.STTProvider,
		"tts_provider":           st.TTSProvider,
		"stt_configured":         st.STTConfigured,
		"tts_configured":         st.TTSConfigured,
		"effective_default_mode": st.EffectiveDefaultMode,
		"effective_default_stt":  st.EffectiveDefaultSTT,
		"effective_default_tts":  st.EffectiveDefaultTTS,
		"adapter":                st.Adapter,
		"vision_active":          st.VisionActive,
		"active_workers":         st.ActiveWorkers,
		"mode":                   st.Preference.Mode,
		"tts_mode":               st.Preference.TTSMode,
		"voice":                  st.Preference.Voice,
		"speed":                  st.Preference.Speed,
		"language":               st.Preference.Language,
		"wake_word_enabled":      st.Preference.WakeWordEnabled,
		"wake_phrase":            st.Preference.WakePhrase,
		"barge_in_enabled":       st.Preference.BargeInEnabled,
		"vision_enabled":         st.Preference.VisionEnabled,
		"realtime_adapter":       st.Preference.RealtimeAdapter,
	})
}

func (o *Operations) configure(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in ConfigureRequest
	ownerID, err := o.ready(call, &in)
	if err != nil {
		return operation.Result{}, err
	}
	result, err := call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		pref, txErr := o.manager.Configure(txCtx, ownerID, &in)
		if txErr != nil {
			return operation.Result{}, txErr
		}
		return operation.JSONResult(map[string]any{
			"mode":              pref.Mode,
			"tts_mode":          pref.TTSMode,
			"voice":             pref.Voice,
			"speed":             pref.Speed,
			"language":          pref.Language,
			"wake_word_enabled": pref.WakeWordEnabled,
			"wake_phrase":       pref.WakePhrase,
			"barge_in_enabled":  pref.BargeInEnabled,
			"vision_enabled":    pref.VisionEnabled,
			"realtime_adapter":  pref.RealtimeAdapter,
			"updated_at":        formatTime(pref.UpdatedAt),
		})
	})
	if err != nil {
		return result, moduleFailure(err)
	}
	return result, nil
}

func (o *Operations) sessions(_ context.Context, call *operation.Call) (operation.Result, error) {
	ownerID, err := o.ready(call, nil)
	if err != nil {
		return operation.Result{}, err
	}
	list := o.manager.ListSessions(ownerID)
	rows := make([]map[string]any, 0, len(list))
	for i := range list {
		s := &list[i]
		rows = append(rows, map[string]any{
			"talk_id":       s.TalkID,
			"session_id":    s.SessionID,
			"device_id":     s.DeviceID,
			"state":         s.State,
			"mode":          s.Mode,
			"effective_stt": s.EffectiveSTT,
			"effective_tts": s.EffectiveTTS,
			"work_running":  s.WorkRunning,
			"started_at":    formatTime(s.StartedAt),
		})
	}
	return operation.JSONResult(map[string]any{"rows": rows})
}
