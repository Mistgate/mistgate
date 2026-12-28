package provision

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/node/hostctl"
	"github.com/mistgate/mistgate/internal/panel/store"
	"golang.org/x/crypto/ssh"
)

const remotePreflightScript = `set -eu
if [ "$(id -u)" -ne 0 ]; then exit 10; fi
if [ ! -r /etc/os-release ]; then exit 11; fi
. /etc/os-release
cpu_count="$(getconf _NPROCESSORS_ONLN 2>/dev/null || printf 0)"
memory_kb="$(awk '/^MemTotal:/ {print $2; exit}' /proc/meminfo)"
disk_kb="$(df -Pk /root | awk 'NR == 2 {print $4}')"
if [ -f /var/lib/mistgate-node/identity.pem ]; then
  enrolled=yes
  node_id="$(head -c 262145 /var/lib/mistgate-node/agent.json 2>/dev/null | grep -o '"node_id"[[:space:]]*:[[:space:]]*"[^"]*"' | head -n 1 | cut -d '"' -f 4)"
else
  enrolled=no
  node_id=""
fi
if [ -x /bin/systemctl ] || [ -x /usr/bin/systemctl ]; then systemd=yes; else systemd=no; fi
printf 'distribution=%s\n' "${ID:-unknown}"
printf 'version=%s\n' "${VERSION_ID:-unknown}"
printf 'kernel=%s\n' "$(uname -r)"
printf 'architecture=%s\n' "$(uname -m)"
printf 'cpu_count=%s\n' "$cpu_count"
printf 'memory_bytes=%s\n' "$((memory_kb * 1024))"
printf 'disk_available_bytes=%s\n' "$((disk_kb * 1024))"
if command -v nft >/dev/null 2>&1; then nftables=yes; else nftables=no; fi
printf 'systemd=%s\n' "$systemd"
printf 'nftables=%s\n' "$nftables"
printf 'already_enrolled=%s\n' "$enrolled"
printf 'existing_node_id=%s\n' "$node_id"
ipv6="$(ip -6 -o addr show scope global 2>/dev/null | awk '{split($4, a, "/"); print a[1]}' | head -n 4 | paste -sd, - || true)"
printf 'ipv6=%s\n' "$ipv6"
`

// remoteNftablesInstallScript puts the nftables package on a server without the nft command (a cloud image of Debian 13
// has none; the agent's SSH guard, port hopping, WARP routing and UDP delivery check need it). It is the one package the
// install adds, and the wizard shows it as a step of its own. Exit status: 0 nft is there, 20 the server has no apt-get
// (Debian and Ubuntu are the only supported systems, so this is a damaged image), 21 the install did not work.
//
// apt waits for another package manager (cloud-init and unattended-upgrades run in the first minutes of a fresh image):
// a refused lock is retried every 5 s, 60 times in all, so the wait is 5 minutes whatever apt-get ran. A started apt-get
// is never cut. A first failure that is not the lock refreshes the package lists (a fresh image has none) and installs once
// more. Output is captured, not shown: the wizard reports only the step and its code.
const remoteNftablesInstallScript = `set -eu
if command -v nft >/dev/null 2>&1; then exit 0; fi
command -v apt-get >/dev/null 2>&1 || exit 20
export DEBIAN_FRONTEND=noninteractive LC_ALL=C NEEDRESTART_MODE=l NEEDRESTART_SUSPEND=1
waited=0
apt_run() {
  while :; do
    if out="$(apt-get -o Dpkg::Options::=--force-confdef -o Dpkg::Options::=--force-confold "$@" 2>&1)"; then return 0; fi
    case "$out" in
      *'Could not get lock'*|*'Unable to acquire the dpkg'*|*'Unable to lock directory'*|*'is held by process'*|*'Waiting for cache lock'*) ;;
      *) return 1 ;;
    esac
    waited=$((waited + 1))
    if [ "$waited" -ge 60 ]; then return 1; fi
    sleep 5
  done
}
if ! apt_run install -y --no-install-recommends nftables; then
  apt_run update || true
  apt_run install -y --no-install-recommends nftables || exit 21
fi
command -v nft >/dev/null 2>&1 || exit 21
`

// remoteFirewallPreparationScript adjusts only an already-active host firewall.
// Provider firewalls cannot be reached through this SSH connection, and an
// inactive firewall is deliberately left inactive.
//
// Only the ports the node serves are opened, never the SSH port: the panel is already logged in through it, so it is open
// to the panel, and a rule of ours would widen what the owner limited to some addresses (UFW also takes it over a "limit"
// rule of the same port). UFW: 80/tcp, 443/tcp and 443/udp carry hostctl.ProvisionUFWTag so the agent removes them when
// the node is retired (hostctl.Cleanup); a rule the owner already had is left alone and untagged. firewalld: each port goes
// in at runtime and permanently, without --reload, which would drop runtime-only rules such as fail2ban bans and Docker
// chains.
const remoteFirewallPreparationScript = `set -eu
ssh_port="${1:-}"
case "$ssh_port" in
  ''|*[!0-9]*) exit 10 ;;
esac
if [ "$ssh_port" -lt 1 ] || [ "$ssh_port" -gt 65535 ]; then exit 10; fi

if command -v ufw >/dev/null 2>&1 && ufw status 2>/dev/null | grep -q '^Status: active'; then
  for rule in 80/tcp 443/tcp 443/udp; do
    if ufw show added 2>/dev/null | grep -qx "ufw allow $rule"; then continue; fi
    ufw allow "$rule" comment ` + hostctl.ProvisionUFWTag + ` >/dev/null
  done
fi

if command -v firewall-cmd >/dev/null 2>&1 && firewall-cmd --state >/dev/null 2>&1; then
  zones="$(firewall-cmd --get-active-zones | awk '/^[^[:space:]]/ { print $1 }')"
  if [ -z "$zones" ]; then zones="$(firewall-cmd --get-default-zone)"; fi
  printf '%s\n' "$zones" | while IFS= read -r zone; do
    [ -n "$zone" ] || continue
    for rule in 80/tcp 443/tcp 443/udp; do
      firewall-cmd --zone="$zone" --add-port="$rule" >/dev/null
      firewall-cmd --zone="$zone" --add-port="$rule" --permanent >/dev/null
    done
  done
fi
`

type preflightFailure string

func (e preflightFailure) Error() string { return string(e) }

