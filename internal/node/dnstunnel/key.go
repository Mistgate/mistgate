package dnstunnel

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	mgdns "masterdnsvpn-go"
)

// nodeKey is the static X25519 key of the node: one for all its inbounds, shared by every device the node serves. Devices
// get its public half with their credential and hide their id under it, so a changed key leaves every device unanswered
// until it is given the new one: the engine makes the key once, at the first enabled inbound, and never replaces it. A file
// that exists but cannot be read is an error, not a reason to make a new key.
type nodeKey struct {
	path string

	mu     sync.Mutex
	priv   string
	pubKey string
}

// load returns the private key (43 base64url characters), reading the file or, when there is none, making and saving it.
func (k *nodeKey) load() (string, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.priv != "" {
		return k.priv, nil
	}
	if k.path == "" {
		return "", errors.New("no place to keep the key")
	}
	raw, err := os.ReadFile(k.path)
	switch {
	case err == nil:
		priv := strings.TrimSpace(string(raw))
		pub, perr := mgdns.ServerPublicKey(priv)
		if perr != nil {
			return "", errors.New("the key file is not a key")
		}
		k.priv, k.pubKey = priv, pub
		return priv, nil
	case !errors.Is(err, os.ErrNotExist):
		return "", err
	}
	priv, pub, err := mgdns.GenerateServerKey()
	if err != nil {
		return "", err
	}
	if err := writeKeyFile(k.path, priv+"\n"); err != nil {
		return "", fmt.Errorf("saving the key: %w", err)
	}
	k.priv, k.pubKey = priv, pub
	return priv, nil
}

// public is the public key once load has run (this process made or read the key), else "".
func (k *nodeKey) public() string {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.pubKey
}

// writeKeyFile replaces path atomically with mode 0600, so a crash never leaves half a key behind.
func writeKeyFile(path, data string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".key-*") // 0600
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if _, err := f.WriteString(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
