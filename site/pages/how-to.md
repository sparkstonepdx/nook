---
title: How to: common jobs on a nook server
description: Step-by-step guides for nook: deploy from GitHub, use your own domain, share files and office documents, add people, back up and restore, manage a client's server, and run it privately at home.
---
# How to

Short guides to common jobs. They assume you've finished [getting started](/getting-started/).

## Deploy a site from GitHub

1. On **Apps**, press **New app** and name it.
2. Open the app's **Deploy** page and press **New token**. Copy it now, because nook only shows it once.
3. In the GitHub repo, save it as an Actions secret named `NOOK_TOKEN`.
4. Copy the workflow from **Setup instructions** into the repo and commit it.

When you push to main, the site goes live. Each pull request gets a preview until it closes. A folder of files is a static site. To run a program instead, add an executable named `run` that listens on `$PORT`. [More about deploying](/docs/#deploying)

## Use a domain of its own for a site

1. On **Apps**, open the app, then **Domains**, and press **Allow an address**.
2. Choose **This domain and everything under it** and enter the domain.
3. Add the DNS records listed on **Server**, under **Domains**, using the Copy buttons.
4. In the repo's workflow, set `site:` to the domain, like `client.com`, and push.

nook gets the certificate by itself, and `www.client.com` goes to the same site.

## Use one certificate for every app

Let's Encrypt limits how many certificates a domain can have each week, and previews use them up. One shared certificate, called a wildcard, covers them all. Your DNS has to be at Cloudflare.

1. In Cloudflare, make an API token from the **Edit zone DNS** template, for that domain only.
2. On **Server**, open **Certificates** and press **Share one certificate** beside the domain.
3. Paste the token and save.

Your sites keep the certificates they have until the shared one is ready.

## Share files and edit office documents

OpenCloud keeps the files, and Collabora Online opens the documents. They can use up to 1 GB and 2 GB of memory.

1. From the **Store**, install **OpenCloud**. Set its admin password, and set `COLLABORA_URL` to `https://office.example.com`.
2. Install **Collabora Online**. Set `WOPI_HOSTS` to `cloud.example.com`.
3. Open `https://cloud.example.com` and log in as `admin`.
4. Add your people there. OpenCloud has its own logins, separate from nook's.

## Add a contact form to a static site

1. From the **Store**, install **Formlify**.
2. Mark the form in your HTML with `<form formlify>`. Netlify's own `<form netlify>` works too.
3. Put `{"needs": ["formlify"]}` in the site's `nook.json` and deploy it.
4. On **Apps**, under **Needs you**, press **Connect to formlify**.

Read messages on Formlify's page. For an email each time, also install **Mail relay** and set `NOTIFY_EMAIL`.

## Give someone access to some apps

1. On **Apps**, open each app they'll use, then **Access**, and turn on **Ask for a nook login**.
2. On **People**, press **Invite someone**, choose **Only some apps** and tick them.
3. Press **Make an invite link** and send it. It works once, within 24 hours.

They see those apps, but not the dashboard. To change that later, press **Change access** beside their name on **People**, or **Remove**.

## Restore an app from a backup

1. On **Apps**, open the app, then **Backups**, and press **Restore a backup**.
2. Pick a day and confirm.

The app restarts with that day's data. nook keeps a copy of today's data too, in case you pick the wrong day.

## Restore a whole server

On a new Debian 13 server, [install nook](/getting-started/#2-install-nook). Then, as root:

```sh
nook-admin backup setup --repo s3:https://ENDPOINT/BUCKET/nook --key KEY_ID --existing
nook-admin backup restore-server
```

The first command waits without asking for anything. Enter the bucket's secret key and press Enter, then do the same with the backup password. When the restore finishes, change your DNS to point to the new server. If the old server still works, nook can [move everything for you](/docs/#backups) instead.

## Let someone manage your server

1. On **Server**, go to **Other servers** and press **Link**.
2. Choose **Let someone manage this**, then **Operator** or **Full admin**. [What each can do](/managed-server/)
3. Press **Make a code** and send it to them privately. It works once, within 24 hours.

To end it, press **Unlink** beside their name. **What managers did here** lists their requests.

## Manage a client's server

1. Ask your client for a code, made with the steps above.
2. On your own dashboard, open **Server**, go to **Other servers** and press **Link**.
3. Paste the code and enter the client's name.

To work on their server, choose it from the list at the top. To set up a new server for a client, use **Set up a new server** in the same place, and turn off **Keep this server's key there**.

## Keep a home server private

Nothing on your server is open to the internet. Your apps, the dashboard and the nook login all work, with real certificates, for people on your network. Add NetBird to use them from anywhere.

Your domain's DNS has to be at Cloudflare.

### Set up the server

1. Install nook without forwarding any ports. Use the dashboard at `https://SERVER-IP:8443`, in a browser other than Safari.
2. In your DNS, point `*.example.com` at the server's address on your network, like `192.168.1.20`.
3. On **Domains**, make `example.com` your default domain.
4. On **Server**, open **Certificates** and share one certificate for `example.com`. The page tells you how to make the Cloudflare token it needs.
5. On **Server**, set the **Dashboard address** to `admin.example.com`.

When the certificates are ready, open the dashboard at `https://admin.example.com` and your apps at addresses like `https://files.example.com`. For an app only some people should open, go to its **Access** and turn on **Ask for a nook login**.

**If an address doesn't open at home,** your router may be blocking it. Look for a setting called DNS rebinding and allow your domain there.

**Deploys from GitHub don't work this way,** because GitHub can't reach your server. Deploy on the server with `nook site deploy`.

### Reach it from anywhere with NetBird

[NetBird](https://catalog.sparkstonepdx.com/apps/netbird/) is a private network between your devices. They have to be able to reach NetBird itself from anywhere, so it can't run on the server you're keeping private. Use one of these:

- **Another nook server** with a public address, like a small VPS. Install NetBird from its Store.
- **NetBird's own hosted service,** at [netbird.io](https://netbird.io).

Then connect your home to it:

1. Install NetBird's app on your phone and computers. If you run NetBird yourself, enter its address as the management URL.
2. Connect a machine that stays on at home, and [add your home network to NetBird](https://github.com/sparkstonepdx/nook-catalog/tree/main/packages/netbird#a-truenas-box-and-the-network-behind-it). Include your nook server's address on your network.

The same addresses then work at home and away.
