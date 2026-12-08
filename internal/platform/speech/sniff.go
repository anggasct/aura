package speech

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"strings"
)

const (
	sniffHeaderBytes = 64 * 1024
	oggTailScanBytes = 128 * 1024
	maxID3TagBytes   = 256 * 1024
	maxMP4Boxes      = 64
	maxMP4Depth      = 4
	minSampleRate    = 8000
	maxSampleRate    = 48000
	maxChannels      = 2
)

type AudioProbe struct {
	MIMEType   string
	Codec      string
	SampleRate int
	Channels   int
	DurationMS int64
}

func SniffAudio(rs io.ReadSeeker, size int64) (AudioProbe, error) {
	if rs == nil || size < 12 {
		return AudioProbe{}, errorf(ErrorCodeUnsupportedMedia, "audio payload too small")
	}
	if _, err := rs.Seek(0, io.SeekStart); err != nil {
		return AudioProbe{}, wrapf(ErrorCodeInvalidAudio, err, "seek audio stream")
	}
	headLen := min(size, int64(sniffHeaderBytes))
	head := make([]byte, headLen)
	n, err := io.ReadFull(rs, head)
	if err != nil && err != io.ErrUnexpectedEOF {
		return AudioProbe{}, wrapf(ErrorCodeInvalidAudio, err, "read audio header")
	}
	head = head[:n]
	if len(head) < 12 {
		return AudioProbe{}, errorf(ErrorCodeUnsupportedMedia, "audio header truncated")
	}

	switch {
	case bytes.Equal(head[:4], []byte("OggS")):
		return probeOgg(rs, head, size)
	case bytes.Equal(head[:4], []byte("RIFF")) && bytes.Equal(head[8:12], []byte("WAVE")):
		return probeWAV(rs, head, size)
	case bytes.Equal(head[:4], []byte("fLaC")):
		return probeFLAC(head)
	case len(head) >= 12 && bytes.Equal(head[4:8], []byte("ftyp")):
		return probeMP4(rs, head, size)
	case bytes.Equal(head[:4], []byte{0x1a, 0x45, 0xdf, 0xa3}):
		return probeWebM(head)
	case bytes.Equal(head[:3], []byte("ID3")) || isMPEGFrameSync(head):
		return probeMP3(rs, head, size)
	default:
		return AudioProbe{}, errorf(ErrorCodeUnsupportedMedia, "unsupported audio container")
	}
}

func probeOgg(rs io.ReadSeeker, head []byte, size int64) (AudioProbe, error) {
	if len(head) < 28 {
		return AudioProbe{}, errorf(ErrorCodeUnsupportedMedia, "truncated ogg page header")
	}
	segCount := int(head[26])
	payloadStart := 27 + segCount
	if len(head) < payloadStart+8 {
		return AudioProbe{}, errorf(ErrorCodeUnsupportedMedia, "truncated ogg segment table")
	}
	if head[5]&0x02 == 0 {
		return AudioProbe{}, errorf(ErrorCodeUnsupportedMedia, "ogg stream missing beginning-of-stream flag")
	}
	payload := head[payloadStart:]
	var probe AudioProbe
	var preSkip uint16
	switch {
	case len(payload) >= 19 && bytes.Equal(payload[:8], []byte("OpusHead")):
		channels := int(payload[9])
		if channels < 1 || channels > maxChannels {
			return AudioProbe{}, errorf(ErrorCodeUnsupportedMedia, "unsupported opus channel count %d", channels)
		}
		preSkip = binary.LittleEndian.Uint16(payload[10:12])
		probe = AudioProbe{
			MIMEType:   "audio/ogg",
			Codec:      "opus",
			SampleRate: 48000,
			Channels:   channels,
		}
	case len(payload) >= 30 && bytes.Equal(payload[:7], []byte("\x01vorbis")):
		channels := int(payload[11])
		sampleRate := int(binary.LittleEndian.Uint32(payload[12:16]))
		if channels < 1 || channels > maxChannels || sampleRate < minSampleRate || sampleRate > maxSampleRate {
			return AudioProbe{}, errorf(ErrorCodeUnsupportedMedia, "unsupported vorbis stream parameters")
		}
		probe = AudioProbe{
			MIMEType:   "audio/ogg",
			Codec:      "vorbis",
			SampleRate: sampleRate,
			Channels:   channels,
		}
	default:
		return AudioProbe{}, errorf(ErrorCodeUnsupportedMedia, "ogg container does not carry opus or vorbis audio")
	}

	bosCount, lastGranule, err := scanOggStructure(rs, size)
	if err != nil {
		return AudioProbe{}, err
	}
	if bosCount != 1 {
		return AudioProbe{}, errorf(ErrorCodeUnsupportedMedia, "chained or multi-stream ogg audio is not supported")
	}
	if lastGranule > int64(preSkip) && probe.SampleRate > 0 {
		samples := lastGranule - int64(preSkip)
		probe.DurationMS = samples * 1000 / int64(probe.SampleRate)
	}
	return probe, nil
}

