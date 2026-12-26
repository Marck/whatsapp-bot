# whatsapp-bot

Removes and blocks people who join your WhatsApp community or group with a phone number that is not allowed. By default only Dutch mobile numbers (`+316...`) may stay.

The bot is a linked device of a normal WhatsApp account, like WhatsApp Web. It needs no public address, no webhook and no Meta business account.

Working on the code with an AI agent? Point it to [AGENTS.md](AGENTS.md).

## What it does

For everyone who joins a protected group, the bot looks up the phone number and logs it. Then:

| Who | What happens |
| --- | --- |
| Number starts with an allowed prefix, or is on the exception list | Stays |
| Admin, or the bot itself | Stays, always |
| Phone number not visible to the bot | Stays, with a warning in the log (see `REMOVE_HIDDEN_NUMBERS`) |
| Everyone else | Removed from the whole community (or the single group) and blocked |

Good to know:

- **Blocking is personal in WhatsApp.** It stops contact with the bot account only, not with other admins or members, and it does not bar anyone from the community. If a removed person gets back in, the bot removes them again.
- The rule looks at the number only. A scammer with a `+316` number stays, and a real member with a foreign number needs an entry in `ALLOWED_NUMBERS`.
- WhatsApp does not officially support bots on normal accounts and may ban one. **Use a separate number**, not your own.
- Phone numbers are personal data. They end up in the log, so limit who can read it and how long it is kept.

## Before you start

1. A phone number for the bot, with WhatsApp active on a phone. Open WhatsApp there at least every two weeks, or WhatsApp unlinks the bot.
2. Add that account to the community and make it a **community admin**. For a group outside a community, make it a group admin. Without this it cannot see phone numbers or remove people.
3. A computer or server that is always on, with Docker (including Compose) or Podman.

## Run

```bash
git clone https://github.com/Marck/whatsapp-bot.git
```

```bash
cd whatsapp-bot && cp .env.example .env
```

1. **Link the account.** Start the bot and scan the QR code in the log with the phone of the bot account (WhatsApp > Settings > Linked devices > Link a device). If the code expires, a new one follows after a minute.

   ```bash
   docker compose up --build
   ```

   Rather type a code than scan? Put the number of the bot account in `PAIR_PHONE`.

2. **Choose what to protect.** With `PROTECTED_GROUPS` empty, the log lists what the account is in. Put the ID of the community in `PROTECTED_GROUPS` in `.env`. That covers all its groups, also ones added later.

3. **Test.** `DRY_RUN=true` is the default: the bot only logs `DRY_RUN: member would be removed`. Restart, let it run for a while and check that it picks the right people.

   ```bash
   docker compose up -d --build
   ```

   ```bash
   docker compose logs -f
   ```

4. **Go live.** Set `DRY_RUN=false` and run `docker compose up -d` again.

The first real removal is worth watching: check in WhatsApp that the person is gone from the community and its groups.

## Configure

All settings are environment variables. After a change, run `docker compose up -d` again. A wrong value stops the bot with a clear message.

| Setting | Default | Meaning |
| --- | --- | --- |
| `PROTECTED_GROUPS` | empty | IDs of communities and/or groups to protect, separated by commas |
| `ALLOWED_PREFIXES` | `+316` | Numbers that may stay, for example `+316,+324` to add Belgian mobiles |
| `ALLOWED_NUMBERS` | empty | Full numbers that may always stay |
| `DRY_RUN` | `true` | Only log, remove nobody |
| `BLOCK` | `true` | Also block removed people on the bot account |
| `REMOVE_HIDDEN_NUMBERS` | `false` | Also remove people whose number is not visible to the bot |
| `CHECK_EXISTING` | `false` | Also check everyone who is already a member, once per start. Try it with `DRY_RUN=true` first |
| `PAIR_PHONE` | empty | Number of the bot account, to link with a code instead of a QR code |
| `LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error` |
| `DATA_DIR` | `/data` in the image, else `data` | Where the session is stored |
| `HEALTH_PORT` | `8080` | Port of the health check, `/healthz` |

## Run it elsewhere

The [Dockerfile](Dockerfile) works on any container platform, on amd64 and arm64. What it needs:

- Persistent storage on `/data`, writable for user ID 65532. Losing it means linking again.
- **Exactly one copy.** Two copies with the same session disconnect each other.
- Outgoing internet access. No incoming traffic.
- `/healthz` answers 200 when connected and 503 when not, so also while waiting to be linked. On Kubernetes, use it as a readiness probe rather than a liveness probe.

Without Compose:

```bash
docker build -t whatsapp-bot . && docker run -d --name whatsapp-bot --restart unless-stopped --env-file .env -v whatsapp-bot:/data whatsapp-bot
```

With Podman, replace `docker` with `podman`, and build with `--format docker` to keep the built-in health check.

Without containers, with [Go](https://go.dev/dl/) (version in `go.mod`), on Linux or macOS. The session is then stored in `./data`:

```bash
set -a; . ./.env; set +a; go run .
```

**Protect the session.** Whoever has `/data/session.db` controls the linked WhatsApp account. Never share or commit it. To shut the bot out, remove it under Linked devices on the phone.

## Problems

| Log or symptom | Solution |
| --- | --- |
| `the bot account does not look like an admin` | Make the account a community admin |
| `cannot read group, is the bot a member?` | Add the account to that group, joins there may be missed otherwise |
| `member has a hidden phone number` | Check that the bot is an admin, then judge by hand |
| `could not remove member` | Remove the person by hand, the error tells why |
| `client outdated` | Restart. If it returns, update (below) |
| `the device was unlinked` | Link again with the new QR code |
| `another copy of the bot uses the same session` | Stop the other copy |

## Update

WhatsApp changes now and then, and the library that talks to it ([whatsmeow](https://github.com/tulir/whatsmeow)) follows. Back up `/data` first: a newer version may upgrade the session file in a way an older version cannot read.

```bash
docker run --rm -v "$PWD":/src -w /src golang:1.27.5 sh -c "go get go.mau.fi/whatsmeow@latest && go mod tidy && go test ./..."
```

```bash
docker compose up -d --build
```

## Extend

| File | Contents |
| --- | --- |
| `config.go` | Settings, and the rule for who may stay (`Allowed`) |
| `guard.go` | What happens when someone joins |
| `whatsapp.go` | The calls to WhatsApp |
| `session.go` | Session file, linking, health check, logging |
| `main.go` | Start, WhatsApp events, shutdown |

A different rule goes in `Allowed`, a different action in `check` in `guard.go`. The tests use a fake WhatsApp, so they never touch a real account:

```bash
go test ./...
```

[AGENTS.md](AGENTS.md) has the details, the pitfalls and a worked example.
