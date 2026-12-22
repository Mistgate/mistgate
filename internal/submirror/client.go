package submirror

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"unicode"
)

// The sealed sync: how the Mistgate client asks the panel through a mirror node that must read neither the device's key nor
// the answer (ADR 0020). Another repository implements it from the test vectors; its bytes are frozen, and another format
// gets another path and another field of sync.
//
//	request  enc 32 || ciphertext    HPKE base mode, X25519 + HKDF-SHA256 + AES-256-GCM, info clientInfo, no additional data
//	         inside: JSON {"time","key","headers"}, then spaces
//	answer   nonce 12 || AES-256-GCM(Export(clientExport, 32) of the same context), no additional data
//	         inside: uint32 length of the gzip || gzip || zeros up to a multiple of clientPad
//	         unpacked: uint32 length of the JSON || JSON {"status","headers"} || body

const (
	// ClientKeyLabel is the label of vault.Derive for the key the client seals its requests for. The apps keep the public half,
	// and another label cuts off everyone whose panel is blocked; 1 is the generation of the key.
	ClientKeyLabel = "mistgate client sealed/1"
	// ClientVersion is what a client says in "mirrors" of X-Mistgate-Caps when it knows this format.
	ClientVersion = "2"
	// MaxClientRequest is the largest sealed request.
	MaxClientRequest = 16 << 10

	clientInfo      = "mg-client-sealed/1"
	clientExport    = "mg-client-sealed/1 answer"
	clientEnc       = 32
	clientPad       = 1024
	maxClientAnswer = 4 << 20
)

// clientHeaders are the headers of a sync that a sealed request can carry; others are left out, and so is a value no HTTP server
// would have let in.
var clientHeaders = []string{"X-Mistgate-Caps", "If-None-Match", "User-Agent", "X-Ver-Os"}

// ClientKey opens the requests of the clients.
type ClientKey struct{ key *ecdh.PrivateKey }

// NewClientKey makes the key of a secret of 32 bytes, vault.Derive(ClientKeyLabel).
func NewClientKey(secret []byte) *ClientKey {
	k, err := ecdh.X25519().NewPrivateKey(secret)
	if err != nil { // only for another length
		panic(err)
	}
	return &ClientKey{k}
}

// Public is the public half as sync names it.
func (k *ClientKey) Public() string {
	return base64.RawURLEncoding.EncodeToString(k.key.PublicKey().Bytes())
}

// The names of the algorithms in the derivations of RFC 9180: DHKEM(X25519, HKDF-SHA256), then with HKDF-SHA256 and AES-256-GCM.
const (
	clientKEM   = "KEM\x00\x20"
	clientSuite = "HPKE\x00\x20\x00\x01\x00\x02"
)

// labeledExtract and labeledExpand are those of RFC 9180, section 4.
func labeledExtract(suite string, salt []byte, label string, secret []byte) []byte {
	prk, err := hkdf.Extract(sha256.New, append([]byte("HPKE-v1"+suite+label), secret...), salt)
	if err != nil { // only in FIPS mode
		panic(err)
	}
	return prk
}

func labeledExpand(suite string, prk []byte, label string, info []byte, size int) []byte {
	key, err := hkdf.Expand(sha256.New, prk, string(binary.BigEndian.AppendUint16(nil, uint16(size)))+"HPKE-v1"+suite+label+string(info), size)
	if err != nil { // only for a length over 255 hashes
		panic(err)
	}
	return key
}

