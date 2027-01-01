# Upgrading UWAS

Operator-facing notes for upgrades that change runtime behavior. For the full
list of changes per release, see [CHANGELOG.md](CHANGELOG.md).

---

## Upgrading to v0.11.55

Security and firewall release; drop-in binary, no data migration. Worth knowing:

- **Firewall, check this first:** if ufw was off while the Firewall page was opened, earlier versions may have left a "deny everything" rule. Turning the firewall on with `ufw enable` can then lock you out over SSH. If `ufw show added` lists `ufw deny to any` and the firewall is off, run `ufw delete deny from any to any`.
- **`.php` on sites that do not run PHP:** static sites, and folders served beside a proxy, answer 403 for these files; their source was sent before. If a PHP site was set up as static, change its type to PHP, and change the passwords and keys kept in its `.php` files, such as `config.php` or Joomla's `configuration.php`, because they may have been read. On a static site, `wp-config.php` was already blocked by its name.
- **Download scripts with `X-Accel-Redirect`:** a value that contains `..` or names a PHP script is refused, normally with 404. `X-Sendfile` is unchanged.
- **PHP on another host (`php.fpm_address`):** such a site no longer moves to the server's own PHP when the other host does not answer at start; it answers 502 until it does. If that host is gone for good, correct or remove `php.fpm_address` in the domain's YAML and restart UWAS. Addresses on `127.0.0.1` and names that cannot be resolved are handled as before.
- **MinIO from the software library:** its images were taken off Docker Hub. Update moves an installed MinIO to Silo, the maintained fork, after a backup; data, user name and password stay the same. Nothing changes until you press Update.
- **Gitea and Vaultwarden with a connected domain:** disconnect the domain and connect it again once, so that the application learns its address.
- **SFTP accounts:** Fix Permissions repairs uploads on sites whose account was opened before v0.11.54. The account does not have to be created again.
- **After the update:** reload the panel once if a tab was open during the update.

---

## Upgrading to v0.11.54

Restore and WordPress release; drop-in binary, no data migration. Worth knowing:

- **WordPress sites with an SFTP account:** if media uploads or updates fail on such a site, press Fix Permissions on the WordPress page, then delete the SFTP account and create it again. It gets a new password, and its SSH keys have to be added again. Accounts opened from now on do not need it.
- **SFTP account that can no longer change files outside `wp-content`:** Fix Permissions hands the site's files back to the web server, as before; on a server without WP-CLI so does a WordPress core update or reinstall from the panel. Delete the SFTP account and create it again afterwards.
- **"Harden All" on a site without SSL:** if it made the login page of wp-admin unreachable, turn off Force SSL Admin in the site's security settings on the WordPress page.
- **Restoring a site:** the domain must exist on the server first. Restore keeps an existing `wp-config.php`, the domain's settings and files added after the backup.
- **Brand colour:** a Primary Color set under White-Label Branding now also colours buttons, switches and links.
- **After the update:** reload the panel once if a tab was open during the update.

---

## Upgrading to v0.11.53

Control panel release; drop-in binary, no data migration. The server itself, its configuration and the API are unchanged. Worth knowing for the panel:

- **Pages moved in the menu:** PHP, applications and databases are in a group of their own, Apps & Data. The addresses of the pages are the same, so bookmarks keep working. `Ctrl+K` or `⌘K` finds any page or site by name.
- **Narrower windows:** between 1024 and 1279 pixels wide the menu starts as icons. The button at its top opens it, and the panel remembers the choice.
- **Audit Log and Services:** the audit log is filtered by action with a list, and a service offers Start when it is stopped, and Restart and Stop when it runs.
- **After the update:** reload the panel once if a tab was open during the update.

---

## Upgrading to v0.11.52

Reliability release; drop-in binary, no data migration. Behavior changes worth knowing:

- **Backup schedules in cron form:** `*/n` for days and months counts from 1, as in the system's cron. `0 3 */2 * *` ran on the days 2, 4, 6… and now runs on 1, 3, 5…; `0 3 1 */3 *` moves from March, June, September and December to January, April, July and October. When one of the two day fields begins with `*` and the other names days, both have to match: `0 0 */1 * 1` ran every day and now runs on Mondays. Schedules without `*/n` in the day, month or weekday field run as before. The backup page shows the next run.
- **PHP pages without output:** an empty page with status 200 stays a 200; UWAS made a 500 of it. Fatal errors are still answered 500, by PHP itself. A monitor that relied on the 500 for empty pages should check the content instead. A download handed over with `X-Accel-Redirect` or `X-Sendfile` whose file cannot be served is answered 404.
- **PHP in another container or on another host:** a site needs a `.tmp` directory in its document root that PHP can write to. Without it uploads fail and larger request bodies reach PHP empty. The log now names the missing directory.
- **PHP-FPM:** UWAS closes the connection after every request, so that idle connections no longer hold workers.
- **Load balancing with `uri_hash`:** the query string counts too. Addresses are distributed among the backends anew once with this update.

---

## Upgrading to v0.11.51

Reliability release; drop-in binary, no data migration. Behavior changes worth knowing:

- **`uwas backup` in scripts and cron:** it exits with an error when the configuration was not found or a domain file, `.env` or certificate could not be added. The archive with the rest is still written. Run it as a user that may read all of them, usually root.
- **Bandwidth limits:** the counters are kept in `bandwidth.json` next to the config file from now on. They start at zero one last time with this update, so a site blocked at its limit is open again until it reaches the limit.
- **Alerts:** a webhook or Slack address must answer with a 2xx code. One that redirects now counts as failed; enter the final address. A Telegram answer without `"ok": true` counts as failed too.
- **PHP:** a response with a malformed `Status` header is answered 502, not 200. An explicit `Status: 200` stays 200 when the script also sends `Location`.
- **Domains API:** an empty `proxy.upstreams` or `redirect.target` is refused with 400 for a proxy or redirect site. `"client_ca": ""` and `"client_auth": ""` in `ssl` now remove these settings; they were ignored.

---

## Upgrading to v0.11.50

Security and reliability release; drop-in binary, no data migration. Behavior changes worth knowing:

**Check after upgrading**

