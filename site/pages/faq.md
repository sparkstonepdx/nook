---
title: nook FAQ: cost, requirements, security and backups
description: Answers about nook: what it costs, what server you need, whether it runs Docker, how backups and updates work, what a manager can see, and how to leave.
---
# Questions people ask

## The basics

### What is nook?

Software you install on a server you own or rent. It runs your websites, apps from its store and your own programs. Each one gets its own address, and you look after them all from one dashboard. It has nothing to do with the Nook e-reader.

### Who is it for?

[Small businesses](/small-business/), people with a [home server](/home-server/), and [solo developers and small studios](/software-studio/). If you'd rather not look after a server, [someone can manage it for you](/managed-server/).

### What does it cost?

nook has no subscription, no account and no charge per person. You pay other companies for the server, the domain and the backup storage.

### Do I need to know Linux?

Not for everyday use. To set it up, you paste two commands into the server's terminal. After that, you do most things in the dashboard. An unusual problem may need someone who knows Linux, so have someone you can call.

### Is the source code public?

Yes, [on GitHub](https://github.com/sparkstonepdx/nook), and so is [the store's catalog](https://github.com/sparkstonepdx/nook-catalog). nook's license is AGPL version 3. You can use it, change it and share it. If you share a copy, or let other people use a version you changed, you give them its source code under the same license.

## Requirements

### What server do I need?

A new Debian 13 machine, amd64 or arm64, with nothing else on it. How much memory it needs depends on your apps: GoatCounter's limit is 128 MB, while OpenCloud's is 1 GB and Collabora's is 2 GB.

### Can I run it at home?

Yes. Forward ports 80 and 443, or [keep it private to your network](/how-to/#keep-a-home-server-private).

### Does it run Docker containers?

No. Apps run as ordinary programs. The Registry app can store container images, but nook doesn't run them.

### Can it host my email?

It can send email from your apps through a provider like Amazon SES. The store has no app for inboxes yet, so keep yours where they are.

### Can I use one login for everything?

For apps that use the nook login, yes. Forms and Files always do, and you can turn it on for your own sites. Others, like OpenCloud and GoatCounter, have their own logins.

## Safety

### What happens if my server dies?

Install nook on a new one, connect it to your backups and [restore everything](/how-to/#restore-a-whole-server). You need the backup password, so keep it somewhere other than the server.

### How often does it back up?

Every day, before each nook update, and whenever you ask. It keeps 7 daily, 4 weekly and 6 monthly copies. They're encrypted before they leave the server.

### Who installs updates?

You choose for each app. nook can install every update, only fixes, or fixes and features. It can also tell you first, or leave the app alone. If an update doesn't work, nook puts the old version back. PostgreSQL and Collabora are different: nook tells you, but someone has to fix it. Security fixes for Debian can install by themselves too, if you turn that on.

### Can one app break into another?

nook is built to stop that. Each app can only see its own files, and can't reach another app's private port unless you connect them. The [security model](/docs/#security-model) lists the details and the known limits.

### What can someone managing my server see?

Your apps, their logs, and their settings and passwords. They can't see your people's logins, and nook doesn't let them look through your files. [See the full list](/managed-server/).

## Leaving

### What if I stop using nook?

You keep everything. Your data is in ordinary files and folders on your server, and you can open the backups with restic, a free program.

### Can I move to a different server?

Yes. nook can [move everything to a new server](/docs/#backups). Then you change your DNS to point to it.

### Do my sites depend on Sparkstone being up?

No. Your sites run on your own server. New versions of nook come from GitHub, and most store apps come from the projects that make them.