type remotePreflight struct {
	facts  *adminv1.NodePreflight
	nodeID string
	ipv6   []netip.Addr // the server's global IPv6 addresses (at most 4)
}

var nodeIDPattern = regexp.MustCompile(`^nod_[a-z2-7]{26}$`)

// requeue recovers the jobs a dead process left running or cancelling (store.RequeueNodeProvisionJobs). A subscription host
// install that fails or is cancelled there keeps its role (residualSecret), so a retry is a host install again.
func (s *Service) requeue(ctx context.Context) error {
	running, err := s.st.RunningNodeProvisionJobs(ctx)
	if err != nil {
		return err
	}
	keep := map[string][]byte{}
	for _, job := range running {
		if residual := s.residualSecret(job); len(residual) > 0 {
			keep[job.ID] = residual
		}
	}
	return s.st.RequeueNodeProvisionJobs(ctx, s.cfg.Now(), keep)
}

// rotateSettle is how long after a start the replacement of the panel's SSH key waits. A panel that was just updated and fails in its
// first minutes is put back together with its data as they were before: no node may have a key by then that those data do not know.
const rotateSettle = 5 * time.Minute

// Run recovers interrupted jobs and executes queued installations serially; between them it replaces the panel's SSH key on the nodes,
// one at a time, while a replacement goes on.
func (s *Service) Run(ctx context.Context) error {
	s.rotateFrom = s.cfg.Now().Add(rotateSettle)
	if err := s.requeue(ctx); err != nil {
		return fmt.Errorf("provision: recover jobs: %w", err)
	}
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		ran, err := s.runNext(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		if !ran {
			ran, err = s.rotateNext(ctx)
			if err != nil {
				if ctx.Err() != nil {
					return nil
				}
				return err
			}
		}
		if ran {
			continue
		}
		select {
		case <-ctx.Done():
			return nil
		case <-s.work:
		case <-ticker.C:
		}
	}
}

// Drain is the pass of a host that cannot keep a loop running between events (the edge edition's alarm): it claims and
// runs at most one queued job, then says whether another is waiting. busy: a pass is already running in this process,
// nothing was done. The first pass of a Service also recovers jobs a dead process left running, as Run does at start.
func (s *Service) Drain(ctx context.Context) (more, busy bool, err error) {
	if !s.drainMu.TryLock() {
		return false, true, nil
	}
	defer s.drainMu.Unlock()
	if !s.recovered {
		if err := s.requeue(ctx); err != nil {
			return false, false, fmt.Errorf("provision: recover jobs: %w", err)
		}
		s.recovered = true
	}
	if _, err := s.runNext(ctx); err != nil {
		return false, false, err
	}
	if ctx.Err() != nil {
		// The pass ran out of time with a job still running: queue it for the next pass instead of leaving it running
		// forever (this process will not recover it again). The attempt counter still bounds how often that can happen.
		recoverCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := s.requeue(recoverCtx); err != nil {
			return false, false, fmt.Errorf("provision: recover jobs: %w", err)
		}
	}
	more, err = s.st.NodeProvisionJobsQueued(context.WithoutCancel(ctx))
	if err != nil {
		return false, false, fmt.Errorf("provision: look for queued jobs: %w", err)
	}
	return more, false, nil
}

// runNext claims the oldest queued job and runs it to its end. ran is false when nothing was queued.
func (s *Service) runNext(ctx context.Context) (ran bool, err error) {
	// Keep the claim and active-cancel registration in one critical section.
	// A cancellation request either wins before the claim or sees the cancel
	// function after the row becomes running.
	s.cancelMu.Lock()
	job, ok, err := s.st.ClaimNodeProvisionJob(ctx, s.cfg.Now())
	var jobCtx context.Context
	var cancel context.CancelFunc
	if ok {
		jobCtx, cancel = context.WithCancel(ctx)
		s.active[job.ID] = cancel
	}
	s.cancelMu.Unlock()
	if err != nil {
		return false, fmt.Errorf("provision: claim job: %w", err)
	}
	if !ok {
		return false, nil
	}
	stopWatcher, watcherDone := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(watcherDone)
		s.watchWorkerCancellation(jobCtx, job.ID, stopWatcher, cancel)
	}()
	s.runJob(jobCtx, job)
	close(stopWatcher)
	<-watcherDone
	cancel()
	s.cancelMu.Lock()
	delete(s.active, job.ID)
	s.cancelMu.Unlock()
	return true, nil
}

