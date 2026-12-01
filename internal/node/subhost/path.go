package subhost

import (
	"crypto/sha256"
	"encoding/hex"
)

// AgentPath derives the path used by remote agents after they prove their TLS identity.
func AgentPath(path string) string { return derivedPath("mistgate/subhost/agent\x00", path) }

// ControlPath derives the private bridge path the panel uses to carry agent links.
func ControlPath(path string) string { return derivedPath("mistgate/subhost/control\x00", path) }

func derivedPath(purpose, path string) string {
	sum := sha256.Sum256([]byte(purpose + path))
	var out [1 + 2*sha256.Size]byte
	out[0] = '/'
	hex.Encode(out[1:], sum[:])
	return string(out[:])
}
