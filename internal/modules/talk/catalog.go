package talk

import (
	"encoding/json"

	"github.com/anggasct/aura/internal/platform/multimodal"
	"github.com/anggasct/aura/internal/platform/operation"
)

const (
	GroupName = "talk"

	operationStatus    = "talk.status"
	operationConfigure = "talk.configure"
	operationSessions  = "talk.sessions"
)

func fieldsOutput(kind operation.OutputKind, names ...string) operation.Output {
	fields := make([]operation.OutputField, 0, len(names))
	for _, name := range names {
		fields = append(fields, operation.OutputField{Name: name})
	}
	return operation.Output{Kind: kind, Fields: fields}
}

func speedParamSchema() json.RawMessage {
	return json.RawMessage(`{"type":"number","minimum":0.5,"maximum":2.0,"description":"Speech playback speed multiplier between 0.5 and 2.0."}`)
}

func Catalog() operation.Catalog {
	return operation.Catalog{
		Group: operation.Group{
			Name:    GroupName,
			Summary: "Manage realtime Talk Mode preferences and active voice sessions",
		},
		Descriptors: []operation.Descriptor{
			{
				ID:          operationStatus,
				Summary:     "Show Talk Mode speech providers, effective defaults, and owner preferences",
				Description: "Reports active Talk Mode session count, configured STT and TTS provider IDs, resolved default recognition and synthesis paths, and persisted owner preferences without exposing credentials.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Output: fieldsOutput(
					operation.OutputRecord,
					"active_sessions",
					"stt_provider",
					"tts_provider",
					"stt_configured",
					"tts_configured",
					"effective_default_mode",
					"effective_default_stt",
					"effective_default_tts",
					"adapter",
					"vision_active",
					"active_workers",
					"mode",
					"tts_mode",
					"voice",
					"speed",
					"language",
					"wake_word_enabled",
					"wake_phrase",
					"barge_in_enabled",
					"vision_enabled",
					"realtime_adapter",
				),
			},
			{
				ID:          operationConfigure,
				Summary:     "Update persisted Talk Mode defaults and voice preferences",
				Description: "Stores owner Talk Mode preferences including recognition mode, TTS mode, voice, speed, language, opt-in foreground Standby wake word, and barge-in settings.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				Params: []operation.Param{
					{
						Name:    "mode",
						Kind:    operation.KindEnum,
						Summary: "preferred recognition mode",
						Enum: []operation.EnumValue{
							{Value: ModeAuto},
							{Value: ModeTwoWay},
							{Value: ModeOnDevice},
						},
					},
					{
						Name:    "tts_mode",
						Kind:    operation.KindEnum,
						Summary: "preferred speech synthesis path",
						Enum: []operation.EnumValue{
							{Value: TTSModeAuto},
							{Value: TTSModeServer},
							{Value: TTSModeDevice},
						},
					},
					{
						Name:      "voice",
						Kind:      operation.KindString,
						Summary:   "preferred TTS voice name or id",
						MaxLength: MaxVoiceBytes,
					},
					{
						Name:    "speed",
						Kind:    operation.KindJSON,
						Summary: "speech playback speed between 0.5 and 2.0",
						Schema:  speedParamSchema(),
					},
					{
						Name:      "language",
						Kind:      operation.KindString,
						Summary:   "auto or BCP-47 language hint",
						MaxLength: MaxLanguageBytes,
					},
					{
						Name:    "wake_word_enabled",
						Kind:    operation.KindBoolean,
						Summary: "enable foreground Standby wake word",
					},
					{
						Name:      "wake_phrase",
						Kind:      operation.KindString,
						Summary:   "foreground Standby wake phrase",
						MinLength: 1,
						MaxLength: MaxWakePhraseRunes,
					},
					{
						Name:    "barge_in_enabled",
						Kind:    operation.KindBoolean,
						Summary: "allow speaking over Aura to interrupt speech",
					},
					{
						Name:    "vision_enabled",
						Kind:    operation.KindBoolean,
						Summary: "enable live camera and screen vision sharing during talk sessions",
					},
					{
						Name:    "realtime_adapter",
						Kind:    operation.KindEnum,
						Summary: "preferred realtime multimodal adapter",
						Enum: []operation.EnumValue{
							{Value: ""},
							{Value: multimodal.AdapterCascade},
							{Value: multimodal.AdapterOpenAIWS},
							{Value: multimodal.AdapterGeminiLive},
							{Value: multimodal.AdapterGenericOmniWS},
						},
					},
				},
				Output: fieldsOutput(
					operation.OutputRecord,
					"mode",
					"tts_mode",
					"voice",
					"speed",
					"language",
					"wake_word_enabled",
					"wake_phrase",
					"barge_in_enabled",
					"vision_enabled",
					"realtime_adapter",
					"updated_at",
				),
			},
			{
				ID:          operationSessions,
				Summary:     "List active Talk Mode sessions",
				Description: "Lists active realtime Talk Mode sessions owned by the caller with resolved STT/TTS mode, state, and background work status.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Output: fieldsOutput(
					operation.OutputTable,
					"talk_id",
					"session_id",
					"device_id",
					"state",
					"mode",
					"effective_stt",
					"effective_tts",
					"work_running",
					"started_at",
				),
			},
		},
	}
}
