---
title: "Plan and apply"
description: "The plan, then apply scheme and the changes that wait for the owner."
meta:
  Server: "the panel's MCP"
  Access: "API token and its profile"
---

*Scheme*

## Plan and apply

Some temporary refusals before any work starts leave a plan in `planned` or `approved` until its original expiry; the response says `busy`, gives a reason code and tells you when to retry with the same `confirm_token`. The expiry is not extended, successful applies cannot be repeated, and other failures still mark the plan `failed`.

1. The agent calls `<tool>_plan` with the arguments. The panel validates them, reads what it needs and describes the change in its own words. Nothing changes. The result:

   ```json
   {
     "plan_id": "pln_...",
     "summary": "Disable 5 users: their connections end and their devices are dropped from the nodes.",
     "facts": [{"key": "count", "value": "5"}, {"key": "users", "value": "...", "untrusted": true}],
     "needs_approval": true,
     "danger": ["bulk"],
     "expires_in_s": 600,
     "confirm_token": "cf_...",
     "next": "..."
   }
   ```

2. The agent shows the plan to the person it works for and waits for their go-ahead. If `needs_approval` is true, it also waits for the owner.
3. The agent calls `<tool>_apply` with the `confirm_token`, its only argument. The panel runs exactly the stored arguments, once, and answers with `plan_id`, `status: "applied"` and a one-line result.

The confirm token:

- works once, for 10 minutes, and only for the token that made the plan and only with that tool;
- carries no arguments: they cannot change between plan and apply;
- applying a plan that was already applied returns the same result again; a token of another plan, tool or API token is simply "unknown confirm token".

When an apply cannot run, it says why: "waiting for the owner to approve plan pln_…; it expires at …", "rejected by the owner", "expired: make a new plan", "already running", "failed: …. Make a new plan.", "the token was revoked", or "timeout, outcome unknown: check before retrying".

### Which plans wait for the owner

A plan needs the owner when one of these applies (the `danger` list):

