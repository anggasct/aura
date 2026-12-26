package backupcrypto

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/anggasct/aura/internal/platform/fault"
)

func TestBIP39WordListIntegrity(t *testing.T) {
	words := WordList()
	if len(words) != WordListSize {
		t.Fatalf("len(WordList()) = %d, want %d", len(words), WordListSize)
	}
	sum := sha256.Sum256([]byte(rawEnglishWordList))
	const wantSHA256 = "2f5eed53a4727b4bf8880d8f3f199efc90e58503646d9ff8eff3a2ed3b24dbda"
	if got := hex.EncodeToString(sum[:]); got != wantSHA256 {
		t.Fatalf("wordlist sha256 = %s, want %s", got, wantSHA256)
	}
	seenPrefix := make(map[string]string, len(words))
	for _, w := range words {
		prefix := w
		if len(prefix) > UniquePrefixSize {
			prefix = prefix[:UniquePrefixSize]
		}
		if prev, exists := seenPrefix[prefix]; exists {
			t.Fatalf("duplicate 4-letter prefix %q for %q and %q", prefix, prev, w)
		}
		seenPrefix[prefix] = w
		resolved, ok := ResolveUniquePrefix(prefix)
		if !ok || resolved != w {
			t.Fatalf("ResolveUniquePrefix(%q) = (%q, %v), want (%q, true)", prefix, resolved, ok, w)
		}
	}
}

func TestWordNormalizationAndGeneration(t *testing.T) {
	generated, err := GenerateWords()
	if err != nil {
		t.Fatalf("GenerateWords: %v", err)
	}
	if len(generated) != RecoveryWordLen {
		t.Fatalf("len(generated) = %d, want %d", len(generated), RecoveryWordLen)
	}
	mixed := make([]string, len(generated))
	for i, w := range generated {
		mixed[i] = "  " + strings.ToUpper(w) + "\t"
	}
	canonA, err := CanonicalWords(generated)
	if err != nil {
		t.Fatalf("CanonicalWords(generated): %v", err)
	}
	canonB, err := CanonicalWords(mixed)
	if err != nil {
		t.Fatalf("CanonicalWords(mixed): %v", err)
	}
	if canonA != canonB {
		t.Fatalf("CanonicalWords mismatch: %q vs %q", canonA, canonB)
	}
	if _, err := NormalizeWords([]string{"abandon", "ability"}); !fault.HasCode(err, ErrorCodeInvalidWord) {
		t.Fatalf("short word list error = %v, want ErrorCodeInvalidWord", err)
	}
	bad := append([]string(nil), generated...)
	bad[3] = "notawordxyz"
	if _, err := NormalizeWords(bad); !fault.HasCode(err, ErrorCodeInvalidWord) {
		t.Fatalf("unknown word error = %v, want ErrorCodeInvalidWord", err)
	}
}

func TestDeriveDeterministicVectorsAndZeroing(t *testing.T) {
	words := []string{"abandon", "ability", "able", "about", "above", "absent", "absorb", "abstract"}
	salt := bytes.Repeat([]byte{0x42}, SaltSize)
	params := DefaultArgon2Params()

	keys1, err := DeriveFromWords(t.Context(), words, salt, params)
	if err != nil {
		t.Fatalf("DeriveFromWords 1: %v", err)
	}
	keys2, err := DeriveFromWords(t.Context(), []string{"ABANDON", " ability ", "able", "about", "above", "absent", "absorb", "abstract"}, salt, params)
	if err != nil {
		t.Fatalf("DeriveFromWords 2: %v", err)
	}
	if !bytes.Equal(keys1.X25519Priv, keys2.X25519Priv) {
		t.Fatalf("X25519Priv not deterministic")
	}
	if !bytes.Equal(keys1.X25519Pub, keys2.X25519Pub) {
		t.Fatalf("X25519Pub not deterministic")
	}
	if !bytes.Equal(keys1.BlobNameKey, keys2.BlobNameKey) {
		t.Fatalf("BlobNameKey not deterministic")
	}
	ok, err := VerifyWords(t.Context(), words, salt, params, keys1.X25519Pub)
	if err != nil || !ok {
		t.Fatalf("VerifyWords(correct) = (%v, %v), want (true, nil)", ok, err)
	}
	wrong := append([]string(nil), words...)
	wrong[7] = "zoo"
	ok, err = VerifyWords(t.Context(), wrong, salt, params, keys1.X25519Pub)
	if err != nil || ok {
		t.Fatalf("VerifyWords(wrong) = (%v, %v), want (false, nil)", ok, err)
	}

	privRef := keys1.X25519Priv
	blobRef := keys1.BlobNameKey
	keys1.Zero()
	for i, b := range privRef {
		if b != 0 {
			t.Fatalf("X25519Priv[%d] not zeroed", i)
		}
	}
	for i, b := range blobRef {
		if b != 0 {
			t.Fatalf("BlobNameKey[%d] not zeroed", i)
		}
	}
	keys2.Zero()
}