func scanOggStructure(rs io.ReadSeeker, size int64) (bosCount int, lastGranule int64, err error) {
	if _, err := rs.Seek(0, io.SeekStart); err != nil {
		return 0, 0, wrapf(ErrorCodeInvalidAudio, err, "seek ogg start")
	}
	var offset int64
	var pageHdr [27]byte
	var segTable [255]byte
	pages := 0
	const maxOggPages = 200000
	for offset+27 <= size && pages < maxOggPages {
		if _, readErr := io.ReadFull(rs, pageHdr[:]); readErr != nil {
			if errors.Is(readErr, io.EOF) || errors.Is(readErr, io.ErrUnexpectedEOF) {
				break
			}
			return 0, 0, wrapf(ErrorCodeInvalidAudio, readErr, "read ogg page header")
		}
		if !bytes.Equal(pageHdr[:4], []byte("OggS")) {
			return 0, 0, errorf(ErrorCodeUnsupportedMedia, "corrupt ogg page sync")
		}
		if pageHdr[5]&0x02 != 0 {
			bosCount++
			if bosCount > 1 {
				return bosCount, 0, nil
			}
		}
		rawGranule := binary.LittleEndian.Uint64(pageHdr[6:14])
		if rawGranule <= math.MaxInt64 {
			lastGranule = int64(rawGranule)
		}
		segCount := int(pageHdr[26])
		if segCount > 0 {
			if _, err := io.ReadFull(rs, segTable[:segCount]); err != nil {
				return 0, 0, errorf(ErrorCodeUnsupportedMedia, "truncated ogg segment table")
			}
		}
		var bodyLen int64
		for i := range segCount {
			bodyLen += int64(segTable[i])
		}
		offset += 27 + int64(segCount) + bodyLen
		if offset > size {
			return 0, 0, errorf(ErrorCodeUnsupportedMedia, "truncated ogg page body")
		}
		if _, err := rs.Seek(offset, io.SeekStart); err != nil {
			return 0, 0, wrapf(ErrorCodeInvalidAudio, err, "seek next ogg page")
		}
		pages++
	}
	if offset+27 <= size && pages >= maxOggPages {
		return 0, 0, errorf(ErrorCodeUnsupportedMedia, "ogg stream exceeds maximum page limit")
	}
	return bosCount, lastGranule, nil
}

