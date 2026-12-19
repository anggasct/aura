package ambient

import (
	"bytes"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/sha256"
	"crypto/x509"
	"encoding/asn1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"math/big"
	"slices"
	"strings"
	"time"
)

var ed25519SmallOrderPoints = [8][32]byte{
	{0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00},
	{0xec, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x7f},
	{0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00},
	{0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x80},
	{0x26, 0xe8, 0x95, 0x8f, 0xc2, 0xb2, 0x27, 0xb0, 0x45, 0xc3, 0xf4, 0x89, 0xf2, 0xef, 0x98, 0xf0, 0xd5, 0xdf, 0xac, 0x05, 0xd3, 0xc6, 0x33, 0x39, 0xb1, 0x38, 0x02, 0x88, 0x6d, 0x53, 0xfc, 0x05},
	{0x26, 0xe8, 0x95, 0x8f, 0xc2, 0xb2, 0x27, 0xb0, 0x45, 0xc3, 0xf4, 0x89, 0xf2, 0xef, 0x98, 0xf0, 0xd5, 0xdf, 0xac, 0x05, 0xd3, 0xc6, 0x33, 0x39, 0xb1, 0x38, 0x02, 0x88, 0x6d, 0x53, 0xfc, 0x85},
	{0xc7, 0x17, 0x6a, 0x70, 0x3d, 0x4d, 0xd8, 0x4f, 0xba, 0x3c, 0x0b, 0x76, 0x0d, 0x10, 0x67, 0x0f, 0x2a, 0x20, 0x53, 0xfa, 0x2c, 0x39, 0xcc, 0xc6, 0x4e, 0xc7, 0xfd, 0x77, 0x92, 0xac, 0x03, 0x7a},
	{0xc7, 0x17, 0x6a, 0x70, 0x3d, 0x4d, 0xd8, 0x4f, 0xba, 0x3c, 0x0b, 0x76, 0x0d, 0x10, 0x67, 0x0f, 0x2a, 0x20, 0x53, 0xfa, 0x2c, 0x39, 0xcc, 0xc6, 0x4e, 0xc7, 0xfd, 0x77, 0x92, 0xac, 0x03, 0xfa},
}

func isSmallOrderEd25519(raw []byte) bool {
	if len(raw) != ed25519.PublicKeySize {
		return true
	}
	for i := range ed25519SmallOrderPoints {
		if bytes.Equal(raw, ed25519SmallOrderPoints[i][:]) {
			return true
		}
	}
	return false
}

func NormalizePublicKey(alg PubKeyAlg, rawB64 string) (string, error) {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(rawB64))
	if err != nil || len(raw) == 0 {
		return "", errorf(ErrorCodeInvalidArgument, "pubkey_b64 must be valid base64")
	}
	switch alg {
	case PubKeyAlgEd25519:
		var pub ed25519.PublicKey
		if len(raw) == ed25519.PublicKeySize {
			pub = ed25519.PublicKey(raw)
		} else {
			parsed, parseErr := x509.ParsePKIXPublicKey(raw)
			if parseErr != nil {
				return "", errorf(ErrorCodeInvalidArgument, "invalid ed25519 public key")
			}
			edPub, ok := parsed.(ed25519.PublicKey)
			if !ok || len(edPub) != ed25519.PublicKeySize {
				return "", errorf(ErrorCodeInvalidArgument, "public key is not ed25519")
			}
			pub = edPub
		}
		if isSmallOrderEd25519(pub) {
			return "", errorf(ErrorCodeInvalidArgument, "ed25519 public key is a low-order or identity point")
		}
		return base64.StdEncoding.EncodeToString(pub), nil

	case PubKeyAlgECDSAP256:
		var uncompressed []byte
		if len(raw) == 65 && raw[0] == 0x04 {
			uncompressed = raw
		} else {
			parsed, parseErr := x509.ParsePKIXPublicKey(raw)
			if parseErr != nil {
				return "", errorf(ErrorCodeInvalidArgument, "invalid ecdsa_p256 public key")
			}
			ecPub, ok := parsed.(*ecdsa.PublicKey)
			if !ok || ecPub.Curve != elliptic.P256() {
				return "", errorf(ErrorCodeInvalidArgument, "public key is not ecdsa P-256")
			}
			ecdhKey, ecdhErr := ecPub.ECDH()
			if ecdhErr != nil {
				return "", errorf(ErrorCodeInvalidArgument, "invalid ecdsa P-256 curve point")
			}
			uncompressed = ecdhKey.Bytes()
		}
		ecdhPub, err := ecdh.P256().NewPublicKey(uncompressed)
		if err != nil {
			return "", errorf(ErrorCodeInvalidArgument, "invalid ecdsa P-256 uncompressed point")
		}
		return base64.StdEncoding.EncodeToString(ecdhPub.Bytes()), nil

	case PubKeyAlgMLDSA65:
		if len(raw) < 32 {
			return "", errorf(ErrorCodeInvalidArgument, "invalid ml_dsa_65 public key length")
		}
		return base64.StdEncoding.EncodeToString(raw), nil

	default:
		return "", errorf(ErrorCodeSigAlgUnsupported, "unsupported pubkey_alg: %s", alg)
	}
}