func TestEnvelopeRoundTripAndTamperRejection(t *testing.T) {
	words := []string{"abandon", "ability", "able", "about", "above", "absent", "absorb", "abstract"}
	salt, err := GenerateSalt()
	if err != nil {
		t.Fatalf("GenerateSalt: %v", err)
	}
	params := Argon2Params{MemoryKiB: 8192, Time: 1, Threads: 1}
	keys, err := DeriveFromWords(t.Context(), words, salt, params)
	if err != nil {
		t.Fatalf("DeriveFromWords: %v", err)
	}
	defer keys.Zero()

	sizes := []int{0, 1, 17, DefaultChunkSize - 1, DefaultChunkSize, DefaultChunkSize + 1, DefaultChunkSize*3 + 123}
	for _, sz := range sizes {
		plain := bytes.Repeat([]byte{byte(sz%251 + 1)}, sz)
		sealed, hdr, err := SealEnvelope(bytes.NewReader(plain), SealOptions{
			RecipientX25519Pub: keys.X25519Pub,
			Salt:               salt,
			Params:             params,
		})
		if err != nil {
			t.Fatalf("SealEnvelope(size=%d): %v", sz, err)
		}
		if hdr.Version != EnvelopeVersion || hdr.AEAD != EnvelopeAEAD || hdr.ChunkSize != DefaultChunkSize {
			t.Fatalf("unexpected header: %+v", hdr)
		}

		var out bytes.Buffer
		if _, err := OpenEnvelopeWithWords(t.Context(), bytes.NewReader(sealed), &out, words); err != nil {
			t.Fatalf("OpenEnvelopeWithWords(size=%d): %v", sz, err)
		}
		if !bytes.Equal(out.Bytes(), plain) {
			t.Fatalf("decrypted mismatch for size=%d", sz)
		}
	}

	plain := bytes.Repeat([]byte("secret-backup-payload-"), 4000)
	sealed, _, err := SealEnvelope(bytes.NewReader(plain), SealOptions{
		RecipientX25519Pub: keys.X25519Pub,
		Salt:               salt,
		Params:             params,
	})
	if err != nil {
		t.Fatalf("SealEnvelope: %v", err)
	}

	wrongWords := []string{"zoo", "ability", "able", "about", "above", "absent", "absorb", "abstract"}
	var wrongOut bytes.Buffer
	if _, err := OpenEnvelopeWithWords(t.Context(), bytes.NewReader(sealed), &wrongOut, wrongWords); !fault.HasCode(err, ErrorCodeDecryptFailed) {
		t.Fatalf("wrong words error = %v, want ErrorCodeDecryptFailed", err)
	}

	tamperPositions := []int{0, 10, len(sealed) / 2, len(sealed) - 1}
	for _, pos := range tamperPositions {
		corrupt := append([]byte(nil), sealed...)
		corrupt[pos] ^= 0x01
		var badOut bytes.Buffer
		if _, err := OpenEnvelopeWithWords(t.Context(), bytes.NewReader(corrupt), &badOut, words); err == nil {
			t.Fatalf("tamper at byte %d was not rejected", pos)
		}
	}

	truncated := sealed[:len(sealed)-5]
	var truncOut bytes.Buffer
	if _, err := OpenEnvelopeWithWords(t.Context(), bytes.NewReader(truncated), &truncOut, words); err == nil {
		t.Fatalf("truncated envelope was not rejected")
	}
}

func TestEnvelopeToFileAndPerBlobEncryption(t *testing.T) {
	words := []string{"abandon", "ability", "able", "about", "above", "absent", "absorb", "abstract"}
	salt, err := GenerateSalt()
	if err != nil {
		t.Fatalf("GenerateSalt: %v", err)
	}
	params := Argon2Params{MemoryKiB: 8192, Time: 1, Threads: 1}
	keys, err := DeriveFromWords(t.Context(), words, salt, params)
	if err != nil {
		t.Fatalf("DeriveFromWords: %v", err)
	}
	defer keys.Zero()

	payload := bytes.Repeat([]byte("aura-envelope-file-test-"), 3000)
	dest := filepath.Join(t.TempDir(), "test.aurabackup")
	hdr, err := SealEnvelopeToFile(dest, bytes.NewReader(payload), SealOptions{
		RecipientX25519Pub: keys.X25519Pub,
		Salt:               salt,
		Params:             params,
	})
	if err != nil {
		t.Fatalf("SealEnvelopeToFile: %v", err)
	}
	if hdr.CiphertextSHA256 == "" {
		t.Fatalf("missing ciphertext_sha256")
	}

	blobData := bytes.Repeat([]byte("blob-content-1234"), 5000)
	sum := sha256.Sum256(blobData)
	plainSHA := hex.EncodeToString(sum[:])

	var encBlob bytes.Buffer
	entry, err := EncryptBlob(bytes.NewReader(blobData), &encBlob, keys.BlobNameKey, plainSHA)
	if err != nil {
		t.Fatalf("EncryptBlob: %v", err)
	}
	wantEncName, err := EncryptedBlobName(keys.BlobNameKey, plainSHA)
	if err != nil {
		t.Fatalf("EncryptedBlobName: %v", err)
	}
	if entry.EncName != wantEncName {
		t.Fatalf("entry.EncName = %q, want %q", entry.EncName, wantEncName)
	}

	var decBlob bytes.Buffer
	if err := DecryptBlob(bytes.NewReader(encBlob.Bytes()), &decBlob, &entry); err != nil {
		t.Fatalf("DecryptBlob: %v", err)
	}
	if !bytes.Equal(decBlob.Bytes(), blobData) {
		t.Fatalf("decrypted blob mismatch")
	}

	corruptBlob := append([]byte(nil), encBlob.Bytes()...)
	corruptBlob[len(corruptBlob)-1] ^= 0xFF
	var badDec bytes.Buffer
	if err := DecryptBlob(bytes.NewReader(corruptBlob), &badDec, &entry); !fault.HasCode(err, ErrorCodeTampered) {
		t.Fatalf("tampered blob error = %v, want ErrorCodeTampered", err)
	}
}

