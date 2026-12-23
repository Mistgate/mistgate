package submirror

import (
	"bytes"
	"compress/gzip"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hpke"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/mistgate/mistgate/internal/panel/vault"
)

// clientVectors are the examples the client is built from (made with Python, not with this code).
type clientVectors struct {
	Info             string
	ExportContext    string `json:"export_context"`
	PanelPrivateKey  string `json:"panel_private_key"`
	MirrorsKey       string `json:"mirrors_key"`
	DeviceKey        string `json:"device_key"`
	Enc              string
	AnswerKey        string `json:"answer_key"`
	RequestPlaintext string `json:"request_plaintext"`
	Request          string
	Answers          []struct {
		Name, Answer string
		Opens        bool
		Status       int
		Headers      map[string]string
		Body         string
	}
}

func unb64(t *testing.T, s string) []byte {
	t.Helper()
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func readClientVectors(t *testing.T) clientVectors {
	t.Helper()
	raw, err := os.ReadFile("testdata/client_vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var v clientVectors
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	if v.Info != clientInfo || v.ExportContext != clientExport || len(v.Answers) != 12 {
		t.Fatalf("vectors of another format: %q %q, %d answers", v.Info, v.ExportContext, len(v.Answers))
	}
	return v
}

type clientAnswer struct {
	Status  int
	Headers map[string]string
	body    string
}

// openClientAnswer is the client's side of Seal.
func openClientAnswer(key, sealed []byte) (a clientAnswer, err error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return a, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return a, err
	}
	if len(sealed) < 28 {
		return a, ErrInvalid
	}
	inside, err := aead.Open(nil, sealed[:12], sealed[12:], nil)
	if err != nil {
		return a, err
	}
	n := binary.BigEndian.Uint32(inside)
	if uint64(n) > uint64(len(inside)-4) {
		return a, ErrInvalid
	}
	zr, err := gzip.NewReader(bytes.NewReader(inside[4 : 4+n]))
	if err != nil {
		return a, err
	}
	plain, err := io.ReadAll(zr)
	if err != nil {
		return a, err
	}
	n = binary.BigEndian.Uint32(plain)
	if uint64(n) > uint64(len(plain)-4) {
		return a, ErrInvalid
	}
	a.body = string(plain[4+n:])
	return a, json.Unmarshal(plain[4:4+n], &a)
}

func TestClientVectors(t *testing.T) {
	v := readClientVectors(t)
	k := NewClientKey(unb64(t, v.PanelPrivateKey))
	if k.Public() != v.MirrorsKey {
		t.Fatalf("public key %s, want %s", k.Public(), v.MirrorsKey)
	}
	q, err := k.Open(unb64(t, v.Request))
	if err != nil {
		t.Fatal(err)
	}
	if q.ID != v.Enc || q.Time != 1782000000 || q.Key != v.DeviceKey || !bytes.Equal(q.answer, unb64(t, v.AnswerKey)) {
		t.Fatalf("opened %+v", q)
	}
	for name, want := range map[string]string{"X-Mistgate-Caps": "v=1; mirrors=2", "If-None-Match": `"e1"`, "User-Agent": "Mistgate/test", "X-Ver-Os": "15"} {
		if got := q.Header[name]; len(got) != 1 || got[0] != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	for _, c := range v.Answers {
		a, err := openClientAnswer(q.answer, unb64(t, c.Answer))
		if (err == nil) != c.Opens {
			t.Errorf("%s: %v, opens: %v", c.Name, err, c.Opens)
			continue
		}
		if !c.Opens {
			continue
		}
		if a.Status != c.Status || a.body != c.Body || !maps.Equal(a.Headers, c.Headers) {
			t.Errorf("%s: %+v", c.Name, a)
		}
		// What Seal makes of the same answer opens as it, and is as long.
		h := http.Header{"Content-Type": {"application/json"}}
		for name, value := range c.Headers {
			h.Set(name, value)
		}
		sealed, err := q.Seal(c.Status, h, []byte(c.Body))
		if err != nil {
			t.Fatal(err)
		}
		again, err := openClientAnswer(q.answer, sealed)
		if err != nil || again.Status != c.Status || again.body != c.Body || !maps.Equal(again.Headers, c.Headers) || len(sealed)%clientPad != nonceSize+tagSize {
			t.Errorf("%s sealed again, %d bytes: %+v, %v", c.Name, len(sealed), again, err)
		}
	}
}

// The key of an installed panel never changes: the apps keep its public half and have no other way to a blocked panel.
func TestClientKeyIsPinned(t *testing.T) {
	v, err := vault.New(make([]byte, vault.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	if got := NewClientKey(v.Derive(ClientKeyLabel)).Public(); got != "IAaavzDqXoDFNUUx6Jk5hXm-S6PzCiQPg3CyF2OdUTk" {
		t.Fatalf("the key of generation 1 became %s", got)
	}
}

// sealFor is the client's side of Open.
func sealFor(t *testing.T, public string, plain string) []byte {
	t.Helper()
	pub, err := ecdh.X25519().NewPublicKey(unb64(t, public))
	if err != nil {
		t.Fatal(err)
	}
	to, err := hpke.NewDHKEMPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	enc, s, err := hpke.NewSender(to, hpke.HKDFSHA256(), hpke.AES256GCM(), []byte(clientInfo))
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := s.Seal(nil, []byte(plain))
	if err != nil {
		t.Fatal(err)
	}
	return append(enc, sealed...)
}

func TestClientRequestOpen(t *testing.T) {
	k := NewClientKey(bytes.Repeat([]byte{7}, 32))
	good := sealFor(t, k.Public(), `{"time":5,"later":{},"key":"k","headers":{"x-mistgate-caps":"v=1","X-VER-OS":"11","Cookie":"c","Authorization":"a","If-None-Match":["e"],"User-Agent":"a\nb"}}   `)
	q, err := k.Open(good)
	if err != nil {
		t.Fatal(err)
	}
	if q.Time != 5 || q.Key != "k" || len(q.Header) != 2 || q.Header.Get("X-Mistgate-Caps") != "v=1" || q.Header.Get("X-Ver-OS") != "11" {
		t.Fatalf("opened %+v", q)
	}
	refused := map[string][]byte{
		"nothing":     nil,
		"short":       good[:47],
		"cut":         good[:len(good)-1],
		"short enc":   good[1:],
		"long enc":    slices.Insert(bytes.Clone(good), 32, 0),
		"enc only":    good[:32],
		"another key": sealFor(t, NewClientKey(bytes.Repeat([]byte{8}, 32)).Public(), `{}`),
		"no JSON":     sealFor(t, k.Public(), "hello"),
		"too large":   sealFor(t, k.Public(), "{}"+strings.Repeat(" ", MaxClientRequest)),
	}
	for i := range good {
		bad := bytes.Clone(good)
		bad[i] ^= 0x80 // of byte 31 too, where X25519 ignores it: the same request must not pass for another one
		refused[fmt.Sprintf("byte %d", i)] = bad
	}
	for _, point := range []string{ // of a small order: crypto/ecdh refuses them, and that is told no differently
		"0000000000000000000000000000000000000000000000000000000000000000",
		"0100000000000000000000000000000000000000000000000000000000000000",
		"e0eb7a7c3b41b8ae1656e3faf19fc46ada098deb9c32b1fd866205165f49b800",
		"5f9c95bca3508c24b1d0b1559c83ef5b04445cc4581c8e86d8224eddd09f1157",
		"ecffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f",
		"edffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f",
		"eeffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f",
	} {
		enc, err := hex.DecodeString(point)
		if err != nil || len(enc) != 32 {
			t.Fatal(point, err)
		}
		refused["point "+point] = append(enc, good[32:]...)
	}
	for name, raw := range refused { // all with the very same error: nothing says what was wrong
		if q, err := k.Open(raw); err != ErrInvalid || q != nil {
			t.Errorf("%s: %+v, %v", name, q, err)
		}
	}
	if _, err := k.Open(sealFor(t, k.Public(), "{}"+strings.Repeat(" ", MaxClientRequest-clientEnc-tagSize-2))); err != nil {
		t.Errorf("the largest: %v", err)
	}
	if _, err := q.Seal(200, nil, make([]byte, maxClientAnswer)); !errors.Is(err, ErrTooLarge) {
		t.Errorf("an answer too large: %v", err)
	}
}
