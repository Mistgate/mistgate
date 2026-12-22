// Package submirror is the format of what a subscription mirror keeps (ADR 0020): a snapshot, which is one answer of the
// panel to one device, sealed with the subscription token, and a tombstone, which revokes snapshots. The panel signs
// both, so a mirror checks a record without knowing the token.
//
// A record, integers big endian:
//
//	magic    4   "MGM1"
//	kind     1   1 snapshot, 2 tombstone
//	format   1   0 any (tombstone only), 1 list, 2 mihomo, 3 xray-json, 4 sing-box, 5 client-sync
//	id       32  SHA-256("mg-mirror-id\x00" || token)
//	device   16  HMAC-SHA256(device key, HWID), its first 16 bytes; zero = any (tombstone only)
//	seq      8   grows over the whole panel, never 0
//	issued   8   unix seconds
//	expires  8   unix seconds, at most MaxLifetime after issued
//	sealed   n   snapshot: 12-byte nonce || AES-256-GCM(seal key, plaintext, additional data = the 78 bytes above)
//	sig      64  Ed25519("mg-mirror-sig\x00" || everything above)
//
// The seal key and the device key are HKDF-SHA256(token, no salt) with info "mg-mirror-seal" and "mg-mirror-device".
// The plaintext is gzip(uint32 length of the header JSON || header JSON || body).
//
// A reader that asked for one view must also compare Format, Device and Seq with what it expects: the signature proves
// that the panel made the record, not that it is the one asked for or the newest.
package submirror

import (
	"bytes"
	"compress/gzip"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"
)

const (
	MaxLifetime    = 90 * 24 * time.Hour
	MaxRecordBytes = 1 << 20
	maxAnswerBytes = 8 << 20

	headerSize = 78
	sigSize    = ed25519.SignatureSize
	nonceSize  = 12
	tagSize    = 16

	kindSnapshot  = 1
	kindTombstone = 2

	idDomain  = "mg-mirror-id\x00"
	sigDomain = "mg-mirror-sig\x00"
)

// Errors do not include tokens, device identifiers or subscription content.
var (
	ErrInvalid   = errors.New("invalid mirror record")
	ErrTooLarge  = errors.New("subscription answer too large for a mirror")
	ErrSignature = errors.New("invalid mirror signature")
	ErrExpired   = errors.New("mirror record expired")
	ErrToken     = errors.New("mirror record could not be opened")
)

// ID finds the records of one subscription token without revealing it.
type ID [32]byte

// Device identifies a device. Its zero value means any device in a tombstone.
type Device [16]byte

// Format is the kind of answer a snapshot holds. AnyFormat is for tombstones.
type Format uint8

const (
	AnyFormat Format = iota
	FormatList
	FormatMihomo
	FormatXrayJSON
	FormatSingBox
	FormatClientSync
)

// IDOf returns the public lookup ID for a subscription token.
func IDOf(token string) ID {
	h := sha256.New()
	h.Write([]byte(idDomain))
	h.Write([]byte(token))
	var id ID
	copy(id[:], h.Sum(nil))
	return id
}

// DeviceOf returns the token-specific tag for an HWID, including an empty HWID.
func DeviceOf(token, hwid string) Device {
	key, err := hkdf.Key(sha256.New, []byte(token), nil, "mg-mirror-device", 32)
	if err != nil {
		// The fixed HKDF output length is valid for SHA-256.
		panic("submirror: invalid device key length")
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(hwid))
	var device Device
	copy(device[:], mac.Sum(nil))
	return device
}

// Answer is what the panel answered an app with.
type Answer struct {
	Header http.Header
	Body   []byte
}

// Record is a verified record. Verify is the only way to obtain its sealed data.
type Record struct {
	ID        ID
	Format    Format
	Device    Device
	Seq       uint64
	Issued    time.Time
	Expires   time.Time
	Tombstone bool
	raw       []byte
}