func probeWAV(rs io.ReadSeeker, head []byte, size int64) (AudioProbe, error) {
	if len(head) < 44 {
		return AudioProbe{}, errorf(ErrorCodeUnsupportedMedia, "truncated wav header")
	}
	riffSize := int64(binary.LittleEndian.Uint32(head[4:8])) + 8
	if riffSize < 44 || riffSize > size+16 {
		return AudioProbe{}, errorf(ErrorCodeUnsupportedMedia, "invalid wav riff size")
	}
	var (
		hasFmt        bool
		hasData       bool
		channels      int
		sampleRate    int
		bitsPerSample uint16
		expectedRate  uint32
		dataSize      uint32
	)
	const maxWAVChunks = 256
	var off int64 = 12
	var chunkHdr [8]byte
	var fmtBuf [16]byte
	for chunks := 0; off+8 <= size && chunks < maxWAVChunks; chunks++ {
		if _, err := rs.Seek(off, io.SeekStart); err != nil {
			return AudioProbe{}, wrapf(ErrorCodeInvalidAudio, err, "seek wav chunk")
		}
		if _, err := io.ReadFull(rs, chunkHdr[:]); err != nil {
			break
		}
		chunkID := string(chunkHdr[:4])
		chunkSize := binary.LittleEndian.Uint32(chunkHdr[4:8])
		dataOff := off + 8
		switch chunkID {
		case "fmt ":
			if chunkSize < 16 || dataOff+16 > size {
				return AudioProbe{}, errorf(ErrorCodeUnsupportedMedia, "truncated wav fmt chunk")
			}
			if _, err := io.ReadFull(rs, fmtBuf[:]); err != nil {
				return AudioProbe{}, errorf(ErrorCodeUnsupportedMedia, "read wav fmt chunk")
			}
			audioFormat := binary.LittleEndian.Uint16(fmtBuf[0:2])
			if audioFormat != 1 && audioFormat != 3 {
				return AudioProbe{}, errorf(ErrorCodeUnsupportedMedia, "unsupported wav audio format %d", audioFormat)
			}
			channels = int(binary.LittleEndian.Uint16(fmtBuf[2:4]))
			sampleRate = int(binary.LittleEndian.Uint32(fmtBuf[4:8]))
			byteRate := binary.LittleEndian.Uint32(fmtBuf[8:12])
			bitsPerSample = binary.LittleEndian.Uint16(fmtBuf[14:16])
			if channels < 1 || channels > maxChannels || sampleRate < minSampleRate || sampleRate > maxSampleRate || byteRate == 0 {
				return AudioProbe{}, errorf(ErrorCodeUnsupportedMedia, "unsupported wav stream parameters")
			}
			if bitsPerSample != 8 && bitsPerSample != 16 && bitsPerSample != 24 && bitsPerSample != 32 {
				return AudioProbe{}, errorf(ErrorCodeUnsupportedMedia, "unsupported wav bit depth %d", bitsPerSample)
			}
			expectedRate = uint32(sampleRate) * uint32(channels) * uint32(bitsPerSample/8)
			if byteRate != expectedRate {
				return AudioProbe{}, errorf(ErrorCodeUnsupportedMedia, "wav byte rate does not match pcm parameters")
			}
			hasFmt = true
		case "data":
			dataSize = chunkSize
			if dataOff+int64(dataSize) > size+16 {
				return AudioProbe{}, errorf(ErrorCodeUnsupportedMedia, "wav data chunk exceeds file size")
			}
			hasData = true
		}
		if hasFmt && hasData {
			break
		}
		step := int64(chunkSize)
		if step%2 == 1 {
			step++
		}
		if step < 0 || step > size-dataOff {
			break
		}
		off = dataOff + step
	}
	if !hasFmt || !hasData || expectedRate == 0 {
		return AudioProbe{}, errorf(ErrorCodeUnsupportedMedia, "wav missing fmt or data chunk")
	}
	durationMS := int64(dataSize) * 1000 / int64(expectedRate)
	return AudioProbe{
		MIMEType:   "audio/wav",
		Codec:      "pcm",
		SampleRate: sampleRate,
		Channels:   channels,
		DurationMS: durationMS,
	}, nil
}

func probeFLAC(head []byte) (AudioProbe, error) {
	if len(head) < 42 {
		return AudioProbe{}, errorf(ErrorCodeUnsupportedMedia, "truncated flac header")
	}
	blockType := head[4] & 0x7f
	blockLen := int(head[5])<<16 | int(head[6])<<8 | int(head[7])
	if blockType != 0 || blockLen < 34 || len(head) < 8+34 {
		return AudioProbe{}, errorf(ErrorCodeUnsupportedMedia, "invalid flac streaminfo block")
	}
	info := head[8 : 8+34]
	sampleRate := int(info[10])<<12 | int(info[11])<<4 | int(info[12]>>4)
	channels := int((info[12]>>1)&0x07) + 1
	totalSamples := (int64(info[13]&0x0f) << 32) | int64(binary.BigEndian.Uint32(info[14:18]))
	if sampleRate < minSampleRate || sampleRate > maxSampleRate || channels < 1 || channels > maxChannels {
		return AudioProbe{}, errorf(ErrorCodeUnsupportedMedia, "unsupported flac stream parameters")
	}
	var durationMS int64
	if totalSamples > 0 {
		durationMS = totalSamples * 1000 / int64(sampleRate)
	}
	return AudioProbe{
		MIMEType:   "audio/flac",
		Codec:      "flac",
		SampleRate: sampleRate,
		Channels:   channels,
		DurationMS: durationMS,
	}, nil
}