| Code | Meaning | Tools |
|---|---|---|
| `step_up` | The operation itself asks for a fresh confirmation in the admin. | the rollout tools, `os_rollout_start`, `os_rollout_cancel`, `os_rollout_pause`, `os_rollout_resume`, `node_rollback`, `node_update_schedule` and its cancel, `node_awg_backend`, `update_timezone`, `update_download_timeout`, `retention`, `node_install`, `node_server_password_rotate`, `node_server_key_add`, `node_server_keys_add`, `node_server_key_remove`, `panel_ssh_key_rotate`, `panel_ssh_key_rotate_finish` |
| `fleet` | It changes what runs on the nodes or removes access from users. | `node_fix`, `node_decoy`, `node_check_source`, `resolver_rules_set`, `node_ipv6`, `relay`, `group_update`, `node_sharing_set`, the rollout tools, `os_rollout_start`, `os_rollout_cancel`, `os_rollout_pause`, `os_rollout_resume`, `node_rollback`, `node_update_schedule` and its cancel, `node_install`, `node_server_password_rotate`, `node_server_key_add`, `node_server_keys_add`, `node_server_key_remove`; all profile creation, update and deployment plans; `decoy_site_assign`, `decoy_site_unassign`, `decoy_site_version` and `decoy_site_revert` when a node stands on the site or is given it |
| `bulk` | It affects multiple targets in one plan, or more than 3 users at once. | multi-node `rollout_start`, multi-node `node_server_keys_add`, `user_disable`, `user_reset_traffic`, `panel_ssh_key_rotate` with two nodes or more |
| `user_change_limit` | With this plan the token would pass its hourly limit of user changes (10, see [Limits](../api.md#limits)), so the plan waits for the owner instead of being refused. The card shows how much of the limit is used. | `user_disable`, `user_reset_traffic`, `user_update`, `users_nodes_set`, `device_revoke` |
| `traffic` | It sends bulk test traffic between nodes. | `path_speed` |
| `channel_traffic` | It moves up to 2 GiB per direction through the node and each of up to three partner nodes. | `channel_measure` |
| `user_page` | It changes a shared subscription setting or data users see or receive. | `subscription_app_upsert`, `subscription_app_remove`, `subscription_rules_set`, `subscription_texts_set`, `subscription_link_limits_set`, `subscription_page_set`, `subscription_mihomo_template_set`, `subscription_routing_set`, `dns_settings_set`, `dns_preset_create`, `dns_preset_update`, `dns_preset_delete`, `announcement_upsert`, `announcement_delete`, `node_update` |
| `user_notices` | It changes what the panel tells the people who use it. | `user_notify_settings_set` |
| `user_broadcast` | It sends a message to people. | `user_broadcast` |
| `schedule` | It makes the panel run tools or the assistant on its own, again and again. | `task_create`, `task_update`, `task_delete` |
| `panel_site` | It changes the site shown at the panel's own address. | `decoy_site_assign`, `decoy_site_unassign`, `decoy_site_version` and `decoy_site_revert` when the panel is among the targets or the site stands on it |
| `decoy_library` | It changes only the library of decoy sites: nothing that runs changes until a site is put on a node or the panel. | `decoy_site_ready`; the other decoy site plans when no node and not the panel is touched |
| `irreversible` | It cannot be undone. | `decoy_site_delete`, `panel_ssh_key_rotate_finish` |
| `ssh_key_rotate` | The panel edits `authorized_keys` on every node listed. | `panel_ssh_key_rotate` |

`group_update` uses `fleet` because changing a group's profiles or disabled nodes can change its members' access. `group_delete` refuses while people are in the group. `node_update` is limited to metadata, subscription-facing switches, the port of a profile on the node and the REALITY target of a node (the last two also raise `fleet`); all its changes use owner approval because the underlying node update API also accepts runtime-changing fields, which this tool does not expose.

Profile plans validate settings and node additions before storing a plan. Every profile change waits for owner approval in the admin. `profile_update` and `profile_deploy` use the profile version read by the plan; if it changes before apply, apply fails with `changed_since_plan`. Deployment merges group links with their current state at each step and reports completed steps if a later step fails. A failed `profile_create` rolls back the new profile and inbounds; deleting the profile also removes its group links. Secret values never appear in profile reads, plan facts, stored plan arguments or audit entries.

### Where the owner approves

Such a plan appears in **AI → Waiting for you**, with a badge in the admin; if the owner linked Telegram, the panel also sends a message that a plan waits, with a link there (the decision is made in the admin only: see [Telegram alerts](../../operations/telegram-alerts.md)). The owner sees the change in the panel's own words, the danger notes, the agent's reason (marked "Written by the agent. The panel did not check it.") and the time left, then chooses:

- **Approve**: asks for the owner's passkey or authenticator code once more. The agent's apply goes through after this, for this plan only.
- **Reject**: the agent's apply fails with "rejected by the owner".

For `node_install`, the approval card shows the SHA-256 host key fingerprint the panel read and its key type (the agent's copy of the plan has the fingerprint redacted, like any key-shaped value). The owner compares it with a trusted copy, ticks the confirmation and chooses how the panel logs in: **Panel key** (the card shows the panel's public key, which must already be on the server; the choice appears when the plan names the panel key) or **Password** (the owner types the server's SSH password there; the install then also adds the panel key to the server by default, so the panel logs in by key from then on). **Approve** stays disabled until the host key is confirmed and, for a password, the password is typed. The panel seals the choice, and a typed password, to that plan, and the agent's apply, which carries only the confirm token, installs with it and with exactly the confirmed host key, once. The password never passes through the agent, its transcript or the model provider. Password rotation has the same owner-approval boundary: the panel generates the new password and never returns it.

A token can never confirm its own plan. Undecided plans expire 10 minutes after they were made. **Recent decisions** keeps the history with the outcome: done, error, expired, cancelled (the token was revoked) and so on. The agent should not poll more often than once every 30 seconds.

### Example: add kl!ck for Windows and macOS

[kl!ck](../../guide/client-apps.md#klck) is the desktop app Mistgate recommends. To put it on the user page for Windows and macOS, an agent with the Operator profile does this. The plan remembers the state of the whole settings, so make each plan after the previous one is applied.

1. `subscription_settings_get`: read the current apps, so you know what is already there and which Happ entries are recommended.
2. `subscription_app_upsert_plan` for Windows:

   ```json
   {
     "platform": "windows",
     "name": "kl!ck",
     "kind": "happ",
     "download_url": "https://github.com/vbu00/klick/releases/latest",
     "add_link_template": "klick://add?url={url_enc}&name={name_enc}",
     "recommended": true,
     "reason": "kl!ck is the recommended desktop app"
   }
   ```

   The plan has `needs_approval` and the danger `user_page`. Show it, ask the owner to approve it in **AI → Waiting for you**, then call `subscription_app_upsert_apply` with the `confirm_token`.
3. The same for macOS: the same arguments with `"platform": "macos"`.
4. So that kl!ck leads, take the badge off Happ on both platforms, one plan each: `{"platform": "windows", "name": "Happ", "recommended": false, "reason": "kl!ck leads on the desktop"}`, then the same with `"macos"`. Only the fields that change are given for an app that already exists.

`kind: "happ"` means "by the subscription link", whatever app opens it. The download link is the release page, because the file names carry the version and the Windows and macOS builds are released separately. The one-tap link works only in kl!ck builds newer than 0.4.0; older builds use **Copy link** on the page. A new app goes to the end of the list; the recommended app leads its platform wherever it stands. `subscription_settings_get` afterwards shows the result (link query strings read `[redacted]` for the agent).

## Next

- [Read tools](read.md): the neighbouring page
- [Change tools](write.md): the neighbouring page
- [MCP server](../mcp.md): back to the overview