// receive is the recipient of HPKE base mode for one message: the message, and the key exported for its answer. crypto/hpke does the
// same, but it links the NIST curves as well, and the public Worker has no room for them; the tests seal with crypto/hpke.
func (k *ClientKey) receive(enc, sealed []byte) (plain, answer []byte, err error) {
	from, err := ecdh.X25519().NewPublicKey(enc)
	if err != nil {
		return nil, nil, err
	}
	dh, err := k.key.ECDH(from) // refuses a point that makes the secret zero
	if err != nil {
		return nil, nil, err
	}
	both := append(from.Bytes(), k.key.PublicKey().Bytes()...)
	shared := labeledExpand(clientKEM, labeledExtract(clientKEM, nil, "eae_prk", dh), "shared_secret", both, 32)

	context := append([]byte{0}, labeledExtract(clientSuite, nil, "psk_id_hash", nil)...) // 0: base mode
	context = append(context, labeledExtract(clientSuite, nil, "info_hash", []byte(clientInfo))...)
	secret := labeledExtract(clientSuite, shared, "secret", nil)
	aead, err := newGCM(labeledExpand(clientSuite, secret, "key", context, 32))
	if err != nil {
		return nil, nil, err
	}
	plain, err = aead.Open(nil, labeledExpand(clientSuite, secret, "base_nonce", context, nonceSize), sealed, nil)
	if err != nil {
		return nil, nil, err
	}
	exporter := labeledExpand(clientSuite, secret, "exp", context, 32)
	return plain, labeledExpand(clientSuite, exporter, "sec", []byte(clientExport), 32), nil
}

func newGCM(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// ClientRequest is an opened request.
type ClientRequest struct {
	ID     string // of these very bytes: a request sent again has the same one
	Time   int64  // unix seconds by the client's clock
	Key    string // the device's key, as in a Bearer header; a secret
	Header http.Header
	answer []byte // the key of its answer
}

// Open opens a sealed request. The error says nothing of why it did not open.
func (k *ClientKey) Open(raw []byte) (*ClientRequest, error) {
	if len(raw) < clientEnc+tagSize || len(raw) > MaxClientRequest {
		return nil, ErrInvalid
	}
	plain, answer, err := k.receive(raw[:clientEnc], raw[clientEnc:])
	if err != nil {
		return nil, ErrInvalid
	}
	var in struct {
		Time    int64          `json:"time"`
		Key     string         `json:"key"`
		Headers map[string]any `json:"headers"` // any: a header of a later version may be no string
	}
	if json.Unmarshal(plain, &in) != nil {
		return nil, ErrInvalid
	}
	q := &ClientRequest{ID: base64.RawURLEncoding.EncodeToString(raw[:clientEnc]), Time: in.Time, Key: in.Key, Header: http.Header{}, answer: answer}
	for name, value := range in.Headers {
		if v, ok := value.(string); ok && slices.Contains(clientHeaders, http.CanonicalHeaderKey(name)) && !strings.ContainsFunc(v, unicode.IsControl) {
			q.Header.Set(name, v)
		}
	}
	return q, nil
}

// Seal seals the answer to q: of its headers, those the client reads.
func (q *ClientRequest) Seal(status int, header http.Header, body []byte) ([]byte, error) {
	head := struct {
		Status  int               `json:"status"`
		Headers map[string]string `json:"headers"`
	}{status, map[string]string{}}
	for _, name := range []string{"Etag", "Retry-After"} {
		if v := header.Get(name); v != "" {
			head.Headers[name] = v
		}
	}
	headJSON, err := json.Marshal(head)
	if err != nil {
		return nil, ErrInvalid
	}
	if 4+len(headJSON)+len(body) > maxClientAnswer {
		return nil, ErrTooLarge
	}
	packed, err := pack(headJSON, body)
	if err != nil {
		return nil, err
	}
	inside := make([]byte, (4+len(packed)+clientPad-1)/clientPad*clientPad)
	binary.BigEndian.PutUint32(inside, uint32(len(packed)))
	copy(inside[4:], packed)

	aead, err := newGCM(q.answer)
	if err != nil {
		return nil, ErrInvalid
	}
	nonce := make([]byte, nonceSize, nonceSize+len(inside)+tagSize)
	_, _ = rand.Read(nonce) // never fails
	return aead.Seal(nonce, nonce, inside, nil), nil
}
