package provision

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"slices"
	"strings"

	"connectrpc.com/connect"
	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/panel/store"
	"golang.org/x/crypto/ssh"
)

const panelSSHKeyAAD = "panel-ssh-key"

// GetPanelSSHKey lazily creates the panel's single ed25519 SSH identity and returns only its public half.
func (s *Service) GetPanelSSHKey(ctx context.Context, _ *connect.Request[adminv1.GetPanelSSHKeyRequest]) (*connect.Response[adminv1.GetPanelSSHKeyResponse], error) {
	key, created, err := s.ensurePanelSSHKey(ctx)
	if err != nil {
		s.cfg.Log.Error("load panel SSH key", "err", err)
		return nil, internalConnectError()
	}
	if created {
		if err := s.audit(ctx, "panel.ssh_key_create", map[string]string{"fingerprint": key.Fingerprint}); err != nil {
			s.cfg.Log.Error("audit panel SSH key creation", "err", err)
			return nil, internalConnectError()
		}
	}
	return connect.NewResponse(&adminv1.GetPanelSSHKeyResponse{PublicKey: key.PublicKey, Fingerprint: key.Fingerprint}), nil
}

// newPanelSSHKey makes an ed25519 key for the panel, its private half sealed.
func (s *Service) newPanelSSHKey() (store.PanelSSHKey, error) {
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return store.PanelSSHKey{}, err
	}
	defer clear(private)
	publicKey, err := ssh.NewPublicKey(public)
	if err != nil {
		return store.PanelSSHKey{}, err
	}
	line := strings.TrimSuffix(string(ssh.MarshalAuthorizedKey(publicKey)), "\n") + " mistgate-panel"
	seed := private.Seed()
	ciphertext := s.vault.Seal(seed, panelSSHKeyAAD)
	clear(seed)
	return store.PanelSSHKey{
		PrivateKey: ciphertext, PublicKey: line, Fingerprint: ssh.FingerprintSHA256(publicKey), CreatedAt: s.cfg.Now().UTC(),
	}, nil
}

func (s *Service) ensurePanelSSHKey(ctx context.Context) (store.PanelSSHKey, bool, error) {
	key, err := s.st.PanelSSHKey(ctx)
	if err == nil {
		return key, false, nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return store.PanelSSHKey{}, false, err
	}
	candidate, err := s.newPanelSSHKey()
	if err != nil {
		return store.PanelSSHKey{}, false, err
	}
	created, err := s.st.CreatePanelSSHKeyIfAbsent(ctx, candidate)
	if err != nil {
		return store.PanelSSHKey{}, false, err
	}
	key, err = s.st.PanelSSHKey(ctx)
	return key, created, err
}

func (s *Service) panelKeySigner(ctx context.Context) (store.PanelSSHKey, ssh.Signer, ed25519.PrivateKey, error) {
	key, _, err := s.ensurePanelSSHKey(ctx)
	if err != nil {
		return store.PanelSSHKey{}, nil, nil, err
	}
	return s.openPanelSSHKey(key)
}

func (s *Service) openPanelSSHKey(key store.PanelSSHKey) (store.PanelSSHKey, ssh.Signer, ed25519.PrivateKey, error) {
	seed, err := s.vault.Open(key.PrivateKey, panelSSHKeyAAD)
	if err != nil {
		return store.PanelSSHKey{}, nil, nil, err
	}
	defer clear(seed)
	if len(seed) != ed25519.SeedSize {
		return store.PanelSSHKey{}, nil, nil, errors.New("provision: invalid sealed panel SSH key")
	}
	private := ed25519.NewKeyFromSeed(seed)
	signer, err := ssh.NewSignerFromKey(private)
	if err != nil {
		clear(private)
		return store.PanelSSHKey{}, nil, nil, err
	}
	return key, signer, private, nil
}

func (s *Service) dialPanelKey(ctx context.Context, target Target, username, hostFingerprint string) (*Connection, string, error) {
	key, signer, private, err := s.panelKeySigner(ctx)
	if err != nil {
		return nil, "", err
	}
	defer clear(private)
	conn, err := s.ssh.DialKey(ctx, target, username, signer, hostFingerprint)
	return conn, key.Fingerprint, err
}