func probeMP4(rs io.ReadSeeker, head []byte, size int64) (AudioProbe, error) {
	if len(head) < 12 {
		return AudioProbe{}, errorf(ErrorCodeUnsupportedMedia, "truncated mp4 header")
	}
	brand := string(head[8:12])
	switch brand {
	case "M4A ", "M4B ", "mp42", "isom", "dash", "qt  ", "mp41":
	default:
		return AudioProbe{}, errorf(ErrorCodeUnsupportedMedia, "unsupported mp4 brand %q", brand)
	}
	durationMS, foundMvhd, err := scanMP4Duration(rs, 0, size, 0)
	if err != nil {
		return AudioProbe{}, err
	}
	if !foundMvhd {
		return AudioProbe{}, errorf(ErrorCodeUnsupportedMedia, "mp4 missing moov/mvhd header")
	}
	return AudioProbe{
		MIMEType:   "audio/mp4",
		Codec:      "aac",
		DurationMS: durationMS,
	}, nil
}

func scanMP4Duration(rs io.ReadSeeker, start, end int64, depth int) (durationMS int64, foundMvhd bool, err error) {
	if depth > maxMP4Depth {
		return 0, false, nil
	}
	var hdr [16]byte
	offset := start
	for boxes := 0; offset+8 <= end && boxes < maxMP4Boxes; boxes++ {
		if _, err := rs.Seek(offset, io.SeekStart); err != nil {
			return 0, false, wrapf(ErrorCodeInvalidAudio, err, "seek mp4 box")
		}
		if _, err := io.ReadFull(rs, hdr[:8]); err != nil {
			return 0, false, errorf(ErrorCodeUnsupportedMedia, "truncated mp4 box header")
		}
		boxSize := int64(binary.BigEndian.Uint32(hdr[:4]))
		boxType := string(hdr[4:8])
		hdrLen := int64(8)
		switch boxSize {
		case 1:
			if end-offset < 16 {
				return 0, false, errorf(ErrorCodeUnsupportedMedia, "truncated extended mp4 box")
			}
			if _, err := io.ReadFull(rs, hdr[8:16]); err != nil {
				return 0, false, errorf(ErrorCodeUnsupportedMedia, "read extended mp4 box")
			}
			extSize := binary.BigEndian.Uint64(hdr[8:16])
			if extSize > math.MaxInt64 {
				return 0, false, errorf(ErrorCodeUnsupportedMedia, "mp4 box size overflow")
			}
			boxSize = int64(extSize)
			hdrLen = 16
		case 0:
			boxSize = end - offset
		}
		if boxSize < hdrLen || boxSize > end-offset {
			return 0, false, errorf(ErrorCodeUnsupportedMedia, "invalid mp4 box bounds")
		}
		switch boxType {
		case "moov":
			dur, found, err := scanMP4Duration(rs, offset+hdrLen, offset+boxSize, depth+1)
			if err != nil || found {
				return dur, found, err
			}
		case "mvhd":
			bodyLen := min(boxSize-hdrLen, int64(32))
			if bodyLen < 20 {
				return 0, false, errorf(ErrorCodeUnsupportedMedia, "truncated mvhd box")
			}
			buf := make([]byte, bodyLen)
			if _, err := io.ReadFull(rs, buf); err != nil {
				return 0, false, errorf(ErrorCodeUnsupportedMedia, "read mvhd box")
			}
			version := buf[0]
			switch version {
			case 0:
				timescale := binary.BigEndian.Uint32(buf[12:16])
				duration := binary.BigEndian.Uint32(buf[16:20])
				if timescale > 0 {
					return int64(duration) * 1000 / int64(timescale), true, nil
				}
			case 1:
				if len(buf) < 32 {
					return 0, false, errorf(ErrorCodeUnsupportedMedia, "truncated mvhd v1 box")
				}
				timescale := binary.BigEndian.Uint32(buf[20:24])
				duration := binary.BigEndian.Uint64(buf[24:32])
				if timescale > 0 && duration < (1<<50) {
					return int64(duration) * 1000 / int64(timescale), true, nil
				}
			}
		}
		offset += boxSize
	}
	return 0, false, nil
}

