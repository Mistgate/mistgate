//go:build !js

package provision

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"time"

	agentv1 "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	nodesubhost "github.com/mistgate/mistgate/internal/node/subhost"
	"github.com/mistgate/mistgate/internal/panel/store"
	"golang.org/x/mod/semver"
)

const (
	recoveryMetaLimit = 256 << 10

	// A compatible executable must also prove that it implements the persisted format.
	minRecoveryAgentVersion = "v0.2.2-dev.4"
	recoveryInvalid         = "node_recovery_invalid"
	recoveryIdentity        = "node_identity_mismatch"
	recoveryCertificate     = "node_certificate_invalid"
	recoveryUnsupported     = "node_agent_version_unsupported"
	recoveryConflict        = "node_recovery_conflict"
	recoveryFailed          = "node_recovery_failed"
)

var recoveryChangePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// PrepareSubHostRecovery checks saved, pinned SSH access and reads the managed agent's registration and metadata.
// It makes no changes; the caller persists the move before calling apply, and closes the connection after the operation.
func (s *Service) PrepareSubHostRecovery(ctx context.Context, nodeID, changeID string, role *agentv1.SubHostRole, access *agentv1.SubHostAccess, action string) (apply func(context.Context) error, close func(), err error) {
	if !nodeIDPattern.MatchString(nodeID) || !recoveryChangePattern.MatchString(changeID) || !validRecoveryAction(role, access, action) {
		return nil, nil, errors.New(recoveryInvalid)
	}
	saved, err := s.st.NodeServerAccess(ctx, nodeID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil, errors.New("ssh_access_missing")
	}
	if err != nil || !validFingerprint(saved.HostFingerprint) {
		return nil, nil, errors.New("ssh_access_unavailable")
	}
	conn, _, err := s.dialAccess(ctx, saved)
	if err != nil {
		return nil, nil, errors.New(publicSSHCode(err))
	}
	defer func() {
		if err != nil {
			_ = conn.Close()
		}
	}()
	remote, err := readRecoveryPreflight(ctx, conn)
	if err != nil {
		return nil, nil, errors.New(publicPreflightCode(err))
	}
	if !remote.facts.AlreadyEnrolled || remote.nodeID != nodeID {
		return nil, nil, errors.New(recoveryIdentity)
	}
	if !remote.facts.Systemd {
		return nil, nil, errors.New(recoveryUnsupported)
	}

	args := " mistgate-recovery " + shellQuote(action) + " " + shellQuote(changeID)
	// The SSH host pin authenticates the connection, not the enrolled agent. Require proof
	// of possession of the agent key on this connection before disclosing any recovery data.
	var nonce [32]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil, nil, errors.New("ssh_preflight_failed")
	}
	challenge := "mistgate-subhost-recovery-v1 " + nodeID + " " + action + " " + changeID + " " + hex.EncodeToString(nonce[:])
	data, err := runRecoveryCommand(ctx, conn, recoveryReadScript, args, strings.NewReader(challenge+"\n"), 20*time.Second, 2*recoveryMetaLimit+640, "ssh_preflight_failed")
	if err != nil {
		return nil, nil, err
	}
	defer clear(data)
	snapshot, ok := parseRecoverySnapshot(data)
	if !ok {
		return nil, nil, errors.New("ssh_preflight_failed")
	}
	if !supportedRecoveryVersion(snapshot.version) {
		return nil, nil, errors.New(recoveryUnsupported)
	}
	signature, sigErr := base64.StdEncoding.DecodeString(snapshot.proof)
	certDER, err := s.recoveryCertificate(ctx, nodeID, snapshot.cert)
	if err != nil || sigErr != nil || !verifyRecoveryProof(certDER, challenge, snapshot.cert, signature) {
		return nil, nil, errors.New(recoveryCertificate)
	}
	updated, err := recoveryMetadata(snapshot.meta, snapshot.backup, nodeID, role, access, action)
	if err != nil {
		return nil, nil, err
	}
	// Only the SSH channel receives the metadata. Build the header while the bounded read buffer is still live.
	cert := snapshot.cert
	header := fmt.Sprintf("%s\n%s\n%s\n%s\n%d\n", snapshot.agentStamp, cert, recoveryDigest(snapshot.meta), recoveryDigest(snapshot.backup), len(updated))
	return func(ctx context.Context) error {
			// Revocation, expiry, or retirement during the panel transition invalidates the operation.
			if _, err := s.recoveryCertificate(ctx, nodeID, cert); err != nil {
				return err
			}
			input := io.MultiReader(strings.NewReader(header), bytes.NewReader(updated))
			_, err := runRecoveryCommand(ctx, conn, recoveryApplyScript, args, input, 150*time.Second, 0, recoveryFailed)
			return err
		}, func() {
			_ = conn.Close()
			clear(updated)
		}, nil
}

