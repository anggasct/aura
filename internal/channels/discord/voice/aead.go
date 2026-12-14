package voice

import (
	"crypto/cipher"
	"encoding/binary"
	"sync/atomic"

	"golang.org/x/crypto/chacha20poly1305"
)

const (
	TransportModeXChaCha20Poly1305RTPSize = "aead_xchacha20_poly1305_rtpsize"

	rtpMinHeaderBytes = 12
	rtpVersion2       = 2
	rtpPayloadOpus    = 0x78
	rtpNonceSuffixLen = 4
	rtpMaxPacketBytes = 4096
)

type RTPHeader struct {
	Version        uint8
	Padding        bool
	Extension      bool
	CSRCCount      uint8
	Marker         bool
	PayloadType    uint8
	Sequence       uint16
	Timestamp      uint32
	SSRC           uint32
	ExtensionWords uint16
	AADLength      int
}

func ParseRTPHeader(packet []byte) (RTPHeader, error) {
	if len(packet) < rtpMinHeaderBytes {
		return RTPHeader{}, errorf(ErrorCodeTransportFailed, "rtp packet shorter than header")
	}
	version := packet[0] >> 6
	if version != rtpVersion2 {
		return RTPHeader{}, errorf(ErrorCodeTransportFailed, "unsupported rtp version")
	}
	padding := packet[0]&0x20 != 0
	extension := packet[0]&0x10 != 0
	csrcCount := packet[0] & 0x0F
	marker := packet[1]&0x80 != 0
	payloadType := packet[1] & 0x7F
	seq := binary.BigEndian.Uint16(packet[2:4])
	ts := binary.BigEndian.Uint32(packet[4:8])
	ssrc := binary.BigEndian.Uint32(packet[8:12])

	aadLen := rtpMinHeaderBytes + int(csrcCount)*4
	var extWords uint16
	if extension {
		if len(packet) < aadLen+4 {
			return RTPHeader{}, errorf(ErrorCodeTransportFailed, "rtp extension preamble truncated")
		}
		extWords = binary.BigEndian.Uint16(packet[aadLen+2 : aadLen+4])
		aadLen += 4
	}
	if len(packet) < aadLen {
		return RTPHeader{}, errorf(ErrorCodeTransportFailed, "rtp header truncated")
	}
	return RTPHeader{
		Version:        version,
		Padding:        padding,
		Extension:      extension,
		CSRCCount:      csrcCount,
		Marker:         marker,
		PayloadType:    payloadType,
		Sequence:       seq,
		Timestamp:      ts,
		SSRC:           ssrc,
		ExtensionWords: extWords,
		AADLength:      aadLen,
	}, nil
}

func BuildRTPHeader(seq uint16, timestamp, ssrc uint32) []byte {
	hdr := make([]byte, rtpMinHeaderBytes)
	hdr[0] = 0x80
	hdr[1] = rtpPayloadOpus
	binary.BigEndian.PutUint16(hdr[2:4], seq)
	binary.BigEndian.PutUint32(hdr[4:8], timestamp)
	binary.BigEndian.PutUint32(hdr[8:12], ssrc)
	return hdr
}

type TransportCipher struct {
	aead    cipher.AEAD
	counter atomic.Uint32
}

func NewTransportCipher(secretKey []byte) (*TransportCipher, error) {
	if len(secretKey) != chacha20poly1305.KeySize {
		return nil, errorf(ErrorCodeTransportFailed, "transport secret key must be %d bytes", chacha20poly1305.KeySize)
	}
	aead, err := chacha20poly1305.NewX(secretKey)
	if err != nil {
		return nil, wrapf(ErrorCodeTransportFailed, err, "initialize transport cipher")
	}
	return &TransportCipher{aead: aead}, nil
}

func (c *TransportCipher) EncryptRTP(seq uint16, timestamp, ssrc uint32, plaintext []byte) ([]byte, error) {
	if c == nil || c.aead == nil {
		return nil, errorf(ErrorCodeTransportFailed, "transport cipher is not initialized")
	}
	if len(plaintext) > rtpMaxPacketBytes {
		return nil, errorf(ErrorCodeTransportFailed, "rtp payload exceeds maximum size")
	}
	hdr := BuildRTPHeader(seq, timestamp, ssrc)
	nonceVal := c.counter.Add(1)
	var nonce [chacha20poly1305.NonceSizeX]byte
	binary.BigEndian.PutUint32(nonce[0:4], nonceVal)
	out := make([]byte, len(hdr), len(hdr)+len(plaintext)+c.aead.Overhead()+rtpNonceSuffixLen)
	copy(out, hdr)
	out = c.aead.Seal(out, nonce[:], plaintext, hdr)
	out = binary.BigEndian.AppendUint32(out, nonceVal)
	return out, nil
}

func (c *TransportCipher) DecryptRTP(packet []byte) (RTPHeader, []byte, error) {
	if c == nil || c.aead == nil {
		return RTPHeader{}, nil, errorf(ErrorCodeTransportFailed, "transport cipher is not initialized")
	}
	if len(packet) > rtpMaxPacketBytes {
		return RTPHeader{}, nil, errorf(ErrorCodeTransportFailed, "rtp packet exceeds maximum size")
	}
	hdr, err := ParseRTPHeader(packet)
	if err != nil {
		return RTPHeader{}, nil, err
	}
	minTotal := hdr.AADLength + c.aead.Overhead() + rtpNonceSuffixLen
	if len(packet) < minTotal {
		return RTPHeader{}, nil, errorf(ErrorCodeTransportFailed, "encrypted rtp packet truncated")
	}
	aad := packet[:hdr.AADLength]
	ciphertext := packet[hdr.AADLength : len(packet)-rtpNonceSuffixLen]
	nonceSuffix := packet[len(packet)-rtpNonceSuffixLen:]

	var nonce [chacha20poly1305.NonceSizeX]byte
	copy(nonce[0:4], nonceSuffix)
	plaintext, err := c.aead.Open(nil, nonce[:], ciphertext, aad)
	if err != nil {
		return RTPHeader{}, nil, wrapf(ErrorCodeTransportFailed, err, "decrypt rtp packet")
	}
	if hdr.Extension {
		extBodyLen := int(hdr.ExtensionWords) * 4
		if extBodyLen > len(plaintext) {
			return RTPHeader{}, nil, errorf(ErrorCodeTransportFailed, "rtp extension body exceeds decrypted payload")
		}
		plaintext = plaintext[extBodyLen:]
	}
	if hdr.Padding {
		if len(plaintext) == 0 {
			return RTPHeader{}, nil, errorf(ErrorCodeTransportFailed, "empty padded rtp payload")
		}
		padLen := int(plaintext[len(plaintext)-1])
		if padLen == 0 || padLen > len(plaintext) {
			return RTPHeader{}, nil, errorf(ErrorCodeTransportFailed, "invalid rtp padding")
		}
		plaintext = plaintext[:len(plaintext)-padLen]
	}
	return hdr, plaintext, nil
}