type ecdsaDERSignature struct {
	R, S *big.Int
}

func VerifySignature(alg PubKeyAlg, normalizedPubB64 string, msg []byte, sigB64 string) error {
	pubBytes, err := base64.StdEncoding.DecodeString(strings.TrimSpace(normalizedPubB64))
	if err != nil || len(pubBytes) == 0 {
		return errorf(ErrorCodeAuthFailed, "invalid stored public key")
	}
	sigBytes, err := base64.StdEncoding.DecodeString(strings.TrimSpace(sigB64))
	if err != nil || len(sigBytes) == 0 {
		return errorf(ErrorCodeAuthFailed, "invalid signature encoding")
	}
	switch alg {
	case PubKeyAlgEd25519:
		if len(pubBytes) != ed25519.PublicKeySize || len(sigBytes) != ed25519.SignatureSize {
			return errorf(ErrorCodeAuthFailed, "invalid ed25519 key or signature length")
		}
		if !ed25519.Verify(ed25519.PublicKey(pubBytes), msg, sigBytes) {
			return errorf(ErrorCodeAuthFailed, "ed25519 signature verification failed")
		}
		return nil

	case PubKeyAlgECDSAP256:
		if len(pubBytes) != 65 || pubBytes[0] != 0x04 {
			return errorf(ErrorCodeAuthFailed, "invalid ecdsa_p256 public key length")
		}
		if _, err := ecdh.P256().NewPublicKey(pubBytes); err != nil {
			return errorf(ErrorCodeAuthFailed, "invalid ecdsa_p256 public key point")
		}
		x := new(big.Int).SetBytes(pubBytes[1:33])
		y := new(big.Int).SetBytes(pubBytes[33:65])
		ecPub := &ecdsa.PublicKey{Curve: elliptic.P256(), X: x, Y: y}
		digest := sha256.Sum256(msg)
		if len(sigBytes) == 64 {
			r := new(big.Int).SetBytes(sigBytes[:32])
			s := new(big.Int).SetBytes(sigBytes[32:])
			if ecdsa.Verify(ecPub, digest[:], r, s) {
				return nil
			}
			return errorf(ErrorCodeAuthFailed, "ecdsa_p256 raw signature verification failed")
		}
		var der ecdsaDERSignature
		rest, asnErr := asn1.Unmarshal(sigBytes, &der)
		if asnErr != nil || len(rest) != 0 || der.R == nil || der.S == nil {
			return errorf(ErrorCodeAuthFailed, "invalid ecdsa_p256 DER signature")
		}
		if !ecdsa.Verify(ecPub, digest[:], der.R, der.S) {
			return errorf(ErrorCodeAuthFailed, "ecdsa_p256 signature verification failed")
		}
		return nil

	case PubKeyAlgMLDSA65:
		return errorf(ErrorCodeSigAlgUnsupported, "ml_dsa_65 signature verification is not enabled on this host")

	default:
		return errorf(ErrorCodeSigAlgUnsupported, "unsupported signature algorithm: %s", alg)
	}
}

