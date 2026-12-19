package slack

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
)

const (
	headerSignature      = "X-Slack-Signature"
	headerTimestamp      = "X-Slack-Request-Timestamp"
	headerRetryNum       = "X-Slack-Retry-Num"
	headerRetryReason    = "X-Slack-Retry-Reason"
	signatureVersion     = "v0"
	signaturePrefix      = "v0="
	signatureHexLength   = sha256.Size * 2
	maxTimestampSkew     = 5 * time.Minute
	maxTimestampDigits   = 15
	signatureFailureText = "request signature verification failed"
)

func ComputeSignature(secretValue, timestamp string, rawBody []byte) string {
	mac := hmac.New(sha256.New, []byte(secretValue))
	_, _ = mac.Write([]byte(signatureVersion))
	_, _ = mac.Write([]byte(":"))
	_, _ = mac.Write([]byte(timestamp))
	_, _ = mac.Write([]byte(":"))
	_, _ = mac.Write(rawBody)
	return signaturePrefix + hex.EncodeToString(mac.Sum(nil))
}

func VerifyRequestSignature(headers http.Header, rawBody []byte, secretValue string, now time.Time) error {
	if secretValue == "" {
		return fault.New(ErrorCodeSignatureInvalid, signatureFailureText)
	}
	timestamps := headers.Values(headerTimestamp)
	signatures := headers.Values(headerSignature)
	if len(timestamps) != 1 || len(signatures) != 1 {
		return fault.New(ErrorCodeSignatureInvalid, signatureFailureText)
	}
	tsRaw := timestamps[0]
	sigRaw := signatures[0]
	if !isCanonicalTimestamp(tsRaw) {
		return fault.New(ErrorCodeSignatureInvalid, signatureFailureText)
	}
	tsSec, err := strconv.ParseInt(tsRaw, 10, 64)
	if err != nil {
		return fault.New(ErrorCodeSignatureInvalid, signatureFailureText)
	}
	requestTime := time.Unix(tsSec, 0).UTC()
	skew := now.UTC().Sub(requestTime)
	if skew < 0 {
		skew = -skew
	}
	if skew > maxTimestampSkew {
		return fault.New(ErrorCodeSignatureInvalid, signatureFailureText)
	}
	if !strings.HasPrefix(sigRaw, signaturePrefix) {
		return fault.New(ErrorCodeSignatureInvalid, signatureFailureText)
	}
	sigHex := sigRaw[len(signaturePrefix):]
	if len(sigHex) != signatureHexLength {
		return fault.New(ErrorCodeSignatureInvalid, signatureFailureText)
	}
	presentedMAC, err := hex.DecodeString(sigHex)
	if err != nil || len(presentedMAC) != sha256.Size {
		return fault.New(ErrorCodeSignatureInvalid, signatureFailureText)
	}
	mac := hmac.New(sha256.New, []byte(secretValue))
	_, _ = mac.Write([]byte(signatureVersion))
	_, _ = mac.Write([]byte(":"))
	_, _ = mac.Write([]byte(tsRaw))
	_, _ = mac.Write([]byte(":"))
	_, _ = mac.Write(rawBody)
	expectedMAC := mac.Sum(nil)
	if subtle.ConstantTimeCompare(presentedMAC, expectedMAC) != 1 {
		return fault.New(ErrorCodeSignatureInvalid, signatureFailureText)
	}
	return nil
}

func isCanonicalTimestamp(raw string) bool {
	if raw == "" || len(raw) > maxTimestampDigits {
		return false
	}
	for i := range len(raw) {
		if raw[i] < '0' || raw[i] > '9' {
			return false
		}
	}
	return true
}
