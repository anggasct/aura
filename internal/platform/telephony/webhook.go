package telephony

import (
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"math/bits"
	"net/url"
	"slices"
	"strings"
	"time"
)

const DefaultWebhookReplayWindow = 5 * time.Minute

func VerifyTimestampWindow(ts, now time.Time, maxSkew time.Duration) error {
	if ts.IsZero() {
		return CodedError(ErrorCodeWebhookReplayRejected, "webhook timestamp is missing", nil)
	}
	if maxSkew <= 0 {
		maxSkew = DefaultWebhookReplayWindow
	}
	delta := now.Sub(ts)
	if delta < 0 {
		delta = -delta
	}
	if delta > maxSkew {
		return CodedError(ErrorCodeWebhookReplayRejected, "webhook timestamp outside replay window", nil)
	}
	return nil
}

func rfc3174Sum(msg []byte) [20]byte {
	h0 := uint32(0x67452301)
	h1 := uint32(0xEFCDAB89)
	h2 := uint32(0x98BADCFE)
	h3 := uint32(0x10325476)
	h4 := uint32(0xC3D2E1F0)

	bitLen := uint64(len(msg)) * 8
	padLen := (56 - (len(msg)+1)%64 + 64) % 64
	buf := make([]byte, len(msg)+1+padLen+8)
	copy(buf, msg)
	buf[len(msg)] = 0x80
	binary.BigEndian.PutUint64(buf[len(buf)-8:], bitLen)

	var w [80]uint32
	for chunk := 0; chunk < len(buf); chunk += 64 {
		for i := range 16 {
			w[i] = binary.BigEndian.Uint32(buf[chunk+i*4:])
		}
		for i := 16; i < 80; i++ {
			w[i] = bits.RotateLeft32(w[i-3]^w[i-8]^w[i-14]^w[i-16], 1)
		}
		a, b, c, d, e := h0, h1, h2, h3, h4
		for i := range 80 {
			var f, k uint32
			switch {
			case i < 20:
				f = (b & c) | ((^b) & d)
				k = 0x5A827999
			case i < 40:
				f = b ^ c ^ d
				k = 0x6ED9EBA1
			case i < 60:
				f = (b & c) | (b & d) | (c & d)
				k = 0x8F1BBCDC
			default:
				f = b ^ c ^ d
				k = 0xCA62C1D6
			}
			temp := bits.RotateLeft32(a, 5) + f + e + k + w[i]
			e = d
			d = c
			c = bits.RotateLeft32(b, 30)
			b = a
			a = temp
		}
		h0 += a
		h1 += b
		h2 += c
		h3 += d
		h4 += e
	}

	var out [20]byte
	binary.BigEndian.PutUint32(out[0:4], h0)
	binary.BigEndian.PutUint32(out[4:8], h1)
	binary.BigEndian.PutUint32(out[8:12], h2)
	binary.BigEndian.PutUint32(out[12:16], h3)
	binary.BigEndian.PutUint32(out[16:20], h4)
	return out
}

func hmacRFC3174(key, msg []byte) [20]byte {
	const blockSize = 64
	var k [blockSize]byte
	if len(key) > blockSize {
		sum := rfc3174Sum(key)
		copy(k[:], sum[:])
	} else {
		copy(k[:], key)
	}
	inner := make([]byte, blockSize+len(msg))
	var outer [blockSize + 20]byte
	for i := range blockSize {
		inner[i] = k[i] ^ 0x36
		outer[i] = k[i] ^ 0x5c
	}
	copy(inner[blockSize:], msg)
	innerSum := rfc3174Sum(inner)
	copy(outer[blockSize:], innerSum[:])
	return rfc3174Sum(outer[:])
}

func ComputeTwilioSignature(authToken, fullURL string, form url.Values) string {
	var b strings.Builder
	b.WriteString(fullURL)
	if len(form) > 0 {
		keys := make([]string, 0, len(form))
		for k := range form {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			vals := form[k]
			if len(vals) == 0 {
				b.WriteString(k)
				continue
			}
			for _, v := range vals {
				b.WriteString(k)
				b.WriteString(v)
			}
		}
	}
	sum := hmacRFC3174([]byte(authToken), []byte(b.String()))
	return base64.StdEncoding.EncodeToString(sum[:])
}

func VerifyTwilioSignature(authToken, fullURL string, form url.Values, providedSig string) error {
	if authToken == "" || providedSig == "" {
		return CodedError(ErrorCodeWebhookInvalidSignature, "missing webhook signing secret or signature", nil)
	}
	expected := ComputeTwilioSignature(authToken, fullURL, form)
	if subtle.ConstantTimeCompare([]byte(expected), []byte(strings.TrimSpace(providedSig))) != 1 {
		return CodedError(ErrorCodeWebhookInvalidSignature, "invalid Twilio webhook signature", nil)
	}
	return nil
}

func VerifyHMACSHA256Base64(secretKey string, payload []byte, providedSig string) error {
	if secretKey == "" || providedSig == "" {
		return CodedError(ErrorCodeWebhookInvalidSignature, "missing HMAC secret or signature", nil)
	}
	mac := hmac.New(sha256.New, []byte(secretKey))
	_, _ = mac.Write(payload)
	expected := base64.StdEncoding.EncodeToString(mac.Sum(nil))
	if subtle.ConstantTimeCompare([]byte(expected), []byte(strings.TrimSpace(providedSig))) != 1 {
		return CodedError(ErrorCodeWebhookInvalidSignature, "invalid HMAC-SHA256 webhook signature", nil)
	}
	return nil
}

func VerifyTelnyxEd25519(publicKeyBase64, timestamp string, body []byte, providedSigBase64 string) error {
	if publicKeyBase64 == "" || timestamp == "" || providedSigBase64 == "" {
		return CodedError(ErrorCodeWebhookInvalidSignature, "missing Telnyx verification parameters", nil)
	}
	pubBytes, err := base64.StdEncoding.DecodeString(strings.TrimSpace(publicKeyBase64))
	if err != nil || len(pubBytes) != ed25519.PublicKeySize {
		return CodedError(ErrorCodeWebhookInvalidSignature, "invalid Telnyx Ed25519 public key", err)
	}
	sigBytes, err := base64.StdEncoding.DecodeString(strings.TrimSpace(providedSigBase64))
	if err != nil || len(sigBytes) != ed25519.SignatureSize {
		return CodedError(ErrorCodeWebhookInvalidSignature, "invalid Telnyx Ed25519 signature", err)
	}
	signed := make([]byte, 0, len(timestamp)+1+len(body))
	signed = append(signed, timestamp...)
	signed = append(signed, '|')
	signed = append(signed, body...)
	if !ed25519.Verify(ed25519.PublicKey(pubBytes), signed, sigBytes) {
		return CodedError(ErrorCodeWebhookInvalidSignature, "Telnyx Ed25519 signature verification failed", nil)
	}
	return nil
}
