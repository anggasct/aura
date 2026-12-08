package speech

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func buildValidOggOpus(t *testing.T, channels byte, granule uint64) []byte {
	t.Helper()
	var out bytes.Buffer
	opusHead := make([]byte, 19)
	copy(opusHead[:8], "OpusHead")
	opusHead[8] = 1
	opusHead[9] = channels
	binary.LittleEndian.PutUint16(opusHead[10:12], 312)
	binary.LittleEndian.PutUint32(opusHead[12:16], 48000)

	writeOggPage(&out, 0x02, 0, opusHead)
	writeOggPage(&out, 0x04, granule, []byte{0xf8, 0xff, 0xfe})
	return out.Bytes()
}

func writeOggPage(buf *bytes.Buffer, headerType byte, granule uint64, payload []byte) {
	var hdr [27]byte
	copy(hdr[:4], "OggS")
	hdr[4] = 0
	hdr[5] = headerType
	binary.LittleEndian.PutUint64(hdr[6:14], granule)
	hdr[26] = 1
	buf.Write(hdr[:])
	buf.WriteByte(byte(len(payload)))
	buf.Write(payload)
}

func buildValidWAV(sampleRate uint32, channels, bitsPerSample uint16, dataBytes uint32) []byte {
	byteRate := sampleRate * uint32(channels) * uint32(bitsPerSample/8)
	blockAlign := channels * (bitsPerSample / 8)
	total := 44 + dataBytes
	buf := make([]byte, total)
	copy(buf[0:4], "RIFF")
	binary.LittleEndian.PutUint32(buf[4:8], total-8)
	copy(buf[8:12], "WAVE")
	copy(buf[12:16], "fmt ")
	binary.LittleEndian.PutUint32(buf[16:20], 16)
	binary.LittleEndian.PutUint16(buf[20:22], 1)
	binary.LittleEndian.PutUint16(buf[22:24], channels)
	binary.LittleEndian.PutUint32(buf[24:28], sampleRate)
	binary.LittleEndian.PutUint32(buf[28:32], byteRate)
	binary.LittleEndian.PutUint16(buf[32:34], blockAlign)
	binary.LittleEndian.PutUint16(buf[34:36], bitsPerSample)
	copy(buf[36:40], "data")
	binary.LittleEndian.PutUint32(buf[40:44], dataBytes)
	return buf
}

func buildValidFLAC(sampleRate, channels int, totalSamples uint64) []byte {
	buf := make([]byte, 42)
	copy(buf[:4], "fLaC")
	buf[4] = 0x80
	buf[5] = 0
	buf[6] = 0
	buf[7] = 34
	info := buf[8:]
	info[10] = byte(sampleRate >> 12)
	info[11] = byte(sampleRate >> 4)
	info[12] = byte((sampleRate&0x0f)<<4) | byte(((channels-1)&0x07)<<1)
	info[13] = byte((totalSamples >> 32) & 0x0f)
	binary.BigEndian.PutUint32(info[14:18], uint32(totalSamples))
	return buf
}

func buildValidMP4(timescale, duration uint32) []byte {
	var out bytes.Buffer
	ftyp := make([]byte, 16)
	binary.BigEndian.PutUint32(ftyp[:4], 16)
	copy(ftyp[4:8], "ftyp")
	copy(ftyp[8:12], "M4A ")
	out.Write(ftyp)

	mvhd := make([]byte, 32)
	binary.BigEndian.PutUint32(mvhd[:4], 32)
	copy(mvhd[4:8], "mvhd")
	binary.BigEndian.PutUint32(mvhd[20:24], timescale)
	binary.BigEndian.PutUint32(mvhd[24:28], duration)

	moovHdr := make([]byte, 8)
	binary.BigEndian.PutUint32(moovHdr[:4], uint32(8+len(mvhd)))
	copy(moovHdr[4:8], "moov")
	out.Write(moovHdr)
	out.Write(mvhd)
	return out.Bytes()
}

func buildValidMP3WithID3() []byte {
	var out bytes.Buffer
	out.Write([]byte{'I', 'D', '3', 3, 0, 0, 0, 0, 0, 0})
	out.Write([]byte{0xff, 0xfb, 0x90, 0x64})
	out.Write(make([]byte, 413))
	return out.Bytes()
}

