package imagegen

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/binary"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
)

const provenanceDomainPrefix = "aura-image-provenance-v1\x00"

var (
	c2paJUMBFMarker = []byte("c2pa")
	c2paUUIDBytes   = []byte{0xD8, 0xFE, 0xC3, 0xD6, 0x1B, 0x0E, 0x48, 0x3C, 0x92, 0x97, 0x58, 0x28, 0x87, 0x7E, 0xC4, 0x81}
)

func DetectC2PA(raw []byte) bool {
	if len(raw) < 12 {
		return false
	}
	if len(raw) >= 8 && bytes.Equal(raw[:8], []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A}) {
		return detectPNGC2PA(raw)
	}
	if len(raw) >= 3 && raw[0] == 0xFF && raw[1] == 0xD8 && raw[2] == 0xFF {
		return detectJPEGC2PA(raw)
	}
	if len(raw) >= 12 && bytes.Equal(raw[:4], []byte("RIFF")) && bytes.Equal(raw[8:12], []byte("WEBP")) {
		return detectWebPC2PA(raw)
	}
	return false
}

func detectPNGC2PA(raw []byte) bool {
	pos := 8
	for pos+12 <= len(raw) {
		chunkLen := int(binary.BigEndian.Uint32(raw[pos : pos+4]))
		chunkType := raw[pos+4 : pos+8]
		dataStart := pos + 8
		dataEnd := dataStart + chunkLen
		if chunkLen < 0 || dataEnd+4 > len(raw) {
			return false
		}
		if bytes.Equal(chunkType, []byte("caBX")) {
			payload := raw[dataStart:dataEnd]
			if bytes.Contains(payload, c2paJUMBFMarker) || bytes.Contains(payload, c2paUUIDBytes) {
				return true
			}
		}
		pos = dataEnd + 4
	}
	return false
}

func detectJPEGC2PA(raw []byte) bool {
	pos := 2
	for pos+4 <= len(raw) {
		if raw[pos] != 0xFF {
			return false
		}
		marker := raw[pos+1]
		pos += 2
		if marker == 0xD8 || marker == 0xD9 {
			continue
		}
		if marker == 0x01 || (marker >= 0xD0 && marker <= 0xD7) {
			continue
		}
		if marker == 0xDA {
			return false
		}
		if pos+2 > len(raw) {
			return false
		}
		segLen := int(binary.BigEndian.Uint16(raw[pos : pos+2]))
		if segLen < 2 || pos+segLen > len(raw) {
			return false
		}
		if marker == 0xEB {
			payload := raw[pos+2 : pos+segLen]
			if bytes.Contains(payload, c2paJUMBFMarker) || bytes.Contains(payload, c2paUUIDBytes) {
				return true
			}
		}
		pos += segLen
	}
	return false
}

func detectWebPC2PA(raw []byte) bool {
	pos := 12
	for pos+8 <= len(raw) {
		fourCC := raw[pos : pos+4]
		chunkLen := int(binary.LittleEndian.Uint32(raw[pos+4 : pos+8]))
		dataStart := pos + 8
		dataEnd := dataStart + chunkLen
		if chunkLen < 0 || dataEnd > len(raw) {
			return false
		}
		if bytes.Equal(fourCC, []byte("C2PA")) {
			payload := raw[dataStart:dataEnd]
			if len(payload) > 0 && (bytes.Contains(payload, c2paJUMBFMarker) || bytes.Contains(payload, c2paUUIDBytes)) {
				return true
			}
		}
		pad := chunkLen & 1
		pos = dataEnd + pad
	}
	return false
}

func CanonicalProvenancePayload(rec *ProvenanceRecord) []byte {
	if rec == nil {
		return nil
	}
	created := rec.CreatedAt.UTC().Format(time.RFC3339Nano)
	size := len(provenanceDomainPrefix) +
		len(rec.ArtifactID) + 1 +
		len(rec.OutputSHA256) + 1 +
		len(rec.ModelDefinitionID) + 1 +
		len(rec.PromptSHA256) + 1 +
		len(rec.ParentArtifactID) + 1 +
		len(created)
	buf := make([]byte, 0, size)
	buf = append(buf, provenanceDomainPrefix...)
	buf = append(buf, rec.ArtifactID...)
	buf = append(buf, 0)
	buf = append(buf, rec.OutputSHA256...)
	buf = append(buf, 0)
	buf = append(buf, rec.ModelDefinitionID...)
	buf = append(buf, 0)
	buf = append(buf, rec.PromptSHA256...)
	buf = append(buf, 0)
	buf = append(buf, rec.ParentArtifactID...)
	buf = append(buf, 0)
	buf = append(buf, created...)
	return buf
}

type ProvenanceSigner interface {
	SignImageProvenance(payload []byte) ([]byte, error)
	PublicKey() ed25519.PublicKey
}

func SignProvenance(signer ProvenanceSigner, rec *ProvenanceRecord) (string, error) {
	if signer == nil {
		return "", errNilArgument("provenance signer")
	}
	if rec == nil {
		return "", errNilArgument("provenance record")
	}
	sig, err := signer.SignImageProvenance(CanonicalProvenancePayload(rec))
	if err != nil {
		return "", wrapError(ErrorCodeUnavailable, "sign image provenance", err)
	}
	return base64.StdEncoding.EncodeToString(sig), nil
}

func VerifyProvenance(pub ed25519.PublicKey, rec *ProvenanceRecord) bool {
	if rec == nil || len(pub) != ed25519.PublicKeySize || rec.ProvenanceSigEd25519 == "" {
		return false
	}
	sig, err := base64.StdEncoding.DecodeString(rec.ProvenanceSigEd25519)
	if err != nil {
		return false
	}
	return appdevice.VerifyImageProvenance(pub, CanonicalProvenancePayload(rec), sig)
}