func (s *Service) runJob(ctx context.Context, job store.NodeProvisionJob) {
	defer func() { s.finishCancellation(job) }()
	if !s.mayContinue(ctx, &job) {
		return
	}
	secret, err := s.openCredentials(job.ID, job.Secret)
	if err != nil {
		s.failJob(ctx, job, "credentials_unavailable")
		return
	}
	defer func() {
		secret.Password = ""
		clear(secret.PrivateKey)
		secret.EnrollmentToken = ""
	}()
	// The first subscription host (design/adr/0018-panel-behind-nat.md): it enrols inside this SSH session, and the role turns
	// on with the install.
	host := secret.SubHostDomain != ""
	if host && (s.cfg.SubHost == nil || s.cfg.subHostLink(secret.SubHostDomain) == "" || secret.SubHostPath == "") {
		s.failJob(ctx, job, "subscription_host_unavailable")
		return
	}
	target, err := NewTarget(job.SSHHost, uint32(job.SSHPort))
	if err != nil {
		s.failJob(ctx, job, "ssh_target_invalid")
		return
	}
	var conn *Connection
	if secret.Method == "panel_key" {
		conn, _, err = s.dialPanelKey(ctx, target, secret.Username, job.HostFingerprint)
	} else if secret.Method == "private_key" {
		var signer ssh.Signer
		var private any
		signer, private, err = signerFromPrivateKey(secret.PrivateKey)
		if err == nil {
			conn, err = s.ssh.DialKey(ctx, target, secret.Username, signer, job.HostFingerprint)
		}
		clearPrivateKey(private)
	} else {
		conn, err = s.ssh.DialAs(ctx, target, secret.Username, secret.Password, job.HostFingerprint)
	}
	if err != nil {
		if ctx.Err() == nil {
			s.failJob(ctx, job, publicSSHCode(err))
		}
		return
	}
	defer conn.Close()

	if err := s.setPhase(ctx, &job, "preflight", "checking_host", secret); err != nil {
		return
	}
	// A subscription host need not reach the panel: the probe of its own domain is informational.
	probeAddr := s.cfg.panelAddress()
	if host {
		probeAddr = net.JoinHostPort(secret.SubHostDomain, "443")
	}
	remote, err := readPreflightFor(ctx, conn, probeAddr, host)
	if err != nil {
		if ctx.Err() == nil {
			s.failJob(ctx, job, publicPreflightCode(err))
		}
		return
	}
	if remote.facts.AlreadyEnrolled && remote.nodeID != job.NodeID {
		s.failJob(ctx, job, s.identityMismatchCode(ctx, remote.nodeID))
		return
	}
	if !remote.facts.AlreadyEnrolled && remote.nodeID != "" {
		s.failJob(ctx, job, "node_identity_unreadable")
		return
	}
	arch, code := supportedPreflightFor(remote.facts, host)
	if code != "" {
		s.failJob(ctx, job, code)
		return
	}
	if host && !secret.SubHostSkipDNS {
		// both names must point at the server, the AAAA records at its IPv6 now that the preflight told it
		if err := s.cfg.SubHost.CheckInstallDNS(ctx, job.SSHHost, secret.SubHostDomain, secret.SubHostSiteName, remote.ipv6); err != nil {
			if ctx.Err() == nil {
				s.failJob(ctx, job, "subscription_host_dns_mismatch")
			}
			return
		}
	}

	binary, size, digest, err := s.cfg.Binaries.OpenNodeBinary(ctx, "linux", arch)
	if err != nil || binary == nil {
		s.failJob(ctx, job, "agent_bundle_unavailable")
		return
	}
	defer binary.Close()
	if size < 1 || size > maxBinaryBytes || remote.facts.DiskAvailableBytes < uint64(size)+(64<<20) {
		s.failJob(ctx, job, "insufficient_disk_space")
		return
	}
	nodeState, _, stateErr := s.cfg.Nodes.ProvisionNodeState(ctx, job.NodeID)
	if stateErr != nil && !errors.Is(stateErr, store.ErrNotFound) {
		s.failJob(ctx, job, "node_state_unavailable")
		return
	}
	if errors.Is(stateErr, store.ErrNotFound) && remote.facts.AlreadyEnrolled {
		s.failJob(ctx, job, "node_state_unavailable")
		return
	}
	if nodeState == "retired" {
		s.failJob(ctx, job, "node_retired")
		return
	}

	// The panel's own way back in comes before anything changes on the host: an own-key install whose panel key the server
	// does not take stops here, not with an agent running and no saved access. For a password install it is optional.
	panelFingerprint := ""
	if secret.Method == "panel_key" {
		key, _, keyErr := s.ensurePanelSSHKey(ctx)
		if keyErr != nil {
			s.failJob(ctx, job, "credentials_unavailable")
			return
		}
		panelFingerprint = key.Fingerprint
	} else if secret.InstallPanelKey {
		if err := s.setPhase(ctx, &job, "access", "installing_panel_key", secret); err != nil {
			return
		}
		if !s.mayContinue(ctx, &job) {
			return
		}
		panelFingerprint, err = s.installPanelSSHKey(ctx, conn, target, secret.Username, job.HostFingerprint)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			if secret.Method == "private_key" {
				s.failJob(ctx, job, publicAuthorizedKeysCode(err))
				return
			}
			if recordErr := s.recordAccessEvent(ctx, job, publicAuthorizedKeysCode(err)); recordErr != nil {
				s.cfg.Log.Error("record optional panel SSH key installation failure", "job_id", job.ID, "err", recordErr)
			}
			panelFingerprint = ""
		}
	}

	if !remote.facts.Nftables {
		// Installing a package changes the owner's server: it is a step of its own, shown by name in the wizard, and a
		// server that cannot get it stops here, before the agent is put on a host where half of it would not work.
		if err := s.setPhase(ctx, &job, "nftables", "installing_nftables", secret); err != nil {
			return
		}
		if !s.mayContinue(ctx, &job) {
			return
		}
		if err := installNftables(ctx, conn); err != nil {
			if ctx.Err() == nil {
				s.failJob(ctx, job, "nftables_install_failed")
			}
			return
		}
	}

	if err := s.setPhase(ctx, &job, "firewall", "preparing_host_firewall", secret); err != nil {
		return
	}
	if !s.mayContinue(ctx, &job) {
		return
	}
	if err := prepareHostFirewall(ctx, conn, job.SSHPort); err != nil {
		if ctx.Err() == nil {
			s.failJob(ctx, job, "host_firewall_configuration_failed")
		}
		return
	}

	if !remote.facts.AlreadyEnrolled || host {
		// A used token is replayable only briefly. If the panel recorded enrollment but the
		// node did not finish writing its identity, rotate the token and retry with the same
		// persisted CSR key. A subscription host enrols again on every attempt (its role and its
		// site's pin come with the enrolment): once the server is enrolled, its token is spent
		// on a key --offline-csr --force replaces, so it always gets a new one.
		if nodeState == "active" || secret.EnrollmentToken == "" || secret.TokenExpiresUnix <= s.cfg.Now().Unix() || secret.CAFingerprint == "" ||
			(host && remote.facts.AlreadyEnrolled) {
			spec := NodeSpec{ID: job.NodeID, Name: job.Name, Address: job.Address, CountryCode: job.CountryCode, Location: job.Location, Provider: job.Provider, Sharing: job.Sharing}
			now := s.cfg.Now().UTC()
			expires := now.Add(defaultEnrollmentTTL)
			token, caFingerprint, err := s.cfg.Nodes.CreateProvisionEnrollment(ctx, spec, job.CreatedBy, now, expires)
			if err != nil {
				s.failJob(ctx, job, publicEnrollmentCode(err))
				return
			}
			secret.EnrollmentToken, secret.CAFingerprint = token, caFingerprint
			secret.TokenExpiresUnix = expires.Unix()
			if !validCAFingerprint(caFingerprint) {
				s.failJob(ctx, job, "panel_ca_unavailable")
				return
			}
			if err := s.persistSecret(ctx, job.ID, &job, secret); err != nil {
				s.failJob(ctx, job, "job_state_unavailable")
				return
			}
		}
	}

	if err := s.setPhase(ctx, &job, "transfer", "uploading_agent", secret); err != nil {
		return
	}
	if !s.mayContinue(ctx, &job) {
		return
	}
	if err := uploadBinary(ctx, conn, binary, size, digest); err != nil {
		if ctx.Err() == nil {
			s.failJob(ctx, job, "agent_transfer_failed")
		}
		return
	}
	if !s.mayContinue(ctx, &job) {
		return
	}
	if err := runSSH(ctx, conn, "install -o root -g root -m 0755 /root/mistgate-node.new /root/mistgate-node && rm -f /root/mistgate-node.new", nil, 20*time.Second); err != nil {
		if ctx.Err() == nil {
			s.failJob(ctx, job, "agent_install_failed")
		}
		return
	}

	var sitePin string
	if !remote.facts.AlreadyEnrolled || host { // a host enrols again: the role and its site's pin come with the enrolment
		if err := s.setPhase(ctx, &job, "enrollment", "enrolling_node", secret); err != nil {
			return
		}
		if !s.mayContinue(ctx, &job) {
			return
		}
		if host {
			sitePin, err = s.runSessionEnrollment(ctx, conn, job, secret, remote.facts.AlreadyEnrolled)
		} else {
			err = runEnrollment(ctx, conn, s.cfg, secret.CAFingerprint, secret.EnrollmentToken)
		}
		if err != nil {
			if ctx.Err() == nil {
				s.failJob(ctx, job, "node_enrollment_failed")
			}
			return
		}
	}
	if host {
		if !s.mayContinue(ctx, &job) {
			return
		}
		if sitePin == "" { // the node printed no pin for its site: the panel could never verify the host
			s.failJob(ctx, job, "node_enrollment_failed")
			return
		}
		if err := s.cfg.SubHost.ActivateInstalled(ctx, job.CreatedBy, job.NodeID, secret.SubHostDomain, secret.SubHostSiteName, secret.SubHostPath, sitePin); err != nil {
			if ctx.Err() == nil {
				s.cfg.Log.Warn("subscription host not activated", "code", "sub_host_activation_failed", "job_id", job.ID, "err", err)
				s.failJob(ctx, job, "subscription_host_activation_failed")
			}
			return
		}
		// From here a job that does not complete turns the role off again: the panel would otherwise dial a host whose agent
		// may never run.
		defer func() {
			if job.Phase == "completed" {
				return
			}
			if err := s.cfg.SubHost.DeactivateInstalled(context.WithoutCancel(ctx), job.CreatedBy, job.NodeID); err != nil {
				s.cfg.Log.Error("subscription host not deactivated after a failed install", "code", "sub_host_deactivation_failed", "job_id", job.ID, "err", err)
			}
		}()
	}

	if err := s.setPhase(ctx, &job, "install", "starting_agent", secret); err != nil {
		return
	}
	if !s.mayContinue(ctx, &job) {
		return
	}
	if err := runSSH(ctx, conn, "/root/mistgate-node install", nil, 45*time.Second); err != nil {
		if ctx.Err() == nil {
			s.failJob(ctx, job, "systemd_install_failed")
		}
		return
	}
	if err := s.setPhase(ctx, &job, "waiting_node", "waiting_for_agent", secret); err != nil {
		return
	}
	if err := s.waitOnline(ctx, job.NodeID); err != nil {
		if ctx.Err() == nil {
			if errors.Is(err, store.ErrNodeRetired) {
				s.failJob(ctx, job, "node_retired")
			} else if host {
				// The host's agent reaches the panel only inside the bridge the panel dials: the fault is on that path.
				s.failJob(ctx, job, "subscription_host_tunnel_down")
			} else {
				s.failJob(ctx, job, "node_not_connected")
			}
		}
		return
	}
	if s.finishJob(ctx, job, secret, panelFingerprint) {
		job.Phase = "completed"
	}
}

