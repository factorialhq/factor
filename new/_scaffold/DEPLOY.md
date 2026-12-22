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
   - Leave `SCAFFOLD_LOCAL_DEV` unset. It is for your machine only.
4. Run `bin/server`. It migrates the database at start (so deploys apply new migrations), then serves until SIGTERM or SIGINT. Run it under whatever supervises processes for you (systemd, a container platform, a PaaS).

## Before you go public

The app is safe to try among people you trust. These gaps are yours to close before strangers can reach it:

- Signing up has no rate limit: anyone can have the app mail any number of addresses, using up your mail provider's quota and your domain's reputation. Limit posts to `/signup`, `/login` and everything under it by client, in your proxy or the app.
- Wrong passwords are counted per account only: anyone who knows an email can pause its password sign-in (sign-in by link still works), and nothing stops one client guessing across many accounts. The same limit covers this.
- Signing up says when an email already has an account, so anyone can check who does.
- Sign-in with Google checks `state`, but uses neither PKCE nor a nonce.
- Uploads are capped per file, not per org, so a member can fill the disk or the bucket.