// dialKnownKey logs in to the node with one of the panel's keys.
func (s *Service) dialKnownKey(ctx context.Context, access store.NodeServerAccess, key store.PanelSSHKey) (*Connection, error) {
	target, err := NewTarget(access.SSHHost, uint32(access.SSHPort))
	if err != nil {
		return nil, err
	}
	_, signer, private, err := s.openPanelSSHKey(key)
	if err != nil {
		return nil, err
	}
	defer clear(private)
	return s.ssh.DialKey(ctx, target, access.SSHUser, signer, access.HostFingerprint)
}

// knownPanelKeys are the panel's keys, two while one replaces the other: the current one, then the old one.
func (s *Service) knownPanelKeys(ctx context.Context) ([]store.PanelSSHKey, error) {
	current, err := s.st.PanelSSHKey(ctx)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	rotation, err := s.st.PanelKeyRotation(ctx)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	if rotation.Active() {
		return []store.PanelSSHKey{current, rotation.OldKey}, nil
	}
	return []store.PanelSSHKey{current}, nil
}

func keyFingerprints(keys []store.PanelSSHKey) []string {
	out := make([]string, 0, len(keys))
	for _, key := range keys {
		out = append(out, key.Fingerprint)
	}
	return out
}

// rotationHoldsKey refuses a change of one of the panel's keys on a node where the panel is replacing it.
func (s *Service) rotationHoldsKey(ctx context.Context, nodeID, fingerprint string) error {
	rotation, err := s.st.PanelKeyRotation(ctx)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		s.cfg.Log.Error("read the replacement of the panel SSH key", "code", "store_failed", "err", err)
		return internalConnectError()
	}
	if !rotation.Active() || fingerprint != rotation.OldKey.Fingerprint && fingerprint != rotation.NewFingerprint {
		return nil
	}
	nodes, err := s.st.PanelKeyRotationNodes(ctx)
	if err != nil {
		s.cfg.Log.Error("read the nodes of the replacement of the panel SSH key", "code", "store_failed", "err", err)
		return internalConnectError()
	}
	if slices.ContainsFunc(nodes, func(n store.PanelKeyRotationNode) bool { return n.NodeID == nodeID && n.Open() }) {
		return connect.NewError(connect.CodeFailedPrecondition, errors.New("panel_ssh_key_rotation_active"))
	}
	return nil
}

// dialAccess uses the panel's key recorded for the node first, then the panel's other key when the server refuses that one (a
// replacement that was interrupted, a database out of a backup, a key the owner put back by hand), then a saved password that was
// last proven to work. Only a refusal leads to the next login: an unreachable server or another host key ends it.
func (s *Service) dialAccess(ctx context.Context, access store.NodeServerAccess) (*Connection, bool, error) {
	target, err := NewTarget(access.SSHHost, uint32(access.SSHPort))
	if err != nil {
		return nil, false, err
	}
	var keyErr error
	if access.PanelKeyFingerprint != "" {
		keys, err := s.knownPanelKeys(ctx)
		if err != nil {
			return nil, false, err
		}
		if len(keys) == 2 && keys[1].Fingerprint == access.PanelKeyFingerprint {
			slices.Reverse(keys)
		}
		keyErr = ErrAuthRejected
		for _, key := range keys {
			conn, err := s.dialKnownKey(ctx, access, key)
			if err == nil {
				return conn, true, nil
			}
			if !errors.Is(err, ErrAuthRejected) {
				return nil, false, err
			}
			keyErr = err
		}
	}
	if len(access.Password) > 0 && access.PasswordLogin {
		password, err := s.openAccessPassword(access.NodeID, access.Password)
		if err != nil {
			return nil, false, err
		}
		conn, err := s.ssh.DialAs(ctx, target, access.SSHUser, password, access.HostFingerprint)
		password = ""
		return conn, false, err
	}
	if keyErr != nil {
		return nil, false, keyErr
	}
	return nil, false, ErrAuthRejected
}