func (s *Service) watchWorkerCancellation(ctx context.Context, jobID string, stop <-chan struct{}, cancel context.CancelFunc) {
	ticker := time.NewTicker(cancelPoll)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-stop:
			return
		case <-ticker.C:
			state, err := s.st.NodeProvisionJobState(ctx, jobID)
			if errors.Is(err, store.ErrNotFound) {
				cancel()
				return
			}
			if err == nil && state != "running" {
				cancel()
				return
			}
		}
	}
}

// mayContinue checks persisted state immediately before a remote mutation. The watcher cancels commands
// already in flight; such a command can still have an unknown partial outcome on the remote host.
func (s *Service) mayContinue(ctx context.Context, job *store.NodeProvisionJob) bool {
	if ctx.Err() != nil {
		return false
	}
	state, err := s.st.NodeProvisionJobState(ctx, job.ID)
	if err == nil && state == "running" {
		return true
	}
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		s.failJob(ctx, *job, "job_state_unavailable")
	}
	return false
}

func (s *Service) setPhase(ctx context.Context, job *store.NodeProvisionJob, phase, code string, secret credentials) error {
	sealed, err := s.sealCredentials(job.ID, secret)
	if err != nil {
		s.failJob(ctx, *job, "job_state_unavailable")
		return err
	}
	now := s.cfg.Now().UTC()
	if err := s.st.UpdateRunningNodeProvisionJobWithEvent(ctx, job.ID, "running", phase, "", sealed, code, now); err != nil {
		s.failJob(ctx, *job, "job_state_unavailable")
		return err
	}
	job.Phase, job.UpdatedAt, job.Secret = phase, now, sealed
	return nil
}

func (s *Service) persistSecret(ctx context.Context, id string, job *store.NodeProvisionJob, secret credentials) error {
	sealed, err := s.sealCredentials(id, secret)
	if err != nil {
		return err
	}
	if err := s.st.UpdateRunningNodeProvisionJob(ctx, id, "running", job.Phase, "", sealed, s.cfg.Now().UTC()); err != nil {
		return err
	}
	job.Secret = sealed
	return nil
}

func (s *Service) failJob(ctx context.Context, job store.NodeProvisionJob, code string) {
	if ctx.Err() != nil {
		return
	}
	now := s.cfg.Now().UTC()
	residual := s.residualSecret(job)
	if err := s.st.UpdateRunningNodeProvisionJobWithEvent(ctx, job.ID, "failed", "failed", code, residual, code, now); err != nil {
		if errors.Is(err, store.ErrConflict) {
			return // A cancellation or another terminal transition won the race.
		}
		s.cfg.Log.Error("mark node provisioning failed", "job_id", job.ID, "error_code", code, "err", err)
		if fallbackErr := s.st.UpdateRunningNodeProvisionJob(ctx, job.ID, "failed", "failed", code, residual, now); fallbackErr != nil {
			s.cfg.Log.Error("clear failed node provisioning job secret", "job_id", job.ID, "err", fallbackErr)
		}
		return
	}
	s.cfg.Log.Warn("node provisioning failed", "job_id", job.ID, "error_code", code)
}

