---
title: Getting started: set up your own server with nook
description: What to have ready, the one command that installs nook on Debian 13, and the first five things to do: login, domain, HTTPS, first app and backups.
---
# Getting started

From an empty server to your first app, with backups on.

## Have these ready

1. **A new server running Debian 13.** Rent one, called a VPS, or use a computer or VM at home. It needs an amd64 or arm64 processor. To choose a size, add up the memory of the apps you want. Each app's page in the store says how much it can use.
2. **A way to log in to it as root,** over SSH or at its keyboard.
3. **A domain name you own.** These steps use `example.com`.
4. **Storage for backups,** with an access key. Any S3-compatible bucket works, like Cloudflare R2 or Backblaze B2.

## 1. Point your domain at the server

Go to where you manage your domain's DNS, often the company you bought it from. Add two `A` records with your server's IP address:

| Type | Name | Value | For |
|---|---|---|---|
| A | `admin.example.com` | your server's IP | the dashboard |
| A | `*.example.com` | your server's IP | your apps, like `files.example.com` |

Open ports 22, 80, 443 (tcp and udp) and 8443 in your provider's firewall, if it has one. At home, forward 80 and 443 from your router, or [keep the server private](/how-to/#keep-a-home-server-private).

## 2. Install nook

Log in to the server as root and run:

```sh
apt-get update && apt-get install -y curl
curl -fsSL https://raw.githubusercontent.com/sparkstonepdx/nook/main/setup-server.sh | sh
```

It installs nook and Caddy, the web server, then shows a setup link that works once.

## 3. Make your login

Open the link. Your browser will warn you about the certificate, because your server doesn't have its own address yet. Continue anyway, then choose a name and password.

Safari doesn't stay logged in at the IP address. Use another browser until step 4 is done.

## 4. Set your addresses

On the dashboard, open **Server**. Under **Settings**:

1. **Default domain:** enter `example.com` and press **Change**. An app named `blog` will be at `blog.example.com`.
2. **Dashboard address:** enter `admin.example.com` and press **Save**.

From now on, log in at `https://admin.example.com`. On a phone, you can add it to your home screen.

## 5. Install your first app

1. Open **Store**, then **Browse**.
2. Pick an app. GoatCounter is a small one to try.
3. Fill in what it asks for and install it.

It gets its own address. To publish your own code, [deploy from GitHub](/how-to/#deploy-a-site-from-github) instead.

## 6. Turn on backups

1. On **Server**, open **Backups** and enter your bucket's address and access key.
2. Save the backup password somewhere other than this server. nook shows it once, and nobody can read the backups without it.
3. Press **Back up now** and check that it finishes.

## What to do next

- [How to](/how-to/) do common jobs, one at a time.
- [Small business](/small-business/): which apps cover what.
- [Have someone manage it](/managed-server/) for you.
- [The full docs](/docs/), for every setting.