// validateHeader applies the same layout and lifetime rules to new and received records.
func validateHeader(raw []byte) error {
	if len(raw) < headerSize+sigSize || len(raw) > MaxRecordBytes {
		return ErrInvalid
	}
	if string(raw[:4]) != "MGM1" {
		return ErrInvalid
	}

	kind := raw[4]
	format := Format(raw[5])
	var device Device
	copy(device[:], raw[38:54])
	sealedLen := len(raw) - headerSize - sigSize

	switch kind {
	case kindSnapshot:
		if format < FormatList || format > FormatClientSync || device == (Device{}) ||
			sealedLen < nonceSize+tagSize {
			return ErrInvalid
		}
	case kindTombstone:
		if format != AnyFormat || sealedLen != 0 {
			return ErrInvalid
		}
	default:
		return ErrInvalid
	}

	seq := binary.BigEndian.Uint64(raw[54:62])
	issued := int64(binary.BigEndian.Uint64(raw[62:70]))
	expires := int64(binary.BigEndian.Uint64(raw[70:78]))
	if seq == 0 || issued < 0 || expires < 0 || expires <= issued ||
		expires-issued > int64(MaxLifetime/time.Second) {
		return ErrInvalid
	}
	return nil
}

func putHeader(raw []byte, kind byte, format Format, id ID, device Device, seq uint64, issued, expires int64) {
	copy(raw[:4], "MGM1")
	raw[4] = kind
	raw[5] = byte(format)
	copy(raw[6:38], id[:])
	copy(raw[38:54], device[:])
	binary.BigEndian.PutUint64(raw[54:62], seq)
	binary.BigEndian.PutUint64(raw[62:70], uint64(issued))
	binary.BigEndian.PutUint64(raw[70:78], uint64(expires))
}

func signatureMessage(raw []byte) []byte {
	message := make([]byte, 0, len(sigDomain)+len(raw))
	message = append(message, sigDomain...)
	return append(message, raw...)
}

func sealCipher(token string) (cipher.AEAD, error) {
	key, err := hkdf.Key(sha256.New, []byte(token), nil, "mg-mirror-seal", 32)
	if err != nil {
		return nil, ErrInvalid
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, ErrInvalid
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, ErrInvalid
	}
	return aead, nil
}

// NewSnapshot encodes, seals and signs an answer.
func NewSnapshot(key ed25519.PrivateKey, token, hwid string, format Format, seq uint64, issued, expires time.Time, a Answer) ([]byte, error) {
	if len(key) != ed25519.PrivateKeySize || token == "" {
		return nil, ErrInvalid
	}
	headerJSON, err := json.Marshal(a.Header)
	if err != nil {
		return nil, ErrInvalid
	}
	if 4+len(headerJSON)+len(a.Body) > maxAnswerBytes {
		return nil, ErrTooLarge
	}

	header := make([]byte, headerSize)
	putHeader(header, kindSnapshot, format, IDOf(token), DeviceOf(token, hwid), seq, issued.Unix(), expires.Unix())
	// Include the minimum sealed length so the common validator can check the header.
	probe := make([]byte, headerSize+nonceSize+tagSize+sigSize)
	copy(probe, header)
	if err := validateHeader(probe); err != nil {
		return nil, err
	}

	compressed, err := pack(headerJSON, a.Body)
	if err != nil {
		return nil, err
	}
	if len(compressed) > MaxRecordBytes-headerSize-nonceSize-tagSize-sigSize {
		return nil, ErrTooLarge
	}

	aead, err := sealCipher(token)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, nonceSize)
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, ErrInvalid
	}
	raw := append(header, nonce...)
	raw = aead.Seal(raw, nonce, compressed, raw[:headerSize])
	raw = append(raw, ed25519.Sign(key, signatureMessage(raw))...)
	if err := validateHeader(raw); err != nil {
		return nil, err
	}
	return raw, nil
}

// pack is gzip(uint32 length of header || header || body).
func pack(header, body []byte) ([]byte, error) {
	var out bytes.Buffer
	zw := gzip.NewWriter(&out)
	var length [4]byte
	binary.BigEndian.PutUint32(length[:], uint32(len(header)))
	for _, part := range [][]byte{length[:], header, body} {
		if _, err := zw.Write(part); err != nil {
			return nil, ErrInvalid
		}
	}
	if err := zw.Close(); err != nil {
		return nil, ErrInvalid
	}
	return out.Bytes(), nil
}