// residualSecret is what a failed job keeps of its secret for a retry: of a subscription host install its role (no login, no
// token); of any other job nothing.
func (s *Service) residualSecret(job store.NodeProvisionJob) []byte {
	fields := s.hostFields(job.ID, job.Secret)
	if fields.SubHostDomain == "" {
		return []byte{}
	}
	sealed, err := s.sealCredentials(job.ID, fields)
	if err != nil {
		return []byte{}
	}
	return sealed
}

// finishJob completes the job; false: it could not (the job is failed instead).
func (s *Service) finishJob(ctx context.Context, job store.NodeProvisionJob, secret credentials, panelFingerprint string) bool {
	now := s.cfg.Now().UTC()
	access := store.NodeServerAccess{
		NodeID: job.NodeID, NodeName: job.Name, SSHHost: job.SSHHost, SSHPort: job.SSHPort,
		SSHUser: secret.Username, HostFingerprint: job.HostFingerprint, PanelKeyFingerprint: panelFingerprint,
	}
	if secret.Method == "panel_key" || secret.Method == "private_key" {
		if panelFingerprint == "" {
			s.failJob(ctx, job, "ssh_panel_key_not_accepted")
			return false
		}
		access.Password = []byte{}
	} else {
		plain := []byte(secret.Password)
		access.Password = s.vault.Seal(plain, store.NodeServerAccessPasswordAAD(job.NodeID))
		clearBytes(plain)
		access.PasswordLogin = true
	}
	if err := s.st.CompleteNodeProvisionJob(ctx, job.ID, access, now); err != nil {
		s.cfg.Log.Error("complete node provisioning job", "job_id", job.ID, "err", err)
		s.failJob(ctx, job, "job_state_unavailable")
		return false
	}
	_ = s.auditAs(context.WithoutCancel(ctx), job.CreatedBy, "node.ssh_provision_complete", map[string]string{"job_id": job.ID, "node_id": job.NodeID, "name": job.Name})
	secret.Password, secret.EnrollmentToken = "", ""
	clear(secret.PrivateKey)
	return true
}

func (s *Service) recordAccessEvent(ctx context.Context, job store.NodeProvisionJob, code string) error {
	return s.st.UpdateRunningNodeProvisionJobWithEvent(ctx, job.ID, "running", "access", "", job.Secret, code, s.cfg.Now().UTC())
}

// finishCancellation ends a job whose cancel was asked while it ran. A subscription host install keeps its role
// (residualSecret): a retry of it is a host install again.
func (s *Service) finishCancellation(job store.NodeProvisionJob) {
	jobID := job.ID
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	changed, err := s.st.FinishCancelledNodeProvisionJob(ctx, jobID, s.cfg.Now().UTC(), s.residualSecret(job))
	if err != nil {
		s.cfg.Log.Error("finish cancelled node provisioning job", "job_id", jobID, "err", err)
		return
	}
	if changed {
		s.cfg.Log.Warn("node provisioning cancelled; remote state may be partial", "job_id", jobID)
	}
}

func (s *Service) waitOnline(ctx context.Context, nodeID string) error {
	deadline := time.NewTimer(s.cfg.WaitOnline)
	defer deadline.Stop()
	ticker := time.NewTicker(s.cfg.RetryDelay)
	defer ticker.Stop()
	for {
		state, connected, err := s.cfg.Nodes.ProvisionNodeState(ctx, nodeID)
		if err != nil {
			return err
		}
		if state == "retired" {
			return store.ErrNodeRetired
		}
		if connected {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return errors.New("provision: timed out waiting for the node")
		case <-ticker.C:
		}
	}
}

func readPreflight(ctx context.Context, conn *Connection, panelAddr string) (*remotePreflight, error) {
	return readPreflightFor(ctx, conn, panelAddr, false)
}

const offlinePreflightCommand = remotePreflightScript + "printf 'panel_reachable=%s\\n' no\n"

func readRecoveryPreflight(ctx context.Context, conn *Connection) (*remotePreflight, error) {
	output, status, err := runRecoverySSH(ctx, conn, offlinePreflightCommand, nil, 20*time.Second, 16<<10)
	if err != nil {
		return nil, err
	}
	if status != 0 {
		return nil, errors.New("provision: remote command failed")
	}
	return parsePreflightFacts(output, true)
}

// readPreflightFor reads the host's facts; allowUnreachable: a panel the host cannot reach is a fact, not a failure (the first
// subscription host, which is what makes the panel reachable).
func readPreflightFor(ctx context.Context, conn *Connection, panelAddr string, allowUnreachable bool) (*remotePreflight, error) {
	command := offlinePreflightCommand
	if panelAddr != "" || !allowUnreachable {
		var err error
		command, err = preflightCommand(panelAddr)
		if err != nil {
			return nil, preflightFailure("panel_address_not_configured")
		}
	}
	output, err := runSSHCapture(ctx, conn, command, nil, 20*time.Second, 16<<10)
	if err != nil {
		return nil, err
	}
	return parsePreflightFacts(output, allowUnreachable)
}

// installNftables runs remoteNftablesInstallScript. The timeout is the lock wait (5 minutes) plus two apt-get runs on a
// slow mirror; a script that is cut by it may leave apt half way, which the next try finishes.
func installNftables(ctx context.Context, conn *Connection) error {
	return runSSH(ctx, conn, "sh -s", strings.NewReader(remoteNftablesInstallScript), nftablesInstallTimeout)
}

const nftablesInstallTimeout = 15 * time.Minute

func prepareHostFirewall(ctx context.Context, conn *Connection, sshPort uint16) error {
	if sshPort == 0 {
		return errors.New("provision: invalid SSH port for firewall preparation")
	}
	return runSSH(ctx, conn, "sh -s -- "+strconv.Itoa(int(sshPort)), strings.NewReader(remoteFirewallPreparationScript), 30*time.Second)
}

func parsePreflightOutput(output []byte) (*remotePreflight, error) {
	return parsePreflightFacts(output, false)
}