- **PHP versions:** a site runs only on the version assigned to it. If that version is no longer installed, the site answers 503 naming it; before, it ran on another version. Check the PHP page and choose an installed version for such sites. Sites that used the system `php-fpm.sock` of another version get a worker of their own version.
- **Role `user`:** it is read-only now. Accounts that manage files, PHP, WordPress or SFTP of their domains need the role `reseller` (allowed in Settings, Multi-User Auth).
- **Backups with PostgreSQL containers:** full backups dump their databases. A container that is stopped or cannot be dumped makes the backup incomplete: it is named in the warnings and the alerts, and older backups are then kept, which needs disk space. Remove containers you no longer need.
- **Requests without a User-Agent** are no longer refused. `global.block_empty_user_agent: true` (Settings, Security, Bot Guard) brings that back.
- **Proxied sites and `proxy_pass` locations:** names such as `.env`, `.gitignore` or `package.json` now reach the application behind UWAS, which has to protect its own files. Files UWAS serves itself stay protected.

**Configuration**

- `bandwidth.action: throttle` only sends alerts, as it always did, and is reported with a warning; use `block` or `alert`.
- A second YAML document in a file, a `domains_dir` or `include` that does not exist and a location `proxy_pass` UWAS cannot connect to are reported when the configuration is loaded.
- Alert e-mails: `global.alerting.email_user` and `email_password` log in to the SMTP server.

**Sites and apps**

- Apps can no longer be created with the names `logs` and `run`; existing ones keep working.
- Renaming a site keeps its bandwidth usage, so a site blocked at its limit stays blocked.
- `.htaccess` rewrites apply to `.php` and `/wp-…` addresses without a file.
- A canary rollout drops the cached pages of the site when it starts or changes.

**Migration tools**

- `uwas migrate nginx` refuses a file that ends inside a `server` or `location` block, and reads `root`, `index`, `try_files` and the certificate from the `http` block when they stand before the server.

**What is served**

- Locations with their own `root`: files of an unknown type are sent as downloads. Directory listings no longer name hidden files and script backups, and follow `Options -Indexes`.
- A directory that has the name of an index file is skipped, and the next index file is tried.
- Compression follows the ratings in `Accept-Encoding`: gzip is sent where the browser rates it above brotli, and `*` counts as accepting both.

**Databases**

- Remote access is refused for the system schemas, for `root` and for a database that does not exist. Access granted by earlier versions is not taken back; check the remote users you no longer need.

---

## Upgrading to v0.11.49

Security and reliability release; drop-in binary, no data migration. Behavior changes worth knowing:

**Check after upgrading**

- **`.htaccess` and `rewrites:`:** rules after a rewrite without `[L]` now run, as in Apache; they were skipped. Add `[L]` where a rule is meant to be the last. `[E=VAR:value]` takes effect, `REQUEST_URI` in `.htaccess` keeps the original path while the rules run, `THE_REQUEST` is the line the browser sent, and a backslash in a target or test string escapes the next character. Sites that answered 500 because of lookaheads, long patterns or more than 200 directives start working, and so do the deny rules in those files.
- **Automatic blocking with `firewall_sync`:** while ufw is installed but off, blocks now go to iptables and really drop traffic. `ufw status` does not list them, and a reboot clears them.
- **Backup disk space:** archives and database dumps are built in the local backup directory, which needs room for the uncompressed dump while a backup runs. Migration, clone and cPanel files go to `/var/tmp`. `TMPDIR` overrides both.
- **WordPress on a remote database:** a site backup or clone is refused with 422 when the site's database is on a server UWAS cannot reach. For site backups, setting `UWAS_DB_HOST` turns that check off.

**Firewall**

- An enable that was never confirmed is undone when UWAS starts again: ufw is disabled if the 60 seconds are over, also if it was turned on by hand in the meantime.
- Enabling the firewall can open more SSH ports than before: those systemd listens on count too.

**Backups and restore**

- A restore loads the restored configuration at once; the answer has `reload_error` if that failed.
- A restore that meets a file over `global.backup.max_file_size` still ends with an error, but everything else is restored. Database dumps are limited only by `global.backup.max_total_size`.
- Symlinked files in `domains_dir` are in the backup. Restoring onto an existing symlink reports the file as skipped.
- Symbolic links inside sites are still not backed up, but named in `warnings`.
- New exports of PostgreSQL container databases replace the existing tables when imported.

**Sites, domains and DNS**

- Newly imported cPanel sites obey their `.htaccess`; earlier imports keep it off.
- `POST /api/v1/migrate` answers 400 for a domain UWAS does not have, an alias included, unless `create_domain` or `local_root` is given.
- Clones of a WordPress whose database is in a UWAS container get their own database and account in that container. Clones of a multisite network no longer get `WP_HOME` and `WP_SITEURL`; sites on subdomains need their names added as aliases.
- Renaming a domain also changes redirect domains that point exactly at the old name, and the library software behind it. n8n is recreated for that, a short interruption. The raw editor does the same as the form.
- "Sync A Record" writes an AAAA record on servers without a public IPv4 address. Route 53 records with a routing policy cannot be changed here, and a name outside the zone without a trailing dot gets the zone appended.
- DNS challenge records that older versions left at Cloudflare are not cleaned up. Neither are domain files of software disconnected earlier; delete such sites on the Domains page.

**Apps**

- UWAS serves the sites after at most 15 seconds even if an app is still starting; that app's site answers 502 until then. A shutdown can take up to 10 seconds longer while an app starts.
- Canary and mirror backends given as `apps://` receive traffic; they were accepted but never reached.
- App instances in the API have the new optional field `starting`.

**API and scripts**

- Purging a tag or host from the cache answers 500 when Redis could not be purged.
- The settings API refuses unknown DNS provider names and values that are not text with 400.
- A password change that could not be stored answers 500 instead of 401.

---

## Upgrading to v0.11.48

Security and reliability release; drop-in binary, no data migration. Behavior changes worth knowing:

**Check after upgrading**

- **Firewall:** existing "Deny from" rules for one address that sit below the allow rules stay where they are. Delete and add them again to make them work. Blocking IPv6 addresses needs ufw 0.36 or newer.
- **Cloudflare tunnels:** every tunnel saved by an older version starts with UWAS, also one you had stopped: older versions did not record that. After the upgrade, stop the ones that should be down, or turn off their "Auto-start". From then on, a tunnel stopped by hand stays down.
- **Canary:** if the domain has a `health_check.path`, the canary backends must answer it too, otherwise they get no visitors. The share now stays at `weight`; visitors already moved to the canary stay there while their cookie lasts. The first response to a new visitor carries `Set-Cookie` and is not cached.
- **n8n from the Software Library** is installed without a preset login. Its first visitor becomes the owner, so open it right after the install.

