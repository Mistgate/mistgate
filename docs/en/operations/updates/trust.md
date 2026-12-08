---
title: Trust and the bundle
description: "One key pair, two signed manifests and a check on the node itself: the panel only delivers."
meta:
  Key: Ed25519, the private half offline
  Node bundle: the dist folder of the data directory
  GitHub check: every 10 minutes
---

- **The release key.** The private half stays offline with whoever signs the releases; the public half is stamped into both binaries at build time.
- **Two manifests.** The node bundle and the panel manifest are signed in different contexts, so an agent will not take the panel manifest for its own update.
- **The node checks.** A hacked panel cannot make a node run code that is not signed with the release key.

The signed node bundle also carries an IPv4 and IPv6 range table with ASN operator names, generated from iptoasn.com (PDDL 1.0). It contains network ranges, not client addresses or records about people.

*Trust*

## How trust works

- There is one Ed25519 key pair, the **release key**. Its private half stays offline with whoever signs the releases; both binaries carry the public half, stamped in at build time. The official binaries carry the project's key. The panel also saves the key in `<data-dir>/release.pub` on its first start.
- Every release has two signed manifests: the node bundle (`manifest.json` with `manifest.sig`) and the panel manifest (`panel-manifest.json` with `panel-manifest.sig`). Each lists the version, the build time, an expiry date and, for every binary, its name, OS, architecture, size and SHA-256. The panel manifest is signed in its own Ed25519 context, so an agent never accepts it as its update and the panel never installs a node binary as itself.
- The agent checks, in this order: the signature against its compiled-in key, the manifest format, the expiry, that the release is newer than itself, and that the bundle has a file for its OS and architecture. It downloads from the panel first over mutual TLS (on the [Cloudflare edition](nodes.md#on-the-cloudflare-edition), over its link); when the VPS panel offers GitHub to a capable agent, it can continue there after a transfer failure. The agent checks the downloaded size and SHA-256 against the signed manifest. A final digest mismatch fails visibly and is not retried from another source. Any failure leaves the installed binary untouched.
- The panel is only a courier: a compromised panel cannot make a node run code that was not signed with the release key.
- Releases are ordered by their build time (the Unix time of the source commit), not by the version string. A release with the same build time as the node is "already current"; an older one is refused as a downgrade.
- A node agent built without a release key cannot update itself; `mistgate-node version` prints the fingerprint of the key it carries. If the key compiled into the panel and `release.pub` differ, the panel logs `release key mismatch` and trusts no bundle until the new key is confirmed: see "Rotate the release key" in [Releases and signing](../releases.md).

*Bundle*

## Where the bundle comes from

The panel keeps the node bundle in `<data-dir>/dist`. (The [Cloudflare edition](nodes.md#on-the-cloudflare-edition) has no such folder and uses its own release; this section and the **Release bundle** line describe a VPS panel.)

- **From GitHub.** A panel with a release key checks the newest release of `Mistgate/mistgate` on the panel's [release channel](channels.md#release-channels) when it starts and every 10 minutes after that. When the release carries a node bundle that verifies with the panel's key and is newer than the bundle the panel has, the panel downloads it, checks every file and replaces `dist` in one step. A release signed with another key is ignored and `dist` stays as it is. Downloading a bundle never updates a node by itself. While a rollout is active (a paused one too), an OS update of a node or an update of the panel is running, the panel does not touch `dist`; the bundle is fetched the moment that ends, and **Read the folder again** also asks GitHub now and says which of these happened: the bundle is already the newest, a newer one was installed, it is downloading, GitHub could not be checked, or it waits for the rollout, the OS update or the panel update.
- **By hand.** A panel built with your own key gets the bundle you sign and copy into `dist`: see "Use a bundle of your own" in [Releases and signing](../releases.md). The panel reads `dist` again within a minute; **Read the folder again** reads it at once.

The **Release bundle** line at the foot of the fleet card of the Updates page shows the result (the details are behind **Details**; they open by themselves when the bundle failed the check or is missing):

| Status | Meaning |
|---|---|
| Signature verified | The signature matches this panel's release key, the manifest is valid and every file is present with the right size and checksum. Only such a bundle can be rolled out and used by the [SSH installation](../../getting-started/ssh-install.md). |
| Failed the check | Something is wrong; the card says what (see below). |
| Not checked | This installation has no usable release key: none in its build or `release.pub`, or the two differ. The panel cannot judge the bundle; the nodes still check it themselves. |
| No bundle | `<data-dir>/dist` has no `manifest.json`. |

| Reason | What to do |
|---|---|
| No release bundle in the panel's data directory | Wait for the GitHub download, or copy your bundle to `<data-dir>/dist`. |
| The signature file (manifest.sig) is missing | Copy `manifest.sig` too. |
| manifest.json is not a valid release manifest | Sign again; do not edit the manifest. |
| The manifest uses a newer format than this panel understands | Update the panel first. |
| The signature does not verify with this panel's release key | The bundle was signed with another key, or the panel was built with another key. |
| The manifest has expired; sign a new one | A newer signature is needed: the maintainers renew it on GitHub, or you sign again with a later `--expires`. |
| A file listed in the manifest is missing | Copy every file of the bundle. |
| A file differs from the manifest (size or checksum) | The copy is incomplete or the file was changed: copy it again. |

The panel serves the bundle's files only to agents with a valid node certificate, through the agent endpoint, with at most four live downloads at a time, in resumable chunks. A resume of the same file takes over that node's slot at once while the previous handler finishes its write. Only regular files in `dist` count (a symbolic link is not followed). Replace a hand-made bundle at once, as a whole; changing it while a rollout runs pauses the rollout.

*Fallback*

## Download sources

On a VPS panel, **Settings → System → Download sources** enables GitHub fallback by default. The panel is always first and cannot be disabled; GitHub is the only optional source currently available. The panel offers GitHub only when its own release key verifies the signed manifest for the exact release tag and that manifest lists the same files as the rollout bundle. A re-signed manifest with a later expiry is accepted when the file list is unchanged. Hand-made bundles and bundles from a panel built with another key are not offered from GitHub. The Cloudflare edition has no setting for this source.

When enabled and offered, the node can request the release binary directly from GitHub if the panel is busy, too slow, or a panel transfer fails. GitHub can see the node's public IP, release tag, binary filename, and `User-Agent: Mistgate-Update/1`, which names the software. The request carries no node ID, panel address, authorization header or panel token. The Updates page shows the current source while a compatible agent downloads; a switch between polls is expected. A failed download lists only source names and short error codes, such as `panel:stalled,github:http_404`.

*Next*

## Next steps

- [Updating nodes](nodes.md): The rollout, the check after an update and the rollback.
- [Releases and signing](../releases.md): Your own key, your own bundle and a change of key.
- [Updates](../updates.md): Back to the entry page of the section.
