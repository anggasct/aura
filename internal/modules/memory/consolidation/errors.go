package consolidation

type ErrorCode string

const (
	ErrorCodeInvalidArgument        ErrorCode = "invalid_argument"
	ErrorCodeNotFound               ErrorCode = "not_found"
	ErrorCodeForbidden              ErrorCode = "forbidden"
	ErrorCodeConflict               ErrorCode = "conflict"
	ErrorCodeUnavailable            ErrorCode = "unavailable"
	ErrorCodeBudgetPaused           ErrorCode = "budget_paused"
	ErrorCodeSuperseded             ErrorCode = "superseded"
	ErrorCodePlaybookTainted        ErrorCode = "playbook_tainted"
	ErrorCodePlaybookSecretDetected ErrorCode = "playbook_secret_detected"
	ErrorCodeBenchmarkFailed        ErrorCode = "benchmark_failed"
)