func parsePreflightFacts(output []byte, allowUnreachable bool) (*remotePreflight, error) {
	values := make(map[string]string, 12)
	allowed := map[string]struct{}{
		"distribution": {}, "version": {}, "kernel": {}, "architecture": {}, "cpu_count": {},
		"memory_bytes": {}, "disk_available_bytes": {}, "systemd": {}, "already_enrolled": {},
		"existing_node_id": {}, "panel_reachable": {}, "nftables": {}, "ipv6": {},
	}
	for _, line := range strings.Split(strings.TrimSpace(string(output)), "\n") {
		key, value, ok := strings.Cut(strings.TrimSuffix(line, "\r"), "=")
		if !ok || key == "" || len(value) > 256 {
			return nil, invalidPreflightFacts()
		}
		if _, ok := allowed[key]; !ok {
			return nil, invalidPreflightFacts()
		}
		if _, exists := values[key]; exists {
			return nil, invalidPreflightFacts()
		}
		values[key] = value
	}
	get := func(key string) (string, bool) {
		v, ok := values[key]
		return v, ok
	}
	parseUint := func(key string, bits int) (uint64, error) {
		v, ok := get(key)
		if !ok || v == "" {
			return 0, invalidPreflightFacts()
		}
		return strconv.ParseUint(v, 10, bits)
	}
	distribution, ok := get("distribution")
	if !ok {
		return nil, invalidPreflightFacts()
	}
	version, ok := get("version")
	if !ok {
		return nil, invalidPreflightFacts()
	}
	kernel, ok := get("kernel")
	if !ok || kernel == "" || strings.ContainsAny(kernel, "\x00\r") {
		return nil, invalidPreflightFacts()
	}
	architecture, ok := get("architecture")
	if !ok {
		return nil, invalidPreflightFacts()
	}
	cpus, err := parseUint("cpu_count", 32)
	if err != nil {
		return nil, invalidPreflightFacts()
	}
	memory, err := parseUint("memory_bytes", 64)
	if err != nil {
		return nil, invalidPreflightFacts()
	}
	disk, err := parseUint("disk_available_bytes", 64)
	if err != nil {
		return nil, invalidPreflightFacts()
	}
	systemd, ok := get("systemd")
	if !ok || systemd != "yes" && systemd != "no" {
		return nil, invalidPreflightFacts()
	}
	enrolled, ok := get("already_enrolled")
	if !ok || enrolled != "yes" && enrolled != "no" {
		return nil, invalidPreflightFacts()
	}
	nodeID, ok := get("existing_node_id")
	if !ok {
		return nil, invalidPreflightFacts()
	}
	if enrolled == "yes" && !nodeIDPattern.MatchString(nodeID) || enrolled == "no" && nodeID != "" {
		return nil, preflightFailure("node_identity_unreadable")
	}
	nftables, ok := get("nftables")
	if !ok || nftables != "yes" && nftables != "no" {
		return nil, invalidPreflightFacts()
	}
	panelReachable, ok := get("panel_reachable")
	if !ok || panelReachable != "yes" && panelReachable != "no" {
		return nil, invalidPreflightFacts()
	}
	if panelReachable != "yes" && !allowUnreachable {
		return nil, preflightFailure("panel_unreachable")
	}
	var ipv6 []netip.Addr
	if v, _ := get("ipv6"); v != "" {
		for _, f := range strings.Split(v, ",") {
			a, err := netip.ParseAddr(f)
			if err != nil || !a.Is6() || a.Is4In6() || a.Zone() != "" || len(ipv6) >= 4 {
				return nil, invalidPreflightFacts()
			}
			ipv6 = append(ipv6, a)
		}
	}
	return &remotePreflight{
		facts: &adminv1.NodePreflight{
			Distribution: distribution, Version: version, Kernel: kernel, Architecture: architecture,
			CpuCount: uint32(cpus), MemoryBytes: memory, DiskAvailableBytes: disk,
			Systemd: systemd == "yes", AlreadyEnrolled: enrolled == "yes", PanelReachable: panelReachable == "yes", Nftables: nftables == "yes",
		},
		nodeID: nodeID,
		ipv6:   ipv6,
	}, nil
}

func preflightCommand(panelAddr string) (string, error) {
	host, port, err := net.SplitHostPort(panelAddr)
	if err != nil || host == "" || port == "" {
		return "", errors.New("provision: invalid panel address")
	}
	// The probe dials each address of the host, IPv4 first, at most three, 3 s each: bash's /dev/tcp tries one address, and a
	// server whose IPv6 is configured but goes nowhere hangs on the first (IPv6) answer, while the agent's dialer falls back to
	// IPv4 and connects. The budget stays well inside the 20 s preflight: an unanswered SYN would otherwise hang for about two
	// minutes and the panel would report ssh_preflight_timeout instead of panel_unreachable.
	return remotePreflightScript + `
probe_timeout=""
if command -v timeout >/dev/null 2>&1; then probe_timeout="timeout 3"; fi
panel_reachable=no
if command -v bash >/dev/null 2>&1; then
  probe_addrs=$( { getent ahostsv4 ` + shellQuote(host) + ` 2>/dev/null; getent ahostsv6 ` + shellQuote(host) + ` 2>/dev/null; } | awk '!seen[$1]++ {print $1}' | head -n 3)
  [ -n "$probe_addrs" ] || probe_addrs=` + shellQuote(host) + `
  for probe_addr in $probe_addrs; do
    if $probe_timeout bash -c 'exec 3<>/dev/tcp/$1/$2' mistgate-probe "$probe_addr" ` + shellQuote(port) + ` >/dev/null 2>&1; then
      panel_reachable=yes
      break
    fi
  done
fi
printf 'panel_reachable=%s\n' "$panel_reachable"
`, nil
}

func supportedPreflight(facts *adminv1.NodePreflight) (string, string) {
	return supportedPreflightFor(facts, false)
}

func supportedPreflightFor(facts *adminv1.NodePreflight, allowUnreachable bool) (string, string) {
	if facts == nil {
		return "", "ssh_preflight_failed"
	}
	if facts.Distribution == "ubuntu" {
		if !versionAtLeast(facts.Version, 22, 4) {
			return "", "unsupported_os_version"
		}
	} else if facts.Distribution == "debian" {
		if !versionAtLeast(facts.Version, 12, 0) {
			return "", "unsupported_os_version"
		}
	} else {
		return "", "unsupported_os"
	}
	if !facts.Systemd {
		return "", "systemd_required"
	}
	if facts.CpuCount == 0 || facts.MemoryBytes < 256<<20 {
		return "", "insufficient_resources"
	}
	if !facts.PanelReachable && !allowUnreachable {
		return "", "panel_unreachable"
	}
	arch, ok := supportedArchitecture(facts.Architecture)
	if !ok {
		return "", "unsupported_architecture"
	}
	return arch, ""
}