**Backups and software**

- Running library software is stopped while its volumes are backed up, also before an update or a removal, and then started again; large volumes can take minutes. If UWAS is killed meanwhile, start the software from the panel. Other operations on the same software answer 409 until it is done.
- "Update" and a restore leave stopped software stopped. The status `restarting` is new.
- An overdue interval backup starts about five minutes after UWAS does.

**Sites**

- PHP: security headers a script sends replace UWAS's defaults. A script over its time limit is answered 504 instead of 502.
- `php.max_response` (YAML, default 64 MiB) limits one PHP response.
- Domain `rewrites:` run once per request; rules that relied on being applied repeatedly need a look.
- An emptied cache TTL in the domain form means the server default. Static sites with CORS enabled are cached again.
- `proxy_pass` locations pass WebSockets without `proxy.websocket`, and the domain's `proxy.insecure_skip_verify` applies to them too.
- WordPress: a core update also updates the database, and fails if that part does.
- When Redis cannot be reached, it is skipped for five seconds at a time.

**Apps**

- `PUT /api/v1/apps/{name}` clears optional fields sent empty; leave a field out to keep it. In the deploy API, an empty `git_branch`, `build_cmd` or `health_path` means the default.
- The first successful manual deploy stores its Git settings, including a given token or key path.
- A rollback rebuilds the previous version, so it takes as long as a build.
- Up to eight apps start or stop at the same time.
- `port: 0` picks a new port, and invalid Git settings are refused with 400 when an app is created.

**API and scripts**

- A temporarily locked login answers 429. Deleting an unknown cron job answers 404. `GET /api/v1/database/list` answers 500 when the database server refuses UWAS. The unknown-domains list answers 403 to non-admins.
- A software install whose domain could not be attached answers 200 with a `warning`; a WordPress install can be `done` with an `error`. The backup API has the new fields `warnings`, `skipped` and `errors`.
- `days_left` in the `cert.expiry` webhook is rounded down and can be negative.
- Hosts with only a MySQL or MariaDB client are shown as having no database server.
- The config export no longer contains app environment variables, canary upstream credentials or php.ini passwords. It is not a backup; use a full backup for that.
- PHP Config refuses an empty value where PHP would read it as 0. "Apply Defaults" in Settings puts the admin panel on 127.0.0.1.
- The update check reports an error when GitHub cannot be reached or limits requests.
- Built-in SFTP server: "remove file" fails on a directory, and "remove directory" on a file.
- Changing Route 53 alias records is refused; use the AWS console.

---

## Upgrading to v0.11.47

Security release; drop-in binary, no data migration. **Take a new full backup after upgrading** (see below). Behavior changes worth knowing:

- **Config check:** a negative `locations[].rate_limit` is refused when the config is loaded; it silently meant no limit. Run `uwas config validate` with the new binary before restarting.
- **Backups:** full backups and `uwas backup` now contain the `.env` next to the config, with the admin API key and PIN. Restrict access to remote backup storage accordingly. Backups made by older versions can lack `domains.d` or `include:` files, and still restore sites outside `web_root` below it.
- **PHP domains:** a location with its own `root:` answers 403 for `.php` files instead of sending their source.
- **`.htaccess`:** a rule that refuses a script also refuses `/script.php/extra`. Error responses lose the cache lifetime that plain `Header` rules set; use `Header always` to keep it.
- **CORS on PHP domains:** the headers PHP sends replace those of the domain's `cors` settings instead of being added to them.
- **`uwas domain remove --cleanup`** deletes `<web_root>/<domain>` with all files. It already did; only the help said otherwise.
- **CLI exit codes:** `uwas php install` without root and `uwas uninstall` of a service that cannot be stopped now fail.
- **Domain API:** `PUT /api/v1/domains/{host}` with `"ip": ""` clears the dedicated IP; it was ignored.
- **Databases:** dropping a database keeps its account while that account has access to another database.
- **Automatic blocking:** entries recorded during `dry_run` are discarded when it is turned off.

---

## Upgrading to v0.11.46

Security release; drop-in binary, no config or data migration. **Check your `.htaccess` files first:** rules that UWAS used to ignore take effect now. Behavior changes worth knowing:

- **`.htaccess` access rules:** patterns with a quote character, `RewriteCond` comparisons (`<`, `-eq`, `-gt` …), `RedirectMatch 404`, `Order Allow,Deny` without further lines, and `AddHandler`/`SetHandler` lines that take PHP away now refuse requests as in Apache. A site that worked only because such a rule was ignored can start answering 403 or 404.
- **`.htaccess` in subdirectories:** a directory with its own `RewriteEngine` line is no longer rewritten by the rules above it (their refusals and redirects still apply). Use `RewriteOptions Inherit` to keep them.
- **PHP path info:** `/dir/script.php/extra` runs that script. A `RewriteRule` that blocks only addresses ending in `\.php` does not cover it; use `<Files>`, `<FilesMatch>` or `Require`.
- **`.htaccess` redirects and headers:** `Redirect` keeps the visitor's query string, and `Header set`/`unset` also act on headers PHP sends.
- **Admin PIN:** deleting files, running a cron command by hand, adding an SFTP SSH key and deleting a Software Library app now ask for it. API clients must send it.
- **DB Explorer and imports:** mysql client commands (`\!`, `system`, `\.`) in queries and dumps are refused or not run.
- **Alerts and webhooks:** with alerting on, a site that goes down sends `domain_down`; webhooks that receive all events also get `domain.update`.
- **Firewall:** enabling it from the panel also allows the ports sshd is configured on.
- **`uwas backup`** reads certificates from `global.acme.storage` unless `--certs` is given. Software Library backups of instances whose name has 60 or more characters were empty; make them again.
- **`uwas doctor`** can report warnings or failures on servers where it said OK.
- **Access logs** per domain now include cache hits, redirects and blocked requests; expect larger files.
- **Raw config editor:** a file with secrets in flow style is shown and saved in block style.
- **Building from source** needs Go 1.26.12. **Docker:** rebuild or pull the images.

---

## Upgrading to v0.11.45

Drop-in binary, no config or data migration. Behavior changes worth knowing:

