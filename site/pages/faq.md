---
title: nook FAQ: cost, requirements, security and backups
description: Answers about nook: what it costs, what server you need, whether it runs Docker, how backups and updates work, what a manager can see, and how to leave.
---
# Questions people ask

## The basics

### What is nook?

Software you install on a server you own or rent. It runs websites, store apps and your own programs there, gives each one an address with HTTPS, and gives you a dashboard to look after them. It has nothing to do with the Nook e-reader.

### Who is it for?

[Small businesses](/small-business/), people with a [home server](/home-server/), and [solo developers and small studios](/software-studio/). If you want the ownership without the upkeep, [someone can manage it for you](/managed-server/).

### What does it cost?

nook has no subscription, no account and no charge per person. You pay your own providers for the server, the domain and the backup storage.

### Do I need to know Linux?

To set it up, you need to paste two commands into a server's terminal. After that, most jobs are in the dashboard. Fixing an unusual problem can still take someone who knows Linux, so have a person to call if that isn't you.

### Is the source code public?

Yes, [on GitHub](https://github.com/sparkstonepdx/nook), and so is [the store's catalog](https://github.com/sparkstonepdx/nook-catalog).

## Requirements

### What server do I need?

A fresh Debian 13 machine, amd64 or arm64, that nook has to itself. How much memory depends on your apps: GoatCounter's limit is 128 MB, while OpenCloud's is 1 GB and Collabora's is 2 GB.

### Can I run it at home?

Yes. Forward ports 80 and 443, or [keep it private to your network](/how-to/#keep-a-home-server-private).

### Does it run Docker containers?

No. Apps are ordinary programs, kept apart by Linux users and systemd. The Registry app stores container images, but nook doesn't run them.

### Can it host my email?

It can send email from your apps through a provider like Amazon SES. The store has no mailbox app yet, so keep your inboxes where they are.

### Can I use one login for everything?

For apps that use the nook login, yes. Forms and Files always do, and you can turn it on for your own sites. Others, like OpenCloud and GoatCounter, keep accounts of their own.

## Safety

### What happens if my server dies?

Install nook on a new one, connect it to your backups and [restore everything](/how-to/#restore-a-whole-server). You need the backup password, so keep it somewhere other than the server.

### How often does it back up?

Daily, before each nook update, and whenever you ask. It keeps 7 daily, 4 weekly and 6 monthly copies, encrypted before they leave the server.

### Who installs updates?

You choose for each app: never, tell me, fixes only, fixes and features, or every release. If an update doesn't come up, nook puts the previous version back. The exceptions are PostgreSQL and Collabora, which come as Debian packages: nook tells you, and the fix is by hand. Debian's security fixes can install themselves too, if you turn that on.

### Can one app break into another?

nook is built to stop that. Each app runs as its own user, sees only its own folder, and can't connect to another app's port unless you connect them. The [security model](/docs/#security-model) lists the details and the known limits.

### What can someone managing my server see?

Its logs, its apps, and their settings and secrets. They don't get your people's logins, and nook gives them no way to browse apps' files. [See the full list](/managed-server/).

## Leaving

### What if I stop using nook?

Your data is ordinary files in ordinary folders on your server, and the backups are in the open restic format. You can read both without nook.

### Can I move to a different server?

Yes. nook can [move everything to a new server](/docs/#backups), and you then point your DNS at it.

### Do my sites depend on Sparkstone being up?

No. They're served by your own server. New versions of nook come from GitHub, and store apps from their own projects.
