# 0020. Subscription mirrors: chosen nodes answer when the panel cannot

Status: accepted, 2026-12-22. Reverses the owner's decision of 2026-10-06 not to build mirrors.

## Context

A subscription has one address, the panel's. When that address, its name or its IP is blocked, or the panel is down, no
app can refresh its servers, although the nodes still work. Three facts shape the answer:

- An app's fetch writes: it registers the device by its HWID and issues credentials for it. Without the panel a mirror
  can only repeat an answer the panel already gave.
- Mobile networks in Russia cut TLS to many foreign hosts after 16 KB, and in whitelist mode pass only Russian addresses.
- Most apps keep one subscription URL and check no signature. Only our own client can try several and verify them.

## Decision

**Mirrors live on nodes the owner chooses.** A mirror has a name and a certificate of its own on the node, never the
subscription subdomain of [0018](0018-panel-behind-nat.md), whose key stays in the panel. A node in Russia is the first
choice for mobile networks, a node abroad the second. File storage comes later and only for the Mistgate client.
Cloudflare waits for measurements.

**Live first, a snapshot second.** The mirror passes the request on to the panel's public subscription address and the
answer is fresh. When the panel cannot be asked it repeats the last snapshot for that device.

**A mirror proves itself with a pass.** A request it passes on carries the node's id and an HMAC of that id and the time the
node was chosen, under a key from the vault master key, and the address of its client. For a trusted pass the panel limits by
that address, under keys of that mirror, and marks its answers; anywhere but the subscriptions the pass is worth nothing. So a
hostile mirror can claim any client address: it can lock out only the people behind itself and fill the audit and the count of
networks with what it likes, and it cannot reach the admin or the agents. Whether "the panel is away" is decided by the outcome
of the request, not by the agent's session.

**A snapshot is encrypted with the subscription token and signed by the panel.** The format is `internal/submirror`:

- The file is found by SHA-256 of the token under a domain of its own, so an id does not match the token hash in the
  panel's database. The device is an HMAC of its HWID under a key from the token.
- The answer (headers and body, gzip) is sealed with AES-256-GCM. The key is HKDF-SHA256 of the token. A stolen disk
  or a storage provider holds neither tokens nor answers.
- Ed25519 signs the whole record, the ciphertext included, so a node checks a record without knowing the token.
- The format has a version. Another repository implements it from the byte layout and the fixed test vector.

