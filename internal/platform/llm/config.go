package llm

type FinishReason string

const (
	FinishReasonUnspecified FinishReason = "FINISH_REASON_UNSPECIFIED"
	FinishReasonStop        FinishReason = "STOP"
	FinishReasonMaxTokens   FinishReason = "MAX_TOKENS"
	FinishReasonSafety      FinishReason = "SAFETY"
)

type Type string

const (
	TypeObject  Type = "OBJECT"
	TypeString  Type = "STRING"
	TypeInteger Type = "INTEGER"
	TypeNumber  Type = "NUMBER"
	TypeBoolean Type = "BOOLEAN"
	TypeArray   Type = "ARRAY"
)

type Schema struct {
	Type        Type               `json:"type,omitempty"`
	Description string             `json:"description,omitempty"`
	Properties  map[string]*Schema `json:"properties,omitempty"`
	Required    []string           `json:"required,omitempty"`
	Items       *Schema            `json:"items,omitempty"`
	Enum        []string           `json:"enum,omitempty"`
}

type Tool struct {
	FunctionDeclarations []*FunctionDeclaration `json:"functionDeclarations,omitempty"`
}

type FunctionDeclaration struct {
	Name                 string  `json:"name,omitempty"`
	Description          string  `json:"description,omitempty"`
	Parameters           *Schema `json:"parameters,omitempty"`
	ParametersJsonSchema any     `json:"parametersJsonSchema,omitempty"`
	Core                 bool    `json:"-"`
}

type ThinkingConfig struct {
	IncludeThoughts bool   `json:"includeThoughts,omitempty"`
	ThinkingBudget  *int32 `json:"thinkingBudget,omitempty"`
	ThinkingLevel   string `json:"thinkingLevel,omitempty"`
}

type SpeechConfig struct {
	VoiceName string `json:"voiceName,omitempty"`
}

type GenerateContentConfig struct {
	SystemInstruction  *Content          `json:"systemInstruction,omitempty"`
	Temperature        *float32          `json:"temperature,omitempty"`
	TopP               *float32          `json:"topP,omitempty"`
	TopK               *float32          `json:"topK,omitempty"`
	CandidateCount     int32             `json:"candidateCount,omitempty"`
	MaxOutputTokens    int32             `json:"maxOutputTokens,omitempty"`
	StopSequences      []string          `json:"stopSequences,omitempty"`
	ResponseLogprobs   bool              `json:"responseLogprobs,omitempty"`
	Logprobs           *int32            `json:"logprobs,omitempty"`
	PresencePenalty    *float32          `json:"presencePenalty,omitempty"`
	FrequencyPenalty   *float32          `json:"frequencyPenalty,omitempty"`
	Seed               *int32            `json:"seed,omitempty"`
	ResponseMIMEType   string            `json:"responseMimeType,omitempty"`
	ResponseSchema     *Schema           `json:"responseSchema,omitempty"`
	ResponseJsonSchema any               `json:"responseJsonSchema,omitempty"`
	Tools              []*Tool           `json:"tools,omitempty"`
	CachedContent      string            `json:"cachedContent,omitempty"`
	PromptCacheKey     string            `json:"promptCacheKey,omitempty"`
	Labels             map[string]string `json:"labels,omitempty"`
	ThinkingConfig     *ThinkingConfig   `json:"thinkingConfig,omitempty"`
	SpeechConfig       *SpeechConfig     `json:"speechConfig,omitempty"`
}

type UsageMetadata struct {
	PromptTokenCount        int32 `json:"promptTokenCount,omitempty"`
	CandidatesTokenCount    int32 `json:"candidatesTokenCount,omitempty"`
	TotalTokenCount         int32 `json:"totalTokenCount,omitempty"`
	CachedContentTokenCount int32 `json:"cachedContentTokenCount,omitempty"`
	CacheCreationTokenCount int32 `json:"cacheCreationTokenCount,omitempty"`
	ThoughtsTokenCount      int32 `json:"thoughtsTokenCount,omitempty"`
}
