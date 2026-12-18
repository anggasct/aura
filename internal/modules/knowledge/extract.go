package knowledge

import (
	"context"

	"github.com/anggasct/aura/internal/platform/document"
	"github.com/anggasct/aura/internal/platform/fault"
)

func extractPDF(ctx context.Context, data []byte) (string, error) {
	text, err := document.ExtractPDF(ctx, data)
	if err != nil {
		return "", mapDocumentError(err)
	}
	return text, nil
}

func extractDOCX(ctx context.Context, data []byte) (string, error) {
	text, err := document.ExtractDOCX(ctx, data)
	if err != nil {
		return "", mapDocumentError(err)
	}
	return text, nil
}

func extractCSV(ctx context.Context, data []byte) (string, error) {
	text, err := document.ExtractCSV(ctx, data)
	if err != nil {
		return "", mapDocumentError(err)
	}
	return text, nil
}

func mapDocumentError(err error) error {
	if err == nil {
		return nil
	}
	code, ok := fault.CodeOf[document.ErrorCode](err)
	if !ok {
		return err
	}
	switch code {
	case document.ErrorCodeTooLarge:
		return fault.Wrap(ErrorCodeSourceTooLarge, err.Error(), err)
	case document.ErrorCodeNotUTF8:
		return fault.Wrap(ErrorCodeSourceNotUTF8, err.Error(), err)
	case document.ErrorCodeUnsupported:
		return fault.Wrap(ErrorCodeSourceUnsupported, err.Error(), err)
	default:
		return fault.Wrap(ErrorCodeInvalidArgument, err.Error(), err)
	}
}