- **Database import:** a dump containing `CREATE DATABASE` or `USE` for another database is refused with an error; strip those statements or import into that database. Uploads over 256 MB are refused before upload.
- **Domain delete with "Delete files"** now really removes `/var/www/<host>`; the option is unchecked by default.
- **Raw php.ini editor:** when domains run on the distribution's php-fpm, it edits and reloads that FPM's php.ini instead of the CGI one.
- **PHP install/update:** a failing `apt-get update` no longer aborts the install; it continues with the existing package lists and shows apt's errors.
- **Domain updates (API/panel):** `php.timeout` is now applied (updates used to keep the old value), and sending `php.max_upload` or `php.timeout` as 0 resets it to the default.
- **Web terminal:** a wrong admin PIN returns 403 `invalid_pin` (429 while locked out) when the ticket is requested.
- **Docker:** rebuild or pull the images for the busybox and OpenSSL fixes.

---

## Upgrading to v0.11.44

Security release; drop-in binary, no config or data migration. Behavior changes worth knowing:

- **Site migration (SSH):** importing into a local database that already has tables, or with a database user that already exists, is now refused with an error instead of overwriting/reusing it. Pick a new database name/user, or drop the old one first.
- **Webhooks and notification settings:** saving a custom header whose name is not a valid HTTP token, whose value contains control characters, or that repeats another header name in a different case now returns 400. Existing configs are not changed; such headers could never be sent anyway.
- **Wildcard hosts with a port** (`*.example.com:8443`) now match requests (previously they never did and traffic went to the default domain).
- **SFTP:** files behind a symlink with an absolute target inside the user's root can now be opened and chmodded; links leaving the root are still refused.
- **Web terminal:** when the shell exits, the session may stay open up to 2s longer to deliver the last output.
- **`uwas doctor --fix`** only stops Apache/Nginx when it actually holds port 80 or 443.

---

## Upgrading to v0.11.43

Security release (dependency and container-image updates only); drop-in binary, no config or data migration, no behavior changes. Docker users should rebuild or pull fresh images.

---

## Upgrading to v0.11.42

Security release; drop-in binary, no config or data migration. Behavior changes worth knowing:

- **Go 1.26.11** is required to build from source (GO-2026-6859 `net/http` fix); release binaries are built with it.
- **Firewall delete/move API:** `DELETE /api/v1/firewall/{n}` and `POST /api/v1/firewall/{n}/move` accept an optional `expect` (the rule as `GET /api/v1/firewall` listed it) and answer **409** when another rule now holds that number. The bundled dashboard sends it; scripts that send only the number behave as before.
- **Backups:** a backup taken while a MariaDB/MySQL Docker DB container is stopped is now marked **incomplete** and does not prune older backups. PostgreSQL Docker databases are still not dumped.
- **Creating a database** whose name already exists answers **409** instead of reusing the schema.
- **`global.mcp.enabled`** now takes effect on save & reload; **`[QSD]`** and a trailing `?` on internal rewrites drop the query string as in Apache; `RewriteCond` TestStrings expand `$N`/`%N`.
- **SFTP:** shutdown closes logged-in sessions; FIFOs are refused as transfer targets; SSH subsystems other than `sftp` are refused.
- **Self-update** no longer offers an older release to a host running a newer build, and installs only the asset named exactly `uwas-<os>-<arch>`.
- **WordPress install** refuses a web root that already contains a directory WordPress would install (e.g. `wp-content`) instead of failing halfway.
- **Environment:** a variable present but empty in the process environment now overrides `.env`; `apps.d` files with unknown keys are rejected.
- **Apps:** after editing an `apps.d` file and reloading, the next start/restart of that app uses the new command, environment, port and auto-restart setting (previously only a UWAS restart applied them).

---

## Upgrading to v0.11.41

Security release; drop-in binary, no config or data migration. Behavior changes worth knowing:

- **Trailing-slash and dot-segment paths** no longer bypass `$`-anchored regex locations (including `basic_auth`), the wp-config copy guard, WAF file-probe rules or the hotlink guard. A request such as `/private/a.txt/` now answers 404.
- **Clone and migrate** stop and discard partial work on failure; a clone whose database copy fails leaves the target `wp-config.php` on the target database name.
- **`DELETE /domains/{host}?cleanup=true`** answers 500 `cleanup incomplete` when cron or SFTP-user removal fails (the domain is still removed). Backup endpoints answer 400/404 instead of 500 for an unknown provider or missing archive.

---

## Upgrading to v0.11.40

Security release; drop-in binary, no config or data migration. Behavior changes worth knowing:

- **PHP workers and wp-cli** no longer run as root. The php-cgi worker runs as the web account (`www-data`, `nginx`, `apache`, `http`, else `nobody`); wp-cli runs as the owner of the site's web root (the web account when the root is root-owned). A root UWAS that cannot resolve the account refuses to start PHP or run wp-cli instead of falling back to root. Site files and `wp-config.php` must be readable by that account.
- **Database import and API-key regeneration** require the PIN / current password.
- **`.phtml`, `.pht`, `.php3`–`.php8`, Composer `vendor/` trees, `node_modules/` and lock files** (`composer.lock`, `yarn.lock`, `pnpm-lock.yaml`, ...) are no longer served as static files. A top-level front-end `/vendor/` or `/assets/vendor/` directory without Composer files is still served.
- **`include:` domains** edited from the panel are rewritten in the file they came from; `domains.d` files starting with `.` are ignored.
- **`uwas stop`** waits `shutdown_grace` plus 10 s before SIGKILL; a second instance that cannot bind leaves the running PID file alone.
- **Dashboard assets** answer 404 for missing files, and the dashboard mount accepts only GET/HEAD.

---

## Upgrading to v0.11.39

Drop-in binary; no config or data migration. Behavior changes worth knowing:

- **Bot guard:** requests that carry `X-Forwarded-For`, `X-Real-IP`,
  `CF-Connecting-IP` or `Forwarded` are no longer treated as local. If UWAS runs
  behind a same-host nginx or cloudflared without trusted-proxy settings, bot
  guard rules (for example empty User-Agent) now apply to those requests;
  configure the proxy as trusted to restore the real client address.
- **PHP sites:** only files that exist on disk are cached by extension;
  `/index.php/x.css` and front-controller routes are always dynamic.
- Package removal, software restore and software backup delete now require the
  PIN, like their sibling routes.
