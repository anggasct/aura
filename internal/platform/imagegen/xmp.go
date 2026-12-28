package imagegen

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"math"
	"strings"

	_ "golang.org/x/image/webp"
)

const (
	IPTCDigitalSourceTypeTrainedAI = "http://cv.iptc.org/newscodes/digitalsourcetype/trainedAlgorithmicMedia"
	c2paTrainedAIAssertion         = "c2pa.trainedAlgorithmicMedia"
	pngXMPKeyword                  = "XML:com.adobe.xmp"
	jpegXMPNamespace               = "http://ns.adobe.com/xap/1.0/\x00"
)

const auraIPTCXMPPacket = `<?xpacket begin="" id="W5M0MpCehiHzreSzNTczkc9d"?>` +
	`<x:xmpmeta xmlns:x="adobe:ns:meta/">` +
	`<rdf:RDF xmlns:rdf="http://www.w3.org/1999/02/22-rdf-syntax-ns#">` +
	`<rdf:Description rdf:about="" xmlns:iptcExt="http://iptc.org/std/Iptc4xmpExt/2008-02-29/">` +
	`<iptcExt:DigitalSourceType>http://cv.iptc.org/newscodes/digitalsourcetype/trainedAlgorithmicMedia</iptcExt:DigitalSourceType>` +
	`</rdf:Description>` +
	`</rdf:RDF>` +
	`</x:xmpmeta>` +
	`<?xpacket end="r"?>`

func HasAITrainedMediaAssertion(raw []byte) bool {
	if len(raw) < 12 {
		return false
	}
	if xmp, ok := ExtractIPTCXMP(raw); ok {
		if strings.Contains(xmp, IPTCDigitalSourceTypeTrainedAI) ||
			strings.Contains(xmp, "trainedAlgorithmicMedia") {
			return true
		}
	}
	if c2paPayload, ok := extractC2PAPayload(raw); ok {
		if bytes.Contains(c2paPayload, []byte(c2paTrainedAIAssertion)) ||
			bytes.Contains(c2paPayload, []byte(IPTCDigitalSourceTypeTrainedAI)) ||
			bytes.Contains(c2paPayload, []byte("trainedAlgorithmicMedia")) {
			return true
		}
	}
	return false
}

func extractC2PAPayload(raw []byte) ([]byte, bool) {
	if len(raw) >= 8 && bytes.Equal(raw[:8], []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A}) {
		pos := 8
		for pos+12 <= len(raw) {
			chunkLen := int(binary.BigEndian.Uint32(raw[pos : pos+4]))
			chunkType := raw[pos+4 : pos+8]
			dataStart := pos + 8
			dataEnd := dataStart + chunkLen
			if chunkLen < 0 || dataEnd+4 > len(raw) {
				return nil, false
			}
			if bytes.Equal(chunkType, []byte("caBX")) {
				return raw[dataStart:dataEnd], true
			}
			pos = dataEnd + 4
		}
		return nil, false
	}
	if len(raw) >= 3 && raw[0] == 0xFF && raw[1] == 0xD8 && raw[2] == 0xFF {
		var combined bytes.Buffer
		pos := 2
		for pos+4 <= len(raw) {
			if raw[pos] != 0xFF {
				break
			}
			marker := raw[pos+1]
			pos += 2
			if marker == 0xD8 || marker == 0xD9 {
				continue
			}
			if marker == 0x01 || (marker >= 0xD0 && marker <= 0xD7) {
				continue
			}
			if marker == 0xDA || pos+2 > len(raw) {
				break
			}
			segLen := int(binary.BigEndian.Uint16(raw[pos : pos+2]))
			if segLen < 2 || pos+segLen > len(raw) {
				break
			}
			if marker == 0xEB {
				combined.Write(raw[pos+2 : pos+segLen])
			}
			pos += segLen
		}
		if combined.Len() > 0 {
			return combined.Bytes(), true
		}
		return nil, false
	}
	if len(raw) >= 12 && bytes.Equal(raw[:4], []byte("RIFF")) && bytes.Equal(raw[8:12], []byte("WEBP")) {
		pos := 12
		for pos+8 <= len(raw) {
			fourCC := raw[pos : pos+4]
			chunkLen := int(binary.LittleEndian.Uint32(raw[pos+4 : pos+8]))
			dataStart := pos + 8
			dataEnd := dataStart + chunkLen
			if chunkLen < 0 || dataEnd > len(raw) {
				return nil, false
			}
			if bytes.Equal(fourCC, []byte("C2PA")) {
				return raw[dataStart:dataEnd], true
			}
			pos = dataEnd + (chunkLen & 1)
		}
	}
	return nil, false
}

