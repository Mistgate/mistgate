package submirror

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hpke"
	"crypto/rand"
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
	// BaseHeader is the inner header of every sealed answer with the current base of the panel. A device that enrolled before the
	// panel's address moved, or on the previous address, holds the older one, so a difference alone is no other panel. The key and the mirrors are only the word
	// of the panel that named them, and a hostile one can name those of another panel; this says which one answered.
	BaseHeader = "Mistgate-Base"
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
type ClientKey struct {
	key    hpke.PrivateKey
	public string
}

// NewClientKey makes the key of a secret of 32 bytes, vault.Derive(ClientKeyLabel).
func NewClientKey(secret []byte) *ClientKey {
	k, err := ecdh.X25519().NewPrivateKey(secret)
	if err != nil { // only for another length
		panic(err)
	}
	key, err := hpke.NewDHKEMPrivateKey(k)
	if err != nil { // only for another curve
		panic(err)
	}
	return &ClientKey{key: key, public: base64.RawURLEncoding.EncodeToString(k.PublicKey().Bytes())}
}

// Public is the public half as sync names it.
func (k *ClientKey) Public() string { return k.public }

// ClientRequest is an opened request.
type ClientRequest struct {
	ID     string // the enc: a request sent again has the same one, and the ciphertext opens with no other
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
	to, err := hpke.NewRecipient(raw[:clientEnc], k.key, hpke.HKDFSHA256(), hpke.AES256GCM(), []byte(clientInfo))
	if err != nil {
		return nil, ErrInvalid
	}
	plain, err := to.Open(nil, raw[clientEnc:])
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
	q := &ClientRequest{ID: base64.RawURLEncoding.EncodeToString(raw[:clientEnc]), Time: in.Time, Key: in.Key, Header: http.Header{}}
	for name, value := range in.Headers {
		if v, ok := value.(string); ok && slices.Contains(clientHeaders, http.CanonicalHeaderKey(name)) && !strings.ContainsFunc(v, unicode.IsControl) {
			q.Header.Set(name, v)
		}
	}
	if q.answer, err = to.Export(clientExport, 32); err != nil {
		return nil, ErrInvalid
	}
	return q, nil
}

// Seal seals the answer to q: of its headers, those the client reads.
func (q *ClientRequest) Seal(status int, header http.Header, body []byte) ([]byte, error) {
	head := struct {
		Status  int               `json:"status"`
		Headers map[string]string `json:"headers"`
	}{status, map[string]string{}}
	for _, name := range []string{"Etag", "Retry-After", BaseHeader} {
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

	block, err := aes.NewCipher(q.answer)
	if err != nil {
		return nil, ErrInvalid
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, ErrInvalid
	}
	nonce := make([]byte, nonceSize, nonceSize+len(inside)+tagSize)
	_, _ = rand.Read(nonce) // never fails
	return aead.Seal(nonce, nonce, inside, nil), nil
}