- With 2FA enabled the dashboard asks for a new code once the stored one
  expires; the per-request gate no longer consumes the code.

---

## Upgrading to v0.11.38

Drop-in binary; no config or data migration. Behavior changes worth knowing:

- `backup.schedule` / `backup.cron` are validated when backups are enabled; an
  invalid value (for example `daily`) now fails config load instead of silently
  never running.
- A second SIGINT/SIGTERM during graceful shutdown terminates the process
  immediately.
- Firewall allow/deny/move and cron add return 400 (not 500) for invalid input.
- Service start/stop/restart and other mutating routes now write audit-log
  entries; the package install endpoint accepts only `install` and `remove`.
- Doctor looks for certificates in `global.acme.storage` and for domains in
  `domains_dir`.

---

## Upgrading to v0.11.37

Drop-in binary; no config or data migration. Behavior changes worth knowing:

- Changing your own admin password now requires `current_password` for every
  role (the Admin Users page has a new field). Resetting another user's
  password is unchanged.
- On a reverse-proxy site's own host, `/healthz` is forwarded to the upstream;
  `/.well-known/health` remains the server-wide check.
- Database remote access returns 409 when the account already exists.

---

## Upgrading to v0.11.36 (includes v0.11.35)

Drop-in binary; no config or data migration. Behavior changes worth knowing:

- `${VAR:-fallback}` in config now uses the fallback when `VAR` is set but
  empty, not only when it is unset.
- MCP `cache_purge` rejects a `null` or non-string `tag`; send `{}` or
  `{"tag":""}` to purge everything.

---

## Upgrading to v0.11.34

Drop-in binary; no config or data migration. New: PHP update and uninstall
from the dashboard, API (`/api/v1/php/update`, `/api/v1/php/uninstall`) and CLI
(`uwas php update`, `uwas php uninstall`). Behavior changes worth knowing:

- **Negative `cache.memory_limit` / `disk_limit` are now rejected** at config
  load instead of silently meaning "unbounded" / "cache off".
- **Child processes lose more variables.** Names ending in `PASSWORD`,
  `PASSWD`, `SECRET`, `TOKEN`, `APIKEY`, `_PWD` (and `MYSQL_PWD`, `PGPASSWORD`)
  are no longer passed to build scripts, deploy hooks and apps.
- **Uptime probes ignore `HTTP_PROXY`/`HTTPS_PROXY`.**
- **A PHP version that is disabled can no longer be assigned to a domain.**
- Docker deploys label containers `uwas.domain=<host>`; an existing container
  with a different label under the same name is no longer replaced.

---

## Upgrading to v0.11.33

Drop-in binary; no config or data migration. **Security release:** also update
PHP on every host to 8.2.35, 8.3.36, 8.4.27 or 8.5.12 or newer
(CVE-2026-109618 / CVE-2026-109619, unauthenticated RCE). UWAS does not patch
the host PHP; the dashboard now flags vulnerable and end-of-life (< 8.2)
installs. Docker users: rebuild `uwas-php` and the WordPress images.

---

## Upgrading to v0.11.29

Drop-in binary; no config or data migration. Built with Go 1.26.9. Behavior
changes worth knowing:

- **Client no-cache is ignored by the response cache.** Requests carrying
  `Cache-Control: no-cache` or `Pragma: no-cache` are now served from cache.
  Use a purge (or a cache rule with `bypass: true`) to force fresh content.
- **Cache entries may expire sooner.** A positive `s-maxage` / `max-age` from
  the origin now caps the domain or rule TTL.
- **Cache rules with `cache_control` now take effect on proxy domains.** If a
  proxied domain has such a rule, clients start receiving that header.
- **Rate limits catch more.** Canonical-host redirects count toward the
  domain rate limit, and global 429s count toward `autoblock.max_rate_hits`
  (when `feed_rate_hits` is on, the default). Behind a shared NAT, check that
  `max_rate_hits` is not so low that a burst of real visitors gets blocked.
- **Logs can drop lines under extreme load** instead of blocking requests; a
  `log output backlogged, lines dropped` warning reports how many.

---

## Upgrading to v0.11.28

Drop-in. Use this tag. The v0.11.27 Git tag is the same product change plus
this release's lint and image-conversion fixes, but its GitHub release did
not publish binaries (dashboard `npm run lint` failed on `no-explicit-any`).

1. **WAF `file_probe`.** If WAF is on and `security.waf.rules` is empty, backup
   and secret-file probes are blocked (403). If the domain lists families
   explicitly, add `file_probe` or those GETs still reach the origin.
2. **Alert copy** for error spikes names HTTP 5xx. Filters still use
   `error_spike`.

---

## Upgrading to v0.11.27

Tag only — no binaries. Upgrade to **v0.11.28**.

---

## Upgrading to v0.11.26

Drop-in. No config or data migration.

1. **Weighted round-robin now uses `weight`.** A pool that was configured
   `3` / `1` and was served evenly will shift traffic toward the heavier
   backend.
2. **`EXPLAIN ANALYZE` is rejected** in the database explorer. Plain
   `EXPLAIN` still works.
3. **`Accept-Encoding: gzip;q=0` is honored.** Clients that refuse gzip get
   an uncompressed body.
4. **Services lists inactive and failed units** that were previously hidden.
   A failed `crontab -l` shows as an error instead of an empty job list.

---

## Upgrading to v0.11.25

Drop-in. Use this tag. The v0.11.24 Git tag is the same product change, but
its GitHub release did not publish binaries (dashboard `npm audit` failed).

Runtime notes are in the v0.11.24 section below.

---

## Upgrading to v0.11.24

Drop-in. No config or data migration.

1. **File Manager** pages directory listings (50 at a time). Search covers
   the whole directory, not only the open page.
2. **New file-manager writes are mode 0600** (owner-only). Existing files
   keep their mode. UWAS itself still serves what it writes; other local
   users cannot read new uploads.
3. **Cache keys changed shape.** The first request for each URL is a miss,
   then the new key is stored. Purge is optional.
4. **PHP/FastCGI responses over 64 MiB** now fail with `ErrResponseTooLarge`
   and a 502. If a site legitimately returns a larger body, set
   `php.max_response` for it (v0.11.48 and newer).

---

## Upgrading to v0.11.23

Drop-in.

1. **Deploy listen timeout** is 45s (was 3s). Slow Node/`npm start` apps
   should no longer false-rollback after a successful fetch/build.