func CanonicalCapabilities(caps NodeCapabilities) (canonical NodeCapabilities, digest string, raw []byte, err error) {
	sensors := make([]SensorDescriptor, len(caps.Sensors))
	copy(sensors, caps.Sensors)
	actuators := make([]ActuatorDescriptor, len(caps.Actuators))
	copy(actuators, caps.Actuators)

	seenSensors := make(map[string]struct{}, len(sensors))
	for i := range sensors {
		sensors[i].ID = strings.TrimSpace(sensors[i].ID)
		sensors[i].EventKind = strings.TrimSpace(sensors[i].EventKind)
		if sensors[i].ID == "" || sensors[i].EventKind == "" {
			return NodeCapabilities{}, "", nil, errorf(ErrorCodeInvalidArgument, "sensor descriptor requires id and event_kind")
		}
		if _, dup := seenSensors[sensors[i].ID]; dup {
			return NodeCapabilities{}, "", nil, errorf(ErrorCodeInvalidArgument, "duplicate sensor id %q", sensors[i].ID)
		}
		seenSensors[sensors[i].ID] = struct{}{}
		if len(sensors[i].Schema) > 0 && !json.Valid(sensors[i].Schema) {
			return NodeCapabilities{}, "", nil, errorf(ErrorCodeInvalidArgument, "sensor %q has invalid schema JSON", sensors[i].ID)
		}
	}
	seenActuators := make(map[string]struct{}, len(actuators))
	for i := range actuators {
		actuators[i].ID = strings.TrimSpace(actuators[i].ID)
		if actuators[i].ID == "" {
			return NodeCapabilities{}, "", nil, errorf(ErrorCodeInvalidArgument, "actuator descriptor requires id")
		}
		if _, dup := seenActuators[actuators[i].ID]; dup {
			return NodeCapabilities{}, "", nil, errorf(ErrorCodeInvalidArgument, "duplicate actuator id %q", actuators[i].ID)
		}
		seenActuators[actuators[i].ID] = struct{}{}
		if !ValidHazardClass(actuators[i].HazardClass) {
			return NodeCapabilities{}, "", nil, errorf(ErrorCodeInvalidArgument, "actuator %q has invalid hazard_class %q", actuators[i].ID, actuators[i].HazardClass)
		}
		if len(actuators[i].ActionSchema) > 0 && !json.Valid(actuators[i].ActionSchema) {
			return NodeCapabilities{}, "", nil, errorf(ErrorCodeInvalidArgument, "actuator %q has invalid action_schema JSON", actuators[i].ID)
		}
	}

	slices.SortFunc(sensors, func(a, b SensorDescriptor) int {
		if c := strings.Compare(a.ID, b.ID); c != 0 {
			return c
		}
		return strings.Compare(a.EventKind, b.EventKind)
	})
	slices.SortFunc(actuators, func(a, b ActuatorDescriptor) int {
		return strings.Compare(a.ID, b.ID)
	})

	canonical = NodeCapabilities{
		Sensors:   sensors,
		Actuators: actuators,
	}
	raw, err = json.Marshal(canonical)
	if err != nil {
		return NodeCapabilities{}, "", nil, wrapError(ErrorCodeUnavailable, "marshal node capabilities", err)
	}
	sum := sha256.Sum256(raw)
	return canonical, hex.EncodeToString(sum[:]), raw, nil
}

func BuildEventSigningPayload(env *EventEnvelope, payloadSHA256 string) ([]byte, error) {
	if env == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "event envelope must not be nil")
	}
	fields := []string{
		env.NodeID,
		env.EventKind,
		env.DedupeKey,
		formatTime(env.OccurredAt),
		env.CapabilitiesSHA256,
		payloadSHA256,
	}
	for _, f := range fields {
		if strings.ContainsRune(f, 0) {
			return nil, errorf(ErrorCodeInvalidArgument, "event envelope fields must not contain null bytes")
		}
	}
	var b bytes.Buffer
	b.WriteString(EventEnvelopeVersion)
	for _, f := range fields {
		b.WriteByte(0)
		b.WriteString(f)
	}
	return b.Bytes(), nil
}

func BuildLeaseSigningPayload(l *Lease) ([]byte, error) {
	if l == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "lease must not be nil")
	}
	fields := []string{
		l.LeaseID,
		l.IntentID,
		l.TargetNodeID,
		l.ActuatorID,
		l.ActionSHA256,
		formatTime(l.IssuedAt),
		formatTime(l.ExpiresAt),
	}
	for _, f := range fields {
		if strings.ContainsRune(f, 0) {
			return nil, errorf(ErrorCodeInvalidArgument, "lease fields must not contain null bytes")
		}
	}
	var b bytes.Buffer
	b.WriteString(LeaseVersion)
	for _, f := range fields {
		b.WriteByte(0)
		b.WriteString(f)
	}
	return b.Bytes(), nil
}

func CanonicalActionDigest(nodeID, actuatorID, action string, params map[string]any) (string, error) {
	raw, err := json.Marshal(struct {
		NodeID     string         `json:"node_id"`
		ActuatorID string         `json:"actuator_id"`
		Action     string         `json:"action"`
		Params     map[string]any `json:"params,omitempty"`
	}{
		NodeID:     nodeID,
		ActuatorID: actuatorID,
		Action:     action,
		Params:     params,
	})
	if err != nil {
		return "", wrapError(ErrorCodeUnavailable, "marshal actuation action digest", err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func SHA256Hex(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func SignEventEnvelopeEd25519(priv ed25519.PrivateKey, env *EventEnvelope) error {
	if env == nil || len(priv) != ed25519.PrivateKeySize {
		return errorf(ErrorCodeInvalidArgument, "invalid ed25519 signing inputs")
	}
	if env.OccurredAt.IsZero() {
		env.OccurredAt = time.Now().UTC()
	}
	payloadSHA := SHA256Hex(env.PayloadJSON)
	msg, err := BuildEventSigningPayload(env, payloadSHA)
	if err != nil {
		return err
	}
	sig := ed25519.Sign(priv, msg)
	env.SigAlg = PubKeyAlgEd25519
	env.SignatureB64 = base64.StdEncoding.EncodeToString(sig)
	return nil
}
