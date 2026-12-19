package artifacts

import "github.com/anggasct/aura/internal/platform/fault"

type ErrorCode string

const (
	ErrorCodeInvalidArgument      ErrorCode = "invalid_argument"
	ErrorCodeUnsupportedMediaType ErrorCode = "unsupported_media_type"
)

func invalidArgument(detail string) error {
	return fault.New(ErrorCodeInvalidArgument, detail)
}
