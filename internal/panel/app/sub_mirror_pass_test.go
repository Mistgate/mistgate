//go:build !js

package app

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hpke"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mistgate/mistgate/internal/panel/mirror"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/subclient"
	"github.com/mistgate/mistgate/internal/submirror"
)

// The assembled panel, on the VPS and in the public Worker of the edge, trusts the pass of a node chosen as a mirror.
func TestAssembledPanelTrustsAMirrorPass(t *testing.T) {
	for name, c := range map[string]struct {
		edge  bool
		build func(Config) (*Panel, error)
	}{
		"vps":         {false, Build},
		"edge public": {true, BuildPublic},
	} {
		t.Run(name, func(t *testing.T) {
			cfg := roleConfig(t, &edgeTickRemote{})
			if !c.edge {
				cfg.Remote = nil
			}
			whole, err := Build(cfg)
			if err != nil {
				t.Fatal(err)
			}
			nodeID := addSilentNodeA(t, whole, time.Now().UTC())
			if _, err := whole.Store.W.ExecContext(context.Background(), `INSERT INTO sub_mirror (node_id, created_at, name) VALUES (?, 7, 'm1.example.net')`, nodeID); err != nil {
				t.Fatal(err)
			}
			token, now := strings.Repeat("b", 43), time.Now().UTC()
			hash := sha256.Sum256([]byte(token))
			if err := errors.Join(
				whole.Store.SetSettings(t.Context(), map[string]string{store.SettingClientAPI: "1"}),
				whole.Store.Access().CreateGroup(t.Context(), store.AccessGroup{ID: "grp_m", Name: "m", CreatedAt: now}),
				whole.Store.Access().CreateUser(t.Context(), store.AccessUser{
					ID: "usr_m", Name: "bob", GroupID: "grp_m", Status: "active", AppHapp: true, AllNodes: true, QuotaReset: "none",
					PeriodStart: now, DeviceLimit: 5, SubTokenHash: hash[:], SubTokenEnc: []byte("sealed"), CreatedAt: now,
				}, store.AccessDevice{}, nil)); err != nil {
				t.Fatal(err)
			}
			if c.edge {
				cfg.Auth = nil
			}
			p, err := c.build(cfg)
			if err != nil {
				t.Fatal(err)
			}
			for createdAt, want := range map[int64]string{7: subclient.MirrorDecoy, 8: ""} {
				req := httptest.NewRequest("GET", "https://example.com"+roleSubPrefix+strings.Repeat("a", 43), nil)
				req.Header.Set(subclient.MirrorHeader, nodeID+" "+mirror.PassSecret(cfg.Vault.Derive(mirror.PassKeyLabel), nodeID, createdAt))
				req.Header.Set(subclient.MirrorClientHeader, "203.0.113.5")
				rec := httptest.NewRecorder()
				p.Handler.ServeHTTP(rec, req)
				if got := rec.Header().Get(subclient.MirrorHeader); rec.Code != 404 || got != want {
					t.Errorf("secret of %d: %d, mark %q, want %q", createdAt, rec.Code, got, want)
				}
			}

			// Sync names the mirror and the key.
			key := submirror.NewClientKey(cfg.Vault.Derive(submirror.ClientKeyLabel)).Public()
			ask := func(method, path, body, auth string) *httptest.ResponseRecorder {
				req := httptest.NewRequest(method, "https://example.com"+roleSubPrefix+path, strings.NewReader(body))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("User-Agent", "Mistgate/0.3.1 (windows)")
				req.Header.Set("X-Mistgate-Caps", "v=1; mirrors=2")
				if auth != "" {
					req.Header.Set("Authorization", "Bearer "+auth)
				}
				rec := httptest.NewRecorder()
				p.Handler.ServeHTTP(rec, req)
				return rec
			}
			device := strings.Repeat("A", 43)
			rec := ask("POST", token+"/client/enrol", `{"hwid":"aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa","model":"PC","platform":"windows","os_version":"11","device_key":"`+device+`"}`, "")
			if rec.Code != 200 {
				t.Fatalf("enrol = %d %s", rec.Code, rec.Body.String())
			}
			var enrol struct{ Base string }
			if err := json.Unmarshal(rec.Body.Bytes(), &enrol); err != nil || enrol.Base == "" {
				t.Fatalf("enrol base = %q: %v", enrol.Base, err)
			}
			want := `"mirrors":{"key":"` + key + `","bases":["https://m1.example.net` + roleSubPrefix + `client"]}`
			if rec := ask("GET", "client/sync", "", device); rec.Code != 200 || !strings.Contains(rec.Body.String(), want) {
				t.Fatalf("sync = %d %s, want %s", rec.Code, rec.Body.String(), want)
			}

			// A sealed request is opened with that key: this one gets a sealed answer, the decoy without the pass.
			raw, err := base64.RawURLEncoding.DecodeString(key)
			if err != nil {
				t.Fatal(err)
			}
			public, err := ecdh.X25519().NewPublicKey(raw)
			if err != nil {
				t.Fatal(err)
			}
			to, err := hpke.NewDHKEMPublicKey(public)
			if err != nil {
				t.Fatal(err)
			}
			enc, s, err := hpke.NewSender(to, hpke.HKDFSHA256(), hpke.AES256GCM(), []byte("mg-client-sealed/1"))
			if err != nil {
				t.Fatal(err)
			}
			sealed, err := s.Seal(nil, []byte(`{"time":1,"key":"","headers":{}}`))
			if err != nil {
				t.Fatal(err)
			}
			answerKey, err := s.Export("mg-client-sealed/1 answer", 32)
			if err != nil {
				t.Fatal(err)
			}
			for createdAt, want := range map[int64]int{7: 200, 8: 404} {
				req := httptest.NewRequest("POST", "https://mirror.example.net"+roleSubPrefix+"client/sealed", bytes.NewReader(append(enc[:32:32], sealed...)))
				req.Header.Set(subclient.MirrorHeader, nodeID+" "+mirror.PassSecret(cfg.Vault.Derive(mirror.PassKeyLabel), nodeID, createdAt))
				req.Header.Set(subclient.MirrorClientHeader, "203.0.113.5")
				rec := httptest.NewRecorder()
				p.Handler.ServeHTTP(rec, req)
				if rec.Code != want {
					t.Errorf("sealed, secret of %d: %d %q", createdAt, rec.Code, rec.Body.String())
				}
				if createdAt == 7 && rec.Code == 200 {
					block, err := aes.NewCipher(answerKey)
					if err != nil {
						t.Fatal(err)
					}
					aead, err := cipher.NewGCM(block)
					if err != nil {
						t.Fatal(err)
					}
					raw := rec.Body.Bytes()
					if len(raw) < 12 {
						t.Fatal("short sealed answer")
					}
					plain, err := aead.Open(nil, raw[:12], raw[12:], nil)
					if err != nil {
						t.Fatal(err)
					}
					zr, err := gzip.NewReader(bytes.NewReader(plain[4 : 4+binary.BigEndian.Uint32(plain)]))
					if err != nil {
						t.Fatal(err)
					}
					unpacked, err := io.ReadAll(zr)
					if err != nil {
						t.Fatal(err)
					}
					var answer struct{ Headers map[string]string }
					if err := json.Unmarshal(unpacked[4:4+binary.BigEndian.Uint32(unpacked)], &answer); err != nil {
						t.Fatal(err)
					}
					if got := answer.Headers[submirror.BaseHeader]; got != enrol.Base {
						t.Errorf("panel base = %q, want %q", got, enrol.Base)
					}
				}
			}
		})
	}
}
