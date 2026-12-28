//go:build !js

package provision

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/mistgate/mistgate/internal/panel/store"
	"golang.org/x/crypto/ssh"
)

const (
	rotateNodeTimeout = 90 * time.Second
	// The first retry comes after rotateRetry, each further one that much later, up to rotateRetryMax: a refused key is a failed
	// login to the server, and more of them could have the panel's address banned there.
	rotateRetry    = 10 * time.Minute
	rotateRetryMax = time.Hour
)

var (
	errKeyNotAccepted   = errors.New("ssh_panel_key_not_accepted")
	errOldStillAccepted = errors.New("panel_ssh_key_old_still_accepted")
	errLineNotCarried   = errors.New("provision: an authorized_keys line cannot be carried over to another key")
)

// rotateNext takes one node further in the replacement of the panel's SSH key, or ends it when no node is left. ran is false when
// there was nothing to do now. What it did is in the database after every step, so a stopped panel goes on from there.
func (s *Service) rotateNext(ctx context.Context) (ran bool, err error) {
	if s.cfg.Now().Before(s.rotateFrom) {
		return false, nil
	}
	rotation, err := s.st.PanelKeyRotation(ctx)
	if errors.Is(err, store.ErrNotFound) || err == nil && (!rotation.Active() || rotation.Held) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	nodes, err := s.st.PanelKeyRotationNodes(ctx)
	if err != nil {
		return false, err
	}
	now, open := s.cfg.Now(), false
	for _, n := range nodes {
		if n.Open() && !n.NextAt.After(now) {
			return true, s.rotateNode(ctx, n.NodeID)
		}
		open = open || n.Open()
	}
	if open {
		return false, nil
	}
	done, err := s.st.CompletePanelKeyRotation(ctx, now)
	if err != nil || !done {
		return false, err
	}
	s.cfg.Log.Info("the panel's SSH key is replaced on every node")
	return true, s.auditAs(ctx, rotation.StartedBy, "panel.ssh_key_rotate_finish", map[string]string{
		"old_fingerprint": rotation.OldKey.Fingerprint, "fingerprint": rotation.NewFingerprint,
	})
}

// rotateNode replaces the key on one node and records how it went.
func (s *Service) rotateNode(ctx context.Context, nodeID string) error {
	s.accessMu.Lock()
	defer s.accessMu.Unlock()
	// Everything is read again under the lock: the owner may have finished the replacement or retired the node meanwhile.
	rotation, err := s.st.PanelKeyRotation(ctx)
	if err != nil {
		return err
	}
	nodes, err := s.st.PanelKeyRotationNodes(ctx)
	if err != nil {
		return err
	}
	var node store.PanelKeyRotationNode
	for _, n := range nodes {
		if n.NodeID == nodeID {
			node = n
		}
	}
	if !rotation.Active() || rotation.Held || !node.Open() {
		return nil
	}
	access, err := s.st.NodeServerAccess(ctx, nodeID)
	if err != nil {
		return err
	}
	current, err := s.st.PanelSSHKey(ctx)
	if err != nil {
		return err
	}

	nodeCtx, cancel := context.WithTimeout(ctx, rotateNodeTimeout)
	err = s.replaceNodeKey(nodeCtx, access, rotation.OldKey, current)
	cancel()
	if ctx.Err() != nil {
		return nil // the panel stops: the node is taken up again at the next start
	}
	fingerprints := map[string]string{"node_id": nodeID, "node": node.NodeName, "old_fingerprint": rotation.OldKey.Fingerprint, "fingerprint": current.Fingerprint}
	if err == nil {
		if err := s.st.PanelKeyNodeDone(ctx, nodeID); err != nil {
			return err
		}
		return s.auditAs(ctx, rotation.StartedBy, "node.ssh_key_replace", fingerprints)
	}
	code := rotateCode(err)
	s.cfg.Log.Warn("the panel's SSH key is not replaced on a node yet", "node_id", nodeID, "code", code)
	now := s.cfg.Now()
	wait := min(rotateRetry*time.Duration(node.Attempts+1), rotateRetryMax)
	if err := s.st.PanelKeyAttemptFailed(ctx, nodeID, code, now.Add(wait), now); err != nil {
		return err
	}
	if code == node.ErrorCode {
		return nil
	}
	fingerprints["code"] = code
	return s.auditAs(ctx, rotation.StartedBy, "node.ssh_key_replace_failed", fingerprints)
}

// replaceNodeKey puts the new key on the server, proves it with a login of its own, records it, and only then removes the old one.
// Password logins may be closed there, so at every moment a key that was just proven has to stay in the file. It may be stopped
// anywhere and run again from the start: each step looks at what the server has. nil: the server takes the new key and refuses the
// old one.
func (s *Service) replaceNodeKey(ctx context.Context, access store.NodeServerAccess, old, current store.PanelSSHKey) error {
	conn, _, err := s.dialAccess(ctx, access)
	if err != nil {
		return err
	}
	defer conn.Close()
	contents, digest, err := readRemoteAuthorizedKeys(ctx, conn)
	if err != nil {
		return err
	}
	both, err := withSuccessor(contents, old.Fingerprint, current.PublicKey)
	if err != nil {
		return err
	}
	wrote := !bytes.Equal(both, contents)
	if wrote {
		if err := writeRemoteAuthorizedKeys(ctx, conn, both, digest); err != nil {
			return err
		}
	}
	proven, err := s.dialKnownKey(ctx, access, current)
	if errors.Is(err, ErrAuthRejected) {
		if wrote {
			s.putBackKeys(ctx, conn, contents, both)
		}
		return errKeyNotAccepted
	}
	if err != nil {
		return err // not a refusal: both keys may stay until the next attempt
	}
	defer proven.Close()
	// Read by the new login, so that it is known to run commands too (a command= option could keep it from that).
	contents, digest, err = readRemoteAuthorizedKeys(ctx, proven)
	if err != nil {
		return err
	}
	if len(withoutKey(contents, current.Fingerprint)) == len(contents) {
		return errors.New("authorized_keys_changed") // somebody took the new key out since the login: the old one stays
	}
	if err := s.st.PanelKeyNodeSwitched(ctx, access.NodeID, s.cfg.Now()); err != nil {
		return err
	}

	if left := withoutKey(contents, old.Fingerprint); !bytes.Equal(left, contents) {
		if err := writeRemoteAuthorizedKeys(ctx, proven, left, digest); err != nil {
			return err
		}
		// The file is a new one: while this connection is open it can still be put back.
		again, err := s.dialKnownKey(ctx, access, current)
		if errors.Is(err, ErrAuthRejected) {
			s.putBackKeys(ctx, proven, contents, left)
			return errKeyNotAccepted
		}
		if err != nil {
			return err
		}
		_ = again.Close()
	}
	refused, err := s.dialKnownKey(ctx, access, old)
	if err == nil {
		_ = refused.Close()
		return errOldStillAccepted
	}
	if !errors.Is(err, ErrAuthRejected) {
		return err
	}
	return nil
}