func buildValidWebM() []byte {
	var out bytes.Buffer
	out.Write([]byte{0x1a, 0x45, 0xdf, 0xa3})
	out.WriteByte(0x87)
	out.Write([]byte{0x42, 0x82, 0x84})
	out.WriteString("webm")
	out.Write([]byte{0x18, 0x53, 0x80, 0x67})
	out.Write([]byte{0x01, 0x00, 0x00, 0x00})
	return out.Bytes()
}

func TestSniffAudioValidFormats(t *testing.T) {
	cases := []struct {
		name     string
		data     []byte
		wantMIME string
		minDurMS int64
	}{
		{"ogg opus", buildValidOggOpus(t, 1, 48000*5+312), "audio/ogg", 4900},
		{"wav pcm", buildValidWAV(16000, 1, 16, 16000*2*3), "audio/wav", 3000},
		{"flac", buildValidFLAC(44100, 2, 44100*4), "audio/flac", 4000},
		{"mp4 m4a", buildValidMP4(1000, 6500), "audio/mp4", 6500},
		{"mp3 id3", buildValidMP3WithID3(), "audio/mpeg", 1},
		{"webm", buildValidWebM(), "audio/webm", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			probe, err := SniffAudio(bytes.NewReader(tc.data), int64(len(tc.data)))
			if err != nil {
				t.Fatalf("SniffAudio(%s): %v", tc.name, err)
			}
			if probe.MIMEType != tc.wantMIME {
				t.Fatalf("MIME = %q, want %q", probe.MIMEType, tc.wantMIME)
			}
			if probe.DurationMS < tc.minDurMS {
				t.Fatalf("DurationMS = %d, want >= %d", probe.DurationMS, tc.minDurMS)
			}
		})
	}
}

func TestSniffAudioRejectsHostileAndChainedPayloads(t *testing.T) {
	chained := append(buildValidOggOpus(t, 1, 48000), buildValidOggOpus(t, 1, 48000)...)
	nonAudioOgg := func() []byte {
		var b bytes.Buffer
		writeOggPage(&b, 0x02, 0, []byte("\x80theora0123456789012345"))
		return b.Bytes()
	}()
	badWAV := buildValidWAV(16000, 8, 16, 64)
	spoofByteRateWAV := buildValidWAV(16000, 1, 16, 32000)
	binary.LittleEndian.PutUint32(spoofByteRateWAV[28:32], 0xFFFFFFFF)
	noMoovMP4 := []byte{0, 0, 0, 12, 'f', 't', 'y', 'p', 'M', '4', 'A', ' '}
	fakeID3 := append([]byte{'I', 'D', '3', 3, 0, 0, 0, 0, 0, 0}, []byte("<html>not audio</html>")...)

	badCases := []struct {
		name string
		data []byte
	}{
		{"empty", nil},
		{"html disguised", []byte("<html><body>hello</body></html>")},
		{"pdf disguised", []byte("%PDF-1.7\n1 0 obj\n<<>>\nendobj\n")},
		{"elf disguised", append([]byte{0x7f, 'E', 'L', 'F'}, make([]byte, 32)...)},
		{"chained ogg", chained},
		{"theora ogg", nonAudioOgg},
		{"8-channel wav", badWAV},
		{"spoofed wav byterate", spoofByteRateWAV},
		{"mp4 without moov", noMoovMP4},
		{"fake id3 html", fakeID3},
		{"bad ebml", []byte{0x1a, 0x45, 0xdf, 0xa3, 0x01, 0x02, 0x03, 0x04, 'm', 'k', 'v', 'x', 0, 0, 0, 0}},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			if probe, err := SniffAudio(bytes.NewReader(tc.data), int64(len(tc.data))); err == nil {
				t.Fatalf("SniffAudio(%s) unexpectedly succeeded: %+v", tc.name, probe)
			}
		})
	}
}

func FuzzSniffAudio(f *testing.F) {
	f.Add(buildValidWAV(16000, 1, 16, 320))
	f.Add(buildValidFLAC(16000, 1, 16000))
	f.Add(buildValidMP4(1000, 2000))
	f.Add(buildValidMP3WithID3())
	f.Add(buildValidWebM())
	f.Fuzz(func(_ *testing.T, data []byte) {
		_, _ = SniffAudio(bytes.NewReader(data), int64(len(data)))
	})
}