**The Mistgate client goes through a mirror sealed.** It needs no snapshots, since it keeps the last answer itself; it needs a way
to the living panel. Its device key is a lasting secret, so a mirror never sees it. The client seals its sync with HPKE
(RFC 9180, `crypto/hpke`) for a key of the panel, and the panel seals the answer with a key exported from the same context. The
node passes bytes it can neither read nor forge.
Each sealed answer names its panel in the inner header `Mistgate-Base`, its current `base` (a device that enrolled before the panel's address moved, or on the previous address, holds the older one): a hostile panel can name the key
and the mirrors of another one as its own, and then the answer opens but is not its own.

- The format is `internal/submirror/client.go`, and its bytes are frozen with test vectors made outside Go. Another format gets another
  path and another field of sync.
- Sync names the mirrors and the public key (`mirrors`) to a client that announced `mirrors=2`, in every answer while there is a
  mirror. When the list cannot be read the answer is `503 retry`, since an answer without the field tells the client to forget them.
- The private key is `vault.Derive` with a generation in its label, pinned by a test. A client whose panel is blocked has no other way
  to learn a new key, so a change of it must accept the old one for a year. That change is not built.
- A request carries its time, five minutes of difference at most, and is taken once: its bytes are remembered for fifteen minutes in
  the limiter. The mark is set after the device is found and before the budget, so a stranger cannot fill the memory and a
  recorded request does not spend the budget of a device. On a VPS the memory is that of the process and holds 8192 marks: after
  a restart, or while the owner of some device floods it, a recorded request can run once more each time,
  as long as its time is good. That costs the device one request of its budget and shows nobody the answer.
- With a node's pass the panel answers the open sync, leave, debug and enrolment with the decoy, and does not announce the client API.
  Without one it answers a sealed request so.

**The mirror key is derived from the vault master key** (`vault.Derive`, a label of its own with a generation number).
Nothing new is stored, and a backup restores it. It is neither the release key nor the fleet CA. Agents get the public
half over their link, the client in its sync.

**A sequence number orders records.** It is one counter for the whole panel: `max(last + 1, unix milliseconds)`. A panel
restored from an older backup therefore does not fall behind its mirrors. A mirror ignores a record that is not newer
than what it holds.

**Revocation is a signed tombstone** for a person, or for one device. It erases the snapshots it covers and blocks older
ones. It lives for the longest lifetime a snapshot can have, 90 days, so an old snapshot cannot return after it.
Revocation does not depend on mirrors: the panel removes the credentials from the nodes, and a stale snapshot names
credentials the nodes refuse.

**A snapshot expires** with the person's subscription, or after a maximum age, whichever is first. The age is a setting,
14 days by default. The format refuses more than 90.

**A new device while the panel is down is refused by default.** The owner may allow the person's general snapshot or
that of the last device instead, for the panel or for a group.

## Consequences

- Without the panel a mirror repeats only what it holds: the snapshot of that device and format. For a link it knows,
  another device or format, a browser (a static page without data) and the calls of the user page get 503, and so do the
  open sync and leave of the Mistgate client with a key of the right shape. Everything else gets the node's decoy, a sealed
  request and a link whose snapshots have all expired or been revoked included.
- An app with one URL does not switch by itself: the person adds the mirror's address. The Mistgate client learns the mirrors from
  its sync and switches on its own.
- Sealing protects the Mistgate client only. The mirror still sees when it asks and from what address, and the size of the
  answer to a kilobyte. A person who also opens the page or another app through the same mirror gives it the subscription token, and
  with that the servers and the keys of those apps.
- A mirror node sees the token and the answer of each request it serves, because it ends the TLS. The no-logging rule
  for tokens, addresses and answers applies there too. Whoever controls a running mirror can read what passes through it
  and, for apps that check no signature, change it.
- The person's page works through a mirror, so the mirror's operator sees the page password typed there. The owner
  accepted that on 2026-12-22.
- A rotated token is gone from the panel's database, so the panel keeps the mirror id and device tags of what it sent:
  without them it could not write a tombstone for the old link.
- The panel finds what to revoke by comparing the snapshots it made with the people and devices it has, every few minutes,
  rather than from each place that disables a person, changes a link or removes a device. A tombstone may come minutes
  late; the credentials are already gone from the nodes by then.
- Access ends for a snapshot when the person is disabled, expired or over the quota, when their term is made shorter than the
  snapshot's, when the link changes, and when the device is removed or blocked. Leaving a group, or a node or profile switched
  off, changes the snapshot only at the app's next fetch from the panel: until then the mirror may name servers that refuse.
- Apps that send no device ID share one snapshot per format. It is the answer to the last of them, headers for that app included
  (`Routing`, `Ping-*`).
- A snapshot is rendered for the mirrors, without the load of the nodes in Happ's server names.
- Traffic and expiry figures in a snapshot are as old as the snapshot.
- A mirror node asks for records and holds the cursor, so the panel keeps nothing per node and both editions do the same.
  A revocation reaches a connected mirror within about a minute after the sweep wrote its tombstone.
- A node keeps no tombstones: it erases what one covers, and its cursor refuses everything older.
- A panel restored from an older backup tells a node that is ahead of it to drop everything and start over. If the panel
  has already written something newer before the node asked, snapshots it no longer knows stay until they expire; they
  name credentials the nodes refuse.
- Both editions send snapshots over the agent link (0003, 0006). The format uses the standard library only and builds
  for `js/wasm`.