2. **Telegram** alert footer shows `hostname · IP`.

No config or data migration.

---

## Upgrading to v0.11.22

Drop-in. App `env` keys keep the order you saved (no alphabetical reshuffle).
Existing YAML maps load in document order going forward.

No config or data migration.

---

## Upgrading to v0.11.21

Drop-in.

1. **Deploy** recovers from leftover `.git/**/*.lock` (e.g. `shallow.lock`)
   and streams live logs in the panel (5m client timeout).
2. **Auto-detected Node builds** run `install` then `build` as separate
   steps — custom `build_cmd` still must not contain `&&` / `|` / `;`.

No config or data migration.

---

## Upgrading to v0.11.20

Drop-in.

1. **Firewall Rules table** no longer lists `# uwas-autoblock` denys (still in
   Auto-Block panel).
2. **Enable** now allows **443/udp** for HTTP/3 (QUIC). Already-enabled hosts
   keep existing rules — re-enable or add `443/udp` manually if needed.

No config or data migration.

---

## Upgrading to v0.11.19

Drop-in. If the firewall panel is missing the bottom IPv4 `DENY any → any` but
still has an IPv6 twin (from an older move bug), open Firewall or click Refresh
— the IPv4 deny is re-added automatically.

No config or data migration.

---

## Upgrading to v0.11.18

Drop-in. Firewall reorder and display fixes only:

1. **↑↓ move** no longer risks deleting the numbered default DENY (delete-first
   move; default deny stays at the bottom and cannot be moved).
2. **Protocol** column shows `any` when empty (source-only / any-port rules).

No config or data migration.

---

## Upgrading to v0.11.17

Drop-in for most hosts. Firewall panel behavior changes slightly:

1. **Enable** now ensures one numbered `DENY any → any` at the bottom (plus the
   UFW default incoming deny policy). If you already had a blanket deny, it is
   not duplicated.
2. **Empty port** in Add Rule means any port. Allow with both port and source
   empty is rejected in the UI (would open the host completely).
3. Re-enabling after disable cleans duplicate allow/deny rows left by earlier
   builds.

---

## Upgrading to v0.11.16

Mostly drop-in. Review if you use the WAF body scanner, firewall panel, remote
MySQL, or app deploy build commands.

### Action may be required

1. **WAF now inspects JSON and multipart bodies.** Legitimate APIs that send
   strings matching SQLi/XSS/PHP patterns in JSON fields or form-data may get
   blocked where they previously passed. Tune WAF rules or exclude those
   paths if needed.

2. **App deploy `build_cmd`** rejects shell chaining (`&&`, `|`, `;`, backticks,
   etc.). Split into a single safe command or a script file invoked without
   metacharacters.

3. **Firewall enable** sets `ufw default deny incoming` (policy) and skips
   duplicate allow rows. Existing numbered rules are unchanged; use Source IP
   and ↑↓ reorder in the panel if you want tighter allow-above-deny ordering.

4. **Remote MySQL** with an active firewall prompts to open `3306/tcp` — decline
   if you only reach MySQL over a private network / tunnel.

---

## Upgrading to v0.11.15

Security hardening release. Most deployments are drop-in; review the items
below if you use multi-user RBAC, location proxies, PHP FastCGI, 2FA, or built-in
SFTP.

### Action may be required

1. **If login fails with “Invalid API key or server unavailable” after a
   Settings / Config Editor save,** open `uwas.yaml` and restore
   `global.admin.api_key` (a corrupted value looks like `****xxxx` or
   `********`). Then restart or reload. v0.11.15 prevents this class of
   overwrite going forward.

2. **Non-admin domain updates** can no longer change `root`, `type`, `proxy`,
   `ip`, `app`, `redirect`, `internal_aliases`, `access_log`, or
   `webhook_secret`. Admins are unchanged.

3. **2FA recovery-code generation** requires a valid TOTP code when TOTP is
   already enabled. Using a recovery code disables TOTP until re-enrolled.

4. **PHP `open_basedir`** is tighter: the parent of the document root is only
   allowed for common framework public directories. Sites that relied on reading
   siblings outside those layouts may need an explicit, reviewed
   `PHP_ADMIN_VALUE` (filtered values that weaken the sandbox are ignored).

5. **Built-in SFTP will not start** if `global.admin.api_key` is empty — set a
   key first.

6. **Location `proxy_pass`** blocks private/link-local targets via dial
   controls and no longer trusts client-supplied `X-Forwarded-For` chains.

---

## Upgrading to v0.11.8