func ExtractIPTCXMP(raw []byte) (string, bool) {
	if len(raw) < 12 {
		return "", false
	}
	if len(raw) >= 8 && bytes.Equal(raw[:8], []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A}) {
		return extractPNGXMP(raw)
	}
	if len(raw) >= 3 && raw[0] == 0xFF && raw[1] == 0xD8 && raw[2] == 0xFF {
		return extractJPEGXMP(raw)
	}
	if len(raw) >= 12 && bytes.Equal(raw[:4], []byte("RIFF")) && bytes.Equal(raw[8:12], []byte("WEBP")) {
		return extractWebPXMP(raw)
	}
	return "", false
}

func extractPNGXMP(raw []byte) (string, bool) {
	pos := 8
	prefix := append([]byte(pngXMPKeyword), 0, 0, 0, 0, 0)
	for pos+12 <= len(raw) {
		chunkLen := int(binary.BigEndian.Uint32(raw[pos : pos+4]))
		chunkType := raw[pos+4 : pos+8]
		dataStart := pos + 8
		dataEnd := dataStart + chunkLen
		if chunkLen < 0 || dataEnd+4 > len(raw) {
			return "", false
		}
		if bytes.Equal(chunkType, []byte("iTXt")) {
			payload := raw[dataStart:dataEnd]
			if bytes.HasPrefix(payload, prefix) {
				return string(payload[len(prefix):]), true
			}
			if bytes.HasPrefix(payload, []byte(pngXMPKeyword+"\x00")) {
				return string(payload), true
			}
		}
		pos = dataEnd + 4
	}
	return "", false
}

func extractJPEGXMP(raw []byte) (string, bool) {
	pos := 2
	ns := []byte(jpegXMPNamespace)
	for pos+4 <= len(raw) {
		if raw[pos] != 0xFF {
			return "", false
		}
		marker := raw[pos+1]
		pos += 2
		if marker == 0xD8 || marker == 0xD9 {
			continue
		}
		if marker == 0x01 || (marker >= 0xD0 && marker <= 0xD7) {
			continue
		}
		if marker == 0xDA || pos+2 > len(raw) {
			return "", false
		}
		segLen := int(binary.BigEndian.Uint16(raw[pos : pos+2]))
		if segLen < 2 || pos+segLen > len(raw) {
			return "", false
		}
		if marker == 0xE1 {
			payload := raw[pos+2 : pos+segLen]
			if bytes.HasPrefix(payload, ns) {
				return string(payload[len(ns):]), true
			}
		}
		pos += segLen
	}
	return "", false
}

func extractWebPXMP(raw []byte) (string, bool) {
	pos := 12
	for pos+8 <= len(raw) {
		fourCC := raw[pos : pos+4]
		chunkLen := int(binary.LittleEndian.Uint32(raw[pos+4 : pos+8]))
		dataStart := pos + 8
		dataEnd := dataStart + chunkLen
		if chunkLen < 0 || dataEnd > len(raw) {
			return "", false
		}
		if bytes.Equal(fourCC, []byte("XMP ")) {
			return string(raw[dataStart:dataEnd]), true
		}
		pos = dataEnd + (chunkLen & 1)
	}
	return "", false
}

func EmbedIPTCXMP(raw []byte, mime string) ([]byte, error) {
	if len(raw) < 12 {
		return nil, errorf(ErrorCodeOutputInvalid, "image payload too short for xmp metadata")
	}
	switch mime {
	case "image/png":
		return embedPNGXMP(raw, []byte(auraIPTCXMPPacket))
	case "image/jpeg":
		return embedJPEGXMP(raw, []byte(auraIPTCXMPPacket))
	case "image/webp":
		return embedWebPXMP(raw, []byte(auraIPTCXMPPacket))
	default:
		return nil, errorf(ErrorCodeOutputInvalid, "unsupported image mime %q for xmp metadata", mime)
	}
}