func supportedArchitecture(raw string) (string, bool) {
	switch raw {
	case "x86_64", "amd64":
		return "amd64", true
	case "aarch64", "arm64":
		return "arm64", true
	default:
		return "", false
	}
}

// uploadBinary streams the agent into a temporary file and proves the node holds exactly the signed bytes, twice: the
// digest of what was read from the source (a corrupted or replaced source), then the digest of the file on the node.
// The second is not redundant: when the connection drops or the sending process restarts mid-stream, `cat` sees the end
// of its input and exits 0 on a truncated file, which only a look at the file itself reveals.
func uploadBinary(ctx context.Context, conn *Connection, binary io.Reader, size int64, expected string) error {
	const remotePath = "/root/mistgate-node.new"
	limited := &io.LimitedReader{R: binary, N: size + 1}
	digest := sha256.New()
	input := io.TeeReader(limited, digest)
	if err := runSSH(ctx, conn, "cat > "+remotePath, input, 3*time.Minute); err != nil {
		return err
	}
	read := size + 1 - limited.N
	if read != size || hex.EncodeToString(digest.Sum(nil)) != expected {
		_ = runSSH(ctx, conn, "rm -f "+remotePath, nil, 10*time.Second)
		return errors.New("provision: agent digest mismatch")
	}
	output, err := runSSHCapture(ctx, conn, "sha256sum "+remotePath, nil, time.Minute, 4<<10)
	if err == nil {
		if fields := strings.Fields(string(output)); len(fields) == 0 || fields[0] != expected {
			err = errors.New("provision: agent digest mismatch on the node")
		}
	}
	if err != nil {
		if ctx.Err() == nil {
			_ = runSSH(ctx, conn, "rm -f "+remotePath, nil, 10*time.Second)
		}
		return err
	}
	return nil
}

// enrollCommand registers the node with the one-time token (sent on stdin, never in the command line):
// over the signed link when selected, else over mTLS.
func enrollCommand(cfg Config, caFingerprint string) string {
	command := "/root/mistgate-node enroll "
	panelAddr, link := cfg.enrollmentEndpoint()
	if link != "" {
		command += "--link-url " + shellQuote(link)
	} else {
		command += "--panel " + shellQuote(panelAddr) + " --sni " + shellQuote(cfg.AgentSNI)
	}
	return command + " --ca-sha256 " + shellQuote(caFingerprint) + " --token-stdin --resume-key"
}

func runEnrollment(ctx context.Context, conn *Connection, cfg Config, caFingerprint, token string) error {
	return runSSH(ctx, conn, enrollCommand(cfg, caFingerprint), strings.NewReader(token+"\n"), 45*time.Second)
}

func runSSH(ctx context.Context, conn *Connection, command string, input io.Reader, timeout time.Duration) error {
	_, err := runSSHCapture(ctx, conn, command, input, timeout, 0)
	return err
}

func runSSHCapture(ctx context.Context, conn *Connection, command string, input io.Reader, timeout time.Duration, outputLimit int) ([]byte, error) {
	output, exitCode, err := runSSHCaptureWithExit(ctx, conn, command, input, timeout, outputLimit, true)
	if err != nil {
		return nil, err
	}
	if exitCode != 0 {
		return nil, errors.New("provision: remote command failed")
	}
	return output, nil
}

// runSSHCaptureAsUser runs a command as the authenticated login without the provisioning sudo wrapper and preserves
// ssh.ExitError status codes for the authorized_keys compare-and-swap scripts.
func runSSHCaptureAsUser(ctx context.Context, conn *Connection, command string, input io.Reader, timeout time.Duration, outputLimit int) ([]byte, int, error) {
	return runSSHCaptureWithExit(ctx, conn, command, input, timeout, outputLimit, false)
}

func runSSHCaptureWithExit(ctx context.Context, conn *Connection, command string, input io.Reader, timeout time.Duration, outputLimit int, privileged bool) ([]byte, int, error) {
	return runSSHCaptureOnConnection(ctx, conn, command, input, timeout, outputLimit, privileged, false)
}

// Unlike the shared provision runner, recovery owns this connection. Closing
// it on cancellation also interrupts an SSH peer that never opens the channel.
func runRecoverySSH(ctx context.Context, conn *Connection, command string, input io.Reader, timeout time.Duration, outputLimit int) ([]byte, int, error) {
	return runSSHCaptureOnConnection(ctx, conn, command, input, timeout, outputLimit, true, true)
}

func runSSHCaptureOnConnection(ctx context.Context, conn *Connection, command string, input io.Reader, timeout time.Duration, outputLimit int, privileged, owned bool) ([]byte, int, error) {
	opCtx := ctx
	var stop func() bool
	if owned {
		var cancel context.CancelFunc
		opCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
		stop = context.AfterFunc(opCtx, func() { _ = conn.Close() })
		defer stop()
	}
	var opening *time.Timer
	if !owned {
		// A server that never answers "open session" is only left by closing the connection. A command that has its
		// session and runs over time ends that session alone (below).
		opening = time.AfterFunc(timeout, func() { _ = conn.Close() })
	}
	session, err := conn.NewSession()
	if opening != nil && !opening.Stop() {
		return nil, 0, context.DeadlineExceeded
	}
	if owned && opCtx.Err() != nil {
		return nil, 0, opCtx.Err()
	}
	if err != nil {
		return nil, 0, err
	}
	defer session.Close()
	session.Stdin = input
	var captured *limitedBuffer
	if outputLimit > 0 {
		captured = &limitedBuffer{limit: outputLimit}
		session.Stdout, session.Stderr = captured, captured
	} else {
		session.Stdout, session.Stderr = io.Discard, io.Discard
	}
	if !owned {
		var cancel context.CancelFunc
		opCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
		stop = context.AfterFunc(opCtx, func() { _ = session.Close() })
	}
	if privileged {
		command = conn.PrivilegedCommand(command)
	}
	err = session.Run(command)
	stop()
	if opCtx.Err() != nil {
		return nil, 0, opCtx.Err()
	}
	exitCode := 0
	if err != nil {
		var exitErr *ssh.ExitError
		if !errors.As(err, &exitErr) {
			return nil, 0, errors.New("provision: remote command failed")
		}
		exitCode = exitErr.ExitStatus()
	}
	if captured != nil {
		if captured.truncated {
			return nil, 0, preflightFailure("preflight_output_invalid")
		}
		return captured.Bytes(), exitCode, nil
	}
	return nil, exitCode, nil
}