// NewTombstone revokes an ID or one of its devices for the maximum lifetime.
func NewTombstone(key ed25519.PrivateKey, id ID, device Device, seq uint64, issued time.Time) ([]byte, error) {
	if len(key) != ed25519.PrivateKeySize {
		return nil, ErrInvalid
	}
	issuedUnix := issued.Unix()
	lifetime := int64(MaxLifetime / time.Second)
	if issuedUnix < 0 || issuedUnix > int64(^uint64(0)>>1)-lifetime {
		return nil, ErrInvalid
	}
	raw := make([]byte, headerSize, headerSize+sigSize)
	putHeader(raw, kindTombstone, AnyFormat, id, device, seq, issuedUnix, issuedUnix+lifetime)
	raw = append(raw, ed25519.Sign(key, signatureMessage(raw))...)
	if err := validateHeader(raw); err != nil {
		return nil, err
	}
	return raw, nil
}

// Verify checks a record's layout, signature and expiry, and keeps its own copy.
func Verify(pub ed25519.PublicKey, raw []byte, now time.Time) (Record, error) {
	if len(pub) != ed25519.PublicKeySize {
		return Record{}, ErrInvalid
	}
	if err := validateHeader(raw); err != nil {
		return Record{}, err
	}
	signed := raw[:len(raw)-sigSize]
	if !ed25519.Verify(pub, signatureMessage(signed), raw[len(raw)-sigSize:]) {
		return Record{}, ErrSignature
	}
	expires := time.Unix(int64(binary.BigEndian.Uint64(raw[70:78])), 0).UTC()
	if !now.Before(expires) {
		return Record{}, ErrExpired
	}
	var r Record
	copy(r.ID[:], raw[6:38])
	copy(r.Device[:], raw[38:54])
	r.Format = Format(raw[5])
	r.Seq = binary.BigEndian.Uint64(raw[54:62])
	r.Issued = time.Unix(int64(binary.BigEndian.Uint64(raw[62:70])), 0).UTC()
	r.Expires = expires
	r.Tombstone = raw[4] == kindTombstone
	r.raw = bytes.Clone(raw)
	return r, nil
}

// Open authenticates and unpacks a snapshot for its subscription token.
func (r Record) Open(token string) (Answer, error) {
	if len(r.raw) < headerSize+sigSize || r.raw[4] != kindSnapshot {
		return Answer{}, ErrInvalid
	}
	var id ID
	copy(id[:], r.raw[6:38])
	if token == "" || IDOf(token) != id {
		return Answer{}, ErrToken
	}
	sealed := r.raw[headerSize : len(r.raw)-sigSize]
	if len(sealed) < nonceSize+tagSize {
		return Answer{}, ErrToken
	}
	aead, err := sealCipher(token)
	if err != nil {
		return Answer{}, ErrToken
	}
	compressed, err := aead.Open(nil, sealed[:nonceSize], sealed[nonceSize:], r.raw[:headerSize])
	if err != nil {
		return Answer{}, ErrToken
	}
	zr, err := gzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		return Answer{}, ErrInvalid
	}
	plain, err := io.ReadAll(io.LimitReader(zr, maxAnswerBytes+1))
	closeErr := zr.Close()
	if err != nil || closeErr != nil || len(plain) > maxAnswerBytes || len(plain) < 4 {
		return Answer{}, ErrInvalid
	}
	headerLen := uint64(binary.BigEndian.Uint32(plain[:4]))
	if headerLen > uint64(len(plain)-4) {
		return Answer{}, ErrInvalid
	}
	end := 4 + int(headerLen)
	var header http.Header
	if err := json.Unmarshal(plain[4:end], &header); err != nil {
		return Answer{}, ErrInvalid
	}
	return Answer{Header: header, Body: plain[end:]}, nil
}

// Blocks reports whether r supersedes or revokes in. A mirror drops an arriving record that one it keeps blocks, and
// erases the snapshots that an accepted one blocks. A snapshot never blocks a tombstone.
func (r Record) Blocks(in Record) bool {
	if r.ID != in.ID || r.Seq < in.Seq {
		return false
	}
	if r.Tombstone {
		return r.Device == (Device{}) || r.Device == in.Device
	}
	return !in.Tombstone && r.Format == in.Format && r.Device == in.Device
}