func embedPNGXMP(raw, xmp []byte) ([]byte, error) {
	sig := []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A}
	if len(raw) < 8 || !bytes.Equal(raw[:8], sig) {
		return nil, errorf(ErrorCodeOutputInvalid, "invalid png header")
	}
	var chunkData bytes.Buffer
	chunkData.WriteString(pngXMPKeyword)
	chunkData.Write([]byte{0, 0, 0, 0, 0})
	chunkData.Write(xmp)
	xmpChunk := buildPNGChunk("iTXt", chunkData.Bytes())

	var out bytes.Buffer
	out.Grow(len(raw) + len(xmpChunk))
	out.Write(sig)

	pos := 8
	inserted := false
	for pos+12 <= len(raw) {
		chunkLen := int(binary.BigEndian.Uint32(raw[pos : pos+4]))
		chunkType := raw[pos+4 : pos+8]
		dataStart := pos + 8
		dataEnd := dataStart + chunkLen
		if chunkLen < 0 || dataEnd+4 > len(raw) {
			return nil, errorf(ErrorCodeOutputInvalid, "truncated png chunk")
		}
		if bytes.Equal(chunkType, []byte("iTXt")) && bytes.HasPrefix(raw[dataStart:dataEnd], []byte(pngXMPKeyword+"\x00")) {
			pos = dataEnd + 4
			continue
		}
		if !inserted && bytes.Equal(chunkType, []byte("IEND")) {
			out.Write(xmpChunk)
			inserted = true
		}
		out.Write(raw[pos : dataEnd+4])
		pos = dataEnd + 4
	}
	if !inserted {
		return nil, errorf(ErrorCodeOutputInvalid, "png missing IEND chunk")
	}
	return out.Bytes(), nil
}

func putUint32BE(dst []byte, n int) {
	dst[0] = byte((n >> 24) & 0xFF)
	dst[1] = byte((n >> 16) & 0xFF)
	dst[2] = byte((n >> 8) & 0xFF)
	dst[3] = byte(n & 0xFF)
}

func putUint32LE(dst []byte, n int) {
	dst[0] = byte(n & 0xFF)
	dst[1] = byte((n >> 8) & 0xFF)
	dst[2] = byte((n >> 16) & 0xFF)
	dst[3] = byte((n >> 24) & 0xFF)
}

func buildPNGChunk(chunkType string, data []byte) []byte {
	buf := make([]byte, 4+4+len(data)+4)
	putUint32BE(buf[0:4], len(data))
	copy(buf[4:8], chunkType)
	copy(buf[8:8+len(data)], data)
	crc := crc32.ChecksumIEEE(buf[4 : 8+len(data)])
	binary.BigEndian.PutUint32(buf[8+len(data):], crc)
	return buf
}

func embedJPEGXMP(raw, xmp []byte) ([]byte, error) {
	if len(raw) < 4 || raw[0] != 0xFF || raw[1] != 0xD8 {
		return nil, errorf(ErrorCodeOutputInvalid, "invalid jpeg header")
	}
	segPayload := make([]byte, 0, len(jpegXMPNamespace)+len(xmp))
	segPayload = append(segPayload, jpegXMPNamespace...)
	segPayload = append(segPayload, xmp...)
	segTotal := len(segPayload) + 2
	if segTotal > math.MaxUint16 {
		return nil, errorf(ErrorCodeOutputInvalid, "xmp packet exceeds jpeg segment limit")
	}
	var seg bytes.Buffer
	seg.Write([]byte{0xFF, 0xE1})
	var lenBuf [2]byte
	binary.BigEndian.PutUint16(lenBuf[:], uint16(segTotal))
	seg.Write(lenBuf[:])
	seg.Write(segPayload)

	var out bytes.Buffer
	out.Grow(len(raw) + seg.Len())
	out.Write(raw[:2])

	pos := 2
	inserted := false
	ns := []byte(jpegXMPNamespace)
	for pos+2 <= len(raw) {
		if raw[pos] != 0xFF {
			if !inserted {
				out.Write(seg.Bytes())
			}
			out.Write(raw[pos:])
			return out.Bytes(), nil
		}
		marker := raw[pos+1]
		if marker == 0xDA || marker == 0xD9 {
			if !inserted {
				out.Write(seg.Bytes())
			}
			out.Write(raw[pos:])
			return out.Bytes(), nil
		}
		if marker == 0x01 || (marker >= 0xD0 && marker <= 0xD7) || marker == 0xD8 {
			out.Write(raw[pos : pos+2])
			pos += 2
			continue
		}
		if pos+4 > len(raw) {
			return nil, errorf(ErrorCodeOutputInvalid, "truncated jpeg segment")
		}
		segLen := int(binary.BigEndian.Uint16(raw[pos+2 : pos+4]))
		if segLen < 2 || pos+2+segLen > len(raw) {
			return nil, errorf(ErrorCodeOutputInvalid, "invalid jpeg segment length")
		}
		segEnd := pos + 2 + segLen
		if marker == 0xE1 && bytes.HasPrefix(raw[pos+4:segEnd], ns) {
			pos = segEnd
			continue
		}
		out.Write(raw[pos:segEnd])
		if marker == 0xE0 && !inserted {
			out.Write(seg.Bytes())
			inserted = true
		}
		pos = segEnd
	}
	if !inserted {
		out.Write(seg.Bytes())
	}
	out.Write(raw[pos:])
	return out.Bytes(), nil
}

