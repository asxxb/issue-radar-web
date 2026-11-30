# Issue Radar: project reference

Self-hosted app that watches GitHub repos, sends ntfy alerts for new issues, and shows them on a private web page.

**Last updated:** 2026-11-30 (uncommitted changes on `main`, after `9c035b6`)

## Stack
- Go (`go.mod` targets 1.21), SQLite through `mattn/go-sqlite3` (vendored in `third_party/`, build tag `libsqlite3`)
- Server-rendered HTML, with the template inside `web.go`. No frontend framework.
- nginx (HTTPS and password) in front, systemd to run it
- Server: AWS EC2, Amazon Linux, x86_64, about 1 GB RAM. Site: `aseeb.space`

## Structure
| Path | Purpose |
|---|---|
| `main.go` | Flags, config loading, startup |
| `watcher.go` | Polling loop and alerts |
| `starter.go` | Global `good first issue` scanner for 10k+ star repos |
| `github.go` | GitHub API client, rate limits, claim and PR checks |
| `store.go` | SQLite tables and queries |
| `ntfy.go` | Sends notifications |
| `web.go` | Routes, HTML, security headers |
| `watcher_test.go`, `web_test.go` | Tests |
| `config.json` | ntfy server, and repos used to fill an empty database |
| `deploy/build.sh` | Builds `./issue-radar` |
| `deploy/install.sh` | Installs the program and service, keeps existing settings |
| `deploy/issue-radar.service` | systemd unit |
| `dist/issue-radar-amd64` | Prebuilt program, may be older than the source |

## How it works
1. The watcher polls each repo and label: priority every 60 s, others every 4 min (omitting labels watches all open unassigned issues).
2. The first run for a repo and label saves existing issues without alerting.
3. New issues are saved as pending, checked for claims and open PRs, then sent to ntfy.
4. The starter scanner (`RunScanner`) runs independently every 60 s, searching GitHub (`label:"good first issue" is:issue is:open no:assignee updated:>=...` with a 20 min overlap window, up to 2 pages), caching repo star counts for 24 h (max 40 new lookups per scan), filtering to `stars >= 10000`, silently baselining on first run, and alerting directly on new qualifying issues (retrying on send failure; sharing the GitHub client's rate-limit pause). Caveat: GitHub search indexing has brief lag (typically ~1–5 min) before newly created or labeled issues appear.
5. Tapping an alert opens `/issue` on the web page.

**Database tables:** `seen` (state: baseline, pending, sent, skipped; includes `found_at` and `created_at`), `baseline`, `etags`, `repos`, `marks`, `repo_stars` (24 h star cache), `starter_state`. Existing databases migrate in place by adding `created_at` if missing, clearing `etags` once, and backfilling `created_at` on later polls without changing row state.

**Routes:** `/` (public home), `/inbox` (inbox: issues created in the last 48 h, `?all=1`, `?sort=created|found`, `?repo=`), `/starter` (`?days=2..14`, good first issues in 10k+ star repos), `/issue?repo=&n=`, `/repos` (`?name=` pre-fills a repo for editing), `POST /repos/add`, `POST /repos/remove`, `/discover`, `/mine`, `POST /marks`

## On the server
| Item | Location |
|---|---|
| Source | `~/issue-radar-web` |
| Program | `/usr/local/bin/issue-radar` |
| Config | `/etc/issue-radar/config.json` |
| Secrets (`GITHUB_TOKEN`, `NTFY_TOPIC`, optional `NTFY_TOKEN`) | `/etc/issue-radar/env` |
| Database | `/var/lib/issue-radar/radar.db` |
| nginx site | `/etc/nginx/conf.d/aseeb.space.conf`, proxies to `127.0.0.1:3001` |

**Deploy after a push** (needs `golang gcc sqlite-devel`):

    cd ~/issue-radar-web && git pull && ./deploy/build.sh && sudo ./deploy/install.sh && sudo systemctl restart issue-radar

**Logs:** `sudo journalctl -u issue-radar -n 20 --no-pager -l`

**Tests:** `go test -mod=mod -tags libsqlite3 ./...`

## Implemented
- [x] Polling with ETags, pagination and rate-limit pauses
- [x] Silent first run, no repeat alerts, retry of failed alerts for 24 h
- [x] Claim-comment and linked-PR warnings (best guess)
- [x] ntfy alerts, plus `-test-alert`
- [x] Inbox: new or everything, SQL 48 h `created_at` cutoff (before `LIMIT 200`), sort (`Latest created` / `Latest found`) and repo filter via GET form, creation age, and empty-state messages
- [x] Starter scanner & `/starter` page: scans GitHub every 60 s (`updated>=` with 20 min overlap; subject to GitHub search lag), filters to `stars >= 10000` (24 h `repo_stars` cache), silent first run, direct ntfy alerts with shared rate-limit pause, DB-only `/starter` view (`?days=2|7|14`) with Save/Working/Skip marks and priority watch button
- [x] Safe DB migration for `created_at` (adds column if missing, clears ETags once, backfills on later polls without repeat alerts)
- [x] Issue page: description and first 100 comments as plain text, warnings, GitHub and contribution links
- [x] Repos page: preset label checkboxes (`good first issue`, `help wanted`, `bug`, `enhancement`, `documentation`, `first-timers-only`) + optional custom labels input, Edit pre-fill, priority, remove, label check, no restart needed
- [x] Cross-site form protection, security headers, localhost-only listener

## Not implemented
- [ ] Limit on password attempts (do before Claim)
- [ ] Claim: editable draft, manual post, 3 per day, 2 active, needs a token that can comment
- [ ] My claims list
- [ ] Discover repos with 10k+ stars
- [ ] Token expiry and failed-check alerts
- [ ] Database backups and log limits
- [ ] Rename the nginx password prompt from "Job Radar"
- [ ] Update `README.md`, which still has old Phase 1 steps

## Rules for changes
- Never commit tokens, the ntfy topic or `.pem` files. The repo is public.
- Never post to GitHub automatically.
- Keep the web listener on localhost.
- Database changes must keep existing `seen` and `baseline` rows, or old issues may alert again.
- Keep it light: no heavy dependencies.