type limitedBuffer struct {
	mu        sync.Mutex
	buf       []byte
	limit     int
	truncated bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	remaining := b.limit - len(b.buf)
	if remaining > 0 {
		if len(p) > remaining {
			b.buf = append(b.buf, p[:remaining]...)
			b.truncated = true
		} else {
			b.buf = append(b.buf, p...)
		}
	} else if len(p) > 0 {
		b.truncated = true
	}
	return len(p), nil
}

func (b *limitedBuffer) Bytes() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]byte(nil), b.buf...)
}

func publicSSHCode(err error) string {
	switch {
	case errors.Is(err, ErrUnsafeTarget), errors.Is(err, ErrNoAddress):
		return "ssh_target_not_public"
	case errors.Is(err, ErrPlatformRefused):
		return "ssh_target_refused"
	case errors.Is(err, ErrHostKey):
		return "ssh_host_key_changed"
	case errors.Is(err, ErrAuthRejected):
		return "ssh_authentication_failed"
	case errors.Is(err, ErrNoPasswordAuth):
		return "ssh_password_auth_unavailable"
	case errors.Is(err, context.Canceled):
		return "ssh_connection_canceled"
	case isTimeoutError(err):
		return "ssh_connection_timeout"
	}
	var authErr ssh.ServerAuthError
	if errors.As(err, &authErr) {
		return "ssh_authentication_failed"
	}
	var authErrPtr *ssh.ServerAuthError
	if errors.As(err, &authErrPtr) && authErrPtr != nil {
		return "ssh_authentication_failed"
	}
	return "ssh_connection_failed"
}

// identityMismatchCode is the code of a server whose /var/lib/mistgate-node belongs to another node than the job's. When
// the panel runs that node (it is known and not retired) the answer says so, and never suggests deleting its directory;
// for a node the panel does not know or has retired, the directory may be cleared by the owner.
func (s *Service) identityMismatchCode(ctx context.Context, nodeID string) string {
	if row, err := s.st.Node(ctx, nodeID); err == nil && row.State != "retired" {
		return "node_identity_known"
	}
	return "node_identity_mismatch"
}

func publicPreflightCode(err error) string {
	var code preflightFailure
	if errors.As(err, &code) {
		return string(code)
	}
	if errors.Is(err, context.Canceled) {
		return "ssh_preflight_canceled"
	}
	if isTimeoutError(err) {
		return "ssh_preflight_timeout"
	}
	return "ssh_preflight_failed"
}

func publicEnrollmentCode(err error) string {
	switch {
	case errors.Is(err, store.ErrConflict):
		return "node_name_taken"
	case errors.Is(err, store.ErrNodeRetired):
		return "node_retired"
	default:
		return "node_enrollment_unavailable"
	}
}

func validCAFingerprint(value string) bool {
	if len(value) != sha256.Size*2 {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}

// runSessionEnrollment enrols the first subscription host without the node dialling the panel: the node keeps its key in
// enroll-pending.pem and hands over a CSR (an interrupted job gets a CSR of the same key again), the panel issues the
// certificate here, and the node stores it with the role. The role and the link address (both hold secrets) go on stdin, never
// in the command line (sudo logs it, /proc shows it). Of the node's output only the CSR line and the pin line are read; nothing
// of it is logged. again: the server is enrolled already (an earlier attempt): it enrols again, replacing that identity.
func (s *Service) runSessionEnrollment(ctx context.Context, conn *Connection, job store.NodeProvisionJob, secret credentials, again bool) (string, error) {
	force := ""
	if again {
		force = " --force"
	}
	output, err := runSSHCapture(ctx, conn, "/root/mistgate-node enroll --offline-csr"+force, nil, 30*time.Second, 4<<10)
	if err != nil {
		return "", err
	}
	csr, err := parseOfflineCSR(output)
	if err != nil {
		return "", err
	}
	nodeID, certPEM, caPEM, err := s.cfg.Nodes.EnrollInSession(ctx, secret.EnrollmentToken, csr)
	if err != nil {
		return "", err
	}
	if nodeID != job.NodeID {
		return "", errors.New("provision: the enrolment token belongs to another node")
	}
	role, err := json.Marshal(offlineRole{LinkURL: s.cfg.subHostLink(secret.SubHostDomain), SubHost: offlineSubHost{
		Names: []string{secret.SubHostDomain}, Path: secret.SubHostPath, SiteName: secret.SubHostSiteName}})
	if err != nil {
		return "", err
	}
	in := append(append(append(role, '\n'), certPEM...), caPEM...)
	command := "/root/mistgate-node enroll --offline-finish --node-id " + shellQuote(nodeID) + " --ca-sha256 " + shellQuote(secret.CAFingerprint) + force
	out, err := runSSHCapture(ctx, conn, command, bytes.NewReader(in), 45*time.Second, 1<<10)
	clear(in)
	if err != nil {
		return "", err
	}
	return parseSitePin(out), nil
}

// offlineRole is the role line of `enroll --offline-finish` (internal/node/agent OfflineRole).
type offlineRole struct {
	LinkURL string         `json:"link_url"`
	SubHost offlineSubHost `json:"sub_host"`
}

type offlineSubHost struct {
	Names    []string `json:"names"`
	Path     string   `json:"path"`
	SiteName string   `json:"site_name,omitempty"`
}

// parseOfflineCSR reads the `csr=<base64 DER>` line of `enroll --offline-csr`.
func parseOfflineCSR(output []byte) ([]byte, error) {
	for _, line := range strings.Split(string(output), "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "csr="); ok {
			der, err := base64.StdEncoding.DecodeString(v)
			if err != nil || len(der) == 0 {
				return nil, errors.New("provision: unreadable CSR from the node")
			}
			return der, nil
		}
	}
	return nil, errors.New("provision: no CSR from the node")
}

// parseSitePin reads the `pin=<sha256 hex>` line of `enroll --offline-finish`; "" when there is none (the node's site on 443 is
// an inbound's, whose pin the node reports itself).
func parseSitePin(output []byte) string {
	for _, line := range strings.Split(string(output), "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "pin="); ok && len(v) == 64 {
			if _, err := hex.DecodeString(v); err == nil {
				return strings.ToLower(v)
			}
		}
	}
	return ""
}
