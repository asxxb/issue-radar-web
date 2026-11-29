# Issue radar

Watches GitHub issues and sends ntfy alerts. Tapping an alert opens the issue on
GitHub. The web app and claim button come in later phases.
It opens no ports, so it does not clash with your job radar.

## Web page
Inbox, issue view and repo settings. It listens on 127.0.0.1:3001 only. nginx
must provide HTTPS and a password (`auth_basic`). Never expose port 3001.
Claiming is not built yet. After the first start, manage repos on the Repos page;
the repo list in config.json is only used to fill an empty database.

Upgrade: `git pull && sudo ./deploy/install.sh && sudo systemctl restart issue-radar`

## Set up
1. GitHub token: Phase 1 only reads public data, so create a fine-grained token
   with public-repository read-only access and no extra permissions.
2. ntfy: install the app and subscribe to a long random topic
   (`openssl rand -hex 16` makes one).
3. Copy the zip to the server, then:

       unzip issue-radar.zip && cd issue-radar
       uname -m                       # x86_64: ready to install
       sudo ./deploy/install.sh       # on aarch64, run ./deploy/build.sh first
       sudo nano /etc/issue-radar/env # fill in GITHUB_TOKEN and NTFY_TOPIC

4. Test the phone alert:

       sudo sh -c 'set -a; . /etc/issue-radar/env; issue-radar -config /etc/issue-radar/config.json -test-alert'

5. Start it:

       sudo systemctl enable --now issue-radar
       journalctl -u issue-radar -f

## Prove it works (Phase 1 acceptance)
1. Create your own public test repo with a `good first issue` label.
2. Add it to `/etc/issue-radar/config.json`, then
   `sudo systemctl restart issue-radar`. Wait for its "first run" log line.
3. Open an issue there with that label. One alert should arrive in about a minute.
4. Restart the service. No second alert should arrive.

## Watching more repos
Any programming language works. Add entries to the config and restart:

    { "name": "owner/repo", "priority": false, "labels": ["good first issue"] }

Label names differ between repos, so copy them from the repo's Labels page.
A "saved 0 existing issues" log line can mean the label name is wrong.
Priority repos are checked every 60 s, others every 4 min.

## Limits
- Claim and linked-PR warnings are best guesses. Read the issue before commenting.
- An issue alerts once, even if it is later relabelled or unassigned.
- Alerts that could not be sent within 24 hours are dropped.
- A crash between sending and saving could repeat one alert.
