---
title: Telegram alerts
description: Send the panel's alerts to Telegram. Set up the bot with BotFather, link your chat, what is sent and to whom, and use the panel watcher for outage alerts.
meta:
  By default: "off"
  Bot: "from BotFather"
  Chat: "each admin links their own"
---


![The Integrations page: the bot, the chat that waits for Start, then linked, and a test message sent](../../images/readme/telegram-dark-en.webp)

- **When a human is needed.** A node goes down or comes back, a check fails, a backup fails, a new release is out, an agent's plan waits for a decision.
- **Off without a bot.** Until the owner sets a bot up, the feature is off.
- **Alerts only.** No commands: nothing can be approved or changed from the chat, except the cards of drafts of notices to people.

The panel can write to your Telegram when something needs a human: a node goes down or comes back, a check fails, a backup fails, a new release is out, an agent's plan waits for your approval. It is **off until the owner sets a bot up**, and it sends alerts: there are no commands, nothing to approve or change from the chat. The one thing it also does is show the owner the cards of drafts of notices to people, with the buttons **Send**, **Don't send** and **Edit text** (see [Notifications to people](../guide/notifications.md#drafts-for-the-owner)); that sends or drops a notice, it approves no plan. An approval stays in the admin, behind a passkey or an authenticator code. What the panel tells the people who use it goes through another bot.

*Owner*

## Set up the bot (owner)

1. In Telegram, open [@BotFather](https://t.me/BotFather), send `/newbot` and follow the questions. Give the bot a name and a username of your own; do not reuse a bot that another program reads.
2. Copy the token BotFather sends (`123456789:AA…`).
3. In the admin, open **Integrations**, paste the token into **Bot token** in the **Bot** row and choose **Save bot**. The panel asks for a fresh sign-in confirmation, checks the token with Telegram (`getMe`) and shows the bot's `@username`.

The token is encrypted with the panel master key, like the other secrets, and is never returned by the API: the screen shows "Token is set" and the username only. **Replace token** sets another one; **Remove** (it asks first, and its button reads **Remove bot**) forgets it. A different bot, or none, **unlinks every chat** (a chat belongs to a bot); the same bot pasted again keeps them. Saving and removing the bot are written to the [audit log](security.md) (`telegram_bot_set`, `telegram_bot_clear`) with the bot's username and never the token.

The panel never takes a webhook: it asks Telegram for new messages (long polling) only to hear the linking code below, so it works behind the decoy site with no inbound port. Telegram does not let a bot with a webhook be polled, so setting the bot **removes a webhook** left on it. Give the panel a bot that nothing else reads: if another program polls it, the card says so ("Another program reads this bot's messages").

*Every admin*

## Link your chat (every admin)

Each admin links their own chat; the owner does not link anyone else. Open **Integrations** and press **Link chat** in the **Your chat** row (a helper or a read-only admin sees this part of the page too, once the owner has set a bot):

1. The panel asks for a fresh sign-in confirmation and shows a one-time code and a button **Open in Telegram** (`https://t.me/<bot>?start=<code>`).
2. In Telegram, press **Start**. If you prefer, send `/start <code>` to the bot yourself.
3. The panel hears it, binds that chat to your admin account and the bot answers "Linked". The card shows **Linked** within a few seconds.

The code works **once** and for **10 minutes**; a new code replaces the old one. Only a private chat can be linked, not a group. A chat sending anything else to the bot gets no reply at all, so a stranger who finds the bot learns nothing from it. A chat belongs to one admin: linking it to another admin moves it.

Once linked you can set **Alerts** to **Off** without unlinking (the switch reads **Send me** while it is on), **Send test** (one message to your chat, at most one every 10 seconds), or **Unlink**. Linking and unlinking are written to the audit log (`telegram_link`, `telegram_unlink`). The card also shows your **Chat ID**, which the panel watcher uses.

*Contents*

## What is sent, and to whom

| What | Who gets it | When |
|:--|:--|:--|
| A [health alert](health.md): node unreachable, alive but no traffic, a silent port, a failing check, the node doctor's failures (a full disk, WARP down, the AmneziaWG module and so on), a certificate about to expire, a paused update, a person refused at the device limit (once, when it opens) | Every linked admin, whatever the role (every role can read them in the admin) | When it opens, and again when it resolves, with how long it lasted |
| An AmneziaWG kernel module that failed to build on a node | Owner | Once per failure |
| A new signed panel release | Owner | Once per version |
| Node agents behind the release | Owner | Once per version, with the names of the nodes |
| A failed [backup](backups.md) | Owner | Once, however often the schedule retries; and when the next backup works |
| An MCP plan waiting for your approval | Owner | When the plan is made, with a link to **AI → Waiting for you**. You decide in the admin, never in the chat |
| The logs of a person's Mistgate app: they came after your request, the person sent them on their own, or the person declined the request | Owner | When it happens, with the person's name, the device and the number of lines, never the logs themselves, and a link to the person's page |
| A lockout after too many failed sign-ins | Owner | When it happens |
| A sign-in from an address this panel has not seen lately; a passkey added or removed, a password login added, a password or authenticator changed | Owner, and the admin it is about | When it happens |

How the messages behave:

- **Bursts become one message.** Events that arrive within about 30 seconds of each other are sent together, one message per chat; an identical line is not repeated.
- **The same open alert is never sent twice.** When it resolves you get one message that says how long it lasted. An alert that a worse one replaced, one you accepted as normal, one you muted and one you closed end without a message, and so does the device-limit alert.
- **Info-level alerts are not sent.** Only warnings and critical ones are (a fixed floor in this version; there are no quiet hours or filters yet).
- **Short, in the panel language.** Messages are in English, Russian or Simplified Chinese, whichever the panel's default language is (**Settings → Interface → Default language**); a panel in Persian or Turkish sends them in English. Names that come from data, such as a node, a profile or a token, are escaped and cut to one line.
- **Never a secret.** A message holds no token, no subscription link and no password.
- **Links only when the panel knows its public address.** With one, a message ends with a link to the right admin page (Health, Updates, Integrations, the backup settings). Without it (the admin is on a separate local listener), the card says so and messages carry no links. Mind that the link holds the address of your hidden admin: it is in the chat history on Telegram's servers, so link only a private chat on an account you trust.

*Reliability*

## Delivery

The panel connects out to `api.telegram.org` over HTTPS; the host must be able to reach it. A failed send is retried with a growing wait; a "too many requests" answer is waited out for as long as Telegram asks, capped at one hour to guard against invalid values; a chat that cannot be written to (you blocked the bot) is not retried. The messages waiting in memory when the panel stops are sent first, within a few seconds; a crash loses them. If Telegram refuses the token, or the panel cannot reach it, the card shows it under **Bot**.

### On the Cloudflare edition

- Messages go out from the one-minute schedule, so a message can arrive up to a minute late. Security notices (a lockout, a sign-in from a new address, a changed sign-in method) are sent right after the request that caused them.
- Linking a chat is heard within about a minute: after you start linking, send `/start <code>` to the bot and wait for the reply.
- A message held in memory is lost when Cloudflare evicts the Worker instance that holds it, as a VPS panel loses it in a crash.
- There is no notice of a new panel release: the release check runs there only when an admin clicks to check for updates.

*If the panel is down*

## Watch for a panel outage

The [panel watcher](panel-watcher.md) is a separate Cloudflare Worker that checks the panel and sends down and recovery alerts to your linked chat. It uses the same bot and your **Chat ID** from your own linked card. It only sends Telegram messages; it does not poll the bot or set a webhook.

*Rights*

## Who can do what

| | Owner | Helper | Read only | API token / MCP |
|:--|:--|:--|:--|:--|
| Set, replace or remove the bot | yes (fresh sign-in confirmation) | no | no | never |
| Link, unlink, switch alerts, send a test for their own chat | yes (linking needs a fresh sign-in confirmation) | yes | yes | never |
| See who linked a chat | yes | no | no | never |

Nothing in this feature is open to API tokens or MCP.

Where to go next:

- [Panel watcher](panel-watcher.md): A message when the panel itself is down.
- [Health](health.md): Where alerts come from.
- [Encrypted backups](backups.md): The alert for a failed backup.