func TestArgon2ConcurrencyLimiterCapsAtTwo(t *testing.T) {
	limiter := NewDerivationLimiter(MaxConcurrentArgon2)
	rel1, ok1 := limiter.TryAcquire()
	rel2, ok2 := limiter.TryAcquire()
	if !ok1 || !ok2 {
		t.Fatalf("first two acquisitions must succeed")
	}
	defer rel1()
	defer rel2()

	words := []string{"abandon", "ability", "able", "about", "above", "absent", "absorb", "abstract"}
	salt := bytes.Repeat([]byte{0x11}, SaltSize)
	_, err := DeriveFromWordsWithLimiter(t.Context(), limiter, words, salt, Argon2Params{MemoryKiB: 8192, Time: 1, Threads: 1})
	if !fault.HasCode(err, ErrorCodeBusy) {
		t.Fatalf("3rd concurrent derivation error = %v, want ErrorCodeBusy", err)
	}

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		rel1()
	}()
	wg.Wait()
	keys, err := DeriveFromWordsWithLimiter(t.Context(), limiter, words, salt, Argon2Params{MemoryKiB: 8192, Time: 1, Threads: 1})
	if err != nil {
		t.Fatalf("derivation after release failed: %v", err)
	}
	keys.Zero()
}

func TestNilDerivationLimiterFailsClosedAndHeaderParamsBoundInWrapAAD(t *testing.T) {
	var nilLimiter *DerivationLimiter
	if rel, ok := nilLimiter.TryAcquire(); ok || rel != nil {
		t.Fatalf("nil DerivationLimiter must fail closed, got (relNonNil=%t, ok=%t)", rel != nil, ok)
	}

	words := []string{"abandon", "ability", "able", "about", "above", "absent", "absorb", "abstract"}
	salt := bytes.Repeat([]byte{0x22}, SaltSize)
	params := Argon2Params{MemoryKiB: 8192, Time: 1, Threads: 1}
	keys, err := DeriveFromWords(t.Context(), words, salt, params)
	if err != nil {
		t.Fatalf("DeriveFromWords: %v", err)
	}
	defer keys.Zero()

	raw, _, err := SealEnvelope(bytes.NewReader([]byte("secret payload")), SealOptions{
		RecipientX25519Pub: keys.X25519Pub,
		Salt:               salt,
		Params:             params,
		ChunkSize:          64 * 1024,
	})
	if err != nil {
		t.Fatalf("SealEnvelope: %v", err)
	}

	hdrLen := binary.BigEndian.Uint32(raw[4:8])
	var hdr EnvelopeHeader
	if err := json.Unmarshal(raw[8:8+hdrLen], &hdr); err != nil {
		t.Fatalf("unmarshal header: %v", err)
	}
	hdr.Argon2Params.Time = 2
	tamperedHdr, err := json.Marshal(&hdr)
	if err != nil {
		t.Fatalf("marshal tampered header: %v", err)
	}
	var tampered bytes.Buffer
	tampered.Write(raw[:4])
	var lenBuf [4]byte
	tamperedLen, err := checkedUint32(len(tamperedHdr))
	if err != nil {
		t.Fatalf("checkedUint32: %v", err)
	}
	binary.BigEndian.PutUint32(lenBuf[:], tamperedLen)
	tampered.Write(lenBuf[:])
	tampered.Write(tamperedHdr)
	tampered.Write(raw[8+hdrLen:])

	var out bytes.Buffer
	if _, err := OpenEnvelopeWithPrivateKey(bytes.NewReader(tampered.Bytes()), &out, keys.X25519Priv); !fault.HasCode(err, ErrorCodeTampered) {
		t.Fatalf("tampered header argon2_params error = %v, want ErrorCodeTampered", err)
	}
}
