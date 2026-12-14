package voice

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/speech"
)

type Operations struct {
	service *Service
}

func NewOperations(service *Service) (*Operations, error) {
	if service == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "voice service must not be nil")
	}
	return &Operations{service: service}, nil
}

func (o *Operations) Bindings() []operation.Binding {
	return []operation.Binding{
		{ID: operationStatus, Handle: o.runStatus},
		{ID: operationConfigure, Handle: o.runConfigure},
		{ID: operationTranscribe, Handle: o.runTranscribe},
		{ID: operationSpeak, Handle: o.runSpeak},
		{ID: operationJoin, Handle: o.runJoin},
		{ID: operationLeave, Handle: o.runLeave},
	}
}

func moduleFailure(err error) error {
	return operation.ModuleFailure[ErrorCode](err)
}

func invocationBase(call *operation.Call) string {
	if call == nil {
		return ""
	}
	if call.IdempotencyKey != "" {
		return call.IdempotencyKey
	}
	return call.RequestDigest
}

func (o *Operations) runStatus(ctx context.Context, call *operation.Call) (operation.Result, error) {
	st, err := o.service.Status(ctx, call.Caller.SessionID, call.Caller.Channel)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return operation.JSONResult(map[string]any{
		"voice_notes_enabled": st.VoiceNotesEnabled,
		"tts_enabled":         st.TTSEnabled,
		"stt_provider":        st.STTProvider,
		"tts_provider":        st.TTSProvider,
		"reply_mode":          st.ReplyMode,
		"tts_voice":           st.TTSVoice,
		"stt_language":        st.STTLanguage,
		"voice_native_status": st.VoiceNativeStatus,
	})
}

func (o *Operations) runConfigure(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var raw map[string]json.RawMessage
	if len(call.Input) > 0 {
		_ = json.Unmarshal(call.Input, &raw)
	}
	var in struct {
		Scope       string `json:"scope"`
		ReplyMode   string `json:"reply_mode"`
		TTSVoice    string `json:"tts_voice"`
		STTLanguage string `json:"stt_language"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	_, hasMode := raw["reply_mode"]
	_, hasVoice := raw["tts_voice"]
	_, hasLang := raw["stt_language"]
	if !hasMode && in.ReplyMode != "" {
		hasMode = true
	}
	if !hasVoice && in.TTSVoice != "" {
		hasVoice = true
	}
	if !hasLang && in.STTLanguage != "" {
		hasLang = true
	}
	pref, err := o.service.Configure(ctx, &ConfigureRequest{
		Scope:       in.Scope,
		ReplyMode:   in.ReplyMode,
		TTSVoice:    in.TTSVoice,
		STTLanguage: in.STTLanguage,
		HasMode:     hasMode,
		HasVoice:    hasVoice,
		HasLanguage: hasLang,
	})
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return operation.JSONResult(map[string]any{
		"scope":        pref.Scope,
		"reply_mode":   pref.ReplyMode,
		"tts_voice":    pref.TTSVoice,
		"stt_language": pref.STTLanguage,
	})
}

func (o *Operations) runTranscribe(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		Source   string `json:"source"`
		Language string `json:"language"`
		Provider string `json:"provider"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	file, err := call.File(ctx, "source")
	if err != nil {
		return operation.Result{}, err
	}
	res, err := o.service.TranscribeFile(ctx, &TranscribeFileRequest{
		Reader:       file,
		FileName:     file.Name(),
		DeclaredMIME: file.MediaType(),
		SessionID:    call.Caller.SessionID,
		Language:     in.Language,
		ProviderID:   in.Provider,
		Budget: speech.BudgetContext{
			InvocationBaseID: invocationBase(call),
			AgentID:          call.Caller.AgentID,
			PrincipalID:      call.Caller.PrincipalID,
			PrincipalClass:   string(call.Caller.Class),
		},
	})
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return operation.JSONResult(map[string]any{
		"text":        res.Text,
		"language":    res.Language,
		"duration_ms": res.DurationMS,
		"provider_id": res.ProviderID,
		"model":       res.Model,
		"artifact_id": res.ArtifactID,
		"truncated":   res.Truncated,
	})
}

func (o *Operations) runSpeak(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		Text     string `json:"text"`
		Voice    string `json:"voice"`
		Format   string `json:"format"`
		Provider string `json:"provider"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	res, err := o.service.Speak(ctx, &SpeakRequest{
		Text:       in.Text,
		Voice:      in.Voice,
		Format:     in.Format,
		ProviderID: in.Provider,
		SessionID:  call.Caller.SessionID,
		Budget: speech.BudgetContext{
			InvocationBaseID: invocationBase(call),
			AgentID:          call.Caller.AgentID,
			PrincipalID:      call.Caller.PrincipalID,
			PrincipalClass:   string(call.Caller.Class),
		},
	})
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return operation.JSONResult(map[string]any{
		"artifact_id": res.ArtifactID,
		"mime_type":   res.MIMEType,
		"duration_ms": res.DurationMS,
		"bytes":       res.Bytes,
		"provider_id": res.ProviderID,
		"model":       res.Model,
	})
}

func (o *Operations) runJoin(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		GuildID   string `json:"guild_id"`
		ChannelID string `json:"channel_id"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	info, err := o.service.JoinLiveVoice(ctx, &LiveVoiceJoinRequest{
		GuildID:       in.GuildID,
		ChannelID:     in.ChannelID,
		TextChannelID: extractDiscordTextChannel(call.Caller.SessionID),
		AgentID:       call.Caller.AgentID,
	})
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return operation.JSONResult(map[string]any{
		"session_id": info.SessionID,
		"guild_id":   info.GuildID,
		"channel_id": info.ChannelID,
		"status":     info.Status,
	})
}

func (o *Operations) runLeave(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		GuildID string `json:"guild_id"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	info, err := o.service.LeaveLiveVoice(ctx, in.GuildID)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return operation.JSONResult(map[string]any{
		"session_id": info.SessionID,
		"status":     info.Status,
	})
}

func extractDiscordTextChannel(sessionID string) string {
	for _, marker := range []string{"/thread:", "/channel:"} {
		if _, after, ok := strings.Cut(sessionID, marker); ok {
			id, _, _ := strings.Cut(after, "/")
			id, _, _ = strings.Cut(id, ":")
			if trimmed := strings.TrimSpace(id); trimmed != "" {
				return trimmed
			}
		}
	}
	return ""
}
