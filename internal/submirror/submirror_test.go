package submirror

import (
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"reflect"
	"testing"
	"time"
)

const (
	testToken = "subscription-token-for-tests"
	testHWID  = "device-hwid-for-tests"
	vectorHex = "4d474d310101f6381a7f8a453ef69c53440ba53c414adc012f978bc09e70be85aa63593bf419cbb6b1d4d66de4c10127f28d02d6c096000000000000002a000000006553f100000000006553ff10000102030405060708090a0b139c3be276f0f1e1c18350b2939ad31c4a293b1a99b928b6052089076b02e6ac39e7d55d806655f91df9f7c65e731639a61114211a1d2009e611596f54839f53e804063dd76730113383892d590655e798ca5b4587f433aff6e3591aebd2155116186aeeeef7c0485185000e299110fada1942dd54cb27f9369aaa4419d01892e480009ebb495bafa8409297eb03d6f1cd9f8f006cb316a08c5003b008"
)

var testIssued = time.Unix(1700000000, 0).UTC()

func testKey() ed25519.PrivateKey {
	seed := make([]byte, ed25519.SeedSize)
	for i := range seed {
		seed[i] = byte(i)
	}
	return ed25519.NewKeyFromSeed(seed)
}

func testSnapshot(t *testing.T, token, hwid string, seq uint64) []byte {
	t.Helper()
	raw, err := NewSnapshot(testKey(), token, hwid, FormatList, seq, testIssued, testIssued.Add(time.Hour), Answer{
		Header: http.Header{"Content-Type": {"text/plain"}, "X-Test": {"one", "two"}},
		Body:   []byte("a unique body marker"),
	})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func testVerify(t *testing.T, raw []byte) Record {
	t.Helper()
	r, err := Verify(testKey().Public().(ed25519.PublicKey), raw, testIssued)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func resign(raw []byte) {
	signed := raw[:len(raw)-sigSize]
	copy(raw[len(raw)-sigSize:], ed25519.Sign(testKey(), signatureMessage(signed)))
}

// fixedSnapshot independently assembles a record with a fixed nonce and gzip level.
// It is also used to make signed records containing malformed or oversized plaintext.
func fixedSnapshot(t *testing.T, token, hwid string, seq uint64, plain []byte) []byte {
	t.Helper()
	var compressed bytes.Buffer
	zw, err := gzip.NewWriterLevel(&compressed, gzip.NoCompression)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := zw.Write(plain); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	header := make([]byte, headerSize)
	putHeader(header, kindSnapshot, FormatList, IDOf(token), DeviceOf(token, hwid), seq,
		testIssued.Unix(), testIssued.Add(time.Hour).Unix())
	nonce := []byte{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11}
	aead, err := sealCipher(token)
	if err != nil {
		t.Fatal(err)
	}
	raw := append(header, nonce...)
	raw = aead.Seal(raw, nonce, compressed.Bytes(), raw[:headerSize])
	return append(raw, ed25519.Sign(testKey(), signatureMessage(raw))...)
}

func answerPlain(t *testing.T, a Answer) []byte {
	t.Helper()
	header, err := json.Marshal(a.Header)
	if err != nil {
		t.Fatal(err)
	}
	plain := make([]byte, 4, 4+len(header)+len(a.Body))
	binary.BigEndian.PutUint32(plain, uint32(len(header)))
	plain = append(plain, header...)
	return append(plain, a.Body...)
}

func TestRoundTrip(t *testing.T) {
	raw := testSnapshot(t, testToken, testHWID, 7)
	for _, secret := range []string{testToken, testHWID, "a unique body marker"} {
		if bytes.Contains(raw, []byte(secret)) {
			t.Fatal("record contains plaintext")
		}
	}
	r := testVerify(t, raw)
	if r.ID != IDOf(testToken) || r.Device != DeviceOf(testToken, testHWID) ||
		r.Format != FormatList || r.Seq != 7 || r.Tombstone ||
		!r.Issued.Equal(testIssued) || !r.Expires.Equal(testIssued.Add(time.Hour)) {
		t.Fatal("unexpected record fields")
	}
	if DeviceOf(testToken, "") == (Device{}) {
		t.Fatal("empty HWID has the wildcard device tag")
	}

	// Verify must retain a copy even if its caller reuses the input buffer.
	for i := range raw {
		raw[i] = 0
	}
	answer, err := r.Open(testToken)
	if err != nil {
		t.Fatal(err)
	}
	wantHeader := http.Header{"Content-Type": {"text/plain"}, "X-Test": {"one", "two"}}
	if !reflect.DeepEqual(answer.Header, wantHeader) || string(answer.Body) != "a unique body marker" {
		t.Fatal("answer did not round trip")
	}
}

func TestCorruptionAndTruncation(t *testing.T) {
	raw := testSnapshot(t, testToken, testHWID, 1)
	pub := testKey().Public().(ed25519.PublicKey)
	for i := range raw {
		changed := bytes.Clone(raw)
		changed[i] ^= 1
		if _, err := Verify(pub, changed, testIssued); err == nil {
			t.Fatalf("flipped byte %d was accepted", i)
		}
	}
	for n := 0; n < len(raw); n++ {
		if _, err := Verify(pub, raw[:n], testIssued); err == nil {
			t.Fatalf("truncation to %d bytes was accepted", n)
		}
	}
}

func TestKeysAndTombstone(t *testing.T) {
	raw := testSnapshot(t, testToken, testHWID, 1)
	otherSeed := bytes.Repeat([]byte{42}, ed25519.SeedSize)
	otherKey := ed25519.NewKeyFromSeed(otherSeed)
	if _, err := Verify(otherKey.Public().(ed25519.PublicKey), raw, testIssued); !errors.Is(err, ErrSignature) {
		t.Fatalf("wrong signing key: %v", err)
	}
	if _, err := Verify(ed25519.PublicKey{1}, raw, testIssued); !errors.Is(err, ErrInvalid) {
		t.Fatalf("short public key: %v", err)
	}
	if _, err := testVerify(t, raw).Open("wrong token"); !errors.Is(err, ErrToken) {
		t.Fatalf("wrong token: %v", err)
	}
	tombstone, err := NewTombstone(testKey(), IDOf(testToken), Device{}, 2, testIssued)
	if err != nil {
		t.Fatal(err)
	}
	r := testVerify(t, tombstone)
	if !r.Tombstone || r.Format != AnyFormat || r.Device != (Device{}) ||
		!r.Expires.Equal(testIssued.Add(MaxLifetime)) {
		t.Fatal("unexpected tombstone fields")
	}
	if _, err := r.Open(testToken); err == nil {
		t.Fatal("opened a tombstone")
	}
}

func TestSealedPartBoundToHeader(t *testing.T) {
	base := testSnapshot(t, testToken, testHWID, 1)
	for _, tc := range []struct {
		name string
		raw  []byte
	}{
		{"device", testSnapshot(t, testToken, "another-device", 1)},
		{"sequence", testSnapshot(t, testToken, testHWID, 2)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Keep the base header and replace its entire sealed part.
			raw := append([]byte{}, base[:headerSize]...)
			raw = append(raw, tc.raw[headerSize:len(tc.raw)-sigSize]...)
			raw = append(raw, make([]byte, sigSize)...)
			resign(raw)
			if _, err := testVerify(t, raw).Open(testToken); !errors.Is(err, ErrToken) {
				t.Fatalf("swapped seal: %v", err)
			}
		})
	}
}

func TestExpiryAndInvalidTimes(t *testing.T) {
	raw := testSnapshot(t, testToken, testHWID, 1)
	pub := testKey().Public().(ed25519.PublicKey)
	expires := testIssued.Add(time.Hour)
	if _, err := Verify(pub, raw, expires.Add(-time.Second)); err != nil {
		t.Fatalf("before expiry: %v", err)
	}
	if _, err := Verify(pub, raw, expires); !errors.Is(err, ErrExpired) {
		t.Fatalf("at expiry: %v", err)
	}
	if _, err := NewSnapshot(testKey(), testToken, testHWID, FormatList, 1,
		testIssued, testIssued.Add(MaxLifetime+time.Second), Answer{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("excessive lifetime: %v", err)
	}
	for _, tc := range []struct {
		name    string
		issued  int64
		expires int64
	}{
		{"negative", -1, 1},
		{"minimum", math.MinInt64, 1},
		{"maximum", 1, math.MaxInt64},
		{"both extremes", math.MinInt64, math.MaxInt64},
		{"reversed", 2, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			changed := bytes.Clone(raw)
			binary.BigEndian.PutUint64(changed[62:70], uint64(tc.issued))
			binary.BigEndian.PutUint64(changed[70:78], uint64(tc.expires))
			resign(changed)
			if _, err := Verify(pub, changed, testIssued); !errors.Is(err, ErrInvalid) {
				t.Fatalf("hostile times: %v", err)
			}
		})
	}
	changed := bytes.Clone(raw)
	changed[len(changed)-1] ^= 1
	if _, err := Verify(pub, changed, expires); !errors.Is(err, ErrSignature) {
		t.Fatalf("signature must be checked before expiry: %v", err)
	}
}

func TestBlocks(t *testing.T) {
	id := IDOf("person")
	otherID := IDOf("another person")
	device := DeviceOf("person", "one")
	otherDevice := DeviceOf("person", "two")
	snapshot := Record{ID: id, Device: device, Format: FormatList, Seq: 10}
	personTombstone := Record{ID: id, Seq: 10, Tombstone: true}
	deviceTombstone := Record{ID: id, Device: device, Seq: 10, Tombstone: true}

	tests := []struct {
		name string
		r    Record
		in   Record
		want bool
	}{
		{"older snapshot", Record{ID: id, Device: device, Format: FormatList, Seq: 9}, snapshot, false},
		{"equal snapshot", snapshot, snapshot, true},
		{"newer snapshot", Record{ID: id, Device: device, Format: FormatList, Seq: 11}, snapshot, true},
		{"other ID", snapshot, Record{ID: otherID, Device: device, Format: FormatList, Seq: 10}, false},
		{"other format", snapshot, Record{ID: id, Device: device, Format: FormatMihomo, Seq: 10}, false},
		{"other device", snapshot, Record{ID: id, Device: otherDevice, Format: FormatList, Seq: 10}, false},
		{"snapshot cannot block tombstone", snapshot, deviceTombstone, false},
		{"person tombstone covers snapshot", personTombstone, snapshot, true},
		{"person tombstone covers device tombstone", personTombstone, deviceTombstone, true},
		{"person tombstone covers person tombstone", personTombstone, personTombstone, true},
		{"device tombstone covers snapshot", deviceTombstone, snapshot, true},
		{"device tombstone covers itself", deviceTombstone, deviceTombstone, true},
		{"device tombstone does not cover other device", deviceTombstone,
			Record{ID: id, Device: otherDevice, Format: FormatList, Seq: 10}, false},
		{"device tombstone does not cover person", deviceTombstone, personTombstone, false},
		{"older tombstone", Record{ID: id, Seq: 9, Tombstone: true}, snapshot, false},
		{"other ID tombstone", Record{ID: otherID, Seq: 10, Tombstone: true}, snapshot, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.r.Blocks(tc.in); got != tc.want {
				t.Fatalf("Blocks = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestDecompressionLimit(t *testing.T) {
	// Compress normally here so the signed record remains below MaxRecordBytes.
	plain := make([]byte, maxAnswerBytes+1)
	copy(plain[4:], "{}")
	binary.BigEndian.PutUint32(plain[:4], 2)
	var compressed bytes.Buffer
	zw := gzip.NewWriter(&compressed)
	if _, err := zw.Write(plain); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	header := make([]byte, headerSize)
	putHeader(header, kindSnapshot, FormatList, IDOf(testToken), DeviceOf(testToken, testHWID),
		1, testIssued.Unix(), testIssued.Add(time.Hour).Unix())
	nonce := make([]byte, nonceSize)
	aead, err := sealCipher(testToken)
	if err != nil {
		t.Fatal(err)
	}
	raw := append(header, nonce...)
	raw = aead.Seal(raw, nonce, compressed.Bytes(), raw[:headerSize])
	raw = append(raw, ed25519.Sign(testKey(), signatureMessage(raw))...)
	if _, err := testVerify(t, raw).Open(testToken); !errors.Is(err, ErrInvalid) {
		t.Fatalf("oversized answer: %v", err)
	}
}

func TestInvalidHeaderJSONLength(t *testing.T) {
	plain := []byte{0, 0, 0, 10, '{', '}'}
	raw := fixedSnapshot(t, testToken, testHWID, 1, plain)
	if _, err := testVerify(t, raw).Open(testToken); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid header length: %v", err)
	}
}

func TestFixedVector(t *testing.T) {
	want := Answer{
		Header: http.Header{"Content-Type": {"text/plain"}},
		Body:   []byte("fixed vector body"),
	}
	built := fixedSnapshot(t, testToken, testHWID, 42, answerPlain(t, want))
	if got := hex.EncodeToString(built); got != vectorHex {
		t.Fatalf("fixed vector mismatch; replace vectorHex with:\n%s", got)
	}
	raw, err := hex.DecodeString(vectorHex)
	if err != nil {
		t.Fatal(err)
	}
	r := testVerify(t, raw)
	if r.ID != IDOf(testToken) || r.Device != DeviceOf(testToken, testHWID) ||
		r.Format != FormatList || r.Seq != 42 {
		t.Fatal("unexpected vector fields")
	}
	got, err := r.Open(testToken)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatal("unexpected vector answer")
	}
}
