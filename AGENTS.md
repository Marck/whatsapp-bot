# Instructions for AI agents

A Go program that removes and blocks people who join a WhatsApp community or group with a phone number that is not allowed. The person you help manages such a community and may not be a programmer: explain in plain language, and do the technical steps yourself where you can. [README.md](README.md) is the manual for humans and documents every setting; read it first.

## Safety rules

- This bot acts on real people. Never set `DRY_RUN=false`, `CHECK_EXISTING=true` or `REMOVE_HIDDEN_NUMBERS=true`, and never widen who gets removed, unless the user asked for exactly that. Show them the dry run result first.
- `session.db` gives full control of the WhatsApp account. Never print, copy, upload or commit it. The same goes for QR and pairing codes.
- Phone numbers, names and group IDs are personal data. Keep them out of code, tests, commits and issues. Use invented numbers such as `+31600000000`.
- `.env` and `data/` are gitignored. Keep it that way.
- Never run a second copy with the same session: they disconnect each other.

## Help the user set it up

1. Check the "Before you start" list in the README with the user. The bot account must be a **community admin**.
2. `cp .env.example .env`, then `docker compose up --build`. The user scans the QR code, you cannot do that.
3. Read the `available` lines in the log, ask which community or group to protect, and put its ID in `PROTECTED_GROUPS`.
4. Restart with `DRY_RUN=true`. Look for `protected groups loaded` with `complete=true`, and no admin error.
5. Only when the user agrees with the dry run: `DRY_RUN=false`, restart, and let the user verify the first removal in WhatsApp.

## Commands

```bash
go vet ./... && go test -race ./...
```

```bash
golangci-lint run
```

```bash
docker build -t whatsapp-bot .
```

CI (`.github/workflows/ci.yml`) runs the same checks and an image scan on every pull request that touches the code.

No Go installed? Run the tests with `docker run --rm -v "$PWD":/src -w /src golang:1.27.5 go test ./...`.

## How it works

```text
WhatsApp > handleEvent (main.go) > Guard task queue > Guard.Run (one task at a time)
             join  > joined > phone > check > remove, block
             other > reload (groups, subgroups, admins)
```

- `Guard` (`guard.go`) holds all decisions and only knows the `WhatsApp` interface. `waClient` (`whatsapp.go`) is the real implementation, `fake` in `guard_test.go` the test one.
- `Guard.Run` is the only goroutine that touches the fields of `Guard`, so there are no locks. Event handlers only queue tasks. Keep it that way: slow work in a handler blocks whatsmeow.
- `check` is the single place that decides and acts. The order matters: self, admin, hidden number, allowed, dry run, remove, block. A new action goes after the dry run case.
- `retry` repeats only temporary errors (`isTemporary`).

## Pitfalls

- **LIDs.** WhatsApp identifies most members by an anonymous ID (`...@lid`), not by phone number. Never read a number from a JID without checking its server; use `Guard.phone`. Pass the JID to WhatsApp as received.
- **An unknown number is not a foreign number.** It is empty, and must not lead to a removal unless `REMOVE_HIDDEN_NUMBERS` is on.
- **Removal from a community** needs `linked_groups="true"` on the request to the community itself. whatsmeow has no method for it, so `RemoveFromCommunity` builds the request through `DangerousInternals`. The format was taken from Baileys and whatsapp-web.js. A whatsmeow update can break it at compile time; if whatsmeow gains a real method, use that.
- **Blocking** only affects the bot account. It does not keep anyone out of a group.
- **Settings.** Invalid values must stop the program. A silent default could remove the wrong people.
- **Session format.** whatsmeow upgrades `session.db` one way. Back it up before updating.
- **`client outdated` (405).** WhatsApp retires old client versions. The bot asks for the current version at every start; if a restart does not help, update whatsmeow (see the README).

## Extend

Adding a setting: field in `Config`, parsing in `loadConfig`, tests in `config_test.go`, and documentation in `.env.example` and the README table.

Adding something the bot does in WhatsApp: method on the `WhatsApp` interface, implementation in `waClient`, the same method on `fake`, a call from `guard.go`, and a case in `guard_test.go`.

Example, a message to an admin group after each removal:

1. Setting `NOTIFY_GROUP`, parsed like `PROTECTED_GROUPS`, empty means off.
2. `Notify(ctx context.Context, group types.JID, text string) error` on the interface, implemented with whatsmeow's `SendMessage`.
3. Call it in `check` after the removal and block, through `g.retry`. Log a failure, never let it stop the removal.
4. Tests: a message after a removal, none in a dry run, none when the setting is empty.

## Before you finish

- `gofmt -l .` prints nothing, and vet, tests and linter pass. The image builds.
- README, `.env.example` and this file match the code.
- Say what you could not test. The tests never talk to WhatsApp; joining, removing and blocking can only be proven with a real account and a test group.