func (s *Service) putBackKeys(ctx context.Context, conn *Connection, contents, written []byte) {
	if err := writeRemoteAuthorizedKeys(ctx, conn, contents, authorizedKeysDigest(written)); err != nil {
		s.cfg.Log.Warn("put authorized_keys back after a refused panel SSH key", "code", rotateCode(err))
	}
}

func rotateCode(err error) string {
	switch {
	case errors.Is(err, errOldStillAccepted):
		return err.Error()
	case errors.Is(err, store.ErrConflict): // retired, or given another access, while the panel was on the server
		return "node_server_access_changed"
	}
	if code := publicAuthorizedKeysCode(err); code != "ssh_authorized_keys_unavailable" {
		return code
	}
	if strings.HasPrefix(err.Error(), "provision: ") && strings.Contains(err.Error(), "authorized_keys") {
		return "ssh_authorized_keys_unavailable" // the server answered, but what it says about the file is of no use
	}
	return publicSSHCode(err)
}

// withSuccessor adds the panel's new key next to every line of the old one, with the same options and comment: from= or no-pty of
// the owner's go over to it, and once the old lines are gone the file is as it was with another key in them. Without a line of the
// old key the new one goes to the end. A file that has the new key already stays as it is.
func withSuccessor(contents []byte, old, current string) ([]byte, error) {
	next, ok := parseAuthorizedKeyLine([]byte(current))
	if !ok {
		return nil, errors.New("provision: the panel's SSH key line is invalid")
	}
	fingerprint := ssh.FingerprintSHA256(next.publicKey)
	out := make([]byte, 0, len(contents)+1024)
	found := false
	for line := range bytes.Lines(contents) {
		out = append(out, line...)
		parsed, valid := parseAuthorizedKeyLine(line)
		if !valid {
			continue
		}
		switch ssh.FingerprintSHA256(parsed.publicKey) {
		case fingerprint:
			return bytes.Clone(contents), nil
		case old:
			successor, err := successorLine(line, parsed.publicKey, next.publicKey)
			if err != nil {
				return nil, err
			}
			if line[len(line)-1] != '\n' {
				out = append(out, '\n')
			}
			out = append(out, successor...)
			found = true
		}
	}
	if !found {
		return withKey(contents, current), nil
	}
	return out, nil
}

// successorLine is an authorized_keys line with another key in it and every other byte as it was.
func successorLine(line []byte, old, next ssh.PublicKey) ([]byte, error) {
	words := func(key ssh.PublicKey) (algorithm, blob []byte) {
		algorithm, blob, _ = bytes.Cut(bytes.TrimSpace(ssh.MarshalAuthorizedKey(key)), []byte(" "))
		return algorithm, blob
	}
	oldAlgorithm, oldBlob := words(old)
	algorithm, blob := words(next)
	blanks := func(b []byte) int { return len(b) - len(bytes.TrimLeft(b, " \t")) }
	// The line is "[options] type blob [comment]". The same two words may stand in the options or the comment, so the place is
	// found the way sshd reads the line.
	at := blanks(line)
	if !bytes.HasPrefix(line[at:], oldAlgorithm) {
		at += optionsLength(line[at:])
		at += blanks(line[at:])
	}
	rest, isKey := bytes.CutPrefix(line[at:], oldAlgorithm)
	gap := blanks(rest)
	if !isKey || gap == 0 || !bytes.HasPrefix(rest[gap:], oldBlob) {
		return nil, errLineNotCarried
	}
	out := slices.Concat(line[:at], algorithm, rest[:gap], blob, rest[gap+len(oldBlob):])
	// The panel's own reading of both lines has the last word.
	_, wasComment, wasOptions, _, err := ssh.ParseAuthorizedKey(line)
	if err != nil {
		return nil, errLineNotCarried
	}
	key, comment, options, _, err := ssh.ParseAuthorizedKey(out)
	if err != nil || comment != wasComment || !slices.Equal(options, wasOptions) || !bytes.Equal(key.Marshal(), next.Marshal()) {
		return nil, errLineNotCarried
	}
	return out, nil
}

// optionsLength is how far the options go: up to the first blank outside quotes, where \" does not end a quote.
func optionsLength(line []byte) int {
	quoted := false
	for i, c := range line {
		switch {
		case c == '"' && (i == 0 || line[i-1] != '\\'):
			quoted = !quoted
		case !quoted && (c == ' ' || c == '\t'):
			return i
		}
	}
	return len(line)
}