func validRecoveryAction(role *agentv1.SubHostRole, access *agentv1.SubHostAccess, action string) bool {
	switch action {
	case "host":
		return role.GetPath() != "" && len(role.GetNames()) != 0 && access != nil
	case "agent":
		return role == nil && access != nil
	case "cancel":
		return role.GetPath() != ""
	default:
		return false
	}
}

func runRecoveryCommand(ctx context.Context, conn *Connection, script, args string, input io.Reader, timeout time.Duration, limit int, failure string) ([]byte, error) {
	output, status, err := runRecoverySSH(ctx, conn, "sh -c "+shellQuote(recoveryScriptPrelude+script)+args, input, timeout, limit)
	if err != nil {
		return nil, errors.New(failure)
	}
	switch status {
	case 0:
		return output, nil
	case 21:
		failure = recoveryUnsupported
	case 22:
		failure = recoveryCertificate
	case 23:
		failure = "node_tcp_443_in_use"
	case 24:
		failure = recoveryConflict
	case 25:
		failure = "node_recovery_restart_failed"
	}
	clear(output)
	return nil, errors.New(failure)
}

type recoverySnapshot struct {
	version, agentStamp, cert, proof string
	meta, backup                     []byte
}

func parseRecoverySnapshot(data []byte) (recoverySnapshot, bool) {
	var fields [6][]byte
	for i := range fields {
		var found bool
		fields[i], data, found = bytes.Cut(data, []byte{'\n'})
		if !found {
			return recoverySnapshot{}, false
		}
	}
	size, err := strconv.Atoi(string(fields[4]))
	backupSize, backupErr := strconv.Atoi(string(fields[5]))
	version, stamp, cert, proof := string(fields[0]), string(fields[1]), string(fields[2]), string(fields[3])
	if len(version) > 128 || len(stamp) == 0 || len(stamp) > 256 || !validCAFingerprint(cert) || len(proof) > 128 || err != nil || backupErr != nil ||
		size <= 0 || size > recoveryMetaLimit || backupSize < 0 || backupSize > recoveryMetaLimit || len(data) != size+backupSize {
		return recoverySnapshot{}, false
	}
	return recoverySnapshot{version: version, agentStamp: stamp, cert: cert, proof: proof, meta: data[:size], backup: data[size:]}, true
}

func supportedRecoveryVersion(line string) bool {
	version, ok := strings.CutPrefix(line, "mistgate-node ")
	if !ok {
		return false
	}
	if !strings.HasPrefix(version, "v") {
		version = "v" + version
	}
	return semver.IsValid(version) && semver.Compare(version, minRecoveryAgentVersion) >= 0
}