func probeWebM(head []byte) (AudioProbe, error) {
	if len(head) < 12 || !bytes.Equal(head[:4], []byte{0x1a, 0x45, 0xdf, 0xa3}) {
		return AudioProbe{}, errorf(ErrorCodeUnsupportedMedia, "invalid ebml header")
	}
	hdrSize, hdrBytes, ok := readEBMLVint(head[4:])
	if !ok || hdrSize <= 0 || hdrSize > 1024 {
		return AudioProbe{}, errorf(ErrorCodeUnsupportedMedia, "invalid ebml header size")
	}
	hdrEnd := 4 + hdrBytes + hdrSize
	if hdrEnd > len(head) {
		return AudioProbe{}, errorf(ErrorCodeUnsupportedMedia, "truncated ebml header")
	}
	ebmlBody := head[4+hdrBytes : hdrEnd]
	docType, found := findEBMLDocType(ebmlBody)
	if !found || !strings.EqualFold(docType, "webm") {
		return AudioProbe{}, errorf(ErrorCodeUnsupportedMedia, "ebml doctype is not webm")
	}
	if hdrEnd+4 > len(head) || !bytes.Equal(head[hdrEnd:hdrEnd+4], []byte{0x18, 0x53, 0x80, 0x67}) {
		return AudioProbe{}, errorf(ErrorCodeUnsupportedMedia, "webm missing segment element")
	}
	return AudioProbe{
		MIMEType: "audio/webm",
		Codec:    "opus",
	}, nil
}

func readEBMLVint(b []byte) (val, width int, ok bool) {
	if len(b) == 0 || b[0] == 0 {
		return 0, 0, false
	}
	mask := byte(0x80)
	width = 1
	for width <= 8 && b[0]&mask == 0 {
		mask >>= 1
		width++
	}
	if width > 8 || width > len(b) {
		return 0, 0, false
	}
	raw := uint64(b[0] & (mask - 1))
	for i := 1; i < width; i++ {
		raw = (raw << 8) | uint64(b[i])
	}
	if raw > 1024 {
		return 0, 0, false
	}
	return int(raw), width, true
}

func findEBMLDocType(body []byte) (string, bool) {
	for i := 0; i < len(body); {
		if i+2 <= len(body) && body[i] == 0x42 && body[i+1] == 0x82 {
			size, w, ok := readEBMLVint(body[i+2:])
			if !ok || size > 64 {
				return "", false
			}
			start := i + 2 + w
			end := start + size
			if end > len(body) {
				return "", false
			}
			return string(body[start:end]), true
		}
		_, idW, ok := readEBMLVint(body[i:])
		if !ok {
			return "", false
		}
		i += idW
		elSize, szW, ok := readEBMLVint(body[i:])
		if !ok || elSize > len(body)-i-szW {
			return "", false
		}
		i += szW + elSize
	}
	return "", false
}

var (
	mpeg1Bitrates = [16]int{0, 32, 40, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320, 0}
	mpeg2Bitrates = [16]int{0, 8, 16, 24, 32, 40, 48, 56, 64, 80, 96, 112, 128, 144, 160, 0}
	mpeg1Rates    = [4]int{44100, 48000, 32000, 0}
	mpeg2Rates    = [4]int{22050, 24000, 16000, 0}
	mpeg25Rates   = [4]int{11025, 12000, 8000, 0}
)

