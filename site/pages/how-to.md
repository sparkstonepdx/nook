---
title: How to: common jobs on a nook server
description: Step-by-step guides for nook: deploy from GitHub, use your own domain, share files and office documents, add people, back up and restore, manage a client's server, and run it privately at home.
---
# How to

Short guides to common jobs. They assume you've finished [getting started](/getting-started/).

## Deploy a site from GitHub

1. On **Apps**, press **New app** and name it.
2. Open the app's **Deploy** page and press **New token**. Copy it; it's shown once.
3. In the GitHub repo, save it as an Actions secret named `NOOK_TOKEN`.
4. Copy the workflow from **Setup instructions** into the repo and commit it.

Pushing to main publishes the site. Pull requests get a preview until they close. A folder of files is a static site; add an executable named `run` that listens on `$PORT` and it's a running app. [More about deploying](/docs/#deploying)

## Use a domain of its own for a site

1. On **Apps**, open the app, then **Domains**, and press **Allow an address**.
2. Choose **This domain and everything under it** and enter the domain.
3. Add the DNS records listed on **Server**, under **Domains**, using the Copy buttons.
4. In the repo's workflow, set `site:` to the domain, like `client.com`, and push.

The certificate arrives by itself, and `www.client.com` redirects to the site.

## Use one certificate for every app

Let's Encrypt limits how many certificates a domain can have each week, and previews use them up. One shared certificate, called a wildcard, covers them all. This needs your DNS at Cloudflare.

1. In Cloudflare, make an API token from the **Edit zone DNS** template, for that domain only.
2. On **Server**, open **Certificates** and press **Share one certificate** beside the domain.
3. Paste the token and save.

Your sites keep the certificates they have until the shared one is ready.

## Share files and edit office documents

OpenCloud holds the files. Collabora Online opens the documents. Their store limits are 1 GB and 2 GB of memory.

1. From the **Store**, install **OpenCloud**. Set its admin password, and set `COLLABORA_URL` to `https://office.example.com`.
2. Install **Collabora Online**. Set `WOPI_HOSTS` to `cloud.example.com`.
3. Open `https://cloud.example.com` and log in as `admin`.
4. Add your people there. OpenCloud keeps its own accounts, apart from nook's.

## Add a contact form to a static site

1. From the **Store**, install **Formlify**.
2. Mark the form in your HTML with `<form formlify>`. Netlify's own `<form netlify>` works too.
3. Put `{"needs": ["formlify"]}` in the site's `nook.json` and deploy it.
4. On **Apps**, under **Needs you**, press **Connect to formlify**.

Read messages on Formlify's page. For an email each time, also install **Mail relay** and set `NOTIFY_EMAIL`.

## Give someone access to some apps

1. On **Apps**, open each app they'll use, then **Access**, and turn on **Ask for a nook login**.
2. On **People**, choose **Only some apps** and tick them.
3. Press **Make an invite link** and send it. It works once, within 24 hours.

They see those apps and nothing else of the dashboard. Change it later with **Access**, or remove them.

## Restore an app from a backup

1. On **Apps**, open the app, then **Backups**, and press **Restore a backup**.
2. Pick a day and confirm.

The app restarts with that day's data. What was there before is kept beside it on the server, in case you picked the wrong day.

## Restore a whole server

On a new Debian 13 server, [install nook](/getting-started/#2-install-nook). Then, as root:

```sh
nook-admin backup setup --repo s3:https://ENDPOINT/BUCKET/nook --key KEY_ID --existing
nook-admin backup restore-server
```

The first command reads the bucket's secret key and then the backup password from its input. When the restore finishes, point your DNS at the new server. If the old server still works, [moving](/docs/#backups) does this for you.

## Let someone manage your server

1. On **Server**, go to **Other servers** and press **Link**.
2. Choose **Let someone manage this**, then **Operator** or **Full admin**. [What each can do](/managed-server/)
3. Press **Make a code** and send it to them privately. It works once, within 24 hours.

To end it, press **Unlink** beside their name. **What managers did here** lists their requests.

## Manage a client's server

1. Ask your client for a code, made with the steps above.
2. On your own dashboard, open **Server**, go to **Other servers** and press **Link**.
3. Paste the code and enter the client's name.

Choose their server in the picker at the top to act on it. To set up a new server for a client, use **Set up a new server** in the same place, and turn off **Keep this server's key there**.

## Keep a home server private

Apps get real certificates and only answer on your network. This needs your domain's DNS at Cloudflare.

1. Install nook without forwarding any ports. Use the dashboard at `https://SERVER-IP:8443`, in a browser other than Safari.
2. In your DNS, point `*.example.com` at the server's address on your network, like `192.168.1.20`.
3. On **Server**, set the **Default domain** to `example.com`, then [share one certificate](#use-one-certificate-for-every-app).
4. Leave **Dashboard address** empty. It needs a certificate that a private server can't get this way.

Your apps answer at names like `files.example.com` once the shared certificate is ready. If a name doesn't resolve at home, your router may be blocking public names that point to private addresses; allow your domain in its DNS rebinding setting. Apps that use the nook login, and deploys from GitHub, need the dashboard to have an address, so they don't work this way.
