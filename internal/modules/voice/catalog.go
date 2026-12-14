package voice

import (
	"encoding/json"

	"github.com/anggasct/aura/internal/platform/capability"
	"github.com/anggasct/aura/internal/platform/operation"
)

const (
	GroupName = "voice"

	operationStatus     = "voice.status"
	operationConfigure  = "voice.configure"
	operationTranscribe = "voice.transcribe"
	operationSpeak      = "voice.speak"
	operationJoin       = "voice.join"
	operationLeave      = "voice.leave"

	maxDiscordSnowflakeBytes = 32
)

func Behaviors() []operation.Behavior {
	return []operation.Behavior{
		{
			ID:      GroupName,
			Group:   GroupName,
			Summary: "voice notes transcribe into untrusted input and optional spoken replies respect voice preferences",
		},
	}
}

func recordOutput(fields ...string) operation.Output {
	out := make([]operation.OutputField, 0, len(fields))
	for _, f := range fields {
		out = append(out, operation.OutputField{Name: f})
	}
	return operation.Output{Kind: operation.OutputRecord, Fields: out}
}

func Catalog() operation.Catalog {
	return operation.Catalog{
		Group: operation.Group{
			Name:    GroupName,
			Summary: "Inspect voice configuration, transcribe audio, synthesize speech, and manage spoken reply preferences",
		},
		Descriptors: []operation.Descriptor{
			{
				ID:          operationStatus,
				Summary:     "Show voice note, TTS, provider, and preference status",
				Exposure:    operation.ExposureAgent,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Description: "Reports whether voice notes and TTS replies are enabled, which speech provider IDs are configured, effective reply preferences, and live voice capability status without disclosing any credentials.",
				Output:      recordOutput("voice_notes_enabled", "tts_enabled", "stt_provider", "tts_provider", "reply_mode", "tts_voice", "stt_language", "voice_native_status"),
			},
			{
				ID:          operationConfigure,
				Summary:     "Update spoken reply mode, TTS voice, or STT language preference",
				Exposure:    operation.ExposureAgent,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				Description: "Stores spoken reply preferences for global, telegram, or discord scope. Cannot modify speech provider URLs, egress policy, or credentials.",
				Params: []operation.Param{
					{
						Name:    "scope",
						Kind:    operation.KindEnum,
						Summary: "preference scope",
						Default: json.RawMessage(`"global"`),
						Enum: []operation.EnumValue{
							{Value: ScopeGlobal},
							{Value: ScopeChannelTelegram},
							{Value: ScopeChannelDiscord},
						},
					},
					{
						Name:    "reply_mode",
						Kind:    operation.KindEnum,
						Summary: "when Aura synthesizes spoken replies",
						Enum: []operation.EnumValue{
							{Value: "off"},
							{Value: "inbound_voice"},
							{Value: "always"},
						},
					},
					{
						Name:      "tts_voice",
						Kind:      operation.KindString,
						Summary:   "preferred TTS voice name or id",
						MaxLength: maxTTSVoiceBytes,
					},
					{
						Name:      "stt_language",
						Kind:      operation.KindString,
						Summary:   "optional BCP-47 language hint for speech transcription",
						MaxLength: maxLangBytes,
					},
				},
				Output: recordOutput("scope", "reply_mode", "tts_voice", "stt_language"),
			},
			{
				ID:              operationTranscribe,
				Summary:         "Transcribe a local, workspace, or session artifact audio file",
				Exposure:        operation.ExposureAgent,
				Risk:            operation.RiskChange,
				Commit:          operation.CommitExternalIdempotent,
				Surfaces:        []operation.Surface{operation.SurfaceCLI, operation.SurfaceAgent},
				SurfaceReason:   "requires a local, workspace, or session artifact file path",
				ReachesNetwork:  true,
				Sink:            true,
				UntrustedOutput: true,
				Description:     "Verifies an audio file's container magic bytes and bounds, transcribes it through the configured speech-to-text provider, and returns the untrusted transcript with provenance metadata.",
				Params: []operation.Param{
					{
						Name:     "source",
						Kind:     operation.KindPath,
						Summary:  "local file, workspace file, or artifact:<id> audio source",
						Required: true,
						Position: 1,
					},
					{
						Name:      "language",
						Kind:      operation.KindString,
						Summary:   "optional BCP-47 language hint",
						MaxLength: maxLangBytes,
					},
					{
						Name:      "provider",
						Kind:      operation.KindString,
						Summary:   "optional speech provider id override",
						MaxLength: maxTTSVoiceBytes,
					},
				},
				Output: recordOutput("text", "language", "duration_ms", "provider_id", "model", "artifact_id", "truncated"),
			},
			{
				ID:             operationSpeak,
				Summary:        "Synthesize spoken audio from text",
				Exposure:       operation.ExposureAgent,
				Risk:           operation.RiskChange,
				Commit:         operation.CommitExternal,
				ReachesNetwork: true,
				Sink:           true,
				Description:    "Synthesizes spoken audio from bounded text through the configured text-to-speech provider, verifies the resulting audio container, and stores it as a session artifact when invoked in a session.",
				Params: []operation.Param{
					{
						Name:      "text",
						Kind:      operation.KindString,
						Summary:   "text to synthesize into speech",
						Required:  true,
						Position:  1,
						MinLength: 1,
						MaxLength: maxSpeakTextRunes,
					},
					{
						Name:      "voice",
						Kind:      operation.KindString,
						Summary:   "optional TTS voice override",
						MaxLength: maxTTSVoiceBytes,
					},
					{
						Name:    "format",
						Kind:    operation.KindEnum,
						Summary: "output audio format",
						Enum: []operation.EnumValue{
							{Value: "ogg_opus"},
							{Value: "mp3"},
							{Value: "wav"},
						},
					},
					{
						Name:      "provider",
						Kind:      operation.KindString,
						Summary:   "optional speech provider id override",
						MaxLength: maxTTSVoiceBytes,
					},
				},
				Output: recordOutput("artifact_id", "mime_type", "duration_ms", "bytes", "provider_id", "model"),
			},
			{
				ID:                   operationJoin,
				Summary:              "Join an allowlisted Discord voice channel for owner live voice",
				Exposure:             operation.ExposureOwner,
				Risk:                 operation.RiskChange,
				Commit:               operation.CommitExternal,
				RequiredCapabilities: []string{capability.CapabilityVoiceNative},
				ReachesNetwork:       true,
				Description:          "Explicitly joins an allowlisted Discord guild voice channel under the voice-native capability, advertising an active indicator and isolating audio strictly to the owner.",
				Params: []operation.Param{
					{
						Name:      "guild_id",
						Kind:      operation.KindString,
						Summary:   "allowlisted Discord guild id",
						Required:  true,
						Position:  1,
						MinLength: 1,
						MaxLength: maxDiscordSnowflakeBytes,
					},
					{
						Name:      "channel_id",
						Kind:      operation.KindString,
						Summary:   "allowlisted Discord voice channel id",
						Required:  true,
						Position:  2,
						MinLength: 1,
						MaxLength: maxDiscordSnowflakeBytes,
					},
				},
				Output: recordOutput("session_id", "guild_id", "channel_id", "status"),
			},
			{
				ID:                   operationLeave,
				Summary:              "Leave the active Discord live voice channel",
				Exposure:             operation.ExposureOwner,
				Risk:                 operation.RiskChange,
				Commit:               operation.CommitExternalIdempotent,
				RequiredCapabilities: []string{capability.CapabilityVoiceNative},
				Description:          "Idempotently disconnects the active Discord live voice session, releasing network sockets, codec handles, and the active indicator.",
				Params: []operation.Param{
					{
						Name:      "guild_id",
						Kind:      operation.KindString,
						Summary:   "optional Discord guild id to leave",
						Position:  1,
						MaxLength: maxDiscordSnowflakeBytes,
					},
				},
				Output: recordOutput("session_id", "status"),
			},
		},
	}
}
