package embedding

import "context"

const (
	APIStyleOpenAI = "openai"
	APIStyleGemini = "gemini"
	APIStyleOllama = "ollama"

	RoleStyleNone      = "none"
	RoleStyleInputType = "input_type"
	RoleStylePrefix    = "prefix"

	MaxBatchSize = 1000
)

type Provider interface {
	Embed(ctx context.Context, role Role, texts []string) ([][]float32, error)
	ModelID() string
	Dimensions() int
}

type Config struct {
	APIStyle        string
	BaseURL         string
	Model           string
	Dimensions      int
	DimensionsField string
	OmitDimensions  bool
	RoleStyle       string
	QueryPrefix     string
	DocumentPrefix  string
}
