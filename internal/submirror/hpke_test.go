package submirror

import (
	"bytes"
	"crypto/ecdh"
	"crypto/hpke"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	mathrand "math/rand/v2"
	"testing"
)

func unhex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func randomBytes(n int) []byte {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return b
}

func newHPKEKey(t *testing.T) *ecdh.PrivateKey {
	t.Helper()
	k, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// hpkeSend is the sender of the standard library.
func hpkeSend(t *testing.T, to *ecdh.PublicKey, info, aad, plain []byte, context string) (enc, sealed, exported []byte) {
	t.Helper()
	pub, err := hpke.NewDHKEMPublicKey(to)
	if err != nil {
		t.Fatal(err)
	}
	enc, s, err := hpke.NewSender(pub, hpke.HKDFSHA256(), hpke.AES256GCM(), info)
	if err != nil {
		t.Fatal(err)
	}
	if sealed, err = s.Seal(aad, plain); err != nil {
		t.Fatal(err)
	}
	if exported, err = s.Export(context, 32); err != nil {
		t.Fatal(err)
	}
	return enc, sealed, exported
}

// The published vector of the suite: mode 0, KEM 0x0020, KDF 0x0001, AEAD 0x0002 in test-vectors.json of
// github.com/cfrg/draft-irtf-cfrg-hpke at 5f503c564da0, which RFC 9180 names as its test vectors.
func TestHPKEPublishedVector(t *testing.T) {
	key, err := ecdh.X25519().NewPrivateKey(unhex(t, "497b4502664cfea5d5af0b39934dac72242a74f8480451e1aee7d6a53320333d"))
	if err != nil {
		t.Fatal(err)
	}
	if got := hex.EncodeToString(key.PublicKey().Bytes()); got != "430f4b9859665145a6b1ba274024487bd66f03a2dd577d7753c68d7d7d00c00c" {
		t.Fatalf("pkRm = %s", got)
	}
	c, err := hpkeReceive(key, unhex(t, "6c93e09869df3402d7bf231bf540fadd35cd56be14f97178f0954db94b7fc256"), unhex(t, "4f6465206f6e2061204772656369616e2055726e"))
	if err != nil {
		t.Fatal(err)
	}
	if got := hex.EncodeToString(c.nonce); got != "151d9929e2449747889bc923" {
		t.Errorf("base_nonce = %s", got)
	}
	if got := hex.EncodeToString(c.exporter); got != "86017151bbff6a1940e8abae2ac9e0e7032e33df1eaaecc02ca6259b130d62df" {
		t.Errorf("exporter_secret = %s", got)
	}
	plain, err := c.open([]byte("Count-0"), unhex(t, "e5d84cd531cfb583096e7cfa9641bd3079cf3a91cda813c52deb5f512be9931980a41de125a925cdad859d5b7a"))
	if err != nil || string(plain) != "Beauty is truth, truth beauty" {
		t.Errorf("pt = %q, %v", plain, err)
	}
	for context, want := range map[string]string{
		"":            "ded6cffafaea6b812cbf3e241e88332adbc077aca81512914213810ee291770a",
		"\x00":        "04d3cb6cc116b28ffd22ad5bc276c60d31fec71ceb87ae24db811c64b7507339",
		"TestContext": "7c5ded445732c14fe09727d29b4251c0fd38455fe8440571e687f0886aac94d2",
	} {
		if got := hex.EncodeToString(c.export(context, 32)); got != want {
			t.Errorf("export %q = %s", context, got)
		}
	}
}

// What the standard library seals opens here, and nothing else does.
func TestHPKEAgainstTheStandardLibrary(t *testing.T) {
	flip := func(b []byte) []byte {
		b = bytes.Clone(b)
		b[mathrand.IntN(len(b))] ^= 1 << mathrand.IntN(8)
		return b
	}
	for i := range 300 {
		// Every size from nothing up, each on its own.
		info, aad, plain := randomBytes(mathrand.IntN(1+i)), randomBytes(mathrand.IntN(1+i)), randomBytes(mathrand.IntN(1+i*8))
		if i%10 == 0 {
			plain = nil
		}
		context := string(randomBytes(mathrand.IntN(64)))
		key := newHPKEKey(t)
		enc, sealed, exported := hpkeSend(t, key.PublicKey(), info, aad, plain, context)
		what := fmt.Sprintf("%d: key %x, enc %x, info %x, aad %x, sealed %x", i, key.Bytes(), enc, info, aad, sealed)
		c, err := hpkeReceive(key, enc, info)
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		if got, err := c.open(aad, sealed); err != nil || !bytes.Equal(got, plain) {
			t.Fatalf("%s: %x, %v", what, got, err)
		}
		if got := c.export(context, 32); !bytes.Equal(got, exported) {
			t.Fatalf("%s: exported %x", what, got)
		}
		for name, bad := range map[string]struct {
			key                    *ecdh.PrivateKey
			enc, info, aad, sealed []byte
		}{
			"another key":  {newHPKEKey(t), enc, info, aad, sealed},
			"enc":          {key, flip(enc), info, aad, sealed},
			"info":         {key, enc, flip(append(bytes.Clone(info), 0)), aad, sealed},
			"info longer":  {key, enc, append(bytes.Clone(info), 0), aad, sealed},
			"aad":          {key, enc, info, flip(append(bytes.Clone(aad), 0)), sealed},
			"aad longer":   {key, enc, info, append(bytes.Clone(aad), 0), sealed},
			"sealed":       {key, enc, info, aad, flip(sealed)},
			"sealed short": {key, enc, info, aad, sealed[:len(sealed)-1]},
			"enc short":    {key, enc[:31], info, aad, sealed},
			"enc long":     {key, append(bytes.Clone(enc), 0), info, aad, sealed},
		} {
			c, err := hpkeReceive(bad.key, bad.enc, bad.info)
			if err != nil {
				continue
			}
			if got, err := c.open(bad.aad, bad.sealed); err == nil {
				t.Fatalf("%s: with %s changed it opened: %x", what, name, got)
			}
		}
	}
}

// lowOrder are the points of a small order: with any key they give a secret of zeros, which everybody knows.
var lowOrder = []string{
	"0000000000000000000000000000000000000000000000000000000000000000",
	"0100000000000000000000000000000000000000000000000000000000000000",
	"e0eb7a7c3b41b8ae1656e3faf19fc46ada098deb9c32b1fd866205165f49b800",
	"5f9c95bca3508c24b1d0b1559c83ef5b04445cc4581c8e86d8224eddd09f1157",
	"ecffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f",
	"edffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f",
	"eeffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f",
}

func TestHPKELowOrderPoints(t *testing.T) {
	k := ClientKey{newHPKEKey(t)}
	for _, point := range lowOrder {
		enc := unhex(t, point)
		if _, err := hpkeReceive(k.key, enc, nil); err == nil {
			t.Errorf("%s is taken", point)
		}
		if _, err := k.Open(append(enc, make([]byte, 100)...)); err != ErrInvalid {
			t.Errorf("%s: %v", point, err)
		}
	}
}