func isMPEGFrameSync(b []byte) bool {
	_, _, _, ok := parseMPEGHeader(b)
	return ok
}

func parseMPEGHeader(b []byte) (bitrateKbps, sampleRate, channels int, ok bool) {
	if len(b) < 4 {
		return 0, 0, 0, false
	}
	if b[0] != 0xff || (b[1]&0xe0) != 0xe0 {
		return 0, 0, 0, false
	}
	versionBits := (b[1] >> 3) & 0x03
	layerBits := (b[1] >> 1) & 0x03
	if versionBits == 1 || layerBits != 1 {
		return 0, 0, 0, false
	}
	bitrateIdx := (b[2] >> 4) & 0x0f
	rateIdx := (b[2] >> 2) & 0x03
	if bitrateIdx == 0 || bitrateIdx == 15 || rateIdx == 3 {
		return 0, 0, 0, false
	}
	switch versionBits {
	case 3:
		bitrateKbps = mpeg1Bitrates[bitrateIdx]
		sampleRate = mpeg1Rates[rateIdx]
	case 2:
		bitrateKbps = mpeg2Bitrates[bitrateIdx]
		sampleRate = mpeg2Rates[rateIdx]
	case 0:
		bitrateKbps = mpeg2Bitrates[bitrateIdx]
		sampleRate = mpeg25Rates[rateIdx]
	default:
		return 0, 0, 0, false
	}
	if bitrateKbps == 0 || sampleRate < minSampleRate || sampleRate > maxSampleRate {
		return 0, 0, 0, false
	}
	channels = 2
	if ((b[3] >> 6) & 0x03) == 3 {
		channels = 1
	}
	return bitrateKbps, sampleRate, channels, true
}

func probeMP3(rs io.ReadSeeker, head []byte, size int64) (AudioProbe, error) {
	var start int64
	if len(head) >= 10 && bytes.Equal(head[:3], []byte("ID3")) {
		if (head[6]|head[7]|head[8]|head[9])&0x80 != 0 {
			return AudioProbe{}, errorf(ErrorCodeUnsupportedMedia, "invalid id3v2 synchsafe size")
		}
		tagSize := int64(head[6])<<21 | int64(head[7])<<14 | int64(head[8])<<7 | int64(head[9])
		start = 10 + tagSize
		if head[5]&0x10 != 0 {
			start += 10
		}
		if start > maxID3TagBytes || start >= size {
			return AudioProbe{}, errorf(ErrorCodeUnsupportedMedia, "id3v2 tag exceeds audio bounds")
		}
	}
	if _, err := rs.Seek(start, io.SeekStart); err != nil {
		return AudioProbe{}, wrapf(ErrorCodeInvalidAudio, err, "seek mp3 frames")
	}
	scanLen := min(size-start, int64(4096))
	buf := make([]byte, scanLen)
	n, err := io.ReadFull(rs, buf)
	if err != nil && err != io.ErrUnexpectedEOF {
		return AudioProbe{}, wrapf(ErrorCodeInvalidAudio, err, "read mp3 frame")
	}
	buf = buf[:n]
	for i := 0; i+4 <= len(buf); i++ {
		if br, sr, ch, ok := parseMPEGHeader(buf[i:]); ok {
			audioBytes := size - start - int64(i)
			durationMS := audioBytes * 8 / int64(br)
			return AudioProbe{
				MIMEType:   "audio/mpeg",
				Codec:      "mp3",
				SampleRate: sr,
				Channels:   ch,
				DurationMS: durationMS,
			}, nil
		}
	}
	return AudioProbe{}, errorf(ErrorCodeUnsupportedMedia, "no valid mpeg audio frame found")
}

func IsSupportedAudioMIME(mime string) bool {
	base := strings.ToLower(strings.TrimSpace(strings.Split(mime, ";")[0]))
	switch base {
	case "audio/ogg", "application/ogg", "audio/opus", "audio/mpeg", "audio/mp3", "audio/wav", "audio/x-wav", "audio/wave", "audio/mp4", "audio/m4a", "audio/x-m4a", "audio/webm", "audio/flac", "audio/x-flac":
		return true
	default:
		return false
	}
}