**Behavior change:** `canonical_host` (the panel's "primary URL") is now
enforced. It was stored but ignored, so both the apex and www answered 200. A
domain with `canonical_host: www` now 301-redirects the apex to www (and
`canonical_host: apex` redirects www to the apex), preserving path and query.
If you set a primary URL and relied on both hostnames serving directly, the
non-primary now redirects. Domains with no `canonical_host` set are unaffected.

Between v0.11.1 and v0.11.8 the notable operator-facing changes (full detail in
CHANGELOG.md): auto-block and the liveness watchdog can be configured from
Settings and enabling the firewall now allows UWAS's own ports with a 60-second
auto-rollback (v0.11.5); the bot guard no longer blocks crawlers from
robots.txt, sitemaps or /.well-known/ (v0.11.7); and a per-domain rate-limit
429 now reports the configured window as Retry-After (v0.11.1).

---

## Upgrading to v0.11.1

No action required. Auto-block and the watchdog can now be configured from
Settings → Security instead of hand-editing `uwas.yaml`, and the Firewall page
gains a live panel of active blocks. As the panel notes, enabling or disabling
either feature — and changing any threshold — still takes effect only after a
service restart; the panel persists the values, `systemctl restart uwas`
applies them.

One behaviour change: a per-domain rate-limit rejection now sends
`Retry-After` matching the configured window instead of a fixed 60 seconds.
A client that honoured the old value will back off for the real window now
(e.g. 10s for a 10s window), which is shorter, not longer.

---

## Upgrading to v0.11.0

Two new subsystems, both **off by default**. Upgrading changes nothing until you
turn them on — but neither is useful left off if you are exposed to floods, and
the watchdog has a footgun worth reading before you enable it.

### Action required to get the new protection

1. **Autoblock is opt-in.** Add `global.autoblock.enabled: true`. Start with
   `dry_run: true` for a day of representative traffic, then read what it would
   have done:

   ```bash
   journalctl -u uwas | grep 'autoblock (dry-run'
   ```

   Anything in there that is a real visitor means a threshold is too tight or
   an address belongs in `whitelist`. Only then set `dry_run: false`. Enabling
   enforcement blind is how an autoblocker takes a site off the internet —
   thresholds wrong in the tight direction are worse than the attack.

   `firewall_sync: true` additionally pushes blocks to ufw/iptables. Without it
   a blocked IP still completes a TCP handshake before being dropped.

2. **The watchdog and `WatchdogSec` must be enabled together.** With
   `WatchdogSec` set in the unit and `global.watchdog.enabled` false, UWAS
   never sends a ping and **systemd restarts a perfectly healthy server every
   60 seconds.** The installer comments `WatchdogSec` out when it finds no
   `watchdog:` block in `uwas.yaml`; if you enable the probe later, uncomment
   it in `/etc/systemd/system/uwas.service.d/10-resilience.conf` and run
   `systemctl daemon-reload`.

3. **Behind Cloudflare or another CDN, confirm the edge ranges are known.**
   `global.cloudflare.ip_ranges` and `global.trusted_proxies` are whitelisted
   automatically. If neither is populated, every connection looks like it comes
   from the CDN edge and autoblock will eventually block one — taking the site
   offline for every visitor that edge serves. Sync the ranges from the panel,
   or list them under `global.autoblock.whitelist`, before enabling
   enforcement.

   With `proxy_protocol: true`, connection-level detection is disabled outright
   (a warning is logged at startup) because every connection arrives from the
   load balancer. Only WAF/rate/404 signals apply. A TLS handshake flood in
   that topology has to be stopped at the load balancer.

### Behavior changes (no action needed)

- **The service now restarts on any exit, not just a failing one.**
  `Restart=always` replaces `Restart=on-failure`, so a process killed by the
  OOM killer comes back the way a crash does. `StartLimitBurst=10` over 5
  minutes replaces systemd's default of 5 in 10 seconds, which used to give up
  permanently and turn a recoverable overload into a lasting outage.
- **`LimitNOFILE` rises to 1048576.** A connection flood exhausts file
  descriptors before anything else and shows up as `accept: too many open
  files` with a listener that has stopped accepting.
- **The installer writes a systemd drop-in** at
  `/etc/systemd/system/uwas.service.d/10-resilience.conf` instead of rewriting
  `uwas.service`. Existing operator edits to the unit are preserved. If you
  have your own `Restart=` or `LimitNOFILE` and want them to win, put them in a
  drop-in that sorts after `10-`.
- **`POST /api/v1/database/docker` returns 400 instead of 503 for a malformed
  body.** It previously reported a Docker daemon problem for bad JSON or a
  missing `root_pass`. Any client keying on the 503 for these cases should read
  400 now.
- **SFTP and SSH pick up two upstream DoS fixes** (`golang.org/x/crypto`
  v0.56.0). No configuration change.

---

## Upgrading to v0.10.1

Six things the panel reported as working and were not. Two change behavior you
may have been relying on.

### Action may be required

1. **`directory_listing` no longer replaces the homepage.** With listings on,
   `GET /` served a file listing even when `index.html` existed. It now serves
   the index and lists only directories that have none. If you were relying on
   the listing appearing at a path that also has an index file, remove the
   index file.

2. **`stale_while_revalidate` now does something.** It was inert, so turning it
   on changed nothing. With it on, an entry past its TTL is served stale for up
   to `grace_ttl` — 24 hours by default — while a refresh runs behind it. Check
   that `grace_ttl` is a window you actually want before enabling it.

### Behavior changes (no action needed)

- **Alerts now reach Slack, Telegram and email.** Those channels were stored
  and never delivered to. If you configured them and forgot, they will start
  sending.
- **The WAF blocks boolean SQL tautologies** (`' OR '1'='1`). Anchored on a
  quote or a numeric equality in the query string, so ordinary queries are
  unaffected.
- **Request metrics halve.** `uwas_requests_total`, the panel's request stat
  and the MCP report were double-counting; existing graphs will show a step
  down that is a correction, not a traffic drop.
- **The panel stops claiming `.htaccess` is enabled everywhere.** It reads
  `mode: import` now instead of any non-empty value, and an invalid mode is
  rejected at config load rather than silently meaning "off".

---

## Upgrading to v0.10.0

Three silent failures fixed and the first measured performance change. Nothing
here requires action, but four things behave differently on the first request
after upgrading.

### Behavior changes (no action needed)

- **Static responses now carry `Cache-Control`.** UWAS previously sent none at
  all, leaving browsers to guess. HTML and extensionless URLs now get
  `no-cache`, which means the browser revalidates through the ETag and gets a
  304 rather than heuristically reusing a page it should not have. Every other
  static file is untouched by default. If a domain already sets Cache-Control
  through `locations[].cache_control`, `cache.rules[].cache_control` or
  `headers`, that value still wins — the new setting only fills a gap.

- **Small static files are held in memory.** A file cache under
  `global.static_cache` keeps files up to 512KB, capped at 64MB total, and
  revalidates an entry against size and mtime before reuse. Editing a file on
  disk is picked up as before. Set `global.static_cache.enabled: false` to
  turn it off, or lower `max_bytes` on a memory-constrained host.

- **New static domains are created with the cache on.** Adding a domain
  through the API or panel now writes `cache.enabled: true` unless the request
  says otherwise, including an explicit `cache: {enabled: false}`. Existing
  domains are untouched, and php, proxy and redirect domains are unaffected.

- **A domain is reported down only after two consecutive failed checks.** One
  slow or bot-challenged reply used to flip the badge immediately, which is
  routine for a site behind a CDN. Recovery still shows on the first good
  check. Health checks also run up to 8 domains at a time instead of strictly
  one after another, and send a browser-shaped User-Agent that keeps the
  `UWAS-Monitor` token.

### Worth knowing

- **The first per-domain cache purge after upgrading may miss older entries.**
  Purging one domain now matches an implicit `site:<host>` tag that entries
  carry from this release onward. Anything cached by the previous version has
  no such tag; those entries fall out on TTL. Purge all if you need them gone
  immediately.

- **Git push webhooks configured with GitHub's default content type now
  work.** They were answered with `415 Unsupported Media Type` before reaching
  the handler, with the failure visible only in GitHub's delivery log. If you
  changed a webhook to `application/json` to work around this, it will keep
  working — both content types are accepted.

---

## Upgrading to v0.8.8

v0.8.8 is a stability and bug-fix release with 26 fixes across the engine,
backup, DNS, cron, middleware, PHP, WordPress, and selfupdate subsystems.
Most changes are transparent bug fixes, but review the items below before
upgrading.

### Action may be required

1. **Cron job timeout now enforced (24h ceiling).** A cron job that hangs
   indefinitely will be killed after 24 hours and its overlap guard released,
   allowing the next scheduled run to proceed. Most setups are unaffected,
   but if you deliberately run cron jobs longer than 24 hours they will now
   be killed.

2. **Crontab read failure now surfaces as an error.** Previously, a transient
   `crontab -l` failure (permission error, fork failure) was silently treated
   as "no crontab" — the crontab would be overwritten with only UWAS's own
   entry, destroying every unrelated cron job on the system. Now the error is
   surfaced and the write aborts. If you see cron job management errors after
   upgrading, verify crontab permissions.

3. **Route53 DNS signing always uses us-east-1.** Route53 is a global AWS
   service and must be signed against us-east-1 regardless of the provider's
   configured region. If you use Route53 with a non-us-east-1 region and your
   setup depended on the previous (incorrect) signing behaviour, verify DNS
   records after upgrading.

4. **Cache: Content-Encoding stripped from cached responses.** The cache now
   strips `Content-Encoding` and `Content-Length` from stored responses so the
   compress middleware re-derives them correctly on each hit. Previously a
   cached response could be served with the wrong encoding header. If you use
   the cache, consider purging it after upgrading to avoid stale entries.

### Behavior changes (no action needed)

- **Backup: day-31 cron schedules now fire.** The calendar-walk algorithm was
  fixed to use real month lengths (previously day 31 never occurred, so
  schedules on the 31st silently never ran).
- **Backup: full-backup retention no longer deletes per-domain backups.**
  Pruning now only targets `uwas-backup-*` files; `uwas-domain-*` backups
  keep their own lifecycle.
- **Cloudflare: zone/record listing now paginates.** Previous code returned
  only the first page (50 zones / 100 records), so record lookups past page 1
  silently failed. Duplicate A records created as a result will not be
  automatically cleaned up.
- **Selfupdate: checksum verification now works.** The previous .sha256 URL
  scheme always 404'd; verification was silently skipped. The new code fetches
  `SHA256SUMS` from the release and validates the binary.
- **WordPress installer: previously silent errors now surface.** HTTP errors,
  download failures, and move failures are now reported instead of silently
  claiming success.
- **Admin 2FA endpoints require admin role.** Non-admin users cannot set up,
  verify, or disable 2FA even when authenticated (multi-user mode only).

---

## Upgrading to v0.8.7

v0.8.7 is a security release. It is a drop-in upgrade for the **default
single-API-key deployment**, but it tightens several defaults and enforces the
multi-user permission model. Review the items below before upgrading,
especially if you run with `global.users.enabled: true` or deploy via
docker-compose.

### Action may be required

1. **docker-compose / `.env` now fail fast on missing secrets.**
   `docker compose up` now **errors out** instead of starting with placeholder
   credentials if any of these are unset:
   - `UWAS_ADMIN_KEY`
   - `DB_ROOT_PASSWORD`
   - `DB_PASSWORD`

   Set them in your `.env` (see `.env.example`). Generate strong values with
   `openssl rand -hex 24`. This prevents accidentally running with the old
   shipped defaults.

2. **Placeholder admin keys are rejected on a public listener.**
   If the admin listener is bound to a non-loopback address and
   `global.admin.api_key` is a well-known placeholder (e.g.
   `please-change-this-admin-key`, `changeme`, `admin`), the server now
   **refuses to start**. Set a strong, unique key, or bind the admin listener to
   `127.0.0.1` / `::1`.

3. **The `user` role is now read-only (multi-user mode only).**
   The declared RBAC model is now enforced: an account with the `user` role can
   **read** its assigned domains but can no longer create, update, or delete
   them (those return `403`). If you relied on `user`-role accounts managing
   domains, move them to the `reseller` role (which retains domain
   create/update/delete). `admin` is unaffected.

4. **Minimum password length is now 12 characters (multi-user mode only).**
   Bootstrap, user creation, password change, and admin password reset reject
   passwords shorter than 12 characters. **Existing passwords keep working** —
   this applies only when a password is set or changed.

5. **Custom SSE/WebSocket clients: `?token=` is no longer accepted.**
   The legacy `?token=<session-or-api-key>` query-parameter auth fallback was
   removed (it leaked credentials to logs/history/Referer). Use the single-use
   ticket flow: `POST /api/v1/auth/ticket`, then connect with
   `?ticket=<ticket>`. The bundled dashboard already does this — only custom
   integrations are affected.

6. **Custom terminal clients: the admin PIN is bound into the ticket.**
   The PIN is no longer read from the WebSocket URL (`?pin=`) in authenticated
   deployments. Send the PIN via the `X-Pin-Code` header on the
   `POST /api/v1/auth/ticket` request; the resulting ticket carries PIN
   verification. (`?pin=` still works only in the no-auth bypass mode.) The
   bundled dashboard already does this.

### Behavior changes (no action needed)

- **`global.users.session_ttl` is now honored.** It was previously ignored
  (sessions were hardcoded to 24h). If you had set it, sessions will now use the
  configured lifetime — verify the value is what you intend.
- **Login lockout is now per-(username, IP).** A flood from one IP no longer
  locks a user out from other IPs. Per-source brute-force is still capped.
- **Admin PIN failures are rate-limited.** Repeated wrong PINs now trip the
  per-IP lockout (previously only audit-logged).
- **File manager: SVG files download instead of previewing.** SVG can carry
  scripts; raster images still preview in a new tab.
- **Dashboard responses carry a strict Content-Security-Policy** and
  `X-Frame-Options: DENY`. If you embed the dashboard in a frame or inject
  custom external scripts, they will be blocked.
- **Per-domain `php.ini` overrides reject newlines/control characters** in keys
  and values (closes a sandbox-escape vector).

### Recommended (optional)

- **Enable a global rate limit** as a DoS backstop for unknown domains and the
  admin API. It is off by default; see the commented `global.rate_limit` block
  in `uwas.example.yaml`.
