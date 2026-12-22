# Deploy

The app is one Go binary. Host it anywhere that runs a binary and reaches a Postgres.

1. Build: `just build` writes `bin/server`. `CGO_ENABLED=0`, so it runs on a bare Linux box: build with `GOOS=linux GOARCH=amd64 just build` for one. The pages' stylesheet and scripts (`pkg/ui`'s layout and Datastar) are in the binary: there is no asset directory to ship.
2. Postgres 18 or newer: create the app's database first, owned by the user the app connects as (`create database scaffold owner <user>`). The app only creates it in local dev. That user also needs `CREATEROLE` the first time, or an administrator to make the role: see `SCAFFOLD_DATABASE_URL` in `.env.example`.
3. Settings: environment variables, see `.env.example` for each. The ones a deploy needs:
   - `SCAFFOLD_DATABASE_URL`, `SCAFFOLD_DATABASE`: the server, and the name of the database from step 2.
   - `SCAFFOLD_BASE_URL`: the public origin, `https://...`.
   - `SCAFFOLD_BOOTSTRAP_USER_EMAIL`: your email, to sign in by link the first time.
   - `SCAFFOLD_RESEND_API_KEY`, `SCAFFOLD_MAIL_FROM`: sign-in links go out by email.
   - `SCAFFOLD_PORT`: where it listens (default 5290). Put a TLS-terminating proxy in front. The notes list stays live over a long-lived server-sent events stream (`POST /live/notes`): the proxy must pass it on unbuffered (the app sends `X-Accel-Buffering: no`) and not time it out early. A page whose stream drops keeps reconnecting until it is back.
   - `SCAFFOLD_STORAGE=s3` and the `SCAFFOLD_S3_*` settings when the disk doesn't survive a redeploy, or you run several instances. Otherwise files go to `SCAFFOLD_STORAGE_DIR`.
   - `SCAFFOLD_TRUSTED_PROXIES`: the proxies in front, when not only ones on a private network. See "Sign-in limits" below.
   - Leave `SCAFFOLD_LOCAL_DEV` unset. It is for your machine only.
4. Run `bin/server`. It migrates the database at start (so deploys apply new migrations), then serves until SIGTERM or SIGINT. Run it under whatever supervises processes for you (systemd, a container platform, a PaaS).

## Sign-in limits

Signing up, asking for a link by email, and signing in are limited per client, and per email (`loginLimits` in `internal/app/login.go`, the rates in factor's `auth/login`). Over a limit, the app answers 429. A client is an IPv4 address or an IPv6 network, and behind a proxy the app only knows it from `X-Forwarded-For`, which it believes from the proxies in `SCAFFOLD_TRUSTED_PROXIES` alone:

- **A proxy beside the app** (nginx or Caddy on the same machine or private network, most hosting platforms): the default, `private`, is right.
- **A CDN in front of that, or a proxy with a public address**: add its ranges, like `private,203.0.113.0/24`. Otherwise all its visitors count as one client, and soon nobody can sign up or in.
- **No proxy, or clients on the same private network as the app**: `none`, or only your proxy's own address. With `private`, those clients can make up an address.

The proxy must add the client's address to the header or replace it, not pass on what the client sent as is. To check, go over a limit (11 wrong passwords in a row): the log line `sign-in limit: refused client ...` should have your own public address, not a proxy's.

Counts are in memory: each instance has its own, and a restart clears them.

## Before you go public

The app is safe to try among people you trust. These gaps are yours to close before strangers can reach it:

- The sign-in limits stop one client, not many together. About ten addresses are enough to fail one account's password 100 times in a row, which pauses its password sign-in for 15 minutes at a time, and four to use up the links one email can ask for in an hour. Each further address can also sign up more accounts. Put a CAPTCHA or your CDN's bot protection on `/signup` and everything under `/login`, and watch your mail provider's volume.
- Signing up says when an email already has an account, so anyone can check who does.
- Sign-in with Google checks `state`, but uses neither PKCE nor a nonce.
- Uploads are capped per file, not per org, so a member can fill the disk or the bucket.
