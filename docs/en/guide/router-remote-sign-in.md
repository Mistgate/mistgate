---
title: Remote sign-in to routers
description: "How the owner opens the page of a router with Mistgate from the panel: the node and the domain it needs, the CAA records, the consent at home, the one-time link, and why a sign-in may not open."
---

A router with Mistgate has a page of its own that opens only in its home network. **Remote sign-in** opens that page from the panel when you are somewhere else. The router connects to one of your nodes, and your browser reaches the router through it. Nobody needs a public address or an open port at home.

The TLS of the page ends in the router: the router holds the certificate and its key, and the node passes encrypted bytes. The page still asks for the Mistgate password of that router.

## What it needs

- **A node** that is online, with a current agent, and with a site of its own on TCP 443 (a profile there that shows the node's own site, not somebody else's). The panel names the reason when a node does not fit.
- **A separate domain or subdomain**, for example `r.example.com`. It must not be the address of the panel or of the subscriptions, nor lie under one, nor hold one.
- **An A record with an asterisk**: `*.r.example.com` to the address of the node, without a proxy (in Cloudflare, the grey cloud).
- **A version of Mistgate on the router that knows remote sign-in.** On the router itself its owner turns on **Remote sign-in** and gives the panel the access "By consent" or "Full access". The panel cannot change either.

Only the owner of the panel can set this up and open a sign-in. The assistant, API tokens and MCP cannot.

## Setting it up

1. Open **Settings → Domains → Remote sign-in to the routers** and choose **Set up**.
2. Pick the node and type the domain. The panel checks both and shows the record to make.
3. Add the record. If the DNS has not caught up yet, check again later or choose **Save anyway**.
4. Save. The services of the node on TCP 443 reconnect once.

**Change** moves it to another node or domain; the sign-ins open at that moment end. **Turn off** ends them too. The DNS records stay: delete them yourself.

## CAA records

A node that was broken into could ask for a certificate for the name of a router and show a false page. A CAA record prevents that: it tells the certificate authority that only the accounts of your routers may get one. By default the panel does not open a sign-in without it.

- Every router has a record of its own, and all of them stand on the domain itself (`r.example.com`). The panel shows each with a copy button once the router has made its account.
- **Remove extra records.** The record of a router that was removed, blocked or linked anew, another certificate authority, or a record without an account lets somebody else get a certificate. While there is one, the sign-in stays closed to every router, and the panel shows the text of the records to remove.
- **Leave the names under the domain alone.** The asterisk has to be an A record. If it has CAA records of its own, or is a CNAME to a name that has them, the authority goes by those and not by the domain's, and the sign-in stays closed.
- **Do not take a router's record away for a while.** The node knows the name of a router after its first sign-in and could get a certificate in the meantime. If it happened, turn remote sign-in off and set it up again: the routers get new names.
- **Require a CAA record** can be turned off. Then a sign-in opens without protection from a broken-into node, and the page says so. Turning it on again ends the open sign-ins and gives the routers new names.

## Opening a sign-in

1. Open the person, then the page of the router, and choose **Open the router's page** in the **Remote sign-in** card. The panel asks to confirm that it is you.
2. The node takes the settings, and the router takes the request when it next asks the panel, usually in 2–5 minutes.
3. With "By consent", a question appears on the page of the router at home. Somebody there has to agree; the question waits an hour. A consent is for one sign-in. With "Full access" nobody is asked.
4. The router connects to the node and gets a certificate if it has none.
5. The **Open** button appears. The link works once and for 5 minutes. It is a secret: do not send it to anybody.

A sign-in ends after 15 minutes with nothing done, and after 4 hours in any case. **End** closes it at once, at any step. It can also be ended at home.

All sign-ins you opened end when you sign out of the panel, end another session, change your password or authenticator app, remove a passkey, or reset the login with `mistgate auth reset-login`. This includes a sign-in opened from your current session: open it again. A new link for a person also ends the sign-in to their router, and so does linking the router again.

## When it does not open

The card names the first thing in the way and what to do about it. After a sign-in it says how it ended. The usual cases:

| What the card says | What to do |
|---|---|
| The node is offline, or remote sign-in does not work on it | Look at the state in **Settings → Domains** |
| The router does not allow the panel to do this, or the switch is off | Only at home, on the router itself |
| The router is not reached | Wait until it asks the panel again |
| A CAA record is needed, or there are extra ones | Correct the records of the domain, then check again |
| Nobody at home answered | Agree with the person and open a new sign-in |
| The router lost the node | It tries for 2 minutes, then the sign-in ends; open a new one |