func embedWebPXMP(raw, xmp []byte) ([]byte, error) {
	if len(raw) < 12 || !bytes.Equal(raw[:4], []byte("RIFF")) || !bytes.Equal(raw[8:12], []byte("WEBP")) {
		return nil, errorf(ErrorCodeOutputInvalid, "invalid webp header")
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > (1<<24) || cfg.Height > (1<<24) {
		return nil, errorf(ErrorCodeOutputInvalid, "invalid webp image dimensions")
	}

	type riffChunk struct {
		fourCC [4]byte
		data   []byte
	}
	chunks := make([]riffChunk, 0, 4)
	hasVP8X := false
	vp8xIdx := -1
	hasAlpha := false
	pos := 12
	for pos+8 <= len(raw) {
		var fourCC [4]byte
		copy(fourCC[:], raw[pos:pos+4])
		chunkLen := int(binary.LittleEndian.Uint32(raw[pos+4 : pos+8]))
		dataStart := pos + 8
		dataEnd := dataStart + chunkLen
		if chunkLen < 0 || dataEnd > len(raw) {
			return nil, errorf(ErrorCodeOutputInvalid, "truncated webp chunk")
		}
		if string(fourCC[:]) == "XMP " {
			pos = dataEnd + (chunkLen & 1)
			continue
		}
		if string(fourCC[:]) == "VP8X" {
			hasVP8X = true
			vp8xIdx = len(chunks)
		}
		if string(fourCC[:]) == "ALPH" {
			hasAlpha = true
		}
		dataCopy := make([]byte, chunkLen)
		copy(dataCopy, raw[dataStart:dataEnd])
		chunks = append(chunks, riffChunk{fourCC: fourCC, data: dataCopy})
		pos = dataEnd + (chunkLen & 1)
	}

	if hasVP8X && vp8xIdx >= 0 && len(chunks[vp8xIdx].data) >= 10 {
		chunks[vp8xIdx].data[0] |= 0x04
	} else {
		vp8xData := make([]byte, 10)
		flags := byte(0x04)
		if hasAlpha {
			flags |= 0x10
		}
		vp8xData[0] = flags
		wMinus1 := uint32(cfg.Width - 1)
		hMinus1 := uint32(cfg.Height - 1)
		vp8xData[4] = byte(wMinus1 & 0xFF)
		vp8xData[5] = byte((wMinus1 >> 8) & 0xFF)
		vp8xData[6] = byte((wMinus1 >> 16) & 0xFF)
		vp8xData[7] = byte(hMinus1 & 0xFF)
		vp8xData[8] = byte((hMinus1 >> 8) & 0xFF)
		vp8xData[9] = byte((hMinus1 >> 16) & 0xFF)
		chunks = append([]riffChunk{{fourCC: [4]byte{'V', 'P', '8', 'X'}, data: vp8xData}}, chunks...)
	}

	chunks = append(chunks, riffChunk{
		fourCC: [4]byte{'X', 'M', 'P', ' '},
		data:   xmp,
	})

	var body bytes.Buffer
	body.WriteString("WEBP")
	var lenBuf [4]byte
	for _, c := range chunks {
		if len(c.data) > math.MaxUint32 {
			return nil, errorf(ErrorCodeOutputInvalid, "webp chunk exceeds riff size limit")
		}
		body.Write(c.fourCC[:])
		putUint32LE(lenBuf[:], len(c.data))
		body.Write(lenBuf[:])
		body.Write(c.data)
		if len(c.data)&1 == 1 {
			body.WriteByte(0)
		}
	}

	if body.Len() > math.MaxUint32 {
		return nil, errorf(ErrorCodeOutputInvalid, "webp payload exceeds riff size limit")
	}
	var out bytes.Buffer
	out.Grow(8 + body.Len())
	out.WriteString("RIFF")
	putUint32LE(lenBuf[:], body.Len())
	out.Write(lenBuf[:])
	out.Write(body.Bytes())
	return out.Bytes(), nil
}
