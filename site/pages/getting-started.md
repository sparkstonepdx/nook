---
title: Getting started: set up your own server with nook
description: What to have ready, the one command that installs nook on Debian 13, and the first five things to do: login, domain, HTTPS, first app and backups.
---
# Getting started

From an empty server to your first app, with backups on.

## Have these ready

1. **A server running a fresh Debian 13.** Rent a VPS, or use a machine or VM at home. It needs amd64 or arm64. Add up the memory limits of the apps you want when choosing a size: each app's store page lists its own.
2. **Root access to it,** over SSH or at its keyboard.
3. **A domain you control.** These steps use `example.com`.
4. **An S3-compatible storage bucket** for backups, such as Cloudflare R2 or Backblaze B2, with an access key.

## 1. Point your domain at the server

Where your domain's DNS is managed, add two `A` records with your server's IP address:

| Type | Name | Value | For |
|---|---|---|---|
| A | `admin.example.com` | your server's IP | the dashboard |
| A | `*.example.com` | your server's IP | your apps, like `files.example.com` |

Open ports 22, 80, 443 (tcp and udp) and 8443 in your provider's firewall, if it has one. At home, forward 80 and 443 from your router, or [keep the server private](/how-to/#keep-a-home-server-private).

## 2. Install nook

As root on the server:

```sh
apt-get update && apt-get install -y curl
curl -fsSL https://raw.githubusercontent.com/sparkstonepdx/nook/main/setup-server.sh | sh
```

It installs Caddy, nook and a swap file, then prints a one-time setup link.

## 3. Make your login

Open the link. It goes to your server's IP address, so your browser warns about the certificate; that's expected this once. Accept it and choose a name and password.

Safari doesn't stay logged in at the IP address. Use another browser until step 4 is done.

## 4. Set your addresses

On the dashboard, open **Server**. Under **Settings**:

1. **Default domain:** enter `example.com` and press **Change**. An app named `blog` will be at `blog.example.com`.
2. **Dashboard address:** enter `admin.example.com` and press **Save**.

Open `https://admin.example.com` and log in there from now on. On a phone, your browser can install it to the home screen.

## 5. Install your first app

1. Open **Store**, then **Install**.
2. Pick an app. GoatCounter is a small one to try.
3. Fill in what it asks for and install it.

It gets its own address and certificate. For your own code, [deploy from GitHub](/how-to/#deploy-a-site-from-github) instead.

## 6. Turn on backups

1. On **Server**, open **Backups** and enter your bucket's address and access key.
2. Save the backup password it shows somewhere other than this server. It's shown once, and nobody can read the backups without it.
3. Press **Back up now** and check that it finishes.

## Where to next

- [How to](/how-to/) do the common jobs, one at a time.
- [Small business](/small-business/): which apps cover what.
- [Have someone manage it](/managed-server/) for you.
- [The full docs](/docs/), for every setting.