func recoveryDigest(data []byte) string {
	if len(data) == 0 {
		return "none"
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func (s *Service) recoveryCertificate(ctx context.Context, nodeID, digest string) ([]byte, error) {
	certs, _, err := s.st.LinkCertificates(ctx, nodeID, s.cfg.Now())
	if err != nil {
		return nil, errors.New(recoveryCertificate)
	}
	for _, cert := range certs {
		block, _ := pem.Decode([]byte(cert.PEM))
		if block != nil && block.Type == "CERTIFICATE" && recoveryDigest(block.Bytes) == digest {
			return block.Bytes, nil
		}
	}
	return nil, errors.New(recoveryCertificate)
}

func verifyRecoveryProof(certDER []byte, challenge, fingerprint string, signature []byte) bool {
	cert, err := x509.ParseCertificate(certDER)
	if err != nil {
		return false
	}
	// The managed agent creates ECDSA enrollment keys. The fingerprint also binds
	// the proof to this certificate in case several certificates use the same key.
	key, ok := cert.PublicKey.(*ecdsa.PublicKey)
	digest := sha256.Sum256([]byte(challenge + "\n" + fingerprint + "\n"))
	return ok && ecdsa.VerifyASN1(key, digest[:], signature)
}

// These fields match the agent's subHostMetaOf, which is intentionally distinct from proto JSON.
// SubHostAccess, on the other hand, is written by the agent with encoding/json and protobuf Go struct tags.
func marshalRecoveryRole(role *agentv1.SubHostRole) ([]byte, error) {
	type identity struct {
		NodeID         string `json:"node_id"`
		Serial         string `json:"serial"`
		ValidUntilUnix int64  `json:"valid_until_unix"`
	}
	meta := struct {
		Names           []string   `json:"names"`
		Path            string     `json:"path"`
		SiteName        string     `json:"site_name,omitempty"`
		ControlCapacity uint32     `json:"control_capacity,omitempty"`
		ControlAgents   []identity `json:"control_agents,omitempty"`
	}{Names: role.Names, Path: role.Path, SiteName: role.SiteName, ControlCapacity: role.ControlCapacity}
	for _, id := range role.ControlAgents {
		if id.GetNodeId() != "" && id.GetSerial() != "" && id.GetValidUntilUnix() > 0 {
			meta.ControlAgents = append(meta.ControlAgents, identity{id.GetNodeId(), id.GetSerial(), id.GetValidUntilUnix()})
		}
	}
	return json.Marshal(meta)
}

// recoveryMetadata returns nil if no write is needed. Unknown fields stay as raw JSON values.
func recoveryMetadata(raw, backup []byte, nodeID string, role *agentv1.SubHostRole, access *agentv1.SubHostAccess, action string) ([]byte, error) {
	var doc map[string]json.RawMessage
	var id string
	if json.Unmarshal(raw, &doc) != nil || json.Unmarshal(doc["node_id"], &id) != nil || id != nodeID {
		return nil, errors.New(recoveryIdentity)
	}
	if len(backup) != 0 {
		var original struct {
			NodeID string `json:"node_id"`
		}
		if json.Unmarshal(backup, &original) != nil || original.NodeID != nodeID {
			return nil, errors.New(recoveryConflict)
		}
	}
	changed := false
	if action == "host" {
		value, err := marshalRecoveryRole(role)
		if err != nil {
			return nil, errors.New(recoveryInvalid)
		}
		changed = !bytes.Equal(doc["sub_host"], value)
		doc["sub_host"] = value
	}
	if action == "cancel" {
		var persistedRole struct {
			Path string `json:"path"`
		}
		if value := doc["sub_host"]; len(value) != 0 && json.Unmarshal(value, &persistedRole) != nil {
			return nil, errors.New(recoveryConflict)
		}
		if persistedRole.Path != "" && persistedRole.Path != role.Path {
			return nil, errors.New(recoveryConflict)
		}
		var persistedAccess agentv1.SubHostAccess
		if value := doc["sub_host_access"]; len(value) != 0 && json.Unmarshal(value, &persistedAccess) != nil {
			return nil, errors.New(recoveryConflict)
		}
		changed = persistedRole.Path == role.Path
		preparedRoute := false
		nextAgentPath := nodesubhost.AgentPath(role.Path)
		for _, route := range persistedAccess.GetHosts() {
			if route.GetEntryNodeId() == nodeID && route.GetPath() == nextAgentPath {
				preparedRoute = true
				break
			}
		}
		if changed {
			delete(doc, "sub_host")
		}
		// The presence of a backup alone does not mean the edit was committed. A write may have
		// stopped after making the backup, or settings may already have cleaned up on reconnect.
		if !changed && !preparedRoute {
			return nil, nil
		}
	}
	if access != nil {
		value, err := json.Marshal(access)
		if err != nil {
			return nil, errors.New(recoveryInvalid)
		}
		changed = changed || !bytes.Equal(doc["sub_host_access"], value)
		doc["sub_host_access"] = value
	}
	if !changed {
		return nil, nil
	}
	updated, err := json.Marshal(doc)
	if err != nil || len(updated) > recoveryMetaLimit {
		return nil, errors.New(recoveryInvalid)
	}
	return updated, nil
}
