package submirror

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/binary"
)

// The recipient of HPKE (RFC 9180) in base mode, for one suite and the first message: DHKEM(X25519, HKDF-SHA256), HKDF-SHA256,
// AES-256-GCM. crypto/hpke does the same and is what the tests compare with, but with all its suites the sealed sync takes 104 KiB of
// the public Worker instead of 53, and the Worker had 120 left.

// The suites of the derivations: that of the KEM and that of all three algorithms.
const (
	hpkeKEM   = "KEM\x00\x20"
	hpkeSuite = "HPKE\x00\x20\x00\x01\x00\x02"
)

// labeledExtract is LabeledExtract of section 4.
func labeledExtract(suite string, salt []byte, label string, secret []byte) []byte {
	prk, err := hkdf.Extract(sha256.New, append([]byte("HPKE-v1"+suite+label), secret...), salt)
	if err != nil { // only for a short secret in FIPS mode, which has no X25519 either
		panic(err)
	}
	return prk
}

// labeledExpand is LabeledExpand of section 4.
func labeledExpand(suite string, prk []byte, label, info string, size int) []byte {
	length := string(binary.BigEndian.AppendUint16(nil, uint16(size)))
	key, err := hkdf.Expand(sha256.New, prk, length+"HPKE-v1"+suite+label+info, size)
	if err != nil { // only for a length over 255 hashes
		panic(err)
	}
	return key
}

type hpkeContext struct {
	aead            cipher.AEAD
	nonce, exporter []byte
}

// hpkeReceive is SetupBaseR of section 5.1.1: Decap of section 4.1, then the key schedule of section 5.1.
func hpkeReceive(key *ecdh.PrivateKey, enc, info []byte) (*hpkeContext, error) {
	from, err := ecdh.X25519().NewPublicKey(enc)
	if err != nil {
		return nil, err
	}
	dh, err := key.ECDH(from) // refuses the points that make it zero, section 7.1.4
	if err != nil {
		return nil, err
	}
	kemContext := string(enc) + string(key.PublicKey().Bytes())
	shared := labeledExpand(hpkeKEM, labeledExtract(hpkeKEM, nil, "eae_prk", dh), "shared_secret", kemContext, 32)

	context := "\x00" + // base mode: no key shared in advance, and no id of one
		string(labeledExtract(hpkeSuite, nil, "psk_id_hash", nil)) +
		string(labeledExtract(hpkeSuite, nil, "info_hash", info))
	secret := labeledExtract(hpkeSuite, shared, "secret", nil)
	aead, err := newGCM(labeledExpand(hpkeSuite, secret, "key", context, 32))
	if err != nil {
		return nil, err
	}
	return &hpkeContext{aead, labeledExpand(hpkeSuite, secret, "base_nonce", context, nonceSize), labeledExpand(hpkeSuite, secret, "exp", context, 32)}, nil
}

// open opens the first message, whose nonce is the base nonce itself.
func (c *hpkeContext) open(aad, sealed []byte) ([]byte, error) {
	return c.aead.Open(nil, c.nonce, sealed, aad)
}

// export is Context.Export of section 5.3.
func (c *hpkeContext) export(context string, size int) []byte {
	return labeledExpand(hpkeSuite, c.exporter, "sec", context, size)
}

func newGCM(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}
