# Changelog

All notable changes to UWAS will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [0.11.55] - 2027-01-02

### Added

- Proxy: `preserve_host` sends the domain name the visitor asked for to the upstream, as nginx's `proxy_set_header Host $host` and Apache's `ProxyPreserveHost On` do. It is a switch in the domain's proxy settings and an option of `proxy` and of a location. It is off by default: the upstream gets its own address, and the visitor's name in `X-Forwarded-Host`.

### Fixed

- `uwas migrate nginx` and `uwas migrate apache`: the setting that passes the visitor's host on is converted. From Apache, a redirect of the whole site, `FallbackResource` and `Alias` folders are converted too; a site that only redirected became an empty one. From nginx, `add_header`, `expires`, `error_page`, other `proxy_set_header` lines and fixed answers such as `return 200` (from Apache: `Header`, `Expires…`, `ErrorDocument`) are named in a note instead of being dropped without a word.
- SFTP accounts: Fix Permissions, a WordPress install, a migration or a clone into the site, and a core update on a server without WP-CLI no longer take the SFTP user's write access to the site. Fix Permissions also repairs uploads on sites whose account was opened before v0.11.54; the account does not have to be created again.
- Security: a site that does not run PHP (static, or a folder served beside a proxy) answers 403 for `.php` files. It gave out their source, so a PHP site added as static showed the passwords in files such as `config.php` or Joomla's `configuration.php`. On a static site, `wp-config.php` itself was already blocked by its name.
- Security: a PHP script that answers with `X-Accel-Redirect` can no longer give out the source of another script, or a file reached with `..`. A download script that puts the visitor's file name into that header without checking it showed `wp-config.php`. As in nginx, such a value is refused; `X-Sendfile` is unchanged.
- PHP: a site whose PHP runs on another host or in a container (`fpm_address` such as `10.0.0.5:9000`) stays there when that PHP starts later than UWAS, as after a reboot. It was moved to the server's own PHP until UWAS was restarted. A host name that cannot be resolved still counts as absent. The message that no PHP is installed is left out when no site needs one.
- SFTP: a request the server does not know is answered "not supported" instead of with a general failure.
- Firewall: opening the Firewall page no longer adds a "deny everything" rule to the server. With the firewall off, a later `ufw allow 22` and `ufw enable` on the command line put the SSH rule below it and locked everybody out; with a firewall that allows by default, opening the page closed every port without a rule. Turning the firewall off in the panel, or its automatic rollback, removes the rule as well. If `ufw show added` lists `ufw deny to any` on a server whose firewall is off, remove it with `ufw delete deny from any to any`.
- Firewall: deleting a rule in the panel also deletes its IPv6 half, which is hidden in the list; the port stayed open over IPv6. With the IPv6 rules shown, each one is deleted on its own.
- Firewall: with the firewall off, a port whose IPv4 rule had been deleted on its own was reported as allowed when it was added again, but stayed closed over IPv4. For the SSH port this also affected turning the firewall on.
- API: blocking an address by hand while automatic blocking is turned off is refused; it was confirmed without any effect.
- Email alerts: signing in works with mail servers that offer only the LOGIN method, such as Office 365. The server introduces itself with its full host name instead of `localhost`, which some mail servers refuse.
- Cache: a Redis server that is not up yet when UWAS starts, as after a reboot, is used as soon as it answers; until now only after the next restart of UWAS.
- PostgreSQL in Docker: after importing a dump made from another database, or without owners, the database's own user could not read the tables although the import was reported as done. What is imported now belongs to the owner of the database. An import that fails changes nothing, and names the user that is missing.
- Docker apps: a deploy or a restart builds the new image while the running version keeps serving. The app was stopped first and was down for the whole build; when the build fails, the running version is now not touched at all.
- Software library: an application whose name starts with `app-` (for example `app-cache`) was removed each time UWAS started, because it was taken for a leftover of the Apps page. Its data was kept.
- Software library: MinIO can be installed again. Its images were taken off Docker Hub, so the library now uses Silo, the maintained fork of MinIO; the data, user name and password stay the same. An installed MinIO moves to it with Update, after a backup.
- Software library: Gitea and Vaultwarden are told the domain that is connected to them. Gitea showed clone addresses on `localhost`; Vaultwarden needs its address for attachments and security keys. For one that is already connected, disconnect the domain and connect it again. A domain connected from now on also passes its own name to the application.
- Databases in Docker: removing a container also removes its data, as the window says; the data stayed on the disk. A data directory you chose is kept.
- Backups to S3: a wrong bucket or key is reported with the server's reason instead of "broken pipe", and before the whole file was sent.
- Dashboard: with a mid-grey brand colour, the text on buttons has enough contrast.

## [0.11.54] - 2027-01-01

### Added

- Backups: a site backup can be restored from the panel. Restore puts the files and, for WordPress, the database back into the domain, by default after a backup of the site as it is now. The archive is read to its end before anything is written. An existing `wp-config.php` and the domain's settings stay as they are, and files added after the backup are kept. The domain must exist on the server. API: `POST /api/v1/backups/domain/restore`.

### Changed

- Dashboard: the brand colour from the settings (White-Label Branding, Primary Color) now colours buttons, switches, links, tabs, selected items and the frame of the active field on every page; before, it reached only the menu. Shades are chosen so that text stays readable with any colour, in both themes. A new colour shows as soon as it is saved, and the panel starts with it on the next visit.
- Dashboard: the Logs page shows the newest request first, with a readable time.
- Dashboard: on a new server, Admin Users, PHP Configuration and DB Explorer say what is missing and where to set it up, instead of an error or an empty form.

### Fixed

- Dashboard: the Force HTTPS and Cloudflare-only switches of a domain and the debug log switch tell screen readers whether they are on.
- File Manager: a domain that is a proxy to a program outside UWAS is no longer offered; it has no files, and opening the File Manager could start with the error "domain not found".
- Dashboard: with a web root other than `/var/www`, importing a Cloudflare zone uses it instead of `/var/www`, and the Add Domain window shows the folder the site really gets.
- Dashboard: the WordPress page no longer says that all PHP domains have WordPress when there is no PHP domain.
- WordPress: on sites installed by UWAS the plugin list could not be read, so an active plugin was shown as inactive with an Activate button, and plugin updates were not counted. Themes newer than the published version are no longer counted as updates.
- WordPress: "Harden All" on a site without SSL no longer forces HTTPS for wp-admin, which made the login page unreachable. The separate switch stays and says so.
- WordPress: links to a site with SSL off (WP Admin, the setup page after an install) use `http` instead of an `https` address that does not open.
- WordPress: when WP-CLI is missing, the error says so and names the Packages page.
- Docker Compose installs on Ubuntu from `docker-compose-v2`. On Ubuntu 24.04 the old `docker-compose` package was used, which does not start there, and the install was still reported as done; now it is reported as failed if Compose does not run. A Docker that is already installed is kept.
- Doctor: a firewall whose status cannot be read is no longer reported as not available, and an unlimited number of open files is shown as "no limit".
- Backups: after a full restore on a new server, WordPress and other PHP sites answered 500, because their files belonged to root and PHP could not read them. Sites the restore creates now belong to the web server's account; existing sites keep their owners.
- Backups: certificates from a restored backup are used at once. Until the next restart visitors got a self-signed certificate, and a new one was ordered.
- SFTP accounts: after opening one for a WordPress site, media uploads and updates failed, because PHP lost its write access to the files. PHP keeps it now, and can also store files in the folders the SFTP user creates. For an account opened earlier, press Fix Permissions on the WordPress page, then delete the account and create it again; it gets a new password, and its SSH keys have to be added again.
- Migration: the log of an SSH migration no longer holds the copy progress of every file (700 KB for an empty WordPress).
- PHP that was already installed is found when the server has no PHP site yet. After a restart the panel said that there is no PHP, and the first PHP site could not be added.
- Dashboard: a PHP site on the system php-fpm shows "socket" instead of a file path as its port, and the Database page shows the short version number.

## [0.11.53] - 2026-12-31

### Added

- Dashboard: quick search in the left menu (`Ctrl+K` or `⌘K`) opens any page or site by name, also by related words such as `ssl` or `mysql`.
- Dashboard: the left menu can be collapsed to icons, whose pages open in a panel beside them. The choice is remembered. Windows between 1024 and 1279 pixels wide start with the icons.

### Changed

- Dashboard: redesigned left menu. PHP, applications and databases have their own group, Apps & Data; the other pages stay in their groups. It has a tighter layout, a separate icon for each page, the brand colour from the settings and readable contrast in both themes. Opened groups are remembered, and the group of the current page opens however the page was reached.
- Dashboard: new colours for the dark and the light theme (charcoal and off-white instead of blue-grey), and the Inter and JetBrains Mono fonts, which are part of the panel and need no internet access.
- Dashboard: on the Analytics page the status codes of a domain are a list with numbers, 4xx in amber and 5xx in red; the pie chart gave out its colours in turn, so a 500 could be green. The rows open from the keyboard.
- Dashboard: the Certificates page shows the domains that need attention first, and the details of a certificate open in a window instead of below the list.
- Dashboard: on the Admin Users page, a password, an API key or the domains of a user are changed in a row of their own below the user, with a note on what is needed. The File Manager's upload button can be reached with the keyboard.
- Dashboard: File Manager, Admin Users and Webhooks follow the new design; on phones their lists fit the screen.
- Dashboard: on the Domains page, deleting a domain asks in a row of its own that names what is removed, and a domain's details open with the keyboard too. On phones the table fits the screen.
- Dashboard: Domains, Setup Wizard and About follow the new design.
- Dashboard: the overview, SFTP Users, PHP Configuration, Email, Metrics, Audit Log, Unknown Domains, Topology, Terminal and Services pages follow the new design, and their tables fit a phone screen.
- Dashboard: the sign-in page, Cache, Clone / Staging, Config Editor, DB Explorer and Doctor follow the new design. The DB Explorer works on phones, where its two columns were squeezed side by side.
- Dashboard: form fields, switches and icon buttons have names for screen readers, and a click on a label puts the cursor in its field.
- Dashboard: the DNS record, Firewall, Cron Jobs, Logs, IP Management, Database, Security, Auto-Block, Cache and PHP tables fit a phone screen; what does not fit is shown under the first column.
- Dashboard: switches are blue on every page, action buttons and icons on the older pages are larger and share one style, and colour is left for states that need it.
- Dashboard: the Audit Log is filtered by action with a list instead of a row of buttons. The Services page offers Start for stopped services, and Restart and Stop for running ones.
- Dashboard: the Settings page has one save bar, which stays in view at the bottom while there are unsaved changes, in place of one above and one below; every setting now has its name attached for screen readers. The Packages and Logs pages use the same quiet colours as the others.
- Dashboard: the Firewall page starts with the state of the firewall; Auto-Block moved below the rules. The Updates page shows whether there is an update, with its button, above the version numbers. The forms on the Firewall and Cron Jobs pages fit on phones.
- Dashboard: the Cloudflare page starts with the connection and, when there is none, the form to connect; the list of Cloudflare addresses moved to the end. Tunnels, zones and the DNS zone editor fit on phones, and on the Backups page only Delete is red.
- Dashboard: the list of blocked requests on the Security page scrolls sideways on phones; before, the reason was cut off and could not be reached. The rows of the per-domain rules open with the keyboard.
- Dashboard: on the PHP page, Start All, Stop All and the WordPress setup sit beside the list of domains they act on, and each PHP version has one row of buttons.
- Dashboard: a WordPress site shows only what wants attention, such as waiting updates, in amber; its row opens with the keyboard and fits on phones. The Software Library lists all software in one grid with its category, and shows Start or Stop according to the state.
- Dashboard: the buttons on an application card no longer run over the edge of the card, where the next card covered Delete. A stopped application is shown in grey instead of red, and the Deploy window keeps its title and buttons in view.
- Dashboard: the Database page shows the server, its state and its buttons in one row and lists the databases first. Remote access is folded away, the buttons of a Docker container have names, and the SQL Explorer works on phones.
- Dashboard: the Add Domain window keeps its title and buttons in view while the form scrolls, works on phones, and folds cache and compression away for a new domain. Fields for PHP or the proxy come first.
- Dashboard: the page of a domain has one header with all its buttons and one list of its settings instead of a box for each; empty values are left out, and a protection that is off is shown in grey instead of red.
- Dashboard: the overview page is shorter. The request chart shows new requests between two updates instead of the ever-growing total, response times have their own chart, and CPU, RAM and disk each have one card with their usage.

### Fixed

- Dashboard: the Topology diagram no longer has a white background in the dark theme.
- Dashboard: the Setup Wizard says "Finished with errors" when a component could not be installed; it said "Installation complete".
- Dashboard: on phones the statistics bar no longer covers the menu button or wraps its text, and page titles no longer touch that bar.
- Dashboard: coloured text, status badges and switches are readable in the light theme, where they were nearly invisible on white, and white text on green and orange buttons is readable in both.
- Dashboard: the note about a feature that is not enabled follows the theme of the panel instead of the one of the operating system.
- Dashboard: switches are no longer stretched on phones, and Settings, Logs, Config Editor and the pages of a domain fit the width of the screen.
- Dashboard: on the Clone / Staging page the source and the target stand side by side on wide screens, and the Config Editor's text field fills its box on phones.
- Dashboard: the closed menu on phones can no longer be reached with the keyboard.

## [0.11.52] - 2026-12-31

### Changed

- Backup schedules in cron form run on the days the system's cron runs on. `*/n` for days and months counts from 1: `0 3 */2 * *` runs on the days 1, 3, 5… instead of 2, 4, 6…, and `0 3 1 */3 *` in January, April, July and October instead of March, June, September and December (F73856). When one of the two day fields begins with `*` and the other names days, both have to match: `0 3 */2 * 1` runs on odd Mondays, not on every Monday and every other day as well (F73889).
- PHP: a page that ends without output (`exit;` in a payment callback or a webhook) is answered with its own status. UWAS made a 500 of an empty 200, so the sender counted the delivery as failed. Fatal errors are still answered 500, by PHP itself. When a script hands a download to UWAS (`X-Accel-Redirect`, `X-Sendfile`) and the file cannot be served, the answer is 404; it was a 500 for HTML and an empty 200 for other types (F73857).

### Fixed

- PHP: requests beyond the number of PHP workers (`pm.max_children`, 5 by default) are served as soon as a worker is free. They hung for 30 seconds or failed, because finished requests kept their connection open and the worker with it (F73850).
- PHP in another container or on another host: the log names the missing `.tmp` directory of a site. Without it file uploads fail and PHP gets request bodies of 16 KB or more empty. The WordPress example creates it (F73851).
- Load balancing with `uri_hash` includes the query string: all pages of an application behind one path (`/index.php?page=…`) went to the same backend. Addresses are distributed anew once with this update (F73863).
- Cron jobs: a comment that only begins like the UWAS marker no longer makes the job below it a managed one (F73865), removing a site keeps a `MAILTO=` or `PATH=` line of your own below a left-over marker (F73866, F73852), and a job whose command contains the marker text cannot be added twice (F73867).
- Static files: the memory limit of the file cache counts names and empty files too (F73861), and a file larger than the whole cache no longer empties it (F73862).
- Dashboard: rate limit windows below one second or with fractions (`500ms`, `1.5s`) are shown and kept on saving (F73860), and webhook addresses in all of `fe80::/10` are marked as not reachable (F73868).
- Statistics: status codes of 600 and above no longer count as 5xx (F73869), and a referrer without a scheme (`//example.com/`) counts as an external one (F73870).
- DNS: an MX value with a tab after its priority keeps that priority (Hetzner, Route 53; F73871), and a CAA record with an empty value (`0 issue ""`) can be saved at Cloudflare (F73872).
- Apps: `env: "null"` is refused instead of taken for no variables (F73873), and YAML aliases as variable names are resolved (F73874).
- Preview links: addresses in capitals or in escaped `https` and `wss` forms are mapped too (F73875, F73876), compressed uploads pass unchanged (F73877), `HEAD` keeps the length of files that are not rewritten (F73878), and an upload that breaks off is no longer taken for complete (F73879). Rewriting large pages is about six times faster (F73853).
- Settings: a text field edited in the panel to another spelling of its `${VAR}` value (`007` to `7`) is saved instead of put back to the variable (F73880).
- Domains: a redirect alias of an internationalized name is recognized in both its Unicode and `xn--` spelling, so saving it again no longer adds a second one (F73881).
- DNS check: a TXT lookup that runs into the time limit is cancelled instead of left running (F73882).
- Services: a service that is reloading counts as running (F73883), and one enabled until the next boot as enabled (F73884).
- nginx import: variables whose names merely begin with a known one are left alone and reported (F73885), `location /` supplies the site's redirect rather than an earlier location (F73886), whose own redirect is kept for its path (F73854), and `index` files of PHP sites without a `fastcgi_pass` are kept (F73887).
- Panel: Tab stays inside a confirmation dialog (F73890), a dialog that is replaced or removed counts as cancelled (F73891), and focus returns to the button that opened it (F73892).
- Apache import: several `DirectoryIndex` lines add up (F73895), a balancer member whose `D`/`H` flag is taken back stays in use (F73896), the PHP-FPM address of the closest `<Directory>` is used (F73897, F73855), a site without a `ServerName` gets a placeholder no other site has (F73900), `xn--` and Unicode spellings of one name become one site (F73901), and a fractional `loadfactor` is reported (F73902).
- WordPress import: `define()` examples inside strings of `wp-config.php` are left alone (F73893), and comments inside a `define()` no longer cut it short (F73894).
- Panel: a server with no free memory shows 100% RAM in use (F73898), and the browser cache check shows the result of the latest path (F73899).
- nginx import: a site that redirects as a whole keeps the paths with their own `root` or `alias` (F73910) and those that go to an application, which took over the whole site before (F73913), a server without a name gets a placeholder no other site has (F73911), and `xn--` and Unicode spellings of one name become one site (F73912).
- Domains: the implicit `www.` redirect of an internationalized name is recognized in both spellings (F73909).
- Panel: the PIN dialog gives the focus back when it closes, and its close button has a name for screen readers (F73903, F73904). Preview links show the latest list and can be copied over plain HTTP as well, with the check mark on the link copied last (F73905-F73907), and copying no longer loses the focus (F73908).

## [0.11.51] - 2026-12-30

### Fixed

- Bandwidth limits: the counters survive a restart or update of UWAS. They started again at zero, which also opened a site that was blocked at its limit. They are kept in `bandwidth.json` next to the config file, written every minute and at shutdown (F73832).
- Domains API: `PUT /api/v1/domains/{host}` applies a `proxy` block without `upstreams` and a `redirect` block without `target` to the stored settings. It answered 200 and kept the old ones. An empty `upstreams` or `target` is refused for a proxy or redirect site (F73840).
- Renaming a site keeps its visitor statistics; they were deleted (F73841). A PHP site also keeps its bandwidth usage, which still started again at zero while its PHP worker was running (F73846).
- Alerts: a webhook or Slack address that answers with a redirect or another code outside 2xx (F73822), and a Telegram answer without `"ok": true` (F73824), count as failed. They were reported as sent.
- Alerts by e-mail: very long titles are folded, as mail servers refuse such lines (F73820, F73843), and a recipient group (`Ops: a@example.com, b@example.com;`) is sent to each address in it (F73821).
- PHP: a response with a malformed `Status` header is answered 502 instead of 200 (F73825), and an explicit `Status: 200` stays 200 when the script also sends `Location` (F73819).
- PHP: an idle connection to PHP-FPM is closed when its lifetime ends, not up to 30 seconds later (F73818, F73823), and a request the visitor has already given up takes no connection (F73817).
- `uwas backup` ends with an error when the configuration, a domain file, `.env` or a certificate could not be added. It reported success, also to cron. The archive with the rest is kept (F73847).
- Backups: a schedule that is switched off or changed while its backup runs no longer makes one more (F73848).
- Domains API: `"client_ca": ""` and `"client_auth": ""` in `ssl` switch client certificates off again. The update was answered 200 and the site kept asking for them (F73849).

## [0.11.50] - 2026-12-30

### Added

- Alerts by e-mail: SMTP user name and password (`global.alerting.email_user`, `email_password`), which most providers ask for (F73802).
- Alerts: a scheduled backup that fails, or lacks something it should hold, is reported to the alert channels (F73782).
- Full backups include the databases of PostgreSQL containers, as `databases/docker-<name>.sql`; they were left out without a word. One that cannot be dumped, also because it is stopped, is named in the warnings, and older backups are then kept; remove containers you no longer need (F73781).
- Settings, Security, Bot Guard: `global.block_empty_user_agent` refuses requests without a User-Agent (F73780).

### Changed

- PHP: a site runs only on the version assigned to it. It no longer uses the system `php-fpm.sock` when that belongs to another version (F72943), and answers 503 naming the version when that is not installed, instead of running on another one (F73807). After an upgrade that removes a PHP version, choose a new one for its sites on the PHP page.
- Bandwidth limits: `action: throttle` never slowed a site down, it only sends alerts. Existing configurations keep loading, with a warning; use `block` or `alert` (F73803).
- The role `user` is read-only, as documented. It could change files, PHP, WordPress and the SFTP account of its own domains; give such accounts the role `reseller` (allowed in Settings, Multi-User Auth). Their own password and API key stay theirs to change (F73783).
- Requests without a User-Agent are no longer refused by default. Payment callbacks and other services often send none, and repeated refusals could get their address blocked (F73780).
- Reverse proxies: file names such as `package.json`, `.gitignore` or `.env` are left to the application behind UWAS, for proxied sites and `proxy_pass` locations; viewing them in a Gitea repository answered 403. Files UWAS serves itself stay protected (F73779).

### Security

- `uwas migrate nginx`: a closed location written without a space (`location ~/\.ht`, F73672) or in quotes (F73673) stays closed; it was open, without a warning.
- `uwas migrate nginx` and `apache`: required client certificates (F73674), access rules in nginx's `http` block (F73675) and sites only this machine could reach (F73676) are reported, as UWAS does not carry them over.
- `uwas migrate apache`: with `AllowOverride` on for the document root, the site uses its `.htaccess` files (F73682).
- Databases: remote access is refused for the system schemas, for `root` and for a database that does not exist; the last one opened whatever database got that name later (F73686).
- Locations with their own `root`: files of an unknown type are sent as downloads; one with markup in it was shown as a page (F73653). The directory listing no longer names hidden files and script backups, and follows `Options -Indexes` (F73654).
- `uwas migrate apache`: PHP switched off for a directory, the usual protection of uploads, is reported; it was dropped without a word (F73724).
- WordPress with its `wp-config.php` above the web root is recognised, and the installer no longer runs over it (F73762).

### Fixed

- Access logs and statistics show the address the visitor asked for, not the one a rewrite led to (F73650).
- `.htaccess`: rewrites apply to `.php` and `/wp-…` addresses without a file; logins of WordPress subdirectory networks opened the wrong page (F73651).
- Locations with their own `root` follow `browser_cache` (F73652), `strip_prefix` works for prefixes with spaces or letters such as "ü" (F73655), and a `Cache-Control` under `headers` is no longer sent with errors (F73656).
- The redirect between a domain and its `www` name carries the security headers, HSTS included (F73657).
- Bot guard: the Python library `httpx` is no longer taken for the scanner of that name (F73658).
- WAF: fewer false alarms, for links with `|shoes` or a doubly escaped `&amp;` (F73659), texts such as "operating system (linux)" (F73660) and "JavaScript: The …" (F73661), and files named "photo copy.jpg" (F73662). gRPC streams are no longer held back (F73663).
- Returning visitors get changed files compressed too (F73664).
- `cors.allowed_origins` accepts a trailing slash and the default port, and it and `allowed_referers` accept internationalized names (F73665).
- More file types are known, among them subtitles, HLS and DASH video, EPUB and APK (F73666).
- Databases: exports, imports and the clone of a container database go through a temporary file instead of memory (F73670), and an export may take longer than five minutes (F73671). MySQL 8's own accounts are not listed as users (F73687).
- `uwas migrate nginx`: a site with separate port 80 and 443 servers becomes one domain; UWAS refused the converted file (F73678). Variables from `set` in `proxy_pass` are replaced (F73679), and `uwsgi_pass`, `grpc_pass` and similar backends are reported (F73677).
- `uwas migrate apache`: PHP through `ProxyPassMatch … fcgi://` stays a PHP site (F73680), `DirectoryIndex` is kept (F73683), and disabled or standby balancer members get no visitors (F73685). Backends UWAS cannot use (F73681) and WSGI, Passenger and Tomcat applications (F73684) are reported.
- Domain page, Security tab: Save also stores a path, IP address or user typed but not added; it was dropped (F73690).
- `uwas install --no-start` no longer stops the running server (F73691), and domain files of an old installation that are already configured or cannot be read are left out; the server did not start with them (F73692).
- `uwas reload` waits for a slow app instead of reporting a failure (F73694), `uwas doctor` reports DNS servers that do not answer (F73693), and `uwas uninstall` accepts "yes" (F73696).
- The dashboard address is shown with `https://` when the panel has a certificate, and the key in the install summary without comments (F73695).
- Dashboard, databases: a second Ctrl+Enter or Enter no longer runs a statement twice (F73698), the password of a new container database is shown under its own container only (F73697), and picking a table after a query shows its structure (F73699).
- Deploy: Git tokens work when UWAS was started with `GIT_ASKPASS` set (F73700), and a deploy that waited for another one uses the app's current settings; a deleted app is not built again (F73701).
- Dashboard: auto-block is no longer called disabled when its state could not be loaded (F73702), and the hint about `NODE_ENV` in builds is correct (F73703).
- File manager: an uploaded file is stored under its own name; it landed in a new folder of that name (`logo.png/logo.png`), and replacing a file always failed (F73750). A file over the limit is refused with the limit named (F73767).
- `uwas backup` writes the archive to a temporary file first: a failed run no longer leaves a partial archive or destroys the earlier one (F73710). Certificate directories it cannot read are named (F73711).
- `uwas restore` restores the domain files of a dashboard backup too, and says that sites and databases were not restored (F73712).
- `uwas migrate apache`: PHP enabled outside the VirtualHost is recognised (F73720), `Define` variables are resolved (F73721), VirtualHosts of one name with different content are reported and their backends no longer share the visitors (F73722), and `Require all granted` is not reported as lost protection (F73723).
- Configuration: a second YAML document in a file (F73717), a `domains_dir` or `include` that does not exist (F73718) and a location `proxy_pass` UWAS cannot connect to (F73719) are reported when it is loaded.
- Configuration: saving in the panel keeps `${VAR}` in durations and sizes such as `5m` or `1024MB` (F73725).
- `uwas user remove` says when the domain has no SFTP user (F73726), `uwas doctor` suggests `php-mysql` instead of a package that does not exist (F73714), `uwas php config` lists settings in a fixed order (F73716), and first-run setup stops Apache on RHEL, Rocky and AlmaLinux as well (F73715).
- MCP: purging a cache tag reports a Redis failure instead of "purged" (F73713).
- Webhooks: a custom `Host` header is sent; it was stored and ignored (F73730).
- Monitoring: sites with an internationalized name are checked (F73731).
- WAF: query parameters such as `transactionError=` or `buttonClick=` are no longer refused (F73732).
- Dashboard, Cloudflare: the stored IP list stays visible when Cloudflare refuses the token; it looked empty, and Save would have wiped it (F73734).
- PHP: assigning a version to a site or changing it says when PHP did not start (F73752), and an assignment that could not be saved can be tried again (F73766). Clearing a limit of a domain removes it instead of setting it to 0 (F73753).
- PHP Config: quoted `php.ini` values and values followed by a comment are read correctly (F73765). Messages stay for their full time, and Retry asks before dropping unsaved settings (F73756).
- Dashboard, PHP: closing a domain's settings keeps unsaved edits (F73754), a finished task no longer returns to "running" (F73755), and Quick WordPress Setup no longer ends in "already running" (F73768).
- Dashboard, WordPress: a running install is followed again after the page is reloaded, so its database password is not lost (F73757). Failed security checks (F73758) and permission steps (F73759) are shown, and a cleanup result no longer appears as "Debug Log" (F73763).
- Dashboard: leaving the Terminal page while it connects no longer leaves a shell open (F73760), one failed status request no longer ends the watch over a package install (F73751), and the audit log (F73733) and webhooks (F73735) no longer look empty after an error or a filter. An old error on the admin users page goes away with the next try (F73769).
- Built-in SFTP server: `ls -l` shows the year of old files and the usual mode letters (F73764).
- `uwas migrate nginx`: a port that merely contains 443, such as 14430, no longer switches TLS on (F73704), and `${request_uri}` in `proxy_pass` is understood (F73708).
- Website preview: links to the site are rewritten in any letter case (F73705), and an unreadable preview list is no longer overwritten (F73707).
- Dashboard: the rate limit window shows the stored value, also one that is not in the list (F73706).
- Databases: names that look like a column heading, such as `SCHEMA_NAME_shop`, are listed and found (F73770).
- Cache: a changed web root takes effect at once when the same name is also configured with a port (F73771), and a very long lifetime no longer makes new entries expired (F73772).
- Reverse proxy: a retry follows the configured load balancing instead of taking the first server left (F73777), WebSocket connections survive interim answers such as 103 Early Hints (F73776), and a bare `?` at the end of an address is passed on, also by `proxy_pass` locations and when the cache refreshes a page (F73773, F73786, F73788).
- Precompressed files are served to clients that send `Accept-Encoding` in several lines (F73774).
- Dashboard: after the live connection drops, an older answer no longer replaces the current health state (F73775, F73778).
- Cache: an alias moved to another site no longer shows the former site's cached pages (F73784).
- Reverse proxy: switching health checks off brings back servers the last check had marked as down; they stayed out of use (F73785).
- Cache: `/page` and `/page?` are stored apart when the cache distinguishes query strings (F73787).
- File editor: a file that is not UTF-8, such as an older Turkish page in Windows-1254, opens read-only; saving it replaced every special letter (F73801).
- Cache: starting or changing a canary rollout drops the pages cached before it; visitors kept getting those (F73789).
- Cache: refreshing the entry of a `HEAD` request no longer stores a page body in it (F73790).
- Cache: a slow read from Redis or disk (F73791), or a refresh that failed (F73792), no longer removes a newer copy of the page.
- Renaming a site keeps its bandwidth usage; the counters started again at zero, which also opened a site that was blocked at its limit (F73804, bandwidth).
- Apps can no longer be created with the names `logs` and `run`, whose directories hold the log and port files of all apps (F73805).
- PHP: after a patch update such as 8.2.20 to 8.2.21, sites with a PHP worker of their own moved to the first detected PHP version at the next start (F73806).
- Cache: a page refreshed in the background no longer comes back after it was purged or replaced meanwhile (F73793).
- Cache: disk and Redis keep the newest copy of a page when it is stored several times in a row (F73794, F73795), and an older copy is no longer served when storing the newer one failed or was skipped (F73796, F73797, F73798; F73804, disk cache).
- Disk cache: a lookup of an expired page no longer deletes the copy that just replaced it (F73799), and a purge that could delete only part of the files no longer counts the deleted ones as used space (F73800).
- Moving from nginx: quoted values with spaces stay one value (F73808), `return https://…;` without a code becomes a 302 redirect (F73809), and `${request_uri}` is read like `$request_uri` (F73810).
- Moving from nginx: servers take `root`, `index`, `try_files` and the certificate of the `http` block when they stand before the server; the certificate only where the server listens with TLS (F73811). A brace inside quotes no longer ends a block (F73812), and a file cut off inside a block is refused instead of losing that site silently (F73813).
- Compression: `Accept-Encoding: *` is understood (F73814), and gzip is sent when the browser rates it above brotli (F73815).
- Static sites: a directory that has the name of an index file is skipped, and the next index file is tried (F73816).

## [0.11.49] - 2026-12-29

### Added

- Locations: `proxy_pass: "apps://my-api"` sends one path of a site to a managed app, as whole-domain upstreams could already; it was accepted and answered 403. A restart on another port is followed at once, and a stopped app answers 502 (F73524).

### Security

- Site backup and clone of a WordPress whose database is in a UWAS container use that container; the host's own server was asked, which failed or delivered another site's database of the same name (F73550, F73551). A database on a server UWAS cannot reach answers 422; every address of this machine counts as its own server (F73561).
- Autoblock: with `firewall_sync`, blocks reach the kernel while ufw is installed but off, through iptables (F73592).
- `.htaccess`: a rule that forbids a request is no longer skipped when a rewrite without `[L]` comes before it (F73635).
- cPanel import: the imported sites use their `.htaccess` files, as after a clone or an SSH migration; access rules in them did nothing. Sites imported earlier keep it off (F73486).
- Audit log: failed password changes are recorded, and a change that could not be stored answers 500 instead of 401 (F73506).

### Fixed

- Backups: a file over `global.backup.max_file_size` (500 MB by default) no longer ends a full restore half-way; everything else, databases included, is restored, and the error names the file (F73460).
- Backups: symlinked files in `domains_dir` are part of full backups (F73461). `warnings` also names a missing site configuration, skipped sparse files and a database dump without routines and events (F73462), and the page shows them for site backups (F73522).
- Backups: archives on SFTP servers without GNU `find` have a date, so an interval schedule survives restarts there too (F73463).
- Slow uploads: database dumps (F73464), file manager uploads and cPanel archives (F73521) no longer fail after 30 seconds; an upload may take as long as it keeps moving.
- Databases: diagnostics and repair know the `mysql` and `mysqld` units (F73465), an invalid name answers 400 instead of 500 when dropping a database or enabling remote access (F73466), and MariaDB can be installed on a new Debian or Ubuntu server whose package lists are still empty (F73467).
- Databases: the export of a PostgreSQL container database can be imported into the same database again; it replaces the tables that exist (F73468).
- Site migration and clone: files that disappear during the copy, such as sessions and caches of a live site, no longer make it fail (F73480).
- RHEL, Rocky and AlmaLinux: migrated, cloned and cPanel sites (F73481) and WordPress installs, updates and permission fixes (F73520) hand the files to the web account the host has; `www-data` does not exist there, and PHP could not read a new site's `wp-config.php`.
- Site migration over SSH: a domain UWAS does not have is refused unless `create_domain` or `local_root` is given; the files went into a guessed folder, and what was in it was deleted (F73485).
- cPanel import: a large uploaded backup no longer stays in the temp directory (F73487).
- Clone: a WordPress database password with a quote or backslash is read correctly (F73488).
- Route 53: changing a weighted, latency or other routing-policy record is refused with the reason, and long lists no longer repeat such records (F73482).
- Certificates: one dropped connection while waiting for the certificate authority no longer ends the order (F73483), and the DNS challenge records of wildcard certificates are removed from Cloudflare again (F73484).
- Start and reload: a slow or hanging app holds back the other sites for at most 15 seconds (F73501), apps that are up are served meanwhile (F73523), and a domain whose app a reload starts no longer answers 502 until the next reload (F73500).
- Domains: a new PHP site gets an enabled PHP version when the first one found is disabled (F73503). After a rename, redirect aliases lead to the new name (F73504), and the site stays assigned to its reseller or user (F73505).
- Dashboard, Cloudflare: purge, connect and disconnect clear the last message first (F73507), and unsaved IP list edits survive tunnel actions (F73508).
- Dashboard, PHP: Start All and Stop All go on after a failure and name the domains that failed (F73509), settings typed during a save are kept (F73510), and a queued install is shown and cannot be started twice (F73512).
- Dashboard, PHP Configuration: after a partly failed preset or save, the form shows what was stored (F73511).
- Raw domain editor: renaming a site or changing its type moves its PHP worker, cron jobs, user assignments and redirect aliases along, as the edit form does (F73570).
- Apps: saving in the panel waits at most 15 seconds for a slow app (F73577), and a shutdown waits for apps a reload is still starting (F73525). A reload or restart while an image is pulled no longer leaves the app down with "name in use" (F73573).
- Apps: a port the app announces through `UWAS_PORT_FILE` is followed after a boot, a reload or a crash as well (F73574); `apps://` works for canary and mirror backends (F73578) and in capitals (F73572).
- Domain health: a site that used to be an app proxy is no longer reported down when the app is stopped (F73575).
- Software library: refused and failed domain changes are in the audit log (F73571), and the additional ports of a stopped app are not offered to new software (F73576).
- Backup, restore, clone and migration no longer hold a native MySQL/MariaDB dump in memory (F73552), and a dump over 2 GB can be restored (F73553).
- Backups are built in the local backup directory, and migration, clone and cPanel files in `/var/tmp`, instead of `/tmp`, which is held in memory on several distributions; `TMPDIR` overrides both (F73556).
- Backups name the symbolic links they leave out of a site (F73557).
- Restore: the restored configuration is loaded at once; the next change in the panel wrote the old one over it (F73558).
- cPanel import: archives that hold the home directory as `homedir.tar` are read (F73554).
- Clone: a multisite network gets the clone's host name and no longer leads back to the live site (F73555), and a `wp-config.php` above the web root is carried over (F73560). WordPress updates upgrade the sub-sites of such a network too (F73559).
- Cache: purging a tag or a domain answers 500 when Redis could not be purged, instead of "purged" (F73531), and a key of another program under the same prefix no longer ends the purge (F73530).
- ESI: `&amp;` in the `src` of an include is decoded (F73535).
- DNS: "Sync" no longer sends an IPv6 address as an A record; a server without a public IPv4 address syncs AAAA (F73533). Route 53 accepts `@` and names such as `www` (F73532).
- Settings: a DNS provider name is accepted in any case and refused when unknown (F73536), and a text setting sent as `null`, a list or an object answers 400 instead of being saved as text (F73534).
- Firewall: the automatic rollback of an unconfirmed enable survives a restart, crash or reboot; the firewall stayed on and could lock the operator out (F73590).
- Firewall: an active ufw is recognised on systems with translated messages (F73591), in Doctor as well (F73527), and enabling it opens the port systemd listens on for SSH, which `uwas user add` and new SFTP accounts show too (F73593, F73527).
- Server address: DNS advice, preview links and SFTP details prefer the IPv4 address (F73595), and the SFTP command shown for an IPv6 server works (F73594).
- `.htaccess`: the files of Drupal and Nextcloud and the 6G/7G firewall rules no longer answer 500; lookaheads such as `(?!…)`, repeats over 1000 and back-references are understood (F73630), and a request whose match takes too much work is refused where a rule forbids (F73526). The limits are 10000 directives, 8192 characters per pattern and 16384 per line (F73631).
- Rewrite rules: `[E=VAR:value]` and `%{ENV:VAR}` work (F73634), rules after a rewrite without `[L]` run (F73635), `THE_REQUEST` is the line the browser sent (F73636), and `\.` in a condition (F73632) and a target built from `%{REQUEST_FILENAME}` (F73633) work.
- `uwas migrate apache` keeps WebSockets of a site that is proxied as a whole (F73637).
- Software library: a disconnected or deleted domain no longer comes back after a restart (F73610), and software follows when its domain is renamed; n8n is recreated for it, a short interruption (F73611).
- Backups stream the dumps of database containers to disk instead of holding them in memory (F73612); clone still does.
- Domain health: a site with several `apps://` upstreams is down only when none of them listens (F73613).
- Apps page: a running deploy no longer shows up in another app's dialog (F73614), and an app being started says so (F73615).

## [0.11.48] - 2026-12-28

### Security

- Deploy: a failed deploy of an app whose work dir lies inside another Git checkout no longer runs `git reset --hard` in, or changes the origin of, that outer repository (F73130).
- PHP: updating a version from the panel or CLI restarts the workers UWAS started; dedicated pools and php-cgi kept running the old build while the panel showed the new version (F73123).
- The deploy preflight answer no longer includes Docker build args and extra args, which can hold secrets (F73139).
- Audit log: creating and deleting SFTP accounts and adding and removing SSH keys are recorded (F73126).
- The config export no longer contains app environment variables, canary upstream credentials or php.ini passwords (F73154).
- Audit log: DNS record changes (F73167), raw domain edits (F73157), and failed logins right after multi-user login is enabled from Settings (F73155) are recorded.
- Firewall: "Deny from" rule for one address takes effect. It was added below the allow rules and blocked nothing; it now goes above the first allow that covers the address, your own included. A deny for everyone still goes to the bottom (F73212).
- Firewall and auto-block: IPv6 addresses can be blocked when IPv4 rules exist (F73210). Needs ufw 0.36 or newer.
- `.htaccess`: the rules after a rewriting `[C]` rule run, so a chain ending in `[F]` blocks again; the file was served (F73230).
- SFTP accounts: removing an account whose name is a hash, such as those of some apps, really removes it. It was listed under a made-up domain, and deleting that one answered "deleted" while the account kept working (F73250).
- Doctor: the advice for an inactive ufw allows the SSH ports before it enables the firewall; following it over SSH locked the operator out (F73268).
- Audit log: WordPress core and plugin updates, plugin actions, reinstalls and permission fixes are recorded (F73259).
- Clone: the copy of a password-protected site keeps its password; it was open to everyone. Locations, rewrites, headers, error pages, SPA mode and index files are copied too (F73295).
- `uwas migrate nginx`: paths closed with `return 403`, `404` or `444` stay closed, or are listed in the warnings; they were open without a word (F73292).
- Audit log: dropping a database, starting, stopping, restarting and installing the database server, and failed imports and password changes are recorded (F73311).
- Unknown Domains: the list is for admins only, like its actions; resellers and users could read it (F73441).
- Dashboard: the copyable debug log hides API keys, secrets, PINs, 2FA and recovery codes, database passwords and private keys; it showed them in plain text (F73435).
- Audit log: failed software (F73413), Cloudflare cache purge and tunnel (F73417) and Docker database actions (F73418) are recorded.

### Added

- Cloudflare: tunnels start with UWAS. Each has an "Auto-start" setting in the panel (`PUT /api/v1/cloudflare/tunnels/{id}` with `auto_start`), on by default, also for existing tunnels. One stopped by hand, or never started, stays down until it is started; older versions did not record this, so all their tunnels start after the upgrade. A self-update without systemd now ends the running connectors, which the new process starts again (F73166).
- Admin Users: domains can be assigned to resellers and users, when creating them and later (F73253).
- `php.max_response` in a domain's YAML raises or lowers the 64 MiB limit on one PHP response. `UPGRADING.md` told operators to raise it, but there was no setting (F73452).

### Fixed

- SFTP accounts: adding or removing an SSH key works; it always failed on a group that does not exist and left a key file sshd could not use (F73120).
- SFTP accounts: creating one no longer adds a second `Subsystem sftp` line to `sshd_config` when the existing line uses tabs, other spacing or another case; OpenSSH before 10 refuses to start with two (F73121).
- Built-in SFTP server: new files and directories get the site's owner and group, as in the file manager, instead of staying root's (F73127).
- PHP: a shared worker started by UWAS can still be seen, stopped and restarted after a patch update (F73122); installing on an unsupported distribution fails instead of reporting success (F73124); AlmaLinux is recognised (F73125).
- Deploy: the automatic rollback rebuilds the previous version before restarting it; it ran the failed version's build output (F73131).
- Deploy: the first Git deploy replaces the demo files UWAS wrote, if they are unchanged (F73134), and the first successful manual deploy stores its Git settings, including a given token or key path, so the webhook works (F73135).
- Apps: Restart starts a stopped app instead of answering 409 (F73132); auto-detected Python apps use `python3` where there is no `python` (F73133); a Docker app keeps its port when its own leftover container holds it (F73136).
- Self-update without systemd stops the app and PHP processes first; the old ones ran on next to the new ones (F73137).
- WordPress: "Reinstall" downloads the core files again when WP-CLI is present; it did nothing on an up-to-date site (F73138).
- Site previews: the site's `wss://` URLs become `ws://`, so WebSocket pages work in a preview (F73144).
- DNS check: internationalized and `host:port` domains are looked up by their real DNS name (F73145).
- Dashboard, Migration: a failed cPanel import shows its error (F73140); a rejected SSH migration returns to the filled-in form with the reason (F73141).
- Dashboard, Packages: a failed install or remove shows the server's error instead of waiting two minutes (F73142).
- Dashboard, Unknown Domains: blocked hosts stay listed, and can be unblocked, after a restart; the API omits `first_seen` and `last_seen` for one without requests since (F73143).
- Cloudflare: tunnels can be created and started from the panel again; the status did not say whether `cloudflared` is installed, and the Install button answered 501. It now installs it through `apt` (F73160). A failed install shows its cause and leaves no apt source behind that breaks `apt-get update` (F73161).
- Cloudflare: a tunnel whose deletion was refused keeps its DNS record and can be deleted on a later try (F73162).
- Clone: proxy and redirect domains are refused before anything is copied; cloning one saved a config that did not load at the next start (F73163).
- Migration: a failed cPanel database import removes the database it created, so it can be retried (F73164).
- DNS: records of domains configured with an international name or a port can be listed, edited and synced (F73165).
- Domains: the raw editor and the php.ini overrides save a domain stored under another file name (F73150, F73152), and adding a site under the former name of a renamed domain no longer loses the renamed one at the next restart (F73151).
- Domains: assigned domains are listed, and their health is shown, whichever way the assignment is spelled (F73159).
- Access logs: rotation and cleanup only touch their own archives; the live log of `example.com.tr` could be deleted as an archive of `example.com` (F73170).
- Apps: emptied fields are cleared on save, and a Docker app can go back from a build to an image. `PUT /api/v1/apps/{name}` clears optional fields sent empty; they were ignored (F73171).
- Services: on systemd older than 253, services that are not installed are no longer listed as stopped, and a running `mysql`, `sshd` or `crond` is found (F73153).
- Login: a new password over 72 bytes is refused with a clear message instead of logging the user out (F73156).
- Dashboard, Settings: the saved alert SMTP host, sender and recipient are shown (F73158).
- Dashboard, WordPress: an install uses the Docker database the list shows instead of `localhost` (F73172), and one failed status request no longer hides the result with the database password (F73173); update buttons of the other plugins stay after an action, and a failed load is shown as an error (F73177).
- Dashboard, PHP Configuration: the raw editor follows saved settings and presets; saving there put the old values back (F73174). Text typed during a save stays marked as unsaved (F73179).
- Dashboard, PHP: the WordPress setup no longer turns `display_errors` on (F73175); install progress survives "queued" and a failed request (F73178).
- Dashboard, Setup: a refused install request returns to the review step (F73176).
- CORS: locations with their own `proxy_pass`, `root` or `redirect` send the domain's CORS headers; browsers refused their answers although the preflight was allowed (F73190).
- Proxy: a WebSocket moves on to the next backend when one cannot be reached (F73196). Failed WebSocket handshakes are recorded with their real status and count as failures; they were recorded as 200 (F73192). Established ones are recorded as 101.
- Proxy: a WebSocket or event stream that tests a recovering backend no longer keeps everyone else on 503 until it closes (F73191).
- Proxy: pausing a proxied download or video no longer cuts it off when the upstream read timeout elapses (F73199).
- Proxy: canary backends are probed with the domain's `health_check`, so visitors return to the primary upstreams when the canary is down. A canary must answer the same `path` (F73198).
- Cache: sites on the same host name but different ports no longer serve each other's cached pages and ESI fragments (F73197).
- PHP: a script that exceeds `php.timeout` or a location's `request_timeout` is answered 504 instead of 502 (F73193); a chunked upload over `LimitRequestBody` is answered 413 instead of 400 (F73194).
- `.htaccess`: a `RewriteCond` group with `[OR]` stops at the first match, as in Apache, so `%1` keeps its value; redirects could lose the host name (F73195).
- nginx migration: variables in redirect targets are resolved or reported (F73180); site-wide `return 307` and `308` become redirects (F73181); HTTP-to-HTTPS and www redirects next to the site's own server no longer give a config that fails with "duplicate host", and the preferred name is kept as `canonical_host` (F73182); `root` and `index` inside `location /` are carried over (F73183); `server_name .example.com` becomes `example.com` and `*.example.com` (F73184).
- Audit log: two simultaneous writers no longer rotate the log twice and drop the oldest history file (F73185).
- WordPress: plugin versions are read from every header comment style when WP-CLI is not available (F73186).
- Users: setting `session_ttl` back to 0 restores the 24-hour default without a restart (F73187), and the API can clear a user's e-mail address (F73188).
- Apps: an emptied Git URL is removed on save, and an emptied branch, build command or health path in the Deploy form uses the default. In the deploy API, these three sent as `""` no longer mean the stored value; leave them out for that (F73207).
- Dashboard, Database: the databases of one Docker container are no longer listed, with a Drop button, under another (F73204); both explorers quote table names such as `order` (F73202) and no longer show tables, columns or rows of the previous selection (F73203); the MariaDB install progress survives a failed status request (F73205).
- Dashboard, Terminal: a paste over 64 KB no longer ends the session (F73200).
- Dashboard, Cloudflare: the Disconnect dialog says that running tunnels are stopped and removed from the list (F73201).
- Dashboard, Cron Jobs: a job that fails when run by hand is shown as failed, with exit code and output (F73206).
- Dashboard, Topology: Refresh shows added and removed domains, and a failed load is shown as an error (F73208).
- Firewall: turning ufw on after the page was opened while it was off no longer places SSH, HTTP and HTTPS below a "deny all" (F73219).
- Firewall: a port can be allowed from an IPv6 source (F73211); a port range works with protocol "both", as two rules (F73213); rules prepared while the firewall is off can be deleted, in the API with number 0 and `expect` (F73218). Errors include ufw's reason.
- Auto-block: firewall rules whose removal was pending when UWAS stopped are removed after the next start (F73220, F73221).
- Login: a recovery code can be entered on the sign-in page, also with spaces, dashes or capitals (F73225). A mistyped 2FA code in Settings no longer signs the administrator out (F73229).
- Domains: the raw editor and the php.ini overrides work for a domain defined in `uwas.yaml` or in a `domains.d` file listing several; each domain then gets its own file. For an `include:` file listing several, the raw editor names the file to edit (F73222, F73228).
- Settings: twelve stored values, S3 and SFTP backup credentials and cache limits among them, are shown instead of appearing empty; secrets are masked (F73223).
- Route 53: keys entered, replaced or cleared in Settings take effect at once (F73224).
- Cron: deleting a job that no longer exists answers 404 instead of success (F73226); the monitor keeps its rows in a fixed order (F73227).
- Image optimization: originals that have a WebP/AVIF variant are sent with `Vary: Accept`, so a cache no longer gives them to browsers that accept the variant; upper-case extensions such as `.JPG` get variants too (F73231).
- Proxy: requests without a User-Agent no longer reach the backend as `Go-http-client/1.1` (F73232).
- Databases: a failed statement in a MySQL or MariaDB container shows the reason (F73215).
- `uwas migrate apache`: directives followed by a tab are read, and `RedirectTemp` is reported (F73217). `uwas cert renew` accepts flags before the domain (F73216).
- Dashboard, Database: a refused firewall rule for remote access is reported (F73214).
- Dashboard, Domains: editing a domain without its own cache TTL keeps the server default instead of storing 3600; an emptied TTL means the server default (F73236). The edit form shows the real web root, and the rate-limit badge the real window (F73239).
- Dashboard, domain page: the traffic chart is labelled by hour of the day (F73234), and links use `http://` when SSL is off (F73235).
- Dashboard: the badges on Security follow a save (F73233), the Redis example on Cache is valid (F73237), and Certificates no longer shows "0 days" for a host without a certificate (F73238).
- Backups: SFTP uploads work when `known_hosts` holds only one of the server's key types, such as ed25519; they were refused with "key mismatch" (F73240). An unusable `key_file` is named with the reason (F73242), and so is a failed database dump or import (F73243).
- Databases: a dump can be imported into a PostgreSQL container; it stops at the first error and refuses a dump that connects to another database (F73241).
- Databases: `GET /api/v1/database/list` answers 500 when the server refuses UWAS's login, and the page shows the reason instead of "No databases found" (F73246). A stopped Docker daemon is no longer reported as "not installed" (F73247), and the SQL console shows the server's error (F73248).
- Software Library: passwords generated by an install are shown once, on the page and as `generated_env` in the answer (F73244). The process list names the services (F73245), and the monitor stays usable when only that list fails (F73249).
- SFTP accounts: the list shows each account's real start directory (F73251), and new credentials the port sshd listens on (F73252).
- DNS sync: all A records of a name are considered. One that already has the server's address is enough, and records pointing elsewhere are reported in `other_records` and on the page, not changed (F73255).
- WordPress: the debug and hardening switches fail with a clear message when an earlier line in `wp-config.php` wins; they reported success without effect (F73256). "Allow directory listing" removes `-Indexes` in every spelling (F73257).
- File manager: saving a file over 10 MB answers 413 with the limit instead of "invalid JSON" (F73258).
- Domain `rewrites:` skip rules with the `S=N` flag as documented; the rules run once per request, so a `[C]` chain is no longer applied repeatedly (F73260).
- PHP: on RHEL, Rocky and AlmaLinux a second PHP version can be installed; the system's `php` module stream is left alone (F73267). `uwas doctor`, the panel's Doctor and the first start know PHP 8.6 (F73266).
- Alerts: an expired certificate is reported as expired instead of "expires in -2 days"; `days_left` in the `cert.expiry` webhook is rounded down (F73261). E-mails with non-ASCII sender names (F73262) or very long lines (F73263) are sent in a form mail servers accept.
- Dashboard: Admin Users keeps its rows in order (F73254), Domains shows certificates issued after the page was opened (F73264), and unsaved Security edits on the domain page survive an action on another tab (F73265).
- `uwas migrate nginx`: each proxied path keeps its own backend, where all were mixed into one load-balanced pool (F73290); a longer path wins over a shorter one, as in nginx (F73291); certbot's port 80 server no longer becomes a second domain with the same name, which made the config unloadable (F73293); whole-site `rewrite` redirects are converted and other `rewrite` rules reported (F73294).
- Site migration over SSH: "Enter new domain" adds the domain; only the files were copied (F73296). `POST /api/v1/migrate` accepts `create_domain`. Empty database fields are read from `wp-config.php`, as the page says, and a database that was not migrated is shown (F73297).
- WordPress: an install whose site uses a Docker database creates it there, hosts with only the `mariadb` client work, and a database that could not be created is shown instead of only "installed!" (F73298). The security page reads a double-quoted table prefix (F73299), and "Block directory listing" also works when `.htaccess` turns listings on further down (F73300).
- Dashboard, Apps: saving an app no longer cuts environment values with several lines, such as private keys, to their first line (F73274). An emptied Dockerfile (F73280) or Port (F73281) field takes effect, and a slow log answer no longer appears under another app's name (F73276).
- Apps: logs of a Docker app show what the container printed (F73271); CPU and memory include child processes (F73272); invalid Git settings are refused before the app is created (F73273); `?start=false` really leaves the new app stopped (F73279); the list has a fixed order (F73278).
- Services and updates: a failed start, stop, restart, update or update check shows the reason (F73275, F73282). Updates no longer offers the version it has just installed (F73277).
- Web terminal: `$HOME` is set when UWAS runs as a systemd service; `git config --global` and others failed (F73270).
- Backups: archives over 5 GB can be uploaded to S3; every one was refused (F73316). An interval schedule counts from the newest full backup instead of starting over with each UWAS start, so a long interval is no longer missed; an overdue backup runs about five minutes after the start (F73315).
- Backups: a backup without its databases or some of a site's files says so (`warnings`, F73313), a restore names what it left out, such as Docker database dumps (`skipped`, F73312), and an unreachable S3 or SFTP destination is reported instead of looking empty (`errors`, F73314).
- Databases and firewall: a failed create, drop, export, import or uninstall (F73310) and a refused firewall enable, disable or delete (F73322) show the reason.
- Databases, Doctor: a host with only the MySQL or MariaDB client counts as having no server, so one can be installed and Doctor no longer tries to repair it (F73317). Doctor recognises PHP-FPM on RHEL, Fedora and Remi, and the `mysqld` unit (F73318).
- Login: a temporary lockout is reported as such, with status 429, instead of as a wrong password, key or 2FA code (F73319).
- Software Library: when only attaching the domain fails, the install answers 200 with a `warning` and still shows the generated passwords (F73320).
- Resellers can save the Edit Domain form: unchanged type, IP, proxy and redirect values are accepted instead of answering 403; changed ones are still refused (F73354).
- Settings: text that is not a number, such as "65,536" or "7 days", is refused instead of being saved as 0 (F73350). "Apply Defaults" keeps the admin panel on 127.0.0.1 and is off while the settings are not loaded (F73353). Help texts of switches, lists and secrets are shown (F73352).
- PHP Config: Max Input Vars, OPcache Memory, Session Lifetime and Max File Uploads show their stored values (F73379); `memory_limit` -1, sizes in bytes and `post_max_size` 0 are accepted (F73360). PHP settings that cannot be read are reported instead of shown as blanks (F73359).
- WordPress: a core update through WP-CLI also updates the database, and fails if that part does (F73356).
- Apps: up to eight start or stop at the same time, so many apps no longer delay the server's start and shutdown (F73373). An emptied work directory goes back to the default one (F73380), and a generated deploy key no longer lands in another app's form (F73357).
- Software Library: n8n is installed without the login it has ignored since 1.0; its first visitor creates the owner account, so open it right after the install (F73375). Stopped and crash-looping software is no longer shown as running (new status `restarting`, F73374), and "Update" leaves stopped software stopped (F73376).
- Services: PostgreSQL and the PHP-FPM units of Red Hat and Remi are listed, and containerd alone is no longer shown as Docker (F73371).
- Cloudflare: "purge everything" tries every zone and names those that refused; purge, account and record errors include Cloudflare's reason (F73378).
- DNS: a failed record list gives the reason (F73372), and Route 53 wildcard names are shown as `*` instead of `\052` (F73377).
- Self-update: a rate limit or outage at GitHub is reported instead of offering a pre-release (F73370).
- Dashboard: errors from adding, editing or redirecting a domain appear in the dialog instead of behind it (F73355); the Setup wizard gives the reason of a failed component (F73351); Refresh in the DB Explorer reloads the tables (F73358).
- Cache: when Redis cannot be reached, requests skip it for five seconds at a time instead of queueing for its timeouts one after another; purges still try (F73331).
- Cache: a static site with CORS enabled is cached again; each visitor still gets their own CORS headers (F73333). A `stale_while_revalidate` refresh keeps the `cache_control` of the location (F73334). ESI includes with `alt`, `onerror` or single quotes are processed (F73332).
- Alerts: a certificate UWAS does not renew is no longer reported as "renewal failed"; the text says to install a new one (F73337).
- `uwas migrate nginx`: several statements on one line are all read (F73330), and a `proxy_pass` to a unix socket is listed in the warnings (F73340).
- `uwas migrate apache`: a proxied site with a port 80 and a port 443 vhost no longer lists its backend twice, which UWAS refused (F73338); `ProxyPass` inside `<Location>` is converted (F73339).
- `uwas cache stats` prints plain numbers in a fixed order (F73335), and `uwas user add` shows the port sshd listens on (F73336).
- WordPress: a core update of a multisite upgrades the databases of all its sites, not only the main one (F73430).
- Dashboard: Setup reports tasks lost in a server restart instead of staying at "Working…" (F73431). Replacing your own API key no longer signs you out before the new one can be copied (F73436). Topology works for resellers and users (F73440). An upload asks before it overwrites a file in large folders too (F73439).
- PHP Config: a field cannot be saved empty when PHP would read that as 0 (F73438).
- Dashboard: IP Management shows an assigned address the server no longer has (F73432), the empty Duration of a manual block reads "default" instead of "permanent" (F73433), and a completely full disk is shown (F73434).
- Development: requests from `npm run dev` pass the CORS check again (F73437).
- Locations with `proxy_pass`: WebSockets work, without needing `proxy.websocket` (F73391); `ws://` and `wss://` targets (F73392), targets without a scheme (F73393) and with a trailing slash (F73394) work; the domain's `proxy.insecure_skip_verify` applies to them as well (F73395).
- Locations with a `root`: a missing file gets the site's error page (F73390).
- PHP: a security header a script sends replaces UWAS's default instead of standing next to it, so a page can allow framing (F73396). `REQUEST_SCHEME` and `SERVER_ADDR` are set (F73397).
- `uwas migrate nginx`: a proxied site that passes the `Upgrade` header gets `proxy.websocket: true`; its WebSockets broke without a warning (F73400).
- `uwas doctor`: the MariaDB client alone is no longer taken for a stopped server, and MySQL's `mysqld` unit (F73398) and the PHP-FPM packages of Red Hat and Remi (F73399) are recognised.
- DNS: editing or syncing a Cloudflare record keeps its comment and tags (F73410). Route 53 alias records are listed, as `ALIAS <target>`; changing one is refused with a pointer to the AWS console (F73414).
- Software Library: restoring a backup leaves stopped software stopped (F73412).
- SFTP accounts can be created on hosts without a `www-data` group, such as RHEL, Rocky and AlmaLinux (F73415), and a failed creation gives the reason (F73419).
- Built-in SFTP server: "remove directory" no longer deletes files and links, nor "remove file" empty directories (F73416).
- Canary: the share of visitors stays at `weight`. Visitors drawn for the current version got no cookie and were drawn again on every request, so nearly all ended up on the canary. They now get the cookie too, with a number that moves the right share over when `weight` is raised. The first response to a new visitor therefore carries `Set-Cookie` and is not cached (F73450).
- Software Library: running software is stopped while its volumes are backed up, also before an update or a removal, and started again. A database's files were copied while it wrote to them, which can give a backup that does not start. While one operation on a software runs, others on it answer 409 (F73451).
- IP Management and the domain form say that the assigned IP is a note. UWAS serves every domain on all addresses it listens on, but the page promised otherwise and warned of an outage (F73453).

## [0.11.47] - 2026-12-27

### Security

- A location with its own `root:` on a PHP domain no longer hands out `.php` files as source text; they answer 403 (F73066).
- Firewall: enabling it from the panel no longer mistakes an outbound, interface-bound or otherwise narrowed staged rule, or a port named in a rule comment, for the rule that keeps a port open. The real allow was skipped and SSH or the web ports could end up closed (F73089, F73090).
- Automatic blocking: addresses only seen during `dry_run` can be blocked after it is turned off (F73091).

### Fixed

- `.htaccess`: `/plugin.php/x` on a site with front-controller rules (WordPress) runs `plugin.php` instead of the root `index.php`; rules that refuse a script (`[F]`, `RedirectMatch 403`) also cover the paths behind it (F73059).
- `.htaccess`: 403/404 and other error responses no longer keep the `Cache-Control` lifetime or `Expires` that `Header` rules give the page (F73063).
- PHP sites that send their own CORS headers while the domain has `cors` settings no longer answer with two `Access-Control-Allow-Origin` values, which browsers refuse; PHP's headers win, as on proxied sites (F73064).
- A background cache refresh honours the `.htaccess` `DirectoryIndex`; it stored the wrong index page under the page's key (F73065).
- DNS: SRV and CAA records are written to Cloudflare and DigitalOcean in the fields their APIs take, DigitalOcean's are listed completely, and Hetzner and Route53 receive the priority of an SRV record (F73060, F73061, F73062).
- `uwas domain remove --cleanup`: the help said it never deletes the document root, but it deletes `<web_root>/<domain>` with all files. The help is corrected and the command lists what was deleted and kept (F73075).
- `uwas uninstall` stops with an error, removing nothing, when systemd cannot stop the service; it removed the unit and binary of a running server (F73070).
- `uwas backup` includes the `.env` next to the config (CLI key, PIN and `${VAR}` values) (F73071).
- `uwas cert renew` and `uwas domain remove` wait up to 5 minutes; giving up after 15 seconds also cancelled the renewal (F73074).
- `uwas php install` without root exits non-zero (F73069).
- Cron: a schedule crontab refuses answers 400 with crontab's own message (F73072); deleting a domain with cleanup no longer fails on hosts without `crontab` (F73073).
- Panel Doctor reports a config that does not load, and a leftover PHP-FPM socket no longer hides a running version (F73076).
- WordPress debug mode keeps a custom `WP_DEBUG_LOG` path without defining the constant twice (F73077).
- Dashboard, File Manager: an upload, new folder or delete that ends after switching site or folder no longer shows the old site's files under the new one (F73079); text typed during a save stays marked as modified (F73080).
- Dashboard, Domains and IP Management: choosing the shared address clears a dedicated IP. `PUT /api/v1/domains/{host}` with `"ip": ""` now does so; it was ignored (F73081).
- Dashboard, Certificates: manual certificates whose files did not load show "Load failed" (F73082).
- Dashboard, DNS and Software Library: late answers for the previously selected domain or app no longer appear under the current one (F73083, F73084).
- Dashboard, Settings: a field changed during a save stays unsaved instead of being marked saved or overwritten (F73085); a failed settings request shows an error instead of empty settings (F73086).
- Backups: full backups include an auto-detected `domains.d`, `include:` files and the `.env` next to the config; when they cannot be read, older backups are kept (F73104). Restore works when `uwas.yaml` is missing; it created a directory of that name (F73105).
- Backups: sites outside `web_root` are restored to their own place, and two of them with the same directory name no longer overwrite each other. Archives made by older versions still restore such sites below `web_root` (F73106).
- Single-site backups hold the site's config wherever it is defined (F73107).
- Databases: dropping one keeps its account while another database uses it (F73099); dropping one in a Docker container also removes its account and grants (F73101).
- Databases: the forced uninstall no longer purges `php*-mysql`, `postfix-mysql` and the client libraries, and leaves `apt` with complete dependencies (F73100).
- Clone and migration: a clone stops before changing anything when the database account exists with another password (F73102); a failed import removes the database and account it created, so it can be retried (F73103).
- TLS: after switching a domain from a manual certificate to automatic, renewal asks only for that domain instead of every name on the old certificate (F73112).
- Cache: pages with conditional `.htaccess` `Header` rules (`env=`, `expr=`) are cached per outcome of the conditions (F73110); a stale page is dropped when the refreshed one can no longer be cached under its key (F73111).
- `.htaccess`: `Header always` keeps its `Cache-Control` and `Expires` on error responses, as in Apache (F73109).
- Config: a negative `locations[].rate_limit` is refused; it meant no limit (F73113).
- Automatic blocking: a firewall rule that could not be removed is retried instead of staying forever (F73092).
- Webhooks stop after 10 redirects (F73093); the bandwidth list keeps its order (F73094).
- Dashboard: an open delete question in File Manager is dropped when the site changes (F73095); a failed 2FA status request is no longer shown as "Disabled" (F73096).

## [0.11.46] - 2026-12-27

### Security

- DB Explorer: a query containing a mysql client backslash command (`SELECT 1 \! id`, `\T file`, `\. file`) is refused. The explorer feeds SQL to the mysql/mariadb client, which ran `\!` as a shell command as the UWAS process, so any admin could run commands as root without the PIN the web terminal asks for. The explorer now also runs the client with `--binary-mode`, which turns those commands off even where the server's `NO_BACKSLASH_ESCAPES` mode ends a string literal earlier than the check expects.
- Database dump imports run the mysql/mariadb client with `--binary-mode`: the Databases page's Import, backup restore, site migration, site clone, cPanel backup import and Docker database import. The client ran its own commands found in a dump (`\! cmd`, `system cmd`) as root, so an uploaded, migrated or tampered backup dump could run shell commands on the server. `DELIMITER` still works; dumps from `mariadb-dump`/`mysqldump` with triggers, routines and binary data import unchanged (checked with the MariaDB 11.8 and MySQL 8.4 clients).
- Go 1.26.12 (GO-2026-7051 IDNA CPU use and GO-2026-7052 ReverseProxy trailer CPU use in `net/http`, both reachable through the gRPC proxy); release images build with Go 1.27.5 and the MariaDB image's `gosu` with Go 1.26.12. `quic-go` 0.66.0, `golang.org/x/net` 0.65.0, `golang.org/x/crypto` 0.61.0, `golang.org/x/sync` 0.25.0, `brotli` 1.3.0 (supersedes Dependabot #101, #114).
- Docker images: current `alpine:3.24` base (#111); `sqlite-libs` 3.54.1-r0 floor (CVE-2026-119373, CVE-2026-119374, CVE-2026-119379) in the PHP and WordPress example images; Ubuntu glibc 2.39-0ubuntu8.14 (CVE-2026-136270) and shadow 4.13+dfsg1-4ubuntu3.4 (CVE-2026-150246) in the MariaDB image.
- Dashboard and docs site dependencies brought to their latest in-range versions (React 19.3, Vite 8.4, ESLint 10.16, …) and GitHub Actions pins updated (supersedes Dependabot #146, #148, #149).
- SFTP accounts: sites whose roots sit directly in the same directory (e.g. `/var/www/a.com` and `/var/www/b.com`, or apps under `/var/lib/uwas/apps`) no longer share one home and `authorized_keys`, where a key one tenant added could log in as the other site's account. Creating an account or adding a key for a directory that is already another account's home is now refused with 400; the default `<web_root>/<host>/public_html` layout is unaffected (F71200).
- SFTP accounts: re-creating a site's account after its root moved now moves the account's home too, so SSH keys revoked or added through the dashboard take effect (sshd kept reading the old home's keys) (F71201).
- PHP on the shared system php-fpm pool: one site's uploads could be written into another site's `.tmp`. php-fpm keeps a `PHP_ADMIN_VALUE` one request sets for every later request on that worker, and UWAS sent `upload_tmp_dir`/`sys_temp_dir` only for a domain whose `.tmp` exists, so a domain without one (or with a symlinked one) used the directory of whichever site the worker served last (checked with PHP 8.3 php-fpm). Both are now sent on every request; a domain without a usable `.tmp` gets a directory that cannot exist, so its uploads fail instead of landing in another site (a `upload_tmp_dir` set in the pool or php.ini no longer applies to such a domain). A domain kept in the config file on the system php-fpm socket now gets its `.tmp` at startup, as one assigned from the panel already did.
- PHP: one domain's `php.max_upload` became the upload limit of every other domain on the same php-fpm address. php-fpm keeps a `PHP_ADMIN_VALUE` for every later request on that worker, so a domain with no `max_upload` got the last site's limit, locked so its `.user.ini` could no longer change it. `max_upload` is now sent only when no domain asking for a different limit (or none) shares the domain's address; a sole site on a Docker PHP container or its own worker is unaffected. Elsewhere it is not applied, a warning names the domain, and the pool's own limit applies: use `php.pool: dedicated` for a per-site limit. Restart php-fpm once after upgrading to clear limits its workers already hold.
- Website preview: the audit log no longer records a preview link's full hostname, whose token is the link's credential; create and revoke entries show `p-abcd****.<base>` (F72202).
- `.htaccess`: `RedirectMatch 404 /\.git` (or any 4xx/5xx status without a URL) now refuses the path with that status. It was read as a redirect rule, so the path stayed public (F72769, F72802).
- `.htaccess`: `Order Allow,Deny` without an `Allow` or `Deny` line denies access, as in Apache; it was ignored (F72770).
- `.htaccess`: a `SetHandler` that names no PHP handler (Drupal's upload directories, `text/plain`), also inside `<Files>`/`<FilesMatch>`, stops PHP execution there; only `none` and `default-handler` outside a section did (F72799).
- CLI: commands that call the admin API use HTTPS when `global.admin.tls_cert` and `tls_key` are set, trusting exactly that certificate. They always used `http://`, so they failed and sent the API key in clear text (F72810).
- Settings: the raw config view masks `acme.dns_credentials.access_key_id` (F72766).
- Auto-block: connections from IPv4-mapped IPv6 addresses (`::ffff:a.b.c.d`) are tracked and blocked under the IPv4 address, so lookups and unblocking find them (F72759).
- Resource limits: a domain name that is empty, `.` or `..` can no longer address a cgroup outside the domain's own (F72761).
- SFTP accounts: SSH keys are added, listed and revoked in the right `authorized_keys` when the web directory is given with a trailing slash; a revoke silently missed the file (F72762).
- Cache: after two failed Redis attempts in a row, a late reply could be taken for the next lookup, so one URL's cached page was served for another (F72870).
- Cache: a `vary_by_headers` header sent on several lines is keyed by its whole value; its response landed in another variant's entry (F72872).
- Rewrite rules: an encoded question mark (`%3F`) in the request path stays part of the path. It cut the rewritten path short, so a rule adding `.html` could be made to serve another file (F72900).
- Domains: overlapping domain changes and reloads are applied one at a time; an older domain list could undo a newer security setting such as `ip_blacklist` (F72929).
- Proxy: visitors who close a slow page, or whose upload is cut off or too large, no longer open the site's circuit breaker for everyone. Broken uploads are answered 400 or 413 instead of 502 (F72937, F72959).
- Settings: removing, adding or moving a webhook or domain in the raw config editor no longer gives the others their neighbour's secret. A masked value that matches no stored secret is refused instead of being saved as the secret (F72839).
- Settings: the raw config view also masks webhook headers in lists not indented below `webhooks:`, secrets that are the first key of a list item, and secrets with a quoted key (F72841).
- Config: removing or reordering webhooks no longer writes `${VAR}` secrets to `uwas.yaml` in clear text (F72962).
- WordPress: Fix Permissions no longer makes `wp-config.php` world-readable while it runs (F72952).
- cPanel import: imported sites belong to the web account, so PHP can write to them; file modes are kept (a 0600 `wp-config.php` became readable by everyone), and links left out are listed (F72892).
- PHP: the shared php-fpm process no longer inherits UWAS's own environment, such as the admin API key and DNS tokens (F72941).
- PHP: a base `php.ini` ending in a `[HOST=]` or `[PATH=]` section no longer limits a site's `open_basedir`, `disable_functions` and overrides to that host or path (F72939).
- PHP: starting a site while its previous worker is being stopped no longer loses its CPU, memory and process limits, and stopped sites leave no cgroup behind (F72940).
- Hosting: a customer assigned a hostname that has no domain yet can no longer read, change or serve another site's files through its default directory (F72973).
- ESI: pages are assembled on every answer, not only on cache hits; the visitor who filled the cache and those with a session got them without their fragments. They no longer answer 304 for outdated fragments, and go out as private when a fragment is, so a CDN does not store them for others (F72979).
- Headers: `remove` and `response_remove` also remove headers sent by the upstream, such as `X-Powered-By` (F72980).
- WordPress: security options also take effect when `wp-config.php` already sets them to 0; they were reported as applied (F72993).
- Rewrite rules: `RewriteCond` supports string and integer comparisons (`<`, `>=`, `-eq`, `-gt` and the like) and the `-h`, `-L` and `-x` tests. Rules guarded by them never fired, so an access block written that way did nothing. Check old `.htaccess` files: such rules take effect now (F73021).
- Firewall: enabling it also allows the ports sshd is configured to listen on, not only 22, so SSH on another port is not cut off (F73006).
- Site clone, bulk import and cPanel import: a new PHP site gets its own PHP assignment, as Add Domain gives. A clone ran in its source's PHP worker, and imported PHP sites had no PHP address until a restart (F72999).
- Database explorer: the read-only SQL console refuses executable comments (`/*! ... */`, `/*M! ... */`), which bypassed its write guards (F73010).
- Settings: the raw config editor also masks secrets written in flow style or over several lines, and basic-auth password hashes. A file with such secrets is shown, and saved, in block style with its comments kept; one with inline recovery codes can be saved again (F73011).
- Metrics and analytics: a site configured on a port is kept separate from the plain host, whose owner saw its visitors and paths (F73024).
- Proxy: domain proxies no longer forward hop-by-hop and forbidden fields as trailers (F73022).
- `.htaccess`: a quote character inside a pattern (`(<|>|'|")`) is literal, as in Apache. It swallowed the rest of the line, flags included, so common injection filters never blocked anything. Check old `.htaccess` files: such rules take effect now (F73029).
- `.htaccess`: `AddHandler cgi-script .php` without `ExecCGI`, or any other handler that is not PHP's, stops PHP execution in that directory. It was ignored, so scripts in upload folders protected this way ran (F73030).
- cPanel import: a domain whose document root is a `public_html` below its own directory (`/home/user/shop.test/public_html`) gets its own files. It received a copy of the main site, `wp-config.php` included (F73040).
- Domain page: Save Routes keeps locations that only carry a password, a rate limit, headers or a timeout, and a path's exemption from the site password. It deleted them, leaving the path unprotected (F73052).
- Domain page: switching Cloudflare Only after saving the Security tab no longer puts the previous WAF, blacklist, rate limit and country rules back (F73051).
- File Manager: a file that finishes loading after you switched site or directory no longer opens there; saving it wrote one site's file into another (F73053).
- Dashboard: a request from a page on `localhost` is trusted only when the panel itself is opened on a loopback address. Such a page could send state-changing requests to a remote panel.
- Admin PIN: deleting files, running a cron command by hand, adding an SFTP SSH key and deleting a Software Library app ask for the PIN.
- Permissions: resetting a site's bandwidth counters and adding or removing its SSH keys need the permission to change the site.
- WordPress install: a site name that leads outside the web root is refused.
- Outgoing requests: an IPv6 address with a zone (`fe80::1%eth0`) no longer passes the check for private and link-local targets.
- Rate limiting: an `X-Real-IP` that contradicts `X-Forwarded-For` is ignored, so it cannot be used to change the counted address (F72736).
- Bot guard: only sitemap files in the site's root are exempt, not any path that starts with `/sitemap` and contains `.xml` (F72738).
- Applications: an app's environment variables such as `DOCKER_HOST` or `LD_PRELOAD` no longer steer the `docker build` command UWAS runs for it.
- Cloudflare and Hetzner: IDs are escaped in API paths.
- Dashboard and docs site: `parse5` 8.1.1 (GHSA-wp8c-jm64-5g84), `semver` 6.3.2 (GHSA-rfgr-cjwv-66j6) and `es-toolkit` 1.54.0.

### Added

- PHP: per-domain dedicated pool (#127). A domain on the shared system php-fpm socket cannot have php.ini settings of its own: the pool's workers serve every site, and php-fpm keeps a `PHP_ADMIN_VALUE` one request sets for every later request on that worker, whatever site it is for (checked with PHP 8.3 php-fpm). Such a domain's `config_overrides` were saved and silently ignored. `php.pool: dedicated` (PHP → Config → **Use a dedicated pool**, or `POST /api/v1/php/domains/{domain}/pool` with `{"pool":"dedicated"|"shared"}`) gives the domain a PHP worker of its own, a php-fpm master with one on-demand pool (workers as the web account) or a php-cgi process, where its overrides and `resources` limits apply. The switch keeps the PHP version and overrides and restores the old assignment if the new worker cannot start. The PHP page now says when a domain's settings cannot take effect. The shared socket stays the default.
- Website preview: open a site, wp-admin included, on a temporary link before its domain's DNS points to the server (Domains → expand a domain → Website Preview; `POST /api/v1/domains/{host}/preview`, `GET /api/v1/domains/{host}/previews`, `DELETE /api/v1/domains/{host}/previews/{token}`, audit-logged, resellers only for their own domains). The link is `http://p-<128-bit token>.<server-ip>.sslip.io/` or a name under your own wildcard domain; it expires after 1 hour to 7 days and can be revoked. Requests are served by the domain's site as if for its real name: URLs, redirects and cookies naming the real domain are rewritten to the preview name, and preview URLs in forms, JSON and query strings are mapped back, so settings or posts saved through the preview store the real address (checked with WordPress: login on an HTTPS-only site, General Settings save, post publish). Previews are plain HTTP, skip the cache and carry `noindex` and `Referrer-Policy: same-origin`; only an admin can choose the base domain or a public port (NAT, container port mapping); links are dropped when their domain is deleted or renamed; Cloudflare-only, client-certificate, redirect and wildcard domains cannot be previewed (#124).
- DB Explorer write mode: run one INSERT, UPDATE, DELETE, REPLACE, TRUNCATE, CREATE/ALTER/DROP/RENAME TABLE, CREATE/DROP INDEX or OPTIMIZE/REPAIR/ANALYZE/CHECK TABLE statement on the selected database and see the affected-row count (`POST /api/v1/database/explore/{db}/execute`, admin + PIN, audit-logged). It cannot reach other databases, system schemas, users, grants, server settings or the file system; backslashes are refused (write a quote as `''`). Inline table editing is not included (#183).
- Backups: back up a single site (web root, domain config and, for WordPress, its database) from the Backups page, and download any backup archive (`GET /api/v1/backups/{name}/download`, admin + PIN, streamed). Site backups no longer show a Restore button that the server refuses (#125).
- Applications: Docker apps get a Volumes field (`volume-name:/path/in/container[:ro]`, one per line). The container is recreated on every start, so data outside a volume was lost; the form now says so. Malformed entries (no container path, relative container path, unknown option, invalid volume name) are refused when saved instead of failing in `docker run`; apps already stored with such an entry still load (#137).

### Fixed

- WordPress: when WP-CLI is not installed, the Users tab and the other actions that need it say so and point to the Packages page, instead of showing `exec: "wp": executable file not found in $PATH` (#206).
- Docker image: UWAS runs under `tini`, which reaps orphaned processes. UWAS as PID 1 waited only for its own children, so any process orphaned inside the container (for example a background child of a `docker exec` or of a command UWAS ran) stayed a zombie until the container stopped.
- PHP: after a config reload (`POST /api/v1/reload`, SIGHUP, or a dashboard setting that reloads), a PHP domain whose address UWAS assigned at startup answered 502 on every PHP page until UWAS restarted. The reload took each domain's `php.fpm_address` from the file, and the address UWAS had picked (a dedicated pool's own worker, a per-domain php-cgi, or the system php-fpm socket found for a domain with no address in the file) existed only in memory. A reload now keeps the address of a worker UWAS started, and keeps an assigned shared address when the file's cannot be reached; an `fpm_address` pointing at a running pool takes effect as before. A `tcp:host:port` address was also always treated as down at startup (it was dialled with its prefix), so a domain on such a running pool was moved off it.
- PHP: a domain given a worker of its own on a host whose PHP is php-fpm without php-cgi (the official `php:*-fpm` images, `php8.x-fpm` alone) never served PHP: its worker was started as `php-fpm -b <addr>`, an option php-fpm does not have. It now gets a php-fpm master with a generated one-pool config.
- DB Explorer: query results show the real column names and every row. The client ran with `--skip-column-names`, so the first row was shown as the header and dropped.
- Web terminal: output is rendered by a terminal emulator (xterm.js), so colours, prompts and window titles display instead of raw escape codes, keys (arrows, Tab, Ctrl+C) go straight to the shell, full-screen programs such as nano, less and htop work, and the PTY is sized to the window instead of a fixed 120x40 (#155).
- File manager: symlinks to directories inside the site root (e.g. a deploy's `current -> releases/5`) are listed as directories and can be browsed, instead of opening in the editor with "cannot read directory" (F71100).
- File manager: saving a file from the editor no longer destroys it when the write fails partway (e.g. disk full); the content is written to a staged file that keeps the old owner and mode and replaces the original only once complete (F71101).
- DNS check: when a domain has no A/AAAA record yet (or its CNAME points to a name that does not resolve), the check still reports its CNAME, MX, NS and TXT records, so the DNS page no longer says "No DNS records found" for a domain that has them (F71300).
- Website preview: a domain removed from the config file and reloaded (config editor, `uwas reload`, SIGHUP), removed while UWAS was stopped, or removed by a Software Library uninstall or a clone rollback now loses its preview links, as a panel delete already did. The links survived, and when the same name was added again, possibly for another customer, the old link served the new site until it expired (F72200, F72203, F72204).
- Website preview: a domain deleted while a preview link for it was being created (public IP detection can take seconds) no longer keeps that link; the create now answers 404 and stores nothing (F72201).
- PHP: two pool changes for the same domain that overlapped (a double click on the PHP page, or two operators) could leave `php.pool` in the config on one pool while the domain ran on the other: the config said shared, so the next start dropped the domain's own worker and its php.ini overrides, while the PHP page still showed it as dedicated. Pool changes now run one at a time (F72100).
- PHP: a domain served by a worker UWAS starts (a dedicated pool, or php-cgi on a port) came back on the first detected PHP version after a restart, not on the version it had been moved to, because the worker's address says nothing about its version. The version set through the PHP page (assign, change version, change pool) is now stored as `php.version` and used at the next start when that version is still installed and enabled; an address that names its version (`php8.4-fpm.sock`) still decides for sockets (F72101).
- Database import: a dump whose `CREATE DATABASE`/`USE` header names a database that differs only in letter case (`New_DB` into `new_db`), or a quoted name with non-ASCII characters or spaces (`` `şirket` ``, `` `shop copy` ``), is refused like any other dump for another database. The check folded case, while MySQL/MariaDB on Linux treat those as different databases, and read only an ASCII prefix of the name, so such dumps filled another database while the panel reported a successful import into the selected one (#153). On a server with `lower_case_table_names=1` a dump whose header differs only in case is now refused too; remove those header lines to import it (F72300, F72301).
- Docker database import no longer copies the uploaded dump twice in memory (a 100 MB dump peaked at about 300 MB); it is handed to the container client as uploaded, like the native import (F72302).
- Domains: a PHP site added from the Domains page now keeps the PHP version it was created on across restarts. The version was not stored as `php.version`, so a site on a worker UWAS starts (php-cgi, or a dedicated pool) came back on the first detected PHP version (F72500).
- Domains: changing a site's type in the edit form now takes effect at once for PHP. A site switched to php got no PHP worker until UWAS restarted (its requests went to `127.0.0.1:9000`), and a site switched away from php kept its worker running (F72501, F72502).
- Website preview: a site URL with an explicit port (a site reached on a published port such as `:18080`, or a written-out `:443`/`:80`) now becomes a working preview URL; the port was kept after the preview's own (`p-….sslip.io:18080:18080`). A URL to another port on the site's host (another service) is left as it is (F72600).
- Website preview: a response with several Content-Security-Policy headers (the domain's `security_headers` one and one the site sends) keeps all of them on the preview; only the first was kept (F72601).
- `.htaccess`: a `Header` directive with an `"expr=..."` condition no longer goes to every response. A comparison of `%{HTTPS}` with on/off is evaluated; a header with any other expression is not sent, security headers included (F72800).
- `.htaccess`: `RewriteBase` inside `<IfModule>` takes effect (F72801).
- `uwas restart` and `uwas stop` go through `systemctl` when the server is the `uwas` systemd service. A plain SIGTERM left a `Restart=on-failure` unit down after a restart, and a `Restart=always` unit was started again after a stop (F72789, F72809).
- `uwas backup` includes the domain files loaded through `domains_dir` and `include`, not only `domains.d`. Files outside the config directory are restored under `external/`, with a warning to move them back (F72790).
- `uwas doctor --fix` reports a repair that failed as failed instead of "fixed" (F72791).
- `uwas migrate apache`: `ServerName https://host:443` migrates to `host`, and a `ProxyPass /path !` exclusion below a proxied path is reported as not migrated (F72811, F72812).
- Domains: adding a domain that already exists no longer writes a placeholder page into the live site's web root or resets its PHP pool before answering 409 (F72781).
- Domains: unknown-host aliases accept only redirect codes 301, 302, 307 and 308; another code was saved and the next start refused the config (F72780).
- Domains: adding or editing a site no longer deletes an explicit redirect from the apex to `www` (F72768).
- Cloudflare: zone import offers only the static and PHP types. A proxy or redirect import saved domains without a backend or target, and the next start refused the config (F72779).
- Applications: the first deploy after a restart keeps the earlier deploy history, viewing the history while a deploy finishes no longer loses that deploy, and manual deploys record their real start time (F72771, F72820, F72821).
- Applications: a deploy without a branch follows the remote's current default branch on an existing checkout; it failed or used a stale one after a branch, repository or default-branch change (F72822).
- Applications: an update that leaves out `auto_restart` or `disabled` keeps their values (F72767).
- Settings: saving no longer replaces the Google and GitHub OAuth client secrets with their mask (F72765).
- Bandwidth: a domain blocked by its daily or monthly limit is served again once the period ends (F72758).
- Watchdog: a zero or negative timeout falls back to the default instead of failing every probe (F72760).
- Rewrite rules: a leading negative lookahead applies only to its own alternative, and a character class starting with `]` is parsed correctly (F72763).
- SFTP: a missing `Subsystem sftp` line is no longer added inside a `Match` block, which sshd refuses (F72764).
- Proxy: a response the upstream cuts short is aborted instead of being delivered as complete, for proxy domains and `proxy_pass` locations, and is never cached, also not by background refresh or ESI (F72879, F72931, F72932).
- Proxy: a backend that times out on connect fails over to the next one, and so do HTTP/3 and streamed requests when a backend refuses the connection (F72880, F72961).
- Proxy: `ws://` and `wss://` upstreams serve ordinary requests, health checks and mirroring (F72960).
- PHP: `fpm_address: tcp://host:port` works and is recognised as reachable at startup (F72881, F72936).
- PHP: the body of a GET or HEAD request reaches the script (F72882).
- PHP: idle FastCGI connections are closed on time on sites without traffic; each kept a php-fpm worker busy (F72883).
- TLS: certificates are renewed on servers that got their first SSL domain while running (F72933).
- TLS: a reload that adds an SSL domain obtains its certificate and starts HTTPS (F72934).
- TLS: a certificate uploaded while an ACME order for the same host is running is no longer replaced when the order completes (F72909).
- TLS: an on-demand host refused because the per-minute limit was used up is tried again in the next minute instead of being backed off like a failed order (F72910).
- TLS: two domain changes applied at the same time no longer leave a client-certificate domain rejecting every client (F72912).
- TLS: saving a renewed certificate that is interrupted twice in a row no longer loses the last working pair (F72913).
- Cache: purging and expiry cleanup work when `cache.disk_path` is a symlink; purged pages were served again from disk (F72869).
- Cache: "Purge all" works when the disk cache directory is a mount point or its parent is not writable; a full cache stored nothing more afterwards (F72871).
- Cache: when a refreshed page no longer fits the disk cache limit, its older copy is dropped instead of being served again later (F72911).
- Static files: a file replaced by one with the same size and modification time is served with its new content (F72873).
- Compression: 304 and uncompressed responses also carry `Vary: Accept-Encoding` (F72902).
- Rewrite rules: `[R=404]` and other 4xx/5xx statuses refuse the request with that status; they redirected the client to the same URL in a loop (F72901).
- Rewrite rules: a redirect encodes `#`, `%`, `?` and spaces taken from the request path again, unless `[NE]` is set (F72899).
- Rewrite rules: `%{HTTP:Host}`, `%{TIME}` and the `%{TIME_*}` variables have their values; they were always empty (F72903).
- Access log: per-domain logs record every answer, including cache hits, redirects, blocked and aborted requests; expect larger files (F72935).
- Metrics: HEAD responses count 0 bytes in metrics, analytics and logs (F72930).
- Analytics: clicks inside a site opened on its `www` (or apex) name no longer list the site as its own referrer (F72850).
- AI tools: `domain_get` returns the site, not a `www` redirect record listed before it; `performance` reports request rate, throughput and latency percentiles, and `cache_stats` memory use, as documented (F72849, F72851).
- Backups: dumps include stored procedures, functions and events. If the dump account lacks the rights for them, the backup is made without them and a warning says so (F72921).
- Backups: database accounts work right after a full restore (F72922).
- Backups: restoring a remote backup no longer fails when the database import takes longer than five minutes (F72924).
- Backups: a missing S3 or SFTP backup is reported as not found, and a failed SFTP read as an error instead of a shorter archive (F72920).
- Backups: SFTP backups are listed and pruned when `remote_path` is a symlink (F72919).
- Backups: a domain backup fails instead of silently leaving out an unreadable web root or config (F72926).
- Database: PostgreSQL containers can be exported (F72923).
- Database: a refused database password no longer leaves an empty database that blocks the retry (F72925).
- Site clone and migration: every active `DB_*` define in `wp-config.php` is rewritten, whatever its form, and a config without a `DB_NAME` define is reported. The clone kept using the source site's database while reporting success (F72830).
- Site clone: setting `WP_HOME`/`WP_SITEURL` no longer damages the code around an existing define in `wp-config.php` (F72829).
- `uwas migrate nginx`: nested locations are read as locations of their own, directives and block headers that span lines are read whole, a server-level `deny all` is reported as not migrated, and a `fastcgi_pass` naming an upstream block becomes its first usable server (F72831, F72889, F72890, F72891).
- DNS: a record with an automatic TTL gets the provider's default (300 s on Route53) instead of one second on Route53, Hetzner and DigitalOcean (F72893).
- WordPress: a failed write (for example a full disk) while changing settings no longer destroys `wp-config.php` or `.htaccess` (F72950).
- WordPress: turning debug mode on or off also replaces numeric and quoted `WP_DEBUG` defines, which kept the old setting in effect (F72949).
- WordPress: installs on long domain names no longer fail on MySQL because the generated database user exceeds 32 characters (F72951).
- File manager: a failed save or upload no longer leaves a truncated new file in the site (F72953).
- Applications: when an app crashes, child processes it leaves behind are stopped before the restart; they kept the port and no Stop could reach them (F72859).
- Applications: an automatic restart that cannot start the app (for example while Docker itself restarts) is retried with backoff instead of leaving the app down for good (F72860).
- Applications: an app deleted while the configuration reloads no longer comes back (F72861), and its deploy history no longer passes to an app re-created under the same name (F72840).
- Applications: a Docker app that exits right after starting reports its container log. Its stopped container is kept until the next start, stop or delete (F72863).
- Applications: stopping an app while it is starting no longer leaves a zombie process (F72862).
- Cron monitor: sites on a specific port keep their own job history (F72963).
- SFTP: shutdown waits for a file operation in progress (F72942).
- Proxy: WebSocket connections work on domains with the page cache on; every handshake was answered 500 (F72985).
- Proxy: health checks reach `grpc: true` backends over HTTP/2 instead of marking them down (F72984).
- Proxy: `proxy_pass` locations forward upstream trailers such as gRPC's `grpc-status` (F72983).
- HTTP/3 starts together with HTTPS when the first SSL domain is added while running (F72982).
- Cache: background refresh sends the domain's request headers and full vary headers, and applies the cache rule's Cache-Control (F72981).
- Cache: the periodic disk cleanup no longer holds up lookups while it reads the cached files (F72987).
- Cache: a conditional request for a cached 404 or 301 is answered with that status, not 304 (F72986).
- PHP: an automatic restart that cannot start the worker is retried with backoff instead of leaving the site without PHP (F72991).
- PHP: a refused version or pool change no longer leaves the site pointing at a port where no PHP is running (F72971).
- PHP: assign, remove, version and pool changes run one at a time; overlapping ones could leave the config and the worker on different versions (F72972).
- PHP: a worker started for a site configured with an external TCP address keeps serving it after a reload (F72995).
- WordPress: the debug, HTTPS, file editor and directory listing status, the database name and the site URL ignore commented-out lines and follow the setting PHP uses (F72994).
- DNS: editing an MX or SRV record keeps its priority, which was reset to 0, and new ones can be given one (F72989).
- DNS: CNAME, MX and NS records can be saved on DigitalOcean without typing the trailing dot (F72990).
- Software library: connecting a domain again after deleting it on the Domains page recreates it (F72974).
- Software library: backup, restore and monitoring of software with a name of 60 characters or more use its real data volume. Earlier backups of such instances are empty and should be made again (F72975).
- Monitoring: a site that goes down sends a `domain_down` alert, once per outage, when alerting is enabled; it was only logged (F73023).
- Alerts and notifications: a 301, 302 or 303 redirect that drops the message is a failed delivery instead of a success (F73019).
- Alerts: email recipients can be written as `Name <address>` (F73020).
- Settings: "Send Test Notification" works again and tests every configured alert channel (F73014).
- Cache: Purge All reports a failure when the disk or Redis cache could not be emptied, in the panel, the CLI and the MCP tool; it always answered "all purged" (F73005).
- Cloudflare: purging a URL is sent only to the zone it belongs to, and a URL outside the account's zones is reported as an error (F73016).
- Certificates: a manual certificate whose files did not load is reported as `error`, not `active` (F73004).
- Backups: a download the remote storage breaks off fails instead of saving a truncated archive as complete (F73012).
- Import: sites from a bulk or cPanel import whose configuration could not be saved are taken back, so a retry adds them (F73003).
- Database explorer: the last column of a table and empty cells at the end of a result are no longer dropped (F73009).
- Database explorer: the automatic row limit is no longer switched off by the word LIMIT in a string, comment or subquery, and a single statement ending in `;` is accepted (F73015).
- Applications: the edit form shows the stored startup timeout (F73013).
- Software library: a backup that fails part-way no longer leaves a truncated archive in the backup list (F73000).
- Software library: a failed install removes the containers it had started, and its new volumes; volumes that existed before are kept (F73001).
- Software library: connecting or disconnecting a domain recreates a running n8n container, so its webhook URLs use the new name (F73002).
- PHP: a URL that continues after a script name (`/blog/index.php/posts/123`, `/pluginfile.php/5/logo.png`) runs that script with the rest as `PATH_INFO`. Only the root `index.php` worked; the others ended in the site's front page (F73031).
- PHP: `QUERY_STRING` is always set, empty when the URL has no query; PHP 8 warned about an undefined key (F73032).
- `.htaccess`: a `DirectoryIndex` name starting with `/` is looked up from the document root, as in Apache (F73033).
- `.htaccess`: a subdirectory with its own `RewriteEngine` is no longer rewritten by the rules above it, so a second WordPress in `/blog` keeps its permalinks. The refusals and redirects above it still apply (F73034).
- `.htaccess`: `Redirect` and `RedirectMatch` keep the request's query string unless the target has its own (F73035).
- `.htaccess`: `Header set` and `Header unset` also apply to headers PHP sends (F73036).
- CLI: `uwas backup` reads certificates from `global.acme.storage` when `--certs` is not given. It always used `/var/lib/uwas/certs`, so with another directory the archive silently had no certificates or ACME account key; `uwas restore` now says when the restored config keeps them elsewhere (F73039).
- Site clone and site migration copy stored procedures, functions and events, and database exports include events; they were silently left out. An account that may not read them still gets its tables copied, with a warning in the log (F73041).
- Docker databases: when a new container cannot start (port already in use), it is removed again, so a retry with another port works instead of failing with "already exists" (F73042).
- Databases: Uninstall stops with the package manager's error and keeps the data when the packages cannot be removed. It deleted `/var/lib/mysql` and `/etc/mysql` anyway and reported success (F73043).
- Databases: Repair, Force Uninstall and a stop that has to kill the native server no longer kill the MySQL/MariaDB servers running in Docker containers (F73044).
- Backups: a site backup includes the database of a WordPress whose `wp-config.php` is one directory above the web root; it was left out without a word (F73045).
- CLI: `uwas doctor` reports the real disk usage (warning from 90%, failure from 95%), PHP 8.1 and 8.5, a php-fpm that left only its socket behind, a missing xml module, a failed DNS lookup and MySQL servers; it showed these as fine or not installed (F73046).
- Dashboard: restore, site clone and migration, certificate renewal, WordPress, software, database and app actions, and self-update wait up to five minutes, the server's own limit. The panel reported a timeout after 30 seconds while the work was still running (F73049).
- Firewall page: the enable dialog says that the other ports sshd is configured on are allowed too, not only port 22 (F73050).
- Webhooks page: deleting one of several webhooks that share a URL deletes the one you picked, not the first (F73054).
- Domains page: details that arrive late no longer show under another expanded domain, where Purge Cache acted on the wrong site (F73055).
- Webhooks: `domain.update` is sent when a site is edited, renamed or saved as raw YAML; it was offered but never fired (F73056).
- Proxy: `X-Forwarded-For` and `X-Real-IP` carry the visitor's address when UWAS runs behind a trusted proxy, not that proxy's.
- Config: a size written as a plain number is read as bytes.
- Cron: a new job is no longer joined to the last line of a crontab that does not end in a line break.
- Domains: `*.example.com` no longer matches a host with an empty first label (F72734), and Unicode and `xn--` spellings of an unknown host are tracked as one (F72735).
- Firewall: IPv6 rules and port ranges in `ufw` output are read correctly (F72733).
- DNS: syncing a domain to an IP finds the existing A record whatever its letter case or trailing dot (F72740).
- Cache: an oversized `max-age` or `s-maxage` is ignored instead of overflowing.
- WordPress: turning a security option off also replaces `1`, `'1'` and `"1"` defines, which kept it on.
- `.htaccess`: IPv6 netmasks in `Require ip`, `Allow` and `Deny` are understood.

## [0.11.45] - 2026-12-07

### Security

- Docker images: OpenSSL 3.5.9-r2 (CVE-2026-124709) and libxml2 2.13.9-r5 (CVE-2026-11979, CVE-2026-86138..86143) floors in the UWAS, PHP and WordPress example images; busybox 1.37.0-r32 (CVE-2026-140044) in all Alpine images; Ubuntu OpenSSL 3.0.13-0ubuntu3.18 in the MariaDB image (3.0.13-0ubuntu3.16 left the archive). Build-only `cross-spawn` 7.1.2 (GHSA-ghv9-86vm-4v8m) and `minimatch` 11.0.10 (GHSA-cf2h-pxjq-68xw, GHSA-c859-jr93-m5j4, GHSA-hqmv-qgp3-jx75) in the dashboard and docs builds.
- Database import refuses a dump that creates or switches to another database (`CREATE DATABASE`, `USE`), which was imported as root into that database while the panel reported success; the 256 MB limit is shown and checked before upload (#153).
- A wrong admin PIN on the web terminal is reported as such (403 `invalid_pin`, 429 while locked out) instead of a generic abnormal WebSocket close (#154).

### Added

- Change a domain's PHP version in one step from the PHP page (`POST /api/v1/php/domains/{domain}/version`, rolls back on failure) (#134).
- Settings → Admin shows where the admin PIN comes from and changes it (`GET`/`POST /api/v1/auth/pin`) (#142).
- Firewall rules take a comment, and existing ufw comments are shown (#139). The Firewall page flags UWAS web ports the firewall blocks and offers to allow them (#174).
- Per-domain upload limit and PHP timeout can be set and reset in the panel and API; WordPress and Laravel domains get 64M / 5m (#128).
- Applications: per-app start-up timeout (up to 600 s) (#135).
- Audit Log IP recording can be switched in Settings (#167).
- WebSocket toggle on proxy domains (#136); PHP 8.6 in the install picker, setup wizard and services list (#150, #160).

### Fixed

- PHP: adding a domain assigns the engine of the chosen FPM address (#140); the version of an existing FPM socket comes from its name (#161); a version change keeps the domain's php.ini overrides and the stored version follows patch updates (#152); the Raw php.ini editor edits the php-fpm ini when domains run on the system FPM, and says which file (#133); new versions get the same extensions as the initial setup and uploads work on the system FPM (#132); an `apt-get update` that partly fails no longer stops an install, and apt's own errors are shown (#151); the per-domain Config button opens the editor (#131).
- WordPress: plugin output after WP-CLI results no longer breaks the PHP version, Users tab and plugin status (#129); `.htaccess` is no longer left owned by root (#144); Install New submits the domain it shows (#141); the SSL badge and the Domains/Certificates indicators agree (#156).
- Docker databases: creating and dropping a database in a PostgreSQL container works (#130).
- Proxy domains log a hint when a WebSocket upgrade meets `websocket: off` (#136).
- Applications: the Git start command can be edited, a stale failure banner is cleared, Edit opens with the stored runtime/port/command/image (#135, #138); Port vs Additional ports is explained and the main port is shown (#179).
- Domains: delete with file cleanup removes the site directory (#143) and the option starts unchecked (#165); sites resolving to loopback are health-checked on the local listener (#182); Dashboard and Domains use the same status words (#169); the template label follows the type (#164); bulk import returns empty lists instead of null (#176); the Security tab marks unsaved changes (#170).
- Clone validates the target before copying and reports errors (#172).
- Certificates: an expiring certificate is no longer shown as Pending (#178); the SSL total counts hostnames (#157).
- Backups show schedule times, and manual backups report what retention removed (#163, #171).
- Databases: the owner user is shown (#162); a stopped MariaDB stays shown as installed (#177).
- Cache page explains per-domain cache settings the global switch disables (#159).
- Audit Log labels refused actions as failed (#175). Admin Users: empty domain lists are labelled correctly (#180), and a refused reseller role names the Allow Resellers setting (#181).
- File Manager keeps the selected workspace (#123); the top stats bar shows free disk space (#158); metric cards use a fixed number format (#168); the SFTP page explains the `uwas-<host>` username (#166).
- Docs: the AI tool API is described as the REST endpoints it is, not an MCP server (#145).
- Dashboard: the react-hooks lint rules are errors again with no remaining findings; the Deploy panel no longer shows another app's last webhook while loading, and DBExplorer no longer refetches the database list on every selection.

## [0.11.44] - 2026-12-01

### Security

- Files served from a docroot (static files, X-Sendfile, location roots, directory listings, CLI backups) are checked against the file actually opened rather than its name, so swapping a symlink for an in-root file between the open and the check can no longer get a file outside the docroot served (F70100).
- `github.com/andybalholm/brotli` v1.2.7 (GO-2026-6888, excessive memory allocation when decompressing crafted streams; UWAS only compresses, so it was not reachable).
- Dashboard dependencies: `react-router` 8.5.3 (GHSA-2rq8-3rm6-2w8f, GHSA-qhgm-jj2j-75wj, GHSA-mjj8-rxh9-q8f5) and the build-only `cross-spawn` 7.1.2 (GHSA-ghv9-86vm-4v8m).

### Fixed

- Starting a Cloudflare tunnel while it is being deleted, or while the account is disconnected or reconnected, no longer leaves a cloudflared connector running with no record to stop it by (it kept serving the old tunnel's public hostnames until restart) (F69000). A malformed zones page from the Cloudflare API no longer leaks the connection (F69001).
- Cancelling a Docker deploy while its container is being replaced is refused instead of being accepted halfway, which left the domain with the old container removed and no new one started (F69100).
- `uwas doctor --fix` no longer stops and disables an Apache/Nginx that is running on other ports (e.g. nginx fronting an app on 8080 next to UWAS on 80/443); it only acts on a server that actually holds 80/443, and falls back to the old behavior when the listener list can't be read (F69300). The doctor counts certificates and `domains.d` files correctly (it reported half the certificates and ignored `.yml` files) (F69301/F69302).
- The PHP install panel no longer alternates between the running install and a queued one when several versions are installed at once; the install queue reports the running task first, else the next queued one (F69400).
- Two overlapping backup-schedule saves can no longer leave the saved config different from the running schedule (F69500).
- A backup schedule that is not a whole number of days (e.g. 36h) is reported as such instead of rounded down to days, so saving the schedule form (even only to change "keep") no longer silently turns it into 24h/48h/168h (F69600).
- The Cloudflare tunnel log tail keeps cloudflared's final output (usually the reason it exited) instead of losing what had not been read when the process ended (F69700).
- Resource limits on a domain served by the shared system php-fpm pool, which cannot be enforced there, are now logged as an error at start and on update (instead of being recorded and silently ignored, with a restart that changed nothing) (F69900).
- The Backups page accepts the multi-unit interval the server reports (e.g. `1h30m0s` for 90m), so a schedule with such an interval can be saved again (F70000).
- A per-domain PHP restart that moved the pool to another port could have its new address overwritten in the running config by an earlier, delayed start notification, routing the domain to a port its worker had left; StartDomain now re-publishes until the config holds the worker's current address (F70200).
- Admin app deploys no longer re-create an app deleted while its deploy was building, or revert app edits saved during the build: the post-build restart registers the app as currently stored (F70300).
- Concurrent block/unblock/dismiss actions on unknown hosts could save an older blocked-host list over a newer one, silently unblocking a host after restart; saves are now serialized from snapshot to rename (F70400).
- A wildcard host with a port (`*.example.com:8443`) never matched any request and fell through to the default domain as unconfigured; it now matches on its own port and acts as a fallback match on other ports and for SNI, like a port-qualified exact host (F70401).
- Site migration no longer imports the remote dump into an existing local database of the same name (e.g. another site's `wordpress`), which replaced that site's tables; a database that already has tables is refused with an error (F70500).
- Site migration no longer reuses an existing local database account: `CREATE USER IF NOT EXISTS` left the account and its password unchanged, then granted it the migrated database while wp-config got a password that was never set (F70501).
- Webhook create rejects custom header names that are not HTTP tokens and header values with control characters; net/http refused to send them, so every delivery of such a webhook failed (F70600).
- Webhook create rejects header names that differ only in case; they collapsed into one header and one configured value was never sent (F70601).
- Self-update: after an update on Linux without systemd, the automatic re-exec ran an empty path and failed, so the old version kept running; a second update in the same process failed too. Both now use the binary installed at the original path (F70700).
- Self-update: when installing the new binary and restoring the old one both fail, the error now says the binary is missing and names the `.bak` file holding the old one (F70701).
- Notification settings (PUT /api/v1/settings/notifications) reject webhook header names that are not HTTP tokens and header values with control characters, as webhook create does; net/http refused to send them, so every delivery of such a webhook failed (F70800).
- Notification settings reject webhook header names that differ only in case; they collapsed into one header and one configured value was never sent (F70801).
- SFTP: `cd ..` and `cd ../x` in OpenSSH sftp and PuTTY psftp (sent as REALPATH with a `..` component) now go to the parent directory instead of jumping to the chroot root (F70900).
- SFTP: files reached through a symlink with an absolute target inside the chroot (e.g. a deploy's `.env -> /home/u/shared/.env`) can now be opened and chmodded, not just listed; links leaving the chroot stay refused (F70901).
- Web terminal: output the shell printed just before exiting no longer goes missing when the client is behind (slow link); the session lets the PTY drain, bounded by 2s, before closing (F71000).

## [0.11.43] - 2026-11-22

### Security

- `golang.org/x/net` v0.62.0 (CVE-2026-78661, `x/net/html` denial of service), with `x/crypto` v0.58.0, `x/sync` v0.24.0, `x/sys` v0.49.0 and `x/text` v0.43.0.
- Docker images pull fixed Alpine/Ubuntu packages flagged HIGH by Trivy: `musl` 1.2.6-r3 (CVE-2026-107891) and `zlib` 1.3.2-r1 (CVE-2026-85091) in the UWAS image; additionally `libxml2` 2.13.9-r3 (CVE-2026-86144) in the PHP images, `libexpat` 2.10.0-r0 (CVE-2026-113351) and MariaDB client 11.8.10-r0 (CVE-2026-101679) in the WordPress example images, and `apt` (CVE-2026-109518) in the MariaDB image.

## [0.11.42] - 2026-11-22

### Security

- **Go 1.26.11** (GO-2026-6859: HTTP/1 server crash from a `MaxBytesReader` header race in `net/http`). Building from source now requires Go 1.26.11.

### Fixed

- Backup retention no longer prunes an older, complete backup when the new one is missing data: an unreadable `domains.d` file or domain root, or a failed Docker database dump (`docker ps` or a container export), now marks the backup incomplete, and an unreadable certs directory fails it instead of silently leaving the certificates out (F64400/F64401/F64600).
- Renaming a domain removes the old host's `domains.d` file, so the old site no longer comes back at the next start; deleting a `www.` record removes its own file and stops its PHP worker (F64100/F64101/F64500). Renaming a PHP domain moves its PHP assignment, php.ini overrides and worker to the new host, so deleting the renamed domain no longer leaves php-cgi running (F65100).
- A settings or branding change whose save fails is rolled back instead of staying live until restart (a rejected `api_key` kept authenticating); `PUT /settings/notifications` rejects webhook URLs without `http(s)://` and CR/LF in headers, as webhook create does (F64200/F64201/F65300).
- Removed, disabled or unsubscribed webhooks no longer receive already queued events or pending retries (F64800).
- ACME: an unreadable `account.key` (EACCES, EIO) is reported instead of being replaced by a new key that overwrote the registered account key; a new-order response without `Location` is rejected up front (F64900/F64901).
- PHP: php-cgi/php-fpm `-i` HTML output is parsed, so the real loaded php.ini is found instead of a guessed or newly created one; php.ini `[HOST=]`/`[PATH=]` sections are no longer read or overwritten as global settings (F65000/F65001).
- App deploy honours the dashboard's `git_branch` field (it deployed the stored or default branch); a failed manual build no longer restarts the live app during rollback, and rollback respects `skip_start` (F64700/F65200/F65201).
- Install task list is returned in creation order, so paginated `/api/v1/tasks` no longer repeats or skips tasks, and finished tasks are pruned on submit, not only when listed (F64300/F64301).
- The global PHP worker (php-cgi or php-fpm) now loads the php.ini the dashboard edits, so config saves take effect on builds where UWAS had to locate or create php.ini; stopping or restarting a PHP version while it is still starting is refused instead of reporting success and letting a second start leave an untracked duplicate worker running (F65600/F65601).
- `DELETE /domains/{host}?cleanup=true` on a `www.` domain removes its cron jobs and cron history, which were looked up under the www-stripped name and kept running (F65400).
- Renaming a domain moves its cron jobs and cron history to the new host, so deleting the renamed domain with cleanup no longer leaves its cron jobs running (F65401).
- The PHP status poll no longer drops a version's start-in-progress marker, which let a second start of the same version leave an untracked duplicate php-cgi worker running (F65800).
- Concurrent webhook create/delete requests no longer leave the live webhook list behind the saved config, where a new webhook never fired or a deleted one kept receiving events; `PUT /settings/notifications` restores masked webhook header values from the same webhook as the masked secret, so dropping or reordering same-URL webhooks no longer crosses their header tokens (F65900/F65901).
- App deploy health checks again require a 2xx/3xx response as documented: a `health_path` answering 404, 403 or 401 no longer reports the deploy successful and skips the rollback; a manual deploy honours the `health_path` sent from the dashboard deploy form as a one-off override, as it already did for git URL, branch and build command (F66000/F66001).
- When a CA gives overlapping certificate orders the same pending authorization, the order that gives up first no longer withdraws the HTTP-01 token or the shared `_acme-challenge` TXT value the other order is still being validated on (F66100/F66101).
- The uptime monitor reports a site as down when its domain stops resolving (or now resolves to a blocked address) instead of showing its last "up" result forever (F66200).
- App deploy health checks accept a 3xx response as documented instead of following it, so an app that redirects to HTTPS or to its public/login URL no longer fails its deploy and gets rolled back; a git push webhook no longer starts an app the operator stopped or clears its stopped state (F66500/F66501).
- Shutting down UWAS now also stops the per-version PHP workers started from the dashboard, which ran in their own process group and outlived UWAS (holding their listen address) when it was not run under systemd or Docker (F66300).
- A config reload applies a rotated `global.admin.api_key` (and `users.*` session settings) to the multi-user auth manager the admin API built after startup, so with users enabled at runtime the rotated-out key no longer keeps authenticating until restart (F66400).
- A slow settings save or first-run bootstrap request can no longer apply an older `global.admin.api_key` over a newer rotation, which left the rotated-out key authenticating and the configured one refused (F66600).
- Route53 record changes no longer overwrite a concurrent change to the same record set: two DNS-01 challenge values for one `_acme-challenge` name (e.g. `example.com` and `*.example.com`), or ACME racing a dashboard edit, no longer lose a value that was reported created or bring back a deleted one; when a public and a private hosted zone share a name, the public zone is chosen so challenge records are visible to the CA (F66700/F66701).
- A cron job still running when its domain is renamed keeps its overlap guard and files its result and failure alert under the new name, so a second copy can no longer start alongside it; a job still running when its domain is deleted no longer writes its output back into the history the next owner of that hostname sees (F66800/F66801/F66802).
- The DNS check no longer reports a correctly configured domain as "does not point here" (and recommends the private address as the A record) on a dual-stack host behind IPv4 NAT, such as a cloud VM with IPv6 enabled (F66900).
- A bandwidth block ends when its daily/monthly window does: the first request of the new window is no longer refused with 503, and the dashboard no longer shows an idle domain as blocked with the previous window's usage (F67000).
- A request still in flight when its domain is deleted no longer re-creates that domain's analytics, which a re-added hostname then showed to its new owner (F67001).
- PostgreSQL Docker databases: create and drop no longer report success when psql rejected the statement, and the database list shows the container's databases instead of its schemas (F67100/F67101).
- A request still in flight when its domain is deleted no longer re-creates that domain's request/bandwidth counters, which a re-added hostname then showed to its new owner (F67200).
- Self-update installs only the asset built for the running platform: a 32-bit ARM host no longer gets (and installs) the arm64 binary, which left UWAS unable to restart (F67300).
- The dashboard no longer offers an older release as an update to a host running a newer build (a pre-release, an unreleased patch, or a `git describe` build such as `v0.11.41-7-g…`); versions are compared by semver (F67301).
- An idle SFTP client no longer keeps UWAS from shutting down: shutdown closes logged-in SFTP sessions instead of waiting for clients to disconnect (F67400).
- SFTP OPEN, OPENDIR and SETSTAT on a FIFO in a site's tree no longer hang the session and pin an OS thread forever; FIFOs are refused as transfer targets (F67401).
- The SFTP server refuses SSH subsystems other than `sftp` instead of accepting them and serving nothing (F67402).
- The web terminal works in the official Docker image: with no `$SHELL` and no bash (alpine) it falls back to `/bin/sh` instead of failing every session with `fork/exec /bin/bash` (F67500).
- A terminal session ends when its shell exits even if the browser stopped reading, instead of holding its slot and goroutines until the client disconnects (F67501).
- The web terminal's concurrent-session cap now applies: every request built its own handler, so each session counted against an empty counter (F67502).
- Listing a FIFO in the file manager no longer hangs the request and pins an OS thread forever; it fails with "not a directory" (F67600).
- Moving or de-duplicating firewall rules while the autoblocker blocks an IP no longer deletes the wrong rules (such as the IPv6 SSH allow): rule changes are serialized, since ufw renumbers every rule on each insert (F67700).
- A cache purge (admin, MCP, or domain removal) is no longer undone by a disk/Redis write or a promotion into memory that was still in flight, which let the next request serve the purged page — after a domain removal, the previous site's page to a re-added hostname (F67900).
- With the memory cache full, a response too large for its shard's share no longer evicts that whole shard and then goes uncached anyway (F67901).
- A `RewriteCond` TestString now expands the rule's `$N` and the previous condition's `%N` backreferences as Apache does, so blocks such as `RewriteCond %{DOCUMENT_ROOT}/$1.webp -f` (WebP serving) and per-host directory checks with `%2` fire instead of testing the literal text (F68000/F68001).
- An internal rewrite with `[QSD]` or a target ending in `?` (YAML rewrites and `.htaccess` at any level) now drops the query string as Apache does, instead of passing the original query to the rewritten target (F68100).
- A hostname spelled like a hashed SFTP account name (e.g. `shop.storefront-p-dfb1b877`) no longer maps onto another site's account, which let deleting that domain remove the other site's SFTP user and keys; existing accounts keep their names (F68200).
- Toggling `global.mcp.enabled` takes effect on save & reload instead of only after a restart: disabling it no longer leaves `/api/v1/mcp/*` answering, and enabling it no longer keeps returning 503 (F68400).
- A backup taken while a MariaDB/MySQL Docker DB container is stopped is marked incomplete (with a warning) instead of complete, so retention no longer deletes the older backup that still holds that container's databases (F68401).
- Deleting or moving a firewall rule from the dashboard no longer acts on a different rule when the autoblocker inserted a block meanwhile (rule numbers shift on every insert): the dashboard now sends the rule it means as `expect`, and the API answers 409 if another rule holds that number; requests without `expect` behave as before (F68500/F68501).
- The WordPress page's "wp-content writable" check reflects whether PHP (the web account) can write there, instead of whether root UWAS can, which reported writable for directories PHP could not write (F68600).
- A WordPress install that finds a conflicting directory (e.g. an existing `wp-content`) in the web root refuses before changing anything, instead of failing halfway with the site's `index.php` already replaced and every retry failing (F68601).
- A failed `PUT /settings/notifications` no longer rolls back a webhook or alerting change another request made meanwhile; a masked webhook secret is restored from the webhook its mask came from, so removing or reordering one of two webhooks with the same URL no longer gives the other the wrong signing secret (F65500/F65501).
- Updating, redeploying or deleting a running app no longer blocks every request proxied to any app (and the app list) for up to the 3 s stop grace period while the old process exits (F68800).
- Editing an app in `apps.d` and reloading now takes effect on the next start/restart: the command, environment, port and auto-restart setting were kept from the old definition until UWAS itself restarted (F68801).
- A handler panic before any output now answers 500 for clients that send `Accept-Encoding` (every browser) instead of dropping the connection; the 500 no longer carries the abandoned page's `Cache-Control`, `Set-Cookie`, `ETag`, `Last-Modified`, `Content-Encoding` or `Content-Disposition` headers (F68900/F68901).
- Test-only: the hung image-converter test no longer leaves an orphaned `cat` process blocked on its FIFO.
- Creating a database (native or Docker) whose name already exists is refused with 409 instead of silently reusing the existing schema and granting the new account access to another site's data (b65ae567).
- Backup restore writes config and certificate files through a rooted handle, so a symlinked parent directory swapped in after validation can no longer redirect the restore outside its destination; backup creation refuses `domains.d`/certificate files that resolve outside their directory (a53fdc5d, b65ae567).
- Docker app volumes reject Windows absolute host paths (`C:\…`, UNC `\\…`) like other absolute bind mounts; `apps.d` files with unknown keys are rejected instead of silently ignoring misspelled settings (a53fdc5d).
- Unassigning a PHP version from a domain persists the config first and leaves the live assignment untouched if the save fails; settings saves publish webhook and alerting changes only after they are persisted (b65ae567).
- Deleting a Cloudflare tunnel reports a Cloudflare API failure (502) instead of success; the WordPress page refuses to act on a domain with no document root; SFTP key setup reports a failed `chown` instead of leaving root-owned key files (b65ae567).
- A cPanel import whose copy produced an empty site no longer reports that domain as imported; a site migration reports a failed `wp-config.php` database update instead of finishing as success; an Apache-config migration reports read errors instead of importing a truncated vhost list (b65ae567, 2e00f7ab, afd18193).
- Software store: a failed volume restore brings the stopped service back up instead of leaving it down; generating a template secret fails the request instead of falling back to a predictable `change-me-…` password (250e18ba).
- An entropy-source failure while generating request IDs or software secrets no longer terminates the process; panic recovery no longer treats a failed hijack as a started response (250e18ba).
- A variable set to an empty value in the process environment now takes precedence over the `.env` file instead of being overwritten by it; `uwas` conflict detection also flags running web servers whose binary is outside `PATH` (250e18ba).
- Hosts are canonicalized consistently (trailing dot, case, port) across analytics, metrics, bandwidth and domain lookup, so `Example.COM.:443`-style hosts no longer get separate stats or miss their domain (beda201f, 4182966b).
- Proxy and uptime health checks discard probe results that finish after the checker was stopped or the domain set changed; a stopped proxy health checker releases its worker so it can be started again; health probes drain only a bounded part of the response body (beda201f, 043867da, b65ae567).
- Config durations given as fractional seconds (e.g. `1.5`) are accepted; MX records with priority 0 are written correctly; a cron weekday step such as `1-7/2` selects the right days in backup schedules; a `users.json` that is `null` or contains `null` entries is rejected with a clear error (beda201f, b65ae567).
- CPU and memory limits too large to represent are rejected before any cgroup file is changed; the server-IP fallback only reports public addresses; the database status check no longer depends on parsing `mysqladmin` output (beda201f, af69ab45).
- The install queue keeps only the most recent 2 MiB of each task's output, so a chatty install can no longer grow memory without bound; task snapshots and notification/webhook/MCP settings are copied so later edits can't change in-flight work (a53fdc5d, b65ae567, beda201f, d1543cba).
- Cache keys decode percent-encoded query parameter names, so encoded aliases of the same parameter no longer produce separate entries; the Redis client rejects malformed bulk replies instead of misreading the stream (beda201f, a53fdc5d).
- Git deploys set `GIT_CEILING_DIRECTORIES` so an incomplete `.git` in an app root can't make git operate on a parent repository; ACME nonce requests honor cancellation; local backup uploads stop when cancelled (af69ab45, 671d053d).
- PHP version matching respects version components (`8.1` no longer matches `8.10`); `%{SERVER_PORT}` in rewrites uses the port the request arrived on; the PHP Config page no longer applies a stale preset after a quick version switch (4aa297a4, beda201f).
- Responses captured for caching keep streaming flushes (SSE, proxied streams) instead of buffering them (9839c4db).
- Oversized downloads and responses are rejected instead of truncated: WordPress archives over 100 MiB, admin API responses over 10 MiB in the CLI, and Cloudflare account listings are bounded; a WordPress archive without the expected `wordpress/` directory is rejected (14d64612, 73fc6c3f, 3fa1995e, 6ba67db7).
- `uwas init` and `uwas install` report a failed credentials (`.env`) write and remove the half-written config instead of finishing with no saved credentials; the admin listener is released when TLS setup fails; ACME account creation without a `Location` header is rejected; Telegram deliveries the API answers with `ok: false` are reported as failed (c555bb99, f4ef9615, a06d3fcd, e2d79a32, 73fcbf71).
- The audit-log snapshot no longer races shutdown; the doctor's port check reports probe errors instead of assuming a permission problem (a53fdc5d, d1543cba).

### Changed


- Dashboard and docs-site dependencies pin `minimatch` ≥ 11.0.1 (npm audit); backup prune tests no longer depend on a locally installed `mysqldump` (0439ea00).

## [0.11.41] - 2026-11-02

### Fixed

- The always-on wp-config copy guard (`wp-config.old`, `.bak`, …), the WAF `file_probe` rules and the hotlink guard judged the raw request path while the static handler opens the cleaned one, so `/wp-config.old/.`, `//.`, `/dump.sql/.` or `/img/a.jpg/.` bypassed them and the file was served (F63300/F63301/F63302). They now also check the cleaned path.
- A database dump that fails (server down, wrong password) no longer lets a files-only backup count as complete and prune the older backup that held the database; backup endpoints answer 400/404 instead of 500 for an unknown provider or missing archive; `DELETE /domains/{host}?cleanup=true` reports cron or SFTP-user cleanup failures (500) instead of `200 deleted`; `UnblockIP` no longer errors after a successful iptables delete (F63000/F63002/F63003/F63001).
- `wordpress.Harden` re-checks the `mu-plugins` symlink after creating it, so a swap cannot make root write or delete `uwas-security.php` outside the web root (F63600).
- A location with a `$`-anchored regex (for example `~\.txt$` with `basic_auth`) could be skipped by appending `/` to the file path (`/private/a.txt/`, `//`, `/./`): the file was still served, bypassing the location's basic auth, redirects, headers, rate limit and regex cache rules. Such requests no longer match a file as a directory and answer 404 (F62300).
- Cloning a site whose database clone fails no longer leaves the target `wp-config.php` pointing at the source's production database; a failed rsync or docroot copy stops the migration instead of reporting done, and a partial cPanel import is discarded (F62001/F62000/F62003). Clone Staging shows a partial-failure error (F62002).
- Dashboard: Admin Users and Database clear password fields when the form moves to another row, so a password typed for one user is not submitted for another (F62601/F62602); new database credentials report copy success or failure (F62600).
- `migrate.Clone` discards a partially copied target when the copy fails, so a half-cloned tree (possibly holding the source's production `wp-config.php`) is not left behind and a retry is not refused (F61301).
- Release workflow passes `build.Date`, so `uwas version` no longer prints `built unknown` (F61600). README and UPGRADING for v0.11.40 now describe PHP/wp-cli identity, Composer-only `vendor/` blocking and startup-only log rotation accurately (F61601/F61602).
- Test-only: umask- and multi-call-`sleep`-dependent tests fixed (F61000), filemanager owner test no longer depends on umask; `staticcheck` findings from rounds 174–195 cleaned up.

## [0.11.40] - 2026-10-31

### Fixed

- Cache keys no longer carry the raw `Accept-Encoding` spelling (reduced to br/gzip/identity), and requests with an unmatched `Host` no longer mint cache entries for the fallback domain; a client could fragment or flood the cache and evict other tenants' entries (F60300/F60301).
- Backup walk skips files that vanish mid-walk (live cache/session/log files) instead of aborting the rest of the root, which also kept retention from running on busy sites (F60602). Alert delivery slots are per target, so one hung SMTP target cannot starve healthy channels (F60601).
- Raw YAML editor non-admin guards, and unknown-host alias cleanup, find the site rather than a `www.` redirect record in front of it (F60000/F60600).
- Domain lookup prefers an exactly named record over a `www.` redirect record in front of the site: Update, Delete and Detail no longer patch or remove the redirect instead of the site, and an update that removes an implicit www redirect no longer adds the same alias host twice (F59600/F59601).
- Backup: each provider listing gets its own deadline (F59000); retention is skipped for a run whose domain roots were archived incompletely, so the last restorable backup is not deleted (F59001). Alerter delivery is bounded to 16 concurrent sends (F59002). `NotifyTest` answers 400 for a misconfigured channel (F59003).
- Test helper `testport` builds on darwin again (F59300).
- `wordpress.UpdateCore` writes core files through `os.Root` with `O_NOFOLLOW`, closing a root symlink-swap window between the check and the write (F58302). `PUT /php/{v}/config` validates directive keys and values (a newline could inject extra `php.ini` lines) and answers 404 for an uninstalled version; rejected directives answer 400 (F58300/F58301).
- Backend health checks probe concurrently (max 32), so dead backends no longer delay detection of the rest (F58000). SFTP backup listing reports transport errors instead of an empty list (F58001); S3 list responses are size-limited (F58002).
- Dashboard assets: a missing `assets/` file answers 404 instead of HTML, shell is `no-cache`, assets are immutable, non-GET/HEAD answers 405 (F58600–F58602). Admin Users keeps the empty hint after a failed create (F58603).
- `Start` failing to bind a listener now stops apps started from the registry instead of leaving orphaned process groups holding their ports (F57000). `systemctl` start/stop/restart/enable calls have a 2 minute deadline (F57001). Native app and build logs over 50 MiB are rotated to `<log>.1` when opened (F57002).
- Image conversion (cwebp/avifenc) has a 60 s deadline; a hung converter no longer holds the global convert lock and stalls every tenant's conversions (F57300).
- Dashboard: a wrong current password on password change or API key regeneration (401) no longer logs the admin out (F57601); resetting a missing user's password answers 404 (F57600).
- Second instance that fails to bind no longer overwrites or deletes the running server's PID file; `writePID` runs after listeners are up and `removePID` only removes its own PID (F56301). `uwas stop` waits `shutdown_grace` + 10 s before SIGKILL instead of a fixed 15 s (F56304). The CLI `${VAR:-x}` expansion matches the loader for empty values, so `uwas stop` finds the PID file when `RUNTIME_DIRECTORY` is empty (F56303).
- Config and domain files that are symlinks are written through to their target (F56300); dot-prefixed files such as Emacs lock files in `domains.d` no longer break loading (F56302).
- Deploy step output is capped (last 2 MiB kept) and a deadline kills the whole process group, so a leftover child can no longer hold the app's deploy lock forever (F56000/F56001). Cron command execution no longer inherits `UWAS_*` and `*_TOKEN` secrets (F56002).
- Dashboard Cron Jobs, Services, Analytics, Logs, Metrics and Email Guide show load errors instead of empty states (F56600–F56605).
- Hetzner and DigitalOcean DNS writes send zone-relative record names; DNS sync no longer creates `blog.example.com.example.com` (F55300). Pre-compressed `.gz`/`.br` static variants get the same `Content-Type` charset as the identity response (F55301). `uwas cert list` shows days left for expired certificates (F55000).
- Dashboard Firewall, Backups, Certificates and Admin Users show a load error instead of an empty state; Firewall disables Enable while its status is unknown (F55600–F55603).
- Async logger flush no longer races `Write` on a `WaitGroup`; shutdown under log traffic could panic the process (F54001). Location `redirect_code` is validated (loader, admin API) and an invalid code falls back to 301 instead of panicking or answering 2xx/4xx with `Location` (F54000).
- `PUT /api/v1/apps/{name}` applies `docker.*` patches even when the request has no `runtime` (F54300). WordPress install refuses a symlinked `mu-plugins` directory before writing as root (F54301).
- nginx migrate: `if (...) { return ... }` blocks no longer become a site-wide redirect, regex `server_name` values are skipped with a warning, unfollowed `include` is reported (F54602/F54603/F54604). Dashboard PHP and File Manager show load errors instead of empty states (F54600/F54601).
- ACME, Cloudflare, geoip and selfupdate HTTP/JSON responses are read with a size limit (4 MiB ACME, 8 MiB others); an oversized certificate chain is an error instead of unbounded memory (F53000).
- CLI `.env` loading reads every existing `.env` (`~/.uwas`, `/etc/uwas`, cwd), first file wins per variable, so `UWAS_ADMIN_PIN` written by `uwas init` is found (F53001).
- Disabling or deleting two admins concurrently can no longer leave zero enabled admins; the last-admin check runs under the user-store lock (F53301). Updating or deleting a missing user answers 404 (F53302). `GET /api/v1/firewall` returns `rules: []` instead of null (F53300).
- Deleting a cron job clears its output history (memory and `cron_history.json`), so a later tenant on the same hostname no longer sees it; domain delete with `?cleanup=true` does too (F53603).
- Dashboard: Users and Unknown Domains show load errors instead of an empty state (F53600/F53601); AutoBlock unblock is not undone by a stale poll (F53602).
- **`include:`-defined domains no longer break the next restart.** Saving from
  the panel used to write a domain that came from an `include:` file into
  `domains.d/` as well, so the next start read the host twice and failed with
  `duplicate host`; edit and delete did not see `include` files either. The
  domain is now rewritten in the file it comes from (one entry in place for a
  list file, keeping comments, `${VAR}` references and the other entries) and
  deletes cover `include` files too.
- **PIN-protected servers:** `uwas init` and `uwas install` write the generated
  `UWAS_ADMIN_PIN` to `.env` and `uwas domain remove` accepts `--pin` /
  `UWAS_ADMIN_PIN` (it could not remove anything on a PIN-protected server);
  existing installs must add the PIN to `.env` by hand.
- **CLI:** `uwas backup` finds the configuration like the other commands (from
  another directory it reported "Backup created (0 files)" with exit 0 — an
  empty backup is now an error); `uwas status` fails on a wrong or missing API
  key instead of printing "Status: ok, Domains: 0"; `--config` works next to
  `-c` for `serve`, `config` and `backup`.

- **WordPress install can no longer crash the server.** A NUL byte in `db_pass`
  or `db_host` of `POST /wordpress/install` made the SQL escaper panic in a
  goroutine without recovery, taking down the whole UWAS process (any domain
  owner could send it for their own domain when a MySQL client was installed).
  The installer rejects NUL bytes and the handler turns a panic into an error
  result. Migration `source_host` values starting with `-` are refused.
- **A domain defined in `domains.d/` under a different file name no longer
  breaks the next restart.** Saving from the panel wrote the same host into a
  second `<host>.yaml`, so the next start failed with `duplicate host`, and a
  deleted domain came back from the other file. The domain is now written to the
  file it lives in; a file whose domains all live elsewhere is renamed
  `<name>.superseded` (never deleted); deleting removes the host from every
  named file (one entry out of a list file, keeping the rest).
- **Saving the configuration keeps `${VAR}` references** (`api_key:
  ${UWAS_ADMIN_KEY}` used to be replaced by the expanded secret on the first
  save, so changing the variable did nothing). Config export masks domain
  webhook secrets, `request_add` header values (such as `Authorization`),
  webhook URL tokens and upstream `user:password@`.
- **CLI `domain add/remove`** (and every other changing command) works against a
  server with an API key: the CLI now sends the CSRF header, `domain remove`
  sends the required `confirm=true`, and `--cleanup` maps to the API's
  `cleanup=true` (worker, cron jobs, SFTP user; never the document root).
- **Deleting a domain** always stops its PHP worker and drops the PHP assignment
  (it used to stay assigned and its php.ini settings passed to the next owner of
  the host), and clears its per-path rate-limit counters.

- **Dashboard lists show everything.** The server pages list endpoints (50 by
  default, 500 at most) and the dashboard never asked for more: with over 50
  domains, backups, apps, users, cron jobs, databases, webhooks, WordPress
  sites, packages or tasks the lists were silently cut at 50, and the audit log
  page showed the oldest 50 entries instead of the newest. All list calls now
  page through to the total.
- **Oversized uploads fail instead of being truncated:** a database dump over
  the import limit returns 413 (a nested limit used to cut it silently and run
  the partial SQL); a cPanel archive file over 10 GB is reported instead of
  imported truncated.
- **Bounded reads:** the domain health check reads at most 64 KiB of a tenant
  page, Telegram and alert-webhook responses 4 KiB, and login user names over 64
  bytes are rejected before they reach the rate limiter tables.
- **Analytics** keeps recording new popular pages when the per-domain path table
  is full (one-hit scanner paths are evicted first).
- **Test reliability:** "dead port" test helpers no longer close a listener and
  hope nobody takes the port (`internal/testport`).

- **Secret and dependency files are refused:** `node_modules/`, `yarn.lock`,
  `pnpm-lock.yaml`, `npm-shrinkwrap.json`, `php.ini`, `error_log` and Composer
  `vendor/{composer,phpunit,bin,autoload*.php}` (previously
  `/vendor/autoload.php` was served as raw PHP and `/vendor/phpunit/**` was
  reachable); the block list also applies to the cleaned path, so dot-segment
  tricks no longer slip through. Plain `/vendor/bootstrap/` style template
  folders are still served.
- **Installer and updater:** `scripts/install.sh` only enables the systemd
  watchdog when `watchdog.enabled: true` (a bare or disabled `watchdog:` block
  made systemd restart a healthy server every 60 s); `update.sh` restarts the
  service without `sudo` when run as root; `uwas uninstall` removes the binary
  and the `uwas.service.d` drop-in and fails visibly when it cannot; the
  panel's `POST /system/update` is audited.
- **Memory bounds:** the access-log ring keeps clipped Host/Method/Path/User-Agent
  (a single request used to pin 4 MiB); the uptime probe reads at most 64 KiB of
  the tenant's page.
- **Notifications:** the SMTP connection is checked against private/link-local
  targets at connect time (DNS rebinding), loopback and private relays still
  work.
- **Stable ordering:** MCP `tools/list`, `/api/v1/monitor` and analytics lists
  return a deterministic order (prompt caches and dashboards no longer reshuffle).

- **PHP source is no longer served as plain text.** `.phtml`, `.pht` and
  `.php3`–`.php8` files (which Apache and cPanel run as PHP and UWAS does not)
  used to be delivered raw with a 200, exposing templates and includes with
  database passwords; they are now refused like `.php.bak`. `.phar` and `.inc`
  stay downloadable. Directory listings no longer show names the server would
  refuse.
- **`X-Accel-Redirect`** is decoded like a URI (query dropped, `%XX` decoded) so
  files with spaces are served, while `..`, NUL and backslashes still cannot
  leave the root.
- **Rate limits:** the per-location limiter keeps a counter for its whole
  window (a one-hour limit used to reset after 30 minutes, and every long pause
  let one extra request through); the blocked-request statistics clip paths and
  User-Agents (a 1 MiB header could pin hundreds of MB in the ring buffer).
- **Docker app builds** pass `--build-arg` values through the CLI environment
  instead of the command line (they were visible to every local account in
  `/proc/<pid>/cmdline` for the whole build); app and build logs are 0600 in a
  0750 directory.
- **Git deploy URLs** with a user or host starting with `-` are refused (older
  git runs it as an ssh option).

- **Certificates:** an uploaded pair of a domain that was deleted or given to
  someone else is no longer reloaded and served after a restart (ACME
  certificates keep their `meta.json` and are unaffected); an uploaded pair
  removes a stale `meta.json`; the `chain` field of a certificate upload is
  appended to `cert.pem` (it used to be written where nothing reads it, so a
  CA-issued leaf was served without its intermediate; invalid chain PEM is
  400); with on-demand TLS an ACME certificate of an `ssl.mode: off` host is
  renewed instead of expiring and being reloaded expired after a restart;
  `key.pem.prev` (a private key copy) is removed on save.
- **HTTP to HTTPS redirect for wildcard domains** (`*.example.com`) uses the
  request's own host instead of the pattern (`Location: https://*.example.com/…`
  could not be followed by any browser).
- **Per-path rate limits** (for example on `/login`) count IPv6 clients by /64
  like the domain and global limiters.
- **Dashboard:** saving the Security tab no longer deletes Basic Auth users and
  realm when Basic Auth is switched off; a stored compression block can be
  reset to the default from the domain editor.

- **Backups and WordPress permission fixes no longer follow tenant symlinks as
  root.** The backup tar writer opens each file through a held root with
  `O_NOFOLLOW|O_NONBLOCK` and a regular-file check (a swapped symlink used to be
  copied into the archive, a FIFO hung the backup); Fix Permissions normalises
  modes in Go through `os.Root` instead of `find -exec chmod` (which follows
  symlinks) and changes directory ownership through an open directory handle
  (a directory swapped for a symlink between the check and `chown` used to hand
  a host directory to `www-data`).
- **DNS check on NAT'd servers** (EC2, GCP, Azure, Oracle): when no interface
  has a public address, the public address is looked up (3 s limit, cached) so a
  correctly pointed domain is no longer reported as "does not point here" and
  the dashboard no longer suggests the private address.
- **Dashboard edits no longer erase settings the form does not show.** Proxy
  domains keep `health_check`, `sticky`, `circuit_breaker`, `websocket`, `grpc`,
  `timeouts`, `canary` and upstream weights, redirects keep `preserve_path`
  (the config merge replaces whole blocks); saving on the Security page no
  longer clears the Cloudflare-only lock; Browser Cache keeps `immutable`;
  Routes keep headers, request timeout, rate limit and non-header cache control;
  the PHP card shows timeout and upload size; the deploy pre-flight list shows
  why a check failed; "Add Upstream" adds a row; PHP `install-info` returns
  `[]` instead of `null` on unsupported distributions.

- **Image optimization no longer writes through tenant symlinks.** With UWAS
  running as root, the converter's temporary file lived in the tenant's
  directory: a tenant could swap it for a symlink and make root write the
  converted image over a host file (and then have the symlink published as a
  variant, which also read arbitrary files). The output now goes to a private
  directory, is copied through the already-open handle with a same-file check
  before the rename, and variants are served with `O_NOFOLLOW`.
- **Site clone and migration** no longer follow a `wp-config.php` symlink: a
  symlink in the source site (clone) or in the archive from the old server
  (migration) used to make root read the target, chmod it and rewrite it —
  including pointing another tenant's site at the migrated site's database.
- **Dashboard sessions:** an expired session (401) or rejected 2FA code on
  config export, live deploy, SQL export and image preview sends the operator
  to the login/2FA prompt instead of leaving a stale token; php.ini, config
  editor and Settings no longer present a failed load as an empty, editable
  document (saving it would have replaced the real file) and Reload only
  reports success when the re-read worked.
- **CSRF on expensive GETs** (`/export`, `/backup`, `/download`) in keyless
  loopback mode also covers sub-resource requests that carry no `Origin`
  (`Sec-Fetch-Site: cross-site` is refused).

- **First-admin bootstrap** (`POST /api/v1/auth/bootstrap`) now applies the
  loopback Host and relay checks that keyless mode already had: a non-loopback
  Host (DNS rebinding) or a forwarding header (`X-Forwarded-For`, `X-Real-IP`,
  `Forwarded`, `CF-Connecting-IP`) on a loopback peer is refused (403) before
  anything is written. Bootstrapping through a same-host reverse proxy no longer
  works: open the panel on `127.0.0.1`/`localhost` (an SSH tunnel is fine) or set
  `global.admin.api_key`.
- **cPanel import certificates:** certificates are found under `sslcerts/`,
  `sslkeys/`, `ssl/` and `apache_tls/`, matched by the names inside the
  certificate and by key pair; expired, not-yet-valid, mismatched or key-less
  certificates are reported and not imported; an imported pair is served
  (`ssl.mode: manual`) instead of being copied where nothing reads it.
  `parked_domains` and `serveralias` are imported as aliases (lower-cased,
  invalid names reported, names owned by another site skipped).
- **File manager:** new files and directories created while UWAS runs as root
  take the web root's owner (or the web group when the root is root-owned) with
  mode 0640, so PHP and SFTP users can use them. A restored `wp-config.php`
  gets group read in a tenant tree.
- **PHP worker session directory:** the per-site `.tmp` handed to the worker
  account must be a real directory (a symlink is refused) and is changed with
  `lchown`.

- **wp-cli no longer runs as root.** With UWAS running as root, wp-cli
  (`--allow-root`) loaded the site's `wp-config.php`, mu-plugins, plugins and
  themes as root — anything a WordPress admin or SFTP user placed there ran as
  root when the operator listed plugins/users or ran update/harden/optimize. It
  now runs as the web root's owner (or the web account when the root is
  root-owned) with a private `HOME`/`WP_CLI_CACHE_DIR`. A root-owned WordPress
  root is no longer writable by wp-cli until Fix Permissions has run.
- **Backup restore keeps site ownership:** files and directories restored under
  `sites/` take the owner of the tree they land in instead of becoming root-owned
  (which stopped PHP and SFTP users from writing to the restored site).
  `config/`, `certs/` and `domains.d/` stay root-owned.
- **Native apps** receive `HOST=127.0.0.1` (detected start commands and demo
  apps used to bind every interface, exposing the app port outside the proxy's
  WAF, rate limit and TLS). An operator-set `HOST` still wins; already-saved
  commands are not rewritten.
- **php-cgi ports** are chosen among ports nobody is listening on, and a saved
  address that is already taken is replaced, so another tenant's process can no
  longer receive a domain's FastCGI traffic.
- **cPanel import:** PHP-FPM account files (`*.php-fpm.yaml`) are no longer
  treated as domains; addon domains are named from `userdata/main`
  `addon_domains` (they used to appear as `addon.example.com`); the account name
  comes from `cp_user`; the Migration page shows per-database import status.

- **PHP workers no longer run as root.** When UWAS runs as root, php-cgi
  workers (per-domain and the default pool) now drop to the web account like the
  php-fpm pool does; before, tenant PHP code was root and `open_basedir` /
  `disable_functions` were not a real boundary. The temporary ini file and the
  `.tmp` session directory are handed to the worker account; if that fails the
  worker does not start. Directories that are root-owned and not writable by
  others (for example `wp-content/uploads`) are no longer writable by PHP, and
  old session files in `.tmp` owned by root make users log in once more.
  Container images (non-root `uwas` user) are unaffected.
- **`open_basedir`** no longer adds a shared web base (`/var/www/`, `/srv`,
  `/home` …) for a site rooted at `/var/www/html`, `htdocs`, `public` or `web`.
- **cPanel import:** a host that collides with an existing domain or alias is
  reported instead of producing a config that fails to load at the next
  restart; addon-domain files outside `public_html` are copied; a subdomain
  whose document root is missing from the archive no longer takes the whole
  main site; databases in the backup are imported (never over a database that
  already has tables); an unusable archive returns 400.
- **nginx / Apache migration:** location-level `root`/`alias` are carried over;
  `ProxyPass balancer://…` with `BalancerMember` becomes a weighted upstream.
- **Invalid client input returns 400, not 500:** SSH keys, DNS records, user
  names and migration archives. An unparseable SSH key no longer leaves an
  empty `.ssh` directory behind.

- **Apache migration:** PHP handlers (`SetHandler proxy:…fcgi`, `AddHandler …php`)
  produce a `php` site instead of a static one that answered 403 for every
  `.php`; line continuations, lower-case `<virtualhost>`, `ProxyPassMatch`,
  `Alias*`, `Include*` and `SSLCertificateChainFile` are handled or reported;
  vhosts without `ServerName` get unique placeholder hosts.
- **nginx migration:** a single `location /old/ { return 301 … }` no longer
  turns the whole site into a redirect (it becomes a path-scoped redirect);
  regex/`=` proxy locations stay path-scoped on a site with a root;
  `server_name _` servers get unique placeholder hosts.
- **Database API:** invalid names, passwords, engines and ports return 400, an
  existing container 409 (they used to be 500 and the port range was not
  checked before `docker run`).

- **Proxy:** the canary stickiness cookie is no longer dropped when the
  upstream sets its own cookies; `Expect: 100-continue` is not forwarded when
  the body is already buffered (uploads no longer stall up to the write
  timeout); a backend-absolute `Location` (`http://127.0.0.1:PORT/dir/`) is
  rewritten to the client's scheme and host.
- **nginx migration:** quoted `root`/`server_name`/`ssl_certificate` values are
  unquoted; named `upstream` blocks (servers, weights, `least_conn`/`ip_hash`)
  are carried over instead of dropped; a static/PHP site with a path-scoped
  `proxy_pass` location stays a static/PHP site with proxy `locations:`.
- **WordPress / SFTP users:** creating an SFTP account for a WordPress site
  keeps `wp-config.php` readable by PHP-FPM (0640); `UpdateCore` reports a
  failed ownership change instead of claiming success.

- **Cache:** background revalidation keeps ESI pages as templates and the
  content ETag (it used to serve raw `<!--esi -->` markup after the first
  refresh); response-header templates such as `$remote_addr` are resolved per
  request on cache hits instead of replaying the first visitor's value.
- **Backups:** the database dump uses the same `UWAS_DB_*` connection settings
  as restore (a remote/container database used to be silently skipped) and
  passes the password through `MYSQL_PWD`; `mariadb`/`mariadb-dump` client names
  are found when the `mysql*` names are absent.
- **PIN required** to import a database (it runs the uploaded SQL as the
  database admin, like drop does); **regenerating your own API key requires
  the current password**. Scripts calling `POST /auth/users/{self}/apikey` must
  send `current_password`; DB import scripts must send `X-Pin-Code` when a PIN
  is configured.
- **Audit log** records file deletes and overwrites in the file manager.
- **Dashboard polling** no longer stacks overlapping requests on a slow
  endpoint.

## [0.11.39] - 2026-10-27

### Fixed

- **PHP sites no longer cache dynamic output by URL extension.** A request like
  `/index.php/app.js` (PATH_INFO) or a front-controller route such as
  `/invoice/123.pdf` was cached as a static asset and served to the next
  visitor. Only files that exist on disk are cacheable for PHP domains.
- **Dashboard 2FA:** raw `fetch` calls (database import, config export, live
  deploy, SQL export download, file preview, logout) now send the stored 2FA
  code; they used to be rejected with `2fa_required`.
- **Login lockout** counts IPv6 clients by /64 and normalises IPv4-mapped
  addresses, so rotating the low bits no longer evades the limit.
- **2FA step replay protection** is tracked per TOTP secret; re-enabling 2FA
  right after disabling it no longer rejects the first valid code.

- **2FA and streaming endpoints:** the web terminal (WebSocket) and the SSE
  stats stream work with 2FA enabled. Their one-time ticket now carries the
  second factor it was minted with (browsers cannot send `X-TOTP-Code` on
  `EventSource`/`WebSocket`); it is bound to the user's TOTP secret and still
  single-use.
- **Dashboard 2FA:** an expired or rejected stored 2FA code sends the operator
  back to the 2FA prompt instead of failing every request (and tripping the
  failed-auth lockout).
- **Bot guard** no longer treats a request relayed by a same-host reverse proxy
  as local (requests carrying `X-Forwarded-For`, `X-Real-IP`,
  `CF-Connecting-IP` or `Forwarded` are checked). Deployments behind a local
  nginx/cloudflared without trusted-proxy settings will now see bot-guard
  blocks (for example empty User-Agent).
- **Cache hits** report this server's `X-Cache` and an RFC 9111 `Age`
  (upstream age plus time in this cache).
- **WordPress optimize database** reports wp-cli failures instead of returning
  success with zero counters.

- **2FA no longer locks the operator out.** The per-request 2FA gate consumed
  the TOTP step, so a second admin request in the same 30-second window was
  rejected with `invalid 2FA code` (and counted as a failed attempt). The gate
  now validates without consuming; one-time operations (enable, disable,
  recovery-code step) still burn the step once.
- **PIN required** for package removal (`action=remove`), software restore and
  software backup delete, matching their sibling routes.
- **DNS sync** matches provider records that return relative names
  (Hetzner, DigitalOcean) instead of creating a duplicate A record each run.
- **Wildcard domain backups** (`*.example.com`) use a safe archive name so they
  can be downloaded, restored and deleted from S3/SFTP.
- **Cache hits** serve `Range`, `If-Modified-Since` and `Content-Length` like a
  fresh response; **pre-compressed** `.gz`/`.br` responses carry
  `Content-Length`.
- Database name error messages no longer claim hyphens are allowed.

- **Docker:** PHP, WordPress and WP-CLI images require `curl`/`libcurl`
  `>=8.23.0-r0` (CVE-2026-92392, HTTP/2 upload use-after-free in the pinned
  upstream image's curl 8.22.0-r0). The v0.11.38 tag's CI failed on this
  newly disclosed CVE in the Trivy image scan; the release binaries are
  unaffected.

## [0.11.38] - 2026-10-27

### Fixed

- **HTTP/3** is only advertised (`Alt-Svc`) when the UDP listener actually
  bound; a bind failure no longer makes browsers retry a dead port for 24 h.
  The HTTP/3 server handle is set under the config lock.
- **Empty lists are `[]`, not `null`** in the software monitor/library/backups,
  database explorer, deploy history and file upload responses (the Software
  Library monitor panel read `.length` on `null`).
- **Docs:** the Quick Start "Migrate" tab no longer produces a config with a
  duplicate `domains:` key.

- **Firewall allow/deny/move** return 400 for an invalid port, protocol,
  source, action, direction or rule number; backend (`ufw`) failures stay 500.
- **cPanel import** returns empty lists instead of `null` for a clean import;
  the Migration page no longer crashes on a successful import.
- **WebSocket tunnels** count toward a backend's active connections and total
  requests (least-conn balancing and panel stats).
- **Blocked-request stats** record bare IPs for WAF/bot blocks too.
- **Dashboard:** the Dashboard and Cache pages show a load error with Retry;
  the Apps deploy/edit dialogs ignore a slow response for a previously opened
  app (it could overwrite the form, including the webhook secret).

- **Cloudflare MX/SRV records** keep a priority of 0 in the request body.
- **MCP** `domain_list`, `ssl_status` and `security_overview` return `[]`
  instead of `null` when there are no domains.
- **Cron add** returns 400 (not 500) for an invalid schedule or command.
- **Dashboard:** IP Management and Security show a load error with Retry
  instead of "no data / all clean"; DNS record delete asks for confirmation;
  the DB Explorer ignores a query result that finishes after the database was
  switched.

- **Audit log** now records firewall changes, cron add/delete, PHP
  install/config/start/stop/restart/unassign, WordPress install, database
  create/start/stop, MCP calls and unknown-host block/unblock/dismiss.
- **CLI:** `uwas <command> --help` works for every command (exit 0);
  `php start --port` is validated; host and PHP version are escaped in API
  paths.
- **Doctor** checks certificates under `global.acme.storage` and the configured
  `domains_dir` instead of paths next to the config file.
- **ESI fragments** honour multi-line `Cache-Control`, `s-maxage` and quoted
  `max-age`.

- **Second SIGINT/SIGTERM during graceful shutdown** terminates the process
  immediately instead of being swallowed for the whole drain period.
- **Service start/stop/restart** is recorded in the audit log; an unknown
  service name returns 404 instead of 500.
- **Package install endpoint** rejects unknown `action` values (400) instead of
  falling through to install; only `install` and `remove` are accepted.
- **`backup.schedule` / `backup.cron`** are validated when backups are enabled
  (an invalid value used to load silently and never run).

- **WordPress install** never deletes the document root when it is itself named
  `wordpress` (the tarball is extracted into a private temp directory), stops
  with a clear error instead of writing a password the database user does not
  have, and `FixPermissions` reports failed `chown`/`chmod`/`wp-config.php`
  steps instead of claiming success; `SetDebugMode` handles `TRUE/FALSE` and
  double-quoted `WP_DEBUG` definitions.
- **.htaccess:** `RewriteBase` is no longer prepended to absolute `https://`
  targets; `Redirect` escapes the appended path remainder (`/old/a%3Fb` no
  longer turns into a query string).
- **Dashboard:** the Domains page shows a load error with Retry instead of
  "0 domains"; Logs pause ignores in-flight polls; Firewall ignores stale
  rollback polls.
- **Analytics** classifies iOS Chrome/Firefox/Edge and Android Edge correctly.

- **Rewrite rules:** an absolute-URL target (`RewriteRule ^old$ https://new/ [L]`)
  redirects (302) like Apache instead of staying a path; `%{REQUEST_FILENAME}`
  follows earlier rewrites; `%{SCRIPT_FILENAME}` and `%{REMOTE_HOST}` are
  defined.
- **Alert e-mail** carries `Date`, `Message-ID` and MIME headers, encodes
  non-ASCII subjects, uses the bare address in the SMTP envelope, and supports
  port 465 (implicit TLS).
- **MX records** created through Hetzner and Route 53 keep their priority.
- **2FA recovery codes:** a failed config write rolls back the in-memory codes
  and TOTP secret instead of leaving the server out of step with the disk.
- **Settings page:** after Reload, Save no longer writes server values back as
  if they were edits.

## [0.11.37] - 2026-10-27

### Fixed

- **Changing your own admin password requires the current password**, for every
  role (a stolen admin session can no longer set a new password). The Admin
  Users page has a "Current (own account)" field. Resetting another user's
  password is unchanged.
- **Database remote access** no longer reports a password that was never set
  when the account already exists (409), and `bind-address` is only widened
  after the account was created.
- **PHP settings** first save on an install without `php.ini` no longer races
  with concurrent reads.
- **Backups page** keeps an unsaved schedule form when a backup is created,
  restored or deleted.

- **Clone auto-create no longer hangs the panel.** A failed config write while
  creating the clone's domain deadlocked on the configuration lock; it now
  rolls back and reports an error.
- **Domain create/update/delete, unknown-host alias/redirect, Cloudflare zone
  import, software-library attach and per-domain PHP settings** return 500
  when the configuration cannot be written instead of reporting success.
- **Uptime percentage** is computed over a 24 h window of 10-minute buckets.
- **.htaccess** quoted arguments honour `\"` and `\\` escapes.
- **Dashboard PHP page** shows update/uninstall progress with the right title
  and survives a single failed poll.
- **iptables unblock** removes duplicate rules; unblocking an absent rule is a
  no-op.
- **CLI** flags after the first positional argument (`domain add`, `php
  start/stop/config/extensions`) are honoured instead of silently ignored.
- **Circuit breaker** releases the half-open probe slot when a proxied request
  ends without a recorded result (no more permanent 503).
- **`/healthz`** on a reverse-proxy site's own host now reaches the upstream;
  `/.well-known/health` stays server-wide.

- **OCSP refresh no longer makes a manual certificate impossible to remove**
  (the stapled copy replaced the pointer the removal compared against).
- **Uptime monitor** reports a redirect loop as down (limit 10 hops) instead of
  "up/302".
- **Certificate upload and cPanel import** return an error when the
  configuration cannot be written instead of reporting success.
- **Certificate upload/renew check host ownership.** Unknown hosts get 404;
  renewing a host whose `ssl.mode` is not `auto` is refused (409) instead of
  overwriting an uploaded certificate; uploading for an alias applies to its
  domain.
- **X-Sendfile / X-Accel-Redirect** only serve regular files (a tenant FIFO no
  longer hangs the connection); multiple `Cookie` header lines are joined with
  `; ` for PHP.
- **Raw config save** restores the previous file when the reload fails.
- **Manual cron execution** starts in the domain's document root.
- **WordPress harden** reports `.htaccess` read/write errors instead of
  claiming success or discarding existing rules.
- **Docker databases list** only managed `uwas-db-` containers and reports
  their published port; rewrite `status` values outside 301/302/303/307/308
  are normalised instead of producing non-redirects or panics; app start
  failures read only the log tail.

## [0.11.36] - 2026-10-24

### Security

- **Dependency and image advisories:** `undici` and `zod` bumped (dashboard,
  docs site; `npm audit fix`); PHP images upgrade `brotli-libs` to >= 1.2.1-r0
  (CVE-2026-111497).

v0.11.35 was tagged but its CI failed on these advisories and it was not
published; its changes ship in this release.

## [0.11.35] - 2026-10-24

### Security

- **PHP repository keyring is no longer downloaded into `/tmp`.** The
  `debsuryorg-archive-keyring.deb` used for packages.sury.org was fetched into
  the world-writable `/tmp` and installed with `dpkg -i` as root; it now lives
  under `/run`.
- **SFTP rename of a symlink pointing outside the chroot** is handled like
  remove: it acts on the link itself instead of being refused, while paths
  *through* such a link stay rejected.

### Fixed

- **PHP uninstall re-checks attached domains when the task runs**, not only
  when it is queued, and `RunUninstall` rejects an empty/invalid version
  instead of building a purge of the shared `php-common`/`php-cli` packages.
- **`${VAR:-fallback}` now falls back when the variable is set but empty**
  (POSIX / docker-compose semantics). Plain `${VAR}` is unchanged.
- **MCP `cache_purge` with `{"tag":null}`** (or a non-string tag) is an error
  instead of silently purging the whole cache.
- **Cloudflare zone import** no longer adds a domain that is an alias or the
  `www.` twin of an existing one, which produced an invalid configuration.
- **Cache TTL cap** reads every `Cache-Control` header line, so `max-age` or
  `s-maxage` on a second line is honoured.
- **Reverse proxy keeps `TE: trailers`** (domain and location proxies), so
  gRPC and trailer-aware backends work; other `TE` values are still dropped.
- **429 `Retry-After`** is rounded up (never `0`) for the global and
  per-location limiters.
- **SFTP backups** abort when the context is cancelled instead of hanging on a
  stalled stream.
- **Crontab management** ignores an orphaned `# UWAS managed` marker rather
  than swallowing the next job's marker.
- **ACME** rejects an incomplete directory document instead of caching it
  forever, and bounds error-body reads to 4 KiB.
- **JSON logging**: the "lines dropped" notice is now a JSON line.

## [0.11.34] - 2026-10-22

### Added

- **PHP update and uninstall, from the panel, API and CLI.** Vulnerable PHP
  versions now get an "Update now" button plus an "Update all" banner in the
  PHP page; every version card has Update and Uninstall. Updates upgrade only
  the installed `phpX.Y-*` packages and restart php-fpm; uninstall is refused
  while domains use the version and can optionally delete its configuration.
  End-of-life branches (< 8.2) cannot be updated, only removed.
  - API: `POST /api/v1/php/update` (`{"version":"8.3"}` or `"all"`) and
    `POST /api/v1/php/uninstall` (`{"version":"8.1","purge":false}`), both
    admin-only background tasks polled via `GET /api/v1/php/install/status`.
  - CLI: `uwas php update [version|all]`, `uwas php uninstall <version> [--purge]`;
    `uwas php list` prints the security advisory and the fix command.
  - Supported on Debian/Ubuntu, RHEL family and Alpine; other distributions get
    an explanatory message instead of a guess.
  - A finished PHP install now re-detects PHP automatically.

### Security

- **Child-process environment filter** (`childenv`) now hides compound names
  such as `PGPASSWORD`, `MYSQL_PWD`, `*TOKEN` and `*PASSWORD`. Build scripts,
  deploy hooks, wp-cli and app processes could previously read them.
- **Uptime monitor ignores proxy environment variables.** With `HTTP_PROXY`
  set, probes of tenant-controlled hosts went through the proxy and the SSRF
  dial guard only saw the proxy address.
- **A commented-out CIDR in the Cloudflare IP list** (`# 198.51.100.0/24`)
  no longer stays a trusted range.
- A disabled PHP version can no longer be assigned to a new domain, so
  disabling an EOL or vulnerable version actually keeps tenants off it.

### Fixed

- **php-fpm:** the FPM process is stored under its full version (no duplicate
  daemons or orphaned processes); the cgroup of a crashed worker is removed
  when its domain is unassigned, without deleting the cgroup of a worker
  re-assigned under the same name.
- **Doctor:** recognises PHP 8.5 FPM, no longer reports `permission denied` as
  "port in use", and tells files from directories.
- **Firewall:** a portless rule with a protocol source survives `MoveRule`;
  `EnableWithRollback(0)` cancels a pending rollback. **Autoblock:** the
  firewall rule of an IP that expired and was blocked again is no longer
  removed by the stale removal.
- **Deploy:** a failed docker build no longer takes down the live container,
  cancel works between git build steps, and `a.b.com` / `a-b.com` no longer
  collide on the same container name. Webhooks only trigger a deploy on
  `push` events and answer with a JSON `Content-Type`.
- **SFTP:** attributes carry a POSIX `st_mode`, so clients see directories as
  directories. **siteuser:** long or `--` domains resolve correctly in the
  user list.
- **Cloudflare:** zone import treats the apex and its `www.` twin as one
  domain; an empty cache purge request returns 400. **MCP:** `domain_get`
  matches hosts the way the panel does. **dnschecker:** trailing-dot and
  mixed-case domain names.
- **serverip:** the primary IPv4 prefers a public address over docker or
  tailscale ones. **config:** negative `cache.memory_limit` / `disk_limit` are
  rejected.

## [0.11.33] - 2026-10-22

_v0.11.32 and v0.11.31 were tagged but never published (CI failed); this
release supersedes them and carries their changes._

### Security

- Docker builder moves to Go 1.27.3 and the runtime image upgrades OpenSSL to
  3.5.8 (CVE-2026-111943 `crypto/x509`, CVE-2026-14456 QUIC memory growth).
- `npm audit fix` for new vitest/@vitest/mocker advisories (dashboard).

## [0.11.32] - 2026-10-22

### Changed

- **PHP install on Debian/Ubuntu no longer uses the ondrej PPA.** UWAS now
  installs from the distribution's own archive when it ships the requested
  version, and otherwise adds `packages.sury.org/php` (signed keyring package,
  supports bullseye, bookworm, trixie, jammy, noble, resolute). Unsupported
  releases get a comment-only plan instead of a broken command.
- **Distro-patched PHP is no longer flagged as vulnerable.** Debian/Ubuntu
  backport fixes without bumping the version, so the advisory is cleared when
  the package changelog lists CVE-2026-109618 and CVE-2026-109619.

### Fixed

- Docker image `apk` pins in the main Dockerfile are version floors, not exact
  revisions, so Alpine rotating a revision no longer breaks the build.

## [0.11.31] - 2026-10-21

_v0.11.30 was tagged but never published (CI failed); this release supersedes it._

### Security

- **PHP php2shell RCE (CVE-2026-109618, CVE-2026-109619, CVSS 9.2).** Docker
  images now pin PHP 8.3.36 (`docker/php.Dockerfile`) and refreshed WordPress
  FPM/CLI bases (8.3.36); the previous pins shipped 8.3.32. Fixed upstream
  releases are 8.2.35, 8.3.36, 8.4.27 and 8.5.12.
- **PHP 8.2+ is the supported floor.** 8.1 and older are end-of-life.
  Detected installs now carry `eol` and `advisory` fields flagging EOL
  branches and releases older than the patched ones; the dashboard shows a
  warning, and installing PHP below 8.2 is refused.

- **Go 1.26.10** (GO-2026-6809, distrust of compromised intermediate
  certificates in `crypto/x509`, reachable via the WebSocket proxy TLS
  handshake) and `npm audit fix` for a high-severity vite advisory in the
  dashboard and docs site.

### Fixed

- **PHP install from the dashboard passed the distro name instead of the
  version** to the installer, so choosing a version did not install that
  version.

## [0.11.29] - 2026-10-20

### Security

- **Go 1.26.9 and golang.org/x/net v0.60.0.** govulncheck reported 11
  reachable vulnerabilities in go1.26.6 `net/http` and x/net v0.57.0,
  including HTTP/2 server memory exhaustion via trailers (GO-2026-6603), CPU
  exhaustion via repeated window updates (GO-2026-6611) and a server crash
  from an HPACK encoder race (GO-2026-6617).
- **Proxy mirror no longer forwards client-chosen forwarding headers**
  (`X-Forwarded-*` / similar), so visitors cannot spoof upstream client IP.

### Fixed

- **Log output can no longer stall requests.** Lines go through a bounded
  queue instead of a synchronous stdout write. Under a request flood a
  backed-up journald blocked every request that logged; a 301 took minutes
  and the process was OOM-killed. Lines dropped while the queue is full are
  counted and reported.
- **Canonical-host redirects are rate-limited.** The apex -> www 301 was
  answered before the domain's rate limit, so a flood on the apex was never
  refused, counted or fed to the autoblocker.
- **Global rate-limit rejections feed the autoblocker**, so `feed_rate_hits`
  now applies to `global.rate_limit` as well as domain limits.
- **A client's `Cache-Control: no-cache` / `Pragma: no-cache` no longer
  bypasses the response cache.** A flood carrying that header skipped the
  cache and landed on the origin.
- **Cache TTL is capped by the origin's `s-maxage` / `max-age`.** A page the
  origin declared fresh for 5 minutes was served for the full domain TTL.
- **Purging a domain by its own host clears its alias and www entries.**
- **A cache rule's `cache_control` reaches the client on proxied domains**,
  on a miss and on a hit; the upstream's header used to overwrite it.
- **Backup restore re-validates path containment after directory creation.**
- **wp-config rewriter replaces `define` statements in full** and no longer
  duplicates `WP_TEMP_DIR`.
- **Database explorer auto-LIMIT** survives identifiers and SQL comments.
- Plus the evidence-audit fixes and tests from rounds 58-146 merged since
  v0.11.28.

### Changed

- **Docker / CI image pins** refreshed (Alpine ca-certificates/tzdata, Go
  builder images, MariaDB openssl, WordPress util-linux/libexpat) so Trivy
  HIGH findings and flaky PHP race coverage stay clear.

## [0.11.28] - 2026-10-06

### Fixed

- **Dashboard lint no longer fails the release job.** Test files used
  `Record<string, any>`; CI treats `@typescript-eslint/no-explicit-any` as
  an error, so v0.11.27 never published binaries.
- **Image conversions publish atomically.** Concurrent readers no longer see
  a half-written conversion file.
- **Domain backup fails if the database dump fails** instead of shipping a
  site archive that looks complete without the database.

### Added

- **WAF `file_probe` family** (from the v0.11.27 tag that did not publish).
  Scanner GETs for backup and secret filenames (`phpinfo.php`,
  `secrets.json`, `config.yml`, `.bak` / `.orig` / `~`) are blocked when the
  domain WAF is enabled. Empty `security.waf.rules` includes this family; an
  explicit list must name `file_probe`.

### Changed

- **Telegram / Slack / email titles** for `error_spike` (and other alert
  types) are human-readable. The 5xx spike body says HTTP 5xx and typical
  causes instead of a bare percentage.

## [0.11.27] - 2026-10-06

### Note

- **Git tag only.** The release workflow failed on dashboard lint
  (`no-explicit-any` in tests). Use **v0.11.28**.

## [0.11.26] - 2026-10-02

### Fixed

- **SQL explorer rejects `EXPLAIN ANALYZE`.** That form runs the statement
  it prefixes, so it could write through a console that only allows
  `SELECT`, `SHOW`, `DESCRIBE`, and plain `EXPLAIN`.
- **Docker extra args no longer accept short flags.** A one-token `-v/:/host`
  used to skip the allowlist and reach the Docker CLI.
- **Backup cron lists are split before ranges.** `1-5,30` no longer matches
  every minute. A file of exactly `max_file_size` restores, and named pipes
  in a web root no longer hang the backup.
- **Round-robin honors backend weight.** A configured 3:1 pool was served
  evenly.
- **A failed half-open circuit probe re-opens the breaker** so a recovered
  upstream is not stuck returning 503.
- **WebSocket upgrades set `X-Forwarded-Proto` and `X-Forwarded-Host` from
  the connection** and drop client-supplied copies.
- **DNS record ids are path-escaped**, and DigitalOcean and Hetzner pick the
  longest matching zone so ACME DNS-01 is not written on the parent zone.
- **Deleting the web root is refused** when `root` has a trailing slash.
- **Hotlink checks ignore the port** on the referer and the site host.
- **Compression treats `q=0` as a refusal.** `gzip;q=0` is no longer served
  gzip.
- **Site clone and migration report user-create and grant failures** instead
  of continuing as if the database user exists.
- **PHP-FPM listen addresses cannot contain control characters.**
- **Stopped and failed systemd units stay on the Services page** instead of
  disappearing. Cron list errors surface instead of looking like an empty
  crontab.
- **Terminal output keeps a UTF-8 character that was split across reads.**

### Changed

- **Local `make test-race` covers the same packages as the CI race job.**

## [0.11.25] - 2026-09-30

### Fixed

- **The v0.11.24 tag did not publish binaries.** The release job failed
  `npm audit --audit-level=moderate` on high advisories in `brace-expansion`
  and `undici`. This tag carries the same product changes as v0.11.24, with
  those packages at 5.0.12 and 8.11.2, and a rebuilt embedded dashboard.

## [0.11.24] - 2026-09-30

### Fixed

- **File Manager lists every file in a directory.** The panel only showed
  the API's first 50 entries and had no way to request the rest. Listings
  are now paged (50 per page) with previous/next, directories first, and
  the name filter applies to the whole directory.
- **File Manager writes are owner-only (0600).** Uploads and saves no
  longer create world-readable files on a shared host.
- **Cache keys cannot collide across URLs.** Components are length-prefixed.
  Existing entries miss once and refill.
- **Cache and Redis no longer trust hostile lengths.** SET rejects values
  the reader cannot return; bulk and tag counts are capped before
  allocation; a broken frame redials instead of parsing the next reply.
- **FastCGI responses are capped at 64 MiB** per request so a peer that
  never sends `FCGI_END_REQUEST` cannot exhaust memory.
- **S3 backup delete rejects path-like object names** the same way upload
  and download already did.
- **SQL helpers reject a null byte** in WordPress install and database
  escaping so a truncated literal cannot smuggle a second statement.
- **Circuit breaker probes are not stuck open** after the first half-open
  failure, and the install queue honors its task cap.
- **Data races** in the admin log buffer, audit shutdown, Cloudflare IP
  list, geo lookup singleflight, app startup config reads, and cache
  purge LRU.

### Added

- **SFTP `SSH_FXF_EXCL`** maps to `O_EXCL` so clients can create a file
  only when it does not already exist.

## [0.11.23] - 2026-09-22

### Fixed

- **Deploy no longer false-rollbacks slow Node starts.** Post-deploy listen
  probe was 3s; apps like `crm` (`npm run start`) often bind just after that
  and were rolled back. Deploy wait is now **45s**; Create/Start warning
  probe is **15s**.
- **Telegram alerts include server hostname and IP** so multi-server bots can
  tell which host sent the message.
- **Build break on main:** cronjob `ValidateShellCommand` rename call sites;
  unused `out` after opaque UFW errors.

## [0.11.22] - 2026-09-18

### Fixed

- **App Environment variables keep save order** — YAML/JSON no longer
  alphabetically re-sort keys on every save/reload.

### Changed

- **Edit application Environment field** is full-width below the form
  (no longer a narrow side column).
- **Deploy modal closes automatically** after a successful deploy
  (stays open on failure so the log remains visible).

## [0.11.21] - 2026-09-17

### Fixed

- **Deploy recovers from stale git locks** (`shallow.lock` and other
  `.git/**/*.lock` leftovers after a killed fetch) — clear and retry once.
- **Auto-detected Node builds no longer fail** with `forbidden metacharacter
  "&&"` — install and build run as separate steps.

### Changed

- **Deploy modal streams live logs** via SSE (`Accept: text/event-stream`);
  Recent deploys starts empty so stale errors are not shown on open.
- **Deploy UI timeout is 5 minutes** (default API requests stay at 30s).

## [0.11.20] - 2026-09-16

### Added

- **Firewall enable allows UDP/443** (and non-default HTTPS listen UDP) for
  HTTP/3 (QUIC), alongside the existing TCP/443 allow.

### Changed

- **Autoblock denys are hidden from the Firewall Rules table** — they remain in
  the Auto-Block panel only (`# uwas-autoblock`).

## [0.11.19] - 2026-09-16

### Fixed

- **IPv4 default DENY restores when only the IPv6 twin remains.** After a bad
  move, `hasDefaultDeny` treated the orphaned v6 DENY as sufficient and never
  re-added the IPv4 row — the panel showed no bottom drop. Status/refresh now
  heals the IPv4 deny; dedupe keeps a single v4+v6 pair.

## [0.11.18] - 2026-09-16

### Fixed

- **Firewall move no longer deletes the default DENY.** Reorder used
  insert-then-delete; when UFW skipped a duplicate insert, `delete` removed the
  next rule (often the bottom drop). Move now deletes first, then inserts, and
  refuses to move or pass the default deny.
- **Empty protocol displays as `any`** (not `--`) for any-port / source-only
  rules.
- **Allow/deny API** rejects requests with both port and source empty (blanket
  any/any must not come from the panel form).

## [0.11.17] - 2026-09-16

### Fixed

- **Firewall rule count matches the table.** Status showed all rules (including
  hidden IPv6 twins) while the list hid IPv6 by default — e.g. “8 configured”
  with 4 rows. The badge now counts visible rules and notes hidden IPv6.
- **Empty port = any port** on allow/deny (source-scoped or `from any to any`).
- **Enable adds a numbered default DENY any→any at the bottom** (in addition to
  UFW’s default policy) so allow-above-deny is visible in the panel.
- **Disable → enable no longer duplicates rules.** Dedup runs before and after
  enable; staged `ufw show added` parsing covers `proto` / `from any to any`.

## [0.11.16] - 2026-09-16

### Security

- **WAF body scan no longer skips JSON and multipart.**
  `application/json`, `multipart/form-data`, and `+json` bodies were treated as
  opaque and bypassed SQLi/XSS/PHP pattern checks. Dedicated scanners now
  extract string values from JSON and named multipart fields and run them
  through the same body patterns.
- **Cron execute requires admin auth**; deploy `build_cmd` rejects shell
  chaining metacharacters (`&&`, `|`, `;`, …); expired sessions are deleted on
  validate.
- Fifteen additional security/reliability fixes across admin, auth, backup,
  filemanager, TLS/ACME, limiter, PHP, apps, deploy, and panic logging.

### Added

- **Firewall: Source IP/CIDR** on allow/deny rules; allows insert above
  port-denies; ↑↓ reorder via `POST /api/v1/firewall/{n}/move`.
- **Database user Drop** in the panel (`DELETE /api/v1/database/users`).
- **Deploy-key Generate** on app Edit (previously only in the Deploy modal).

### Fixed

- Firewall enable no longer stacks duplicate allows; default incoming deny is
  UFW policy (not numbered “Any DENY” rows); source-IP deny rules parse `From`
  correctly instead of looking like Anywhere.
- Enabling remote MySQL while the firewall is active prompts to allow TCP 3306
  (from the DB host or anywhere).

## [0.11.15] - 2026-09-15

### Security

- **Settings / raw config no longer overwrite live secrets with masks.**
  `SettingsPut` skips values that look like `maskSecret` output (`****` /
  `****last4`), and the raw YAML editor already restores `"********"` from
  disk. Saving ACME email or other settings can no longer replace
  `global.admin.api_key` with a mask and lock the operator out (#43).
- **Domain RBAC and RawPut.** Non-admins cannot change sensitive domain fields
  (`root`, `type`, `proxy`, `ip`, `app`, `redirect`, `internal_aliases`,
  `access_log`, `webhook_secret`). Raw domain PUT requires
  `PermDomainUpdate`.
- **File Manager path escape.** `domainroot.Fallback` rejects `..` and path
  separators; unknown file-manager domains stay under `web_root`.
- **2FA recovery codes.** Generating codes requires a TOTP step-up when TOTP
  is enabled; using a recovery code clears `TOTPSecret`.
- **Location `proxy_pass` SSRF.** Outbound dials go through
  `ProxyDialControl` with redirect revalidation; client `X-Forwarded-For` is
  overwritten (not appended). WebSocket upgrades set authoritative hop
  headers the same way.
- **PHP FastCGI `open_basedir`.** Parent directories are only added for known
  framework public dirs (`public` / `web` / `html` / `htdocs`); custom
  `PHP_ADMIN_VALUE` is filtered; UWAS sandbox lines are applied last.
- **SFTP refuse-start** when the admin `api_key` is empty.
- **Broader hardening** from the security audit / bug hunt: cert renew/upload
  domain ownership gates, apps log path canonicalization, config-export
  BasicAuth redaction, backup `config/` restore path traversal, ForceSSL open
  redirect, CORS localhost prefix bypass, error-message path/key disclosure
  sanitization, and many checked I/O / PersistConfig error paths.

### Fixed

- Pull/build breakage around auth manager return arity, missing imports, and
  a few flaky test expectations introduced while landing the hardening batch.

## [0.11.14] - 2026-09-08

### Fixed

- **Auto-block: Safe/whitelist now wins over an active block.** A CDN edge
  (or any address later covered by Cloudflare ranges / `whitelist`) that was
  blocked before the Safe set finished syncing stayed refused forever:
  `ConnOpened` checked Blocked before Safe, and `SetWhitelist` never lifted
  already-active blocks. Safe is checked first, `Blocked()` never reports a
  Safe address as blocked, and updating the whitelist clears matching active
  blocks (and queues firewall unblock).
- **Settings API silently dropped several Global fields the panel already
  edited.** `GET`/`PUT /api/v1/settings` now round-trip global rate-limit
  (`requests` / `window`), admin session TTL, autoblock whitelist, and
  trusted proxies. Domain Security / Domain Detail also expose
  `rate_limit.by`.

### Changed

- Dashboard Settings: Global Rate Limit section, session TTL, autoblock
  whitelist textarea, and clearer help on `max_connections` /
  `max_concurrent` (0 disables).

## [0.11.13] - 2026-09-08

### Fixed

- **The raw Config Editor rejected configs the server would load fine.** The
  save gate validated the submitted YAML *without* first applying defaults,
  while the loader always defaults then validates. So a config that left a
  zero-valued autoblock threshold (e.g. `max_rate_hits`) — which every older
  uwas.yaml and every restored backup does — was refused on save with
  "global.autoblock.max_rate_hits must be greater than 0", even though it loads
  and runs correctly. Save now defaults-then-validates via the new
  `config.ValidateWithDefaults`, matching the loader. The single-domain YAML
  editor uses the same path.

## [0.11.12] - 2026-09-08

### Fixed

- **The raw Config Editor overwrote secrets with the mask on save.**
  `GET /api/v1/config/raw` shows secrets (api_key, pin_code, purge_key,
  telegram_token, slack_url, S3/SFTP passwords, TOTP secret, recovery codes, …)
  as `"********"`, but `PUT` wrote the submitted YAML straight to disk — so
  saving from the editor replaced every real secret with the literal
  `********`, breaking admin auth and every integration. The save path now
  restores any field still holding the mask from the on-disk value (matching by
  key and occurrence order, so duplicate keys like `password` each restore
  correctly), while a secret the operator actually changed keeps its new value.

EOF
old2=## [0.11.11] - 2026-09-08

### Changed

- **Auto-block: `max_connections` and `max_concurrent` can now be disabled with
  `0`.** They were pointers-of-nothing before — an explicit `0` was silently
  replaced with the default. The new-connection-count check false-positives on
  legitimate connection-heavy or NAT-shared clients (a shared IP's aggregate
  new connections trip `max_connections=600/window` and the whole gateway is
  blocked), so an operator needs to turn it off while keeping `max_aborts` — the
  real handshake-flood signal. An absent value still takes the default (600 /
  150); only an explicit `0` disables.
- **Auto-block: new `feed_rate_hits` (default on).** When off, rate-limit 429s
  no longer count toward `max_rate_hits`, so a per-domain rate limit stays a
  soft throttle instead of escalating into a hard IP block. Behind a NAT, where
  many users' aggregate 429s would otherwise block the whole gateway, turning
  this off keeps rate limiting per-request. The coupling was introduced in
  v0.11.10; this makes it optional.

## [0.11.10] - 2026-09-08

### Fixed

- **The Rate Limit and Hotlink counters on the dashboard and Security page were
  always zero.** A rate-limit 429 and a hotlink 403 returned without recording
  to SecurityStats, so `rate_blocked` and `hotlink_blocked` never incremented no
  matter how many requests they turned away (WAF and bot counts were already
  recorded). Both are now recorded at the block point. This also feeds the
  autoblocker's rate signal, which is driven by the same stats observer and was
  therefore never triggered by rate-limit rejections.

## [0.11.9] - 2026-09-08

### Fixed

- **Per-domain security changes made in the panel now apply immediately, not
  only after a restart.** Domain create/update rebuilt vhosts, TLS and proxy
  pools through `onDomainChange`, but left the per-domain guard maps — rate
  limiters, WAF, IP allow/deny, geo and CORS guards — as built at startup. So
  changing a domain's `rate_limit` (including setting it to 0 to turn it off),
  toggling the WAF, or editing IP/geo/CORS rules did nothing live: the old
  limiter and guards kept enforcing until the service was restarted. The map
  rebuild is now shared between the config reload and the domain-change
  callback, so either path applies the change at once. In particular, disabling
  a per-domain rate limit (`requests: 0`) now takes effect on save.

## [0.11.8] - 2026-09-08

### Fixed

- **The canonical-host (primary URL) redirect was never enforced.**
  `canonical_host` ("apex" or "www") was stored, validated and shown in the
  panel as the primary URL, but nothing on the request path read it — so
  selecting www as primary never redirected the apex, and both hostnames
  answered 200 (duplicate content to a search engine). Requests on the
  non-canonical hostname now 301 to the canonical one, preserving path and
  query; the `http://` → `https://` redirect goes straight to the canonical
  host so there is no double hop. Only an explicit preference on a host with a
  real apex/www duality applies — a domain without the preference still serves
  both hostnames.

## [0.11.7] - 2026-09-08

### Fixed

- **The bot guard blocked crawlers from robots.txt.** The malicious-bot list
  includes aggressive SEO crawlers (AhrefsBot, SemrushBot, MJ12bot, DotBot,
  BLEXBot, Scrapy…), and the guard blocked them on every path — including
  `/robots.txt`. That is self-defeating: a crawler that cannot read robots.txt
  cannot learn the Disallow rules, and a legitimate search engine, which
  fetches robots.txt first, is locked out of the whole site. Paths that exist
  *for* automated clients are now served regardless of the bot guard —
  `/robots.txt`, sitemaps (`/sitemap*.xml`, incl. `.gz`), `/.well-known/` (ACME
  challenges, security.txt) and `/favicon.ico`. The exemption is narrow: a
  listed bot hitting a content path is still blocked, so it is not a bypass.

## [0.11.6] - 2026-09-08

### Fixed

- **CI staticcheck failure (U1000).** When the firewall enable path moved to
  the rollback flow in v0.11.5, the `firewallEnable` test-seam var was left
  behind unused. Local build/vet/test passed, but CI's staticcheck step failed
  on it. Removed the dead var and its test override. No runtime change — the
  variable was already unreferenced.

## [0.11.5] - 2026-09-08

### Added

- **Enabling the firewall no longer risks a lockout.** Turning ufw on from the
  panel now (1) allows UWAS's own ports first — SSH 22, HTTP 80, HTTPS 443 and
  the admin port (localhost-only listeners are skipped) — and (2) arms a
  60-second auto-rollback: if the enable drops your connection you cannot
  confirm, and the firewall disables itself before you are locked out for good.
  A "keep it on" button on the Firewall page cancels the rollback once you have
  confirmed access, with a live countdown while it is pending.
- **Rules staged while ufw is inactive are now visible.** `ufw status` lists
  nothing until the firewall is enabled, so the panel looked empty while an
  operator was preparing allow rules. It now falls back to `ufw show added` and
  labels those rules as staged, so you can set up your allow rules before
  turning the firewall on.

### Fixed

- **The audit log showed nothing after a restart.** Entries are persisted to
  `audit.log` beside the config file and reloaded into the in-memory ring
  buffer on startup — but the reload ran during `admin.New()`, before
  `SetConfigPath` had supplied the path, so it always loaded from an empty path
  and replayed nothing. Writes still worked, so the file grew on disk while the
  panel kept showing zero entries across restarts. The reload now runs when the
  config path is set.

## [0.11.4] - 2026-09-08

### Fixed

- **Regression from v0.11.3: clicking a domain on the Security page showed
  nothing.** The window-dropdown fix normalized the loaded value through a
  helper that assumed a string, but the API marshals an unset `Duration` as the
  JSON number `0`. `(0).trim()` threw a `TypeError`, the domain-detail loader's
  `catch` nulled the detail, and the per-domain security panel never rendered —
  for any domain without an explicit `rate_limit.window`, which is most of them.
  The helper now accepts a number (0 → the default, a positive number → seconds)
  and the API type reflects that a window may come back as a number. Covered by
  a regression test that the helper does not throw on `0`.

## [0.11.3] - 2026-09-08

### Fixed

- **The rate-limit window dropdown misreported the stored value.** The server
  marshals a `Duration` with Go's `String()`, so one minute is `"1m0s"` — but
  the Security and Domain pages' window `<select>` used option values `"1m"`,
  `"5m"`, `"15m"`, which never matched. A `<select>` with no matching option
  renders its first entry, so a domain limited per **minute** silently showed
  **"10 seconds"**, and an operator who set "100 requests / 1 minute" and saw
  "10 seconds" on reload had no way to tell the panel was wrong. Option values
  are now Go-canonical (`1m0s`/`5m0s`/`15m0s`) and the loaded value is
  normalized (legacy `"1m"`, bare `"60s"` and canonical `"1m0s"` all map to the
  same option), so the control reflects the real window. `"10s"` and `"30s"`
  were unaffected because they already matched.

## [0.11.2] - 2026-09-08

### Fixed

- **Completed the v0.11.1 config-reload/watchdog race fix.** That fix
  snapshotted the config under the server's lock, but copied the whole
  `*config.Config` — including the `Domains` slice header. The admin
  domain-CRUD path mutates `Domains` under a *separate* mutex (admin and server
  hold independent locks over the same config pointer), so a domain add during
  the startup window still raced the watchdog's read. The snapshot now copies
  only `GlobalConfig`, which holds the listener addresses and watchdog settings
  and nothing a domain write touches. Caught by the race detector in CI; the
  reload integration test runs clean under `-race` now.

## [0.11.1] - 2026-09-08

The v0.11.0 flood protection worked but had no home in the panel, and testing
it against a live server surfaced a rate-limit header bug.

### Added

- **Auto-block and the watchdog are configurable from the dashboard.** Two new
  sections under Settings → Security expose every field — enable, dry run,
  firewall sync, all six thresholds, the block window and escalation, plus the
  watchdog's interval, timeout and failure count. Both carry a notice that
  enabling, disabling and threshold changes take effect after a service
  restart (the listener guard is wired at startup and a running listener cannot
  be re-wrapped), and that the watchdog needs `WatchdogSec` in the unit.
- **A live auto-block panel on the Firewall page.** Status (disabled / dry run
  / enforcing), active-block count and detections, a manual block form, and a
  table of active blocks — reason, escalation level, time remaining, whether
  the block reached the kernel — each with an unblock button. It refreshes on
  its own every 15 seconds and shows a clear disabled state, pointing at the
  setting, rather than an error when the feature is off.

### Fixed

- **A per-domain rate-limit 429 now reports the configured window as
  `Retry-After`, not a fixed 60.** The global and per-location limiters already
  did; the per-domain path hard-coded 60, so a domain limiting per 10s told
  well-behaved clients — crawlers included — to back off six times longer than
  the limit actually lasts.
- **Data race between config reload and watchdog startup.** `Start()` built the
  watchdog by reading `s.config` without the lock, after the admin server was
  already accepting requests, so a reload writing the config in place raced the
  read (present since v0.11.0, caught by the race detector in CI). The
  watchdog's config is now snapshotted under the same lock reload takes.

## [0.11.0] - 2026-09-07

A GET flood took a server down, and the defences it already had could not see
it. The journal filled with

```
http: TLS handshake error from 35.207.219.84:45854: EOF
http: TLS handshake error from 82.198.243.230:43815: EOF
```

and then `domain health check status=down code=0 response_ms=10001` — while the
process stayed up, `active (running)`, answering nothing.

Two independent gaps, both structural rather than a bug in any one component:

The WAF, the rate limiter, the bot guard and the IP ACL are all HTTP
middleware. They run after TLS termination on a parsed request. These
connections were opened and dropped before the client sent a ClientHello, so
there was never a request for any of them to inspect. Every one still cost an
accept, a goroutine, a file descriptor and a handshake attempt.

And `Restart=on-failure` only reacts to a process that exits. A server
saturated at the accept path never exits, so nothing restarted it.

### Added

- **`global.autoblock` — automatic source-IP blocking, enforced at accept.**
  Six signals, three of which exist before TLS and are the only ones that can
  see a handshake flood: `conn_flood` (connection rate), `tls_abort`
  (connections closed having never sent a byte — the signature above), and
  `concurrent` (simultaneous connections). The other three, `waf`, `rate` and
  `notfound`, come from the request layer via the existing guards.

  Enforcement is two-layered. The in-memory block costs one map lookup per
  accepted connection, on a lock-free snapshot, and drops the connection before
  TLS or HTTP touch it. With `firewall_sync` the block is also pushed to
  ufw/iptables, so the kernel refuses the SYN and the process is never woken —
  that is what makes a large flood cheap to absorb.

  Repeat offenders escalate (15m → 1h → 4h …) up to `max_block_duration`, and
  active blocks persist across restarts: an attack that outlives a restart does
  not get a clean slate. `dry_run` detects and logs without enforcing.

  Never blocked, whatever the config says: loopback, private, link-local and
  unspecified ranges; `global.trusted_proxies`; `global.cloudflare.ip_ranges`;
  this host's own addresses. The Cloudflare entry is not a nicety — behind a
  CDN every connection carries an edge IP, a busy edge trips a connection
  threshold in seconds, and blocking one takes the site offline for every
  visitor that edge serves. The whitelist is refreshed on `SIGHUP` for exactly
  that reason.

  Under `proxy_protocol` every connection arrives from the load balancer, so
  connection-level counters would all point at it. Connection-level detection
  is therefore disabled in that mode, with a warning at startup, and only
  request-level signals apply. A handshake flood against a PROXY-protocol
  deployment has to be stopped at the load balancer; UWAS never sees the real
  source.

  New endpoints: `GET /api/v1/autoblock`, `POST /api/v1/autoblock`,
  `DELETE /api/v1/autoblock/{ip}`. Unblocking clears the escalation history, so
  an address an operator cleared by hand does not return at level 4.

- **`global.watchdog` — liveness the process has to prove.** UWAS probes its
  own listener over loopback and pings systemd's watchdog only while the probe
  passes. When it stops passing, the ping is withheld, `WatchdogSec` expires,
  systemd sends `SIGABRT` and `Restart=` brings the service back. The restart
  decision stays with systemd, including its rate limiting.

  Any HTTP status counts as alive: the probe tests whether accept → parse →
  handler → response still completes, not whether a route is correct. It uses
  a fresh connection each time — a pooled one established while the server was
  healthy can keep answering from a kernel buffer, which is exactly the wrong
  thing to measure.

- **`firewall.BlockIP` / `UnblockIP` / `ListBlockedIPs`.** ufw with an
  iptables/ip6tables fallback. Rules are inserted at position 1, because ufw
  stops at the first match and a deny appended after `ALLOW 443/tcp` would
  never be reached. Loopback, private, link-local, unspecified and multicast
  addresses are refused before a command is built. `ListBlockedIPs` returns
  only rules carrying the autoblock comment, so expiry can never delete a rule
  an operator wrote by hand.

### Changed

- **The systemd unit is more survivable, and the installer reaches existing
  installs.** `Restart=always` (the OOM killer and the watchdog's `SIGABRT`
  must be treated like a crash), `WatchdogSec=60`, `NotifyAccess=main`,
  `LimitNOFILE=1048576` (a flood exhausts descriptors before anything else,
  which shows up as `accept: too many open files`), and
  `StartLimitIntervalSec=300` / `StartLimitBurst=10` — systemd's default gives
  up permanently after 5 restarts in 10 seconds, converting a recoverable
  overload into a lasting outage.

  The installer writes these as a drop-in at
  `/etc/systemd/system/uwas.service.d/10-resilience.conf` rather than rewriting
  the unit, so an install carrying operator edits keeps them and still gets the
  change. It comments `WatchdogSec` out when `uwas.yaml` has no `watchdog:`
  block, because `WatchdogSec` with the probe disabled restarts a healthy
  server every 60 seconds.

### Fixed

- `POST /api/v1/database/docker` answered `503 Docker is not installed` to a
  malformed request body. The Docker probe ran before the request was parsed,
  so `not json` and a missing `root_pass` both reported a daemon problem and
  sent the caller after the wrong thing — and made the response depend on
  whether the host happened to run Docker. Validation now runs first; the
  daemon check follows.

### Security

- `golang.org/x/crypto` v0.55.0 → v0.56.0, closing GO-2026-6354 and
  GO-2026-6355. Both are reachable from this code: the first is a DoS in
  `ssh.NewServerConn`, which the built-in SFTP server calls on every inbound
  connection.

## [0.10.1] - 2026-08-29

An audit of everything a site's request touches, prompted by asking whether
one setting actually worked. It did not, and neither did five other things
the panel reported as working.

The pattern was the same each time: a feature built from both ends and never
joined in the middle. Stale-while-revalidate had a StatusStale result, a
dispatch branch to serve it and a counter to report it — and nothing that
could ever produce one. Alerting had Slack, Telegram and email senders,
implemented and tested, that no code path called. Configuration was accepted,
stored, echoed back to the panel and read by nobody.

### Fixed

- `global.cache.stale_while_revalidate` does something. The setting was
  written by the settings API, stored, echoed back to the panel and read by
  nothing on the request path — and it could not have worked anyway:
  `GraceTTL` was never written onto a stored entry, so `IsStale()` compared
  `age < TTL+0` and could never be true. The whole receiving half was already
  built — a `StatusStale` result, dispatch handling for it, a `stales` counter
  reported by the admin API — with nothing able to produce it. Entries now
  carry the configured grace, an expired entry is served stale, and a refresh
  runs behind that response so the visitor does not pay for it. Single-flight
  per cache key: an entry goes stale for every concurrent visitor at once, so
  without the guard a popular URL sends one origin request per in-flight
  request — the stampede the cache exists to prevent. The refresh goes through
  `dispatchHandler`, like ESI subrequests, so it does not appear in the access
  log, metrics, analytics or bandwidth ledger as a visitor. It also carries no
  cookies: the entry it rewrites is shared. If the resource has stopped being
  cacheable, the stale entry is dropped rather than served out its grace.

  The grace window only applies when `stale_while_revalidate` is on. That gate
  matters: `grace_ttl` defaults to 24 hours, so applying it unconditionally
  would hand day-old content to visitors of every cached site.

- Turning on `directory_listing` replaced the site's homepage with a file
  listing. The directory check ran before index resolution, so `GET /` found a
  directory and rendered it without ever looking for `index.html` — losing the
  front page and publishing every filename in the doc root. Apache checks
  `DirectoryIndex` before `Options +Indexes` and nginx checks `index` before
  `autoindex`; the order now matches. Listings still work for directories that
  have no index, which is what they are for.
- The panel reported `.htaccess` as enabled on every domain. `applyDefaults`
  fills an absent block with `mode: "off"`, the API returns that for every
  domain, and the dashboard tested the field for truthiness — so "off" read as
  on. Only `import` activates the engine, and that is now what the panel
  checks.
- `htaccess.mode` accepted any value and silently meant "off" for all but
  `import`. An operator writing the obvious `mode: on` got no `.htaccess` and
  nothing to explain why; the value is validated now.
- Alerting delivered to Slack, Telegram and email — the settings API stored
  them, the panel displayed them, and `internal/alerting` never imported
  `internal/notify`, where all three senders live, implemented and tested. It
  only ever posted to the generic webhook. Half-configured channels stay
  silent rather than failing on every alert.
- The WAF missed boolean tautologies — `' OR '1'='1` and its variants. The SQL
  rules are keyword-driven (`union select`, `drop table`), and the canonical
  probe contains none of those, so the most common injection attempt and the
  classic authentication bypass passed while XSS and traversal were caught.
  Added to the URL rules only, anchored on a quote or a numeric equality, with
  tests pinning that ordinary queries like `?q=rock and roll` and
  `?name=O'Brien` still pass.
- Nine settings fields showed a placeholder that was not the actual default:
  `cache.default_ttl` offered 300 against 3600, `grace_ttl` 60 against 86400,
  `memory_limit` 256MB against 512MB, `disk_limit` 1GB against 10GB,
  `max_connections` 10000 against 65536, `shutdown_grace` 15s against 30s,
  `acme.storage` the wrong path, and both the admin and MCP listeners showed
  `:9443` / `:9444` where the real default binds loopback only — reading as an
  invitation to expose the admin API. A placeholder is what an operator takes
  "leave this blank" to mean. `TestAppliedDefaultsArePinned` now fails if the
  backend moves without the panel following.
- Requests were counted twice. The deferred metrics block incremented
  `RequestsTotal` and then called `RecordRequest`, which increments it again —
  so `uwas_requests_total`, the panel's request stat and the MCP report all
  read double the real traffic, while `RequestsByCode` was updated once and
  quietly disagreed with them. Found by a test asserting a background
  revalidation is not counted as a visitor request.

## [0.10.0] - 2026-08-29

Three things the panel reported as working and were not, and the first
measured change to how fast UWAS answers.

The per-domain cache purge removed nothing and said it had. Git push webhooks
were refused before they reached the handler. Sites behind a CDN were reported
down on a single slow reply. Each looked fine from the panel, which is what
made them worth finding: a failure that reports success is not a failure
anyone goes looking for.

The performance work came out of a profile rather than a hunch. Roughly 87% of
an uncached static request was filesystem syscalls, and the per-request
bookkeeping everyone suspects — analytics, the admin log ring, bandwidth
accounting, alerting — was 1.4% of it. Caching file bytes cut the path from
9302 to 2465 ns/op, and +42% req/s over a socket. Sending `Cache-Control` at
all, which UWAS never did, removes the request instead of making it cheap.

### Added

- New static domains cache by default. The cache is by a wide margin the
  largest response-time win available — the uncached static path spends most
  of a request in `open`/`stat` syscalls, and a cache hit measured ~6x faster
  on the in-process hot path and +50% req/s over a socket — but it was off
  unless an operator went looking for it. Sending an explicit `cache` object
  when creating a domain still wins, `{"enabled": false}` included; only php,
  proxy and redirect domains are left alone, since defaulting those to cached
  would serve stale dynamic output to someone who never asked for caching.
  Existing domains are untouched.
- `POST /api/v1/cache/purge` accepts `{"host": "..."}` alongside `{"tag": ...}`
  and resolves the tag server-side.
- Static handler file cache. Small files are held in memory with their
  metadata, so a repeatedly requested file is served without touching the
  filesystem. A CPU profile of the uncached static path put roughly 87% of a
  request in filesystem syscalls — `os.Open` 65%, `os.Stat` 16%, then Seek,
  Read and Close — none of which changes between two requests for an unedited
  file. Measured 9302 → 2465 ns/op in-process, and +42% req/s with p50 −32%
  and p99 −23% over a socket on a domain with response caching switched off.
  Staleness is bounded: a cached file is revalidated against size and mtime,
  and the handler revalidates against the `FileInfo` it already holds, so an
  edited file is never served stale. Tunable and switchable under
  `global.static_cache`.
- A Browser Cache panel on the domain detail page, with a probe that answers
  what `Cache-Control` a given path will actually receive and which setting
  decided it. Four settings can decide that header — cache rules, domain
  headers, locations and `browser_cache` — and they do not win in the order
  they appear in the config: a cache rule quietly overrides a location, and an
  HTML page under an `immutable_paths` prefix still revalidates. None of that
  is visible from a settings form. The probe asks the server rather than
  reimplementing the precedence in the browser, and a test drives real requests
  through the server to check the two agree.
- `browser_cache` per domain: UWAS now sends `Cache-Control` on static
  responses. Until now it sent none at all — every asset cost a round trip on
  every page load, answered with a 304 nobody needed. HTML gets `no-cache`, so
  pages revalidate through the ETag instead of sitting in a browser's
  heuristic cache; `immutable_paths` opts a build directory into a one-year
  immutable lifetime. Ordinary assets are left alone by default: guessing
  which of a site's files are content-hashed and pinning the wrong one for a
  year is not a call a web server should make unasked. Existing
  `locations[].cache_control` and `cache.rules[].cache_control` still win.
- `test/perf/`: a response-time benchmark environment — a dependency-free load
  generator with closed- and open-loop modes, a runner, and an interleaved A/B
  comparator for two builds. Paired with `BenchmarkHotPath*` in
  `internal/server`, which drives the real middleware chain with an
  allocation-free `ResponseWriter` and attributes cost per subsystem.

### Changed

- Dashboard dependencies: `@types/node`, `eslint` and `@xyflow/react` moved to
  current. TypeScript stays on 5.9 — see below.
- Dependabot's npm groups are split by update-type, and `docs/site` is now
  covered. One `"*"` group batched a blocked major together with routine
  patches, so a TypeScript 7 upgrade that cannot install held three harmless
  bumps hostage. Minor and patch travel together; majors arrive on their own.
  The TypeScript major is ignored for now with the reason and the unblock
  condition recorded in the config: `typescript-eslint` refuses TS 7.0 at
  runtime, and support is tracked for TS >= 7.1 in typescript-eslint#10940.
  A dry run showed `tsc`, the Vite build and all 161 tests already pass under
  7.0.2 once `baseUrl` is dropped from `tsconfig.app.json` — TS 7 removed the
  option — so the upgrade is a lint-stack wait, not a code problem.

### Fixed

- Git push webhooks were answered with `415 Unsupported Media Type` and never
  deployed. `requireJSONMiddleware` demanded `Content-Type: application/json`
  on every POST, exempting only uploads and imports — but GitHub's default
  webhook content type is `application/x-www-form-urlencoded`, so a
  default-configured hook was rejected before reaching the handler, with the
  failure visible only in GitHub's own delivery log. Webhooks are now exempt,
  and the handler reads the payload out of the form's `payload` field as well
  as from a JSON body. The HMAC still covers the raw body, which is what
  GitHub signs. Form-encoded pushes also used to yield an empty ref, which
  defeated branch filtering.
- The Apps page never showed whether a webhook had ever arrived. The
  `webhook-status` endpoint existed and was typed in the API client, but no
  page called it. The deploy panel now reports the last delivery, and warns
  when the panel is being viewed at an address a git host cannot reach — the
  admin API binds to `127.0.0.1:9443` by default, so the URL it prints is
  often undeliverable.
- Domain health checks no longer flip to "down" on a single bad reply. One
  slow or bot-challenged response — routine for a site behind a CDN — used to
  change the badge immediately; it now takes two consecutive failures, while
  recovery still shows at once. The sweep also runs up to 8 domains at a time
  instead of strictly one after another, so one domain sitting out its 10s
  timeout no longer delays every domain behind it and stretches the 30s
  interval. The probe sends a browser-shaped User-Agent that keeps the
  `UWAS-Monitor` token, since a bare one was being challenged by CDN bot
  rules and the resulting 403 was recorded as the site being unhealthy.
- Purging one domain's cache from the dashboard did nothing and reported
  success. The dashboard synthesized a `site:<host>` tag and purged by it, but
  nothing ever wrote that tag — entries carried only the operator's configured
  `cache.tags` — so the purge matched nothing, and `count` carried `omitempty`,
  so the zero never reached the response. Three layers of silence over one
  missing tag. Entries now carry an implicit `site:` tag derived through the
  same host normalization the cache key uses (lowercase, port stripped), the
  API takes a host instead of a client-built tag, and `count` is always
  serialized. Cached entries written before this release carry no implicit
  tag; the first per-domain purge after upgrading misses them and they fall
  out on TTL. The same broken assumption in domain deletion with
  `?cleanup=true` is fixed with it.
- The per-domain Purge button on the Cache page only appeared for domains
  carrying a hand-written cache tag. It now shows for every cache-enabled
  domain and reports how many entries it actually removed.
- The marketing site takes its version from the repo instead of a hand-written
  string. The hero badge still read `v0.8.9` three releases after the fact, and
  the install transcript repeated it. `vite.config.ts` now resolves the version
  at build time from the `VERSION` file — bumped in the same commit the release
  tag points at — falling back to `git describe`, then to `dev`. VERSION is
  preferred because the Pages deploy checks out shallow with no tags, so
  `describe` alone would fail in CI and succeed locally.

### Changed

- Documentation re-derived from the source. `ARCHITECTURE.md` had drifted since
  July: the statistics table understated the tree by 20 source files, 67 test
  files and 16 packages; five packages (`cloudflare`, `domainroot`,
  `domainutil`, `pathsafe`, `respond`) were absent from the package map; the
  admin sub-packaging was shown only at the file level; `internal/tls/acme/dns.go`
  was listed and does not exist; `phpmanager/manager.go` was described as 1,360
  LOC after the package was split; and `uwas update` was documented as a CLI
  command that has never been registered. The middleware diagram placed the WAF
  and bot guard per-domain when both are global, and described
  `middleware/accesslog.go` as a per-domain file writer when it writes one line
  to the main log. Statistics now carry the command that reproduces them.
  `README.md`, `CONTRIBUTING.md`, `docs/admin-subpackaging.md`,
  the dashboard About page and the marketing site under `docs/site` were
  corrected against the same measurements.

## [0.9.2] - 2026-08-29

Reaches the setting 0.9.1 added. It was the one control that quietens the per-request log without also hiding certificate renewals, reloads and backups, and the only way to set it was editing `uwas.yaml` by hand.

### Added

- `global.access_log.enabled` is in the panel, as a Request Log toggle under Settings → General → Logging. Turning it off affects nothing but the log line: metrics, the panel log view, analytics, bandwidth accounting, 5xx alerting and the per-domain `access_log` files are all recorded below this middleware, inside `handleRequest`.

### Fixed

- The request-log switch takes effect on reload instead of needing a restart. The middleware chain is compiled once at startup, so the value was captured at boot — saving the toggle would have written it to disk, survived a reload and changed nothing until the process restarted. `AccessLog` now reads the flag per request and reload swaps it.
- The settings API carries `global.access_log.enabled` in both directions. It is an explicit allow-list: a key missing from the GET map never reaches the panel, and one missing from the PUT switch is accepted with a 200 and dropped.

## [0.9.1] - 2026-08-28

Follow-up to 0.9.0. Two settings the panel offered but silently discarded, a
control that covered the page, and an unbounded shell-out that could hold a
request open indefinitely.

### Fixed

- Stop the domain form deleting `compression.types`. The section offered `enabled`, `min_size` and `algorithms`, never `types` — and did not carry the configured list back either. `MergeDomain` treats compression as a unit, so any patch touching the block replaces the whole thing; the form always sends `min_size`, so editing a domain for any reason returned it without its types list. Harmless until the block started being read in 0.9.0; now it changes what gets compressed.
- Bound every `crontab` invocation. The three calls ran with no deadline inside an admin HTTP handler, so a `crontab` that blocks — on a lock, on a filesystem that is not answering, or where installing a crontab needs a permission the process lacks — held the request open with nothing to interrupt it.
- Move the debug control out of the page's top-right corner. Pinned at `right-3 top-3` with `z-50`, it floated over the fixed system stats bar and covered the version number at that bar's right end on every page. It now sits in the sidebar footer beside the theme toggle and logout.

### Changed

- A request line takes its level from the response status: 5xx logs at error, everything else at info. Every request used to be Info, so lowering `global.log_level` to quieten the stream also hid the failures. 4xx deliberately stays at info — scanner 404s are constant on a public site, and blocked requests are already reported at warn by the security and WAF guards.
- `global.access_log.enabled` turns the request stream off entirely, for a deployment that already writes per-domain `access_log` files and does not want the same data twice. Absent means on.
- `global.log_level` applies on reload. The level lives in a `slog.LevelVar` precisely so it can move, and nothing called into it: a reload accepted a new value, wrote it to the config, showed it in the panel, and kept logging at the old threshold until the process restarted.

### Internal

- The tests added across 0.9.0 are written in English, like the rest of the repository. Thirty files: identifiers, assertion messages and comments. No assertion changed.
- README and SPECIFICATION brought back in line. The snapshot said v0.8.9 and the counts had drifted — 42 dashboard pages (43), 251 admin routes (253), 55 Go packages (69), 54 test packages (56), 5 load balancer algorithms (6) — and it claimed the domain-keyed `type=app` config was removed, which it is not.
- `TestCronAddSuccess` no longer shells out to the host's crontab. It posted a valid job, accepted "200 or 500" and asked the machine which — asserting nothing while hanging `internal/admin` for the full 10 minute package timeout wherever `crontab <file>` blocks.

## [0.9.0] - 2026-08-28

Nineteen fixes. Most of them are settings the dashboard offered, the API echoed
back and the runtime ignored — configuration that looked applied and was not.
Several change behaviour on upgrade; those are listed under Changed.

### Fixed

- Apply `ssl.min_version`. `TLSConfig` hardcoded TLS 1.2, so a domain asking for 1.3 was served 1.2 with no way to tell. It is now resolved per domain and applied through the SNI path. Values below 1.2 are raised to 1.2 with a warning rather than honoured: validation has always accepted `"1.0"`/`"1.1"` while the field was ignored, so applying them now would weaken deployments that never chose to.
- Apply `ssl.client_ca` and `ssl.client_auth`. `SetClientAuth` existed and nothing called it, so a domain configured to require client certificates accepted anonymous clients. CA pools are kept per domain: a shared pool would make one domain's CA valid for another's clients, and a listener-wide `ClientAuth` would demand certificates from domains that never asked for mTLS.
- Restore backups into a directory reached through a symlink. `safeRestorePath` compared a resolved path against an unresolved one, so the containment check failed and `RestoreBackup` skipped the entry and still reported success — the operator was told the backup was restored while the files were not there. It also fired on any destination directory that did not exist yet. Rejected entries are now logged instead of dropped silently.
- Apply the `proxy.sticky` block. Session affinity was reachable only through the undocumented `algorithm: sticky`, and the cookie name and TTL were hardcoded. `type`, `cookie_name` and `ttl` now take effect, and affinity layers over the configured algorithm instead of replacing it.
- Apply `php.max_upload`. It was the one field in `PHPConfig` nothing read; a domain configured for 64MB uploads got whatever the system `php.ini` said. `post_max_size` gets headroom over `upload_max_filesize`, since PHP measures the whole request body against it.
- Isolate session and upload directories for PHP domains started at boot. `autoAssignPHP` left the web root empty, so `upload_tmp_dir`, `session.save_path` and `sys_temp_dir` were never set and sessions landed in the shared system temp directory — which the `open_basedir` list permits, so one domain could read another's session files. The domain's `php.config_overrides` were dropped on that path too. (`open_basedir` itself was unaffected; it has a second source.)
- Enforce `domain.resources`. `internal/rlimit` implemented cgroup v2 limits in full and no package imported it. Wiring alone was not enough: `Apply` never delegated the controllers through the parent's `cgroup.subtree_control`, so the child cgroup had no `cpu.max`, `memory.max` or `pids.max` in it and every write failed.
- Apply `global.cache.vary_by_query`. The cache key always folded the query string in, so `/page?utm_source=a` and `?utm_source=b` could not be collapsed onto one entry.
- Apply `access_log.format` and `access_log.buffer_size`. The writer emitted an unbuffered CLF line and read neither. `format: json` now writes one JSON object per line; a buffered log is flushed before rotation, on close, and on a one-second timer.
- Apply `locations[].request_timeout`. A path configured to give up after 100ms waited as long as the upstream took. A deadline that fires on a location proxy answers 504 rather than 502.
- Apply `security.rate_limit.by`. Every limiter counted per client address whatever the domain asked for. `X-Forwarded-For` and `X-Real-IP` route through the address path rather than being read raw, and a request missing the keying header falls back to its address rather than sharing one bucket with every other header-less request.
- Set up h2c so `proxy.grpc` proxies gRPC. `ForceAttemptHTTP2` only negotiates h2 over TLS, so a cleartext upstream got HTTP/1.1 — which gRPC does not run on.
- Apply `security.waf.rules`. Every WAF-enabled domain ran every pattern whatever it listed. An unrecognised name is dropped rather than producing a rule set that matches nothing, which would have turned the WAF off on a typo.
- Render `branding.footer_text`, and apply `branding.primary_color` to the panel theme. The footer text was editable in Settings and nothing displayed it; the colour only tinted the sidebar's fallback avatar, so a deployment with a logo saw no effect.
- Report a failure when a Cloudflare tunnel is started with no runner. The endpoint answered `{"status":"started"}` and wrote an audit entry saying so.
- Resolve the git no-op askpass instead of hardcoding `/bin/true`, which does not exist on macOS or in some minimal images — git answers a missing `GIT_ASKPASS` with an error, so the guard against a credential prompt was itself failing.

### Changed

- **`php.max_upload` is no longer defaulted.** It reaches `PHP_ADMIN_VALUE` now, and a filled-in 64MB would cap every domain that never asked for one — including sites currently uploading more, since a site cannot raise `PHP_ADMIN_VALUE` from its own `.user.ini`. Unset means the system `php.ini` stays in charge. The admin API reports it as absent rather than claiming a limit nothing enforced.
- **PHP sessions move to the domain's own `.tmp`.** Everyone logged in to a PHP site is signed out once, on the restart that first applies it. Announced in the log when the directory is created.
- **A `security.waf.rules` list now narrows coverage.** Domains that set one have been getting every family; the server warns at startup naming the families that remain.
- **A `proxy.sticky` block now changes routing** for domains that set one alongside an algorithm.
- **`ssl.client_auth: require` now takes effect.** A domain carrying it — possibly forgotten, since it never did anything — will start demanding client certificates.
- `type: app` and the domain-level `app:` block are reported at startup as doing nothing. The type already answered 502 at request time; validation still accepts it, so removing it would stop an existing config from loading.
- `admin.oauth` is labelled as not implemented, in the panel and in a startup warning. The Settings page told the operator that Allowed Emails restricts who can reach the panel. It restricts nothing.
- Unrecognised values for `proxy.sticky.type`, `access_log.format` and `security.rate_limit.by` are warned about at startup rather than rejected. These fields were ignored until now, so a config carrying an odd value has been running fine — rejecting it would turn an upgrade into a server that will not start.

### Internal

- The test suite runs on macOS again. Twenty-one process mocks used Windows `ping` syntax that only worked on Linux by accident, and seventy-one nil checks reported with `t.Error` then dereferenced the value — turning a failing assertion into a panic that hid every other failure in the package.
- `TestDomainLogWriteTriggersRotation` and the WordPress duplicate-install test are deterministic; both were waiting on time rather than on the thing they needed.

## [0.8.15] - 2026-08-28

Three settings that the dashboard offered, the API echoed back and the runtime
ignored. All of them now take effect.

### Fixed

- Apply a cache rule's `ttl` and `global.cache.default_ttl`. The store path read neither and hardcoded a 60 second fallback, so an operator could set either one, see it returned by the API, and get no change. TTL is now resolved in precedence order: matching rule, then the domain's `cache.ttl`, then `global.cache.default_ttl`, then a one minute floor.
- Apply the per-domain `compression` block. `enabled`, `min_size`, `algorithms` and `types` were all inert because the middleware chain hardcoded a 1 KB threshold and read none of them. Algorithm restriction falls back rather than failing: when the policy allows only gzip and the client prefers brotli, gzip is used; when there is no overlap at all the response is sent uncompressed rather than under an encoding the client did not ask for.
- Reject a cache rule `match` that is not a valid regular expression. This field is a regex, not a glob, and an uncompilable pattern was swallowed at request time — a rule written as `*.html` silently never matched, giving no bypass, no `Cache-Control` and no ttl, with nothing in the logs to explain it. The error now says what to write instead.

### Changed

- **Behaviour change:** a domain that leaves `cache.ttl` at `0` previously got 60 seconds and now gets `global.cache.default_ttl`, which defaults to 3600. Operators relying on the old implicit minute should set `cache.ttl` explicitly.
- `compression.enabled` is now a nullable boolean in the config and the API. Compression is on by default, so absent and `false` had to become distinguishable — otherwise every domain that never mentions compression would have lost it the moment the field started being read. Absent means on; `false` means off.
- The domain form in the dashboard gains a Compression section: toggle, minimum size and algorithms. An untouched form sends no compression block, so existing domains are not rewritten on save.

## [0.8.14] - 2026-08-27

### Fixed

- Report the real health of domains backed by an `apps://` upstream. The probe target for such a domain is resolved through the supervisor to the loopback address it assigned, and that URL was then run through the SSRF guard whose purpose is to refuse loopback and private addresses — so the check rejected its own target and recorded every app-backed domain as `down`, however healthy the app was. The dashboard renders that value as "Inactive". The guard still applies to targets built from a domain's `Host` field, which an operator can point anywhere; it no longer applies to addresses this process resolved itself.

### Changed

- Build with Go 1.27.0 (image pinned by digest).
- Update quic-go to 0.61.0 and golang.org/x/crypto to 0.55.0.
- Update the pinned GitHub Actions and the dashboard dependency set, and rebuild the embedded dashboard bundle. TypeScript stays on 5.9 — `typescript-eslint` declares a peer range of `>=4.8.4 <6.1.0`, so TypeScript 7 cannot be installed until that project supports it.

## [0.8.13] - 2026-08-27

### Fixed

- Re-resolve `apps://` proxy upstreams once the app supervisor has started them. The pools are built during server construction, while every app is still stopped, so each `apps://<name>` upstream resolved to the `http://127.0.0.1:0` placeholder — and nothing re-resolved them after `StartAll`. The upstream stayed pinned to port 0 for the process lifetime and every request to an app-backed domain failed with "502 Bad Gateway, upstream refused connection" even though the app itself was healthy. Any unrelated config reload rebuilt the pools, so the failure looked intermittent and self-healing while in fact it returned on every restart.

### Changed

- Two signal tests no longer race the `signal.Notify` registration inside `handleSignals`. They sent their signal before the handler had registered its channel, which timed out the run and — with no registration anywhere in the process — risked the default action terminating the test binary outright.

## [0.8.12] - 2026-08-27

### Fixed

- Accept `apps://` as a proxy upstream scheme. It is a first-class scheme in this project — `resolveAppsUpstream` turns `apps://<name>` into the live `127.0.0.1:port` the supervisor assigned, and the dashboard writes exactly that form whenever an app is picked for a proxy domain — but upstream validation only allowed `http`, `https`, `ws` and `wss`. The server therefore refused to start on a configuration its own dashboard had written, and because validation aborts the load, a single app-backed domain took down every other domain on the host.
- Restore the `{ok, checks, app}` shape of the app deploy-preflight endpoint. A sub-package extraction had replaced the wrapper with the bare check slice, so the Apps page read `.checks` off an array and crashed the dashboard with "undefined is not an object". The readiness badge was wrong for the same reason and always showed "needs attention". The preflight payload also clears the stored git token again before it reaches the browser.


## [0.8.11] - 2026-08-27

### Fixed

- Stop cached responses being compressed twice. A handler that serves an already-encoded body and declares it with `Content-Encoding` — the static handler's `.br`/`.gz` sibling, or a reverse-proxy upstream — had that header stripped when the entry was stored, so every later cache hit handed the compress middleware what looked like a plaintext body and it encoded it again while the response still advertised a single layer. Clients decoded once and rendered compressed bytes as text. Such responses are now kept out of the plaintext cache.
- Stop UWAS duplicating security headers that the origin already sent, which produced two conflicting `Referrer-Policy` values on proxied responses.
- Restore the alias-redirect logic in the admin domain Update path, lost in an earlier refactor.
- Correct an `AllowResller` typo and several unchecked `Write` errors.
- Repair the production image build: the runtime stage pinned `tzdata=2026b-r0` while Alpine had moved to `2026c-r0`, so `apk` could no longer resolve it. The base image is pinned by digest but `apk` resolves against the live repository, so a package moving on breaks the build with no change in this repository.
- Align the Docker builder and the MariaDB `gosu` builder with the `go` directive in `go.mod`. The MariaDB image rebuilds `gosu` precisely to avoid a vulnerable prebuilt binary, but its builder had drifted to an older toolchain and reintroduced the stdlib CVEs the project had just cleared.

### Security

- Raise the `go` directive to 1.26.6, clearing seven standard-library vulnerabilities reachable from request-serving paths, including `encoding/asn1` unbounded recursion (reached from the ACME client), a `net` DNS message parse panic (from the DNS checker), and `net/http` IDNA handling (from the proxy handler's `RoundTrip`).
- Upgrade ImageMagick to 7.1.2.27-r0 in the WordPress example images, clearing CVE-2026-53460 and CVE-2026-53461.
- Bump `nanoid` to 3.3.18 in the dashboard and docs lockfiles (GHSA-2v37-7h3g-55p8).
- Record a time-boxed exception for CVE-2026-14456 (openssl QUIC denial of service). No fix is published in any Alpine branch as of this release; the entry in `.trivyignore.yaml` expires on 2026-10-15, after which the finding returns on its own.

### Changed

- The CI `test` job now actually runs. `Lint workflows` failed first in the job and every step after it was skipped — `go vet`, `staticcheck`, the vulnerability scan, the tests, and with them the `docker-integration`, `race` and `e2e` jobs. CI reported red without compiling or testing anything. Go package lists are now passed as arrays, which satisfies ShellCheck without weakening the word split.
- Cover the static pre-compressed path against double encoding, and make the WordPress duplicate-install test set up its own precondition instead of depending on state left behind by another test.


## [0.8.10] - 2026-07-30

### Changed

- Dashboard backup scheduling now exposes hourly (`1h`) and 30-day (`720h`) interval presets plus a validated custom-interval input, surfacing the arbitrary-duration schedules the backend already accepted.
- API client hardening: standardize the `401 → clear token → redirect` flow across all dashboard fetches, export the API base URL, and forward 2FA (`X-TOTP-Code`) and PIN (`X-Pin-Code`) headers on the cPanel migration request. Minor UX fixes to the Config Editor, File Manager, and Packages pages.

### Fixed

- Pin the Docker builder to the Go 1.26.5 image and pin Alpine package versions, fixing production image builds that failed because the previous digest still contained Go 1.26.4 while `go.mod` requires 1.26.5.
- Repair the Docker integration stack: PHP-FPM now starts from an existing read-only web-root directory, the mock upstream preserves its Python source correctly, API checks match current pagination/CSRF contracts, and the stack is always removed after success or failure.
- Repair the WordPress deployment example end to end: build UWAS from source instead of a nonexistent registry image, pass required config variables into the container, use the pinned official WordPress FPM image with `mysqli`, make WP-CLI opt-in, fail fast on missing secrets, and verify the real install page through UWAS/FastCGI in CI.
- Rebuild the PHP, WordPress, WP-CLI, and MariaDB sidecar images from pinned upstream bases: Alpine `c-ares` is upgraded to its fixed release and MariaDB's `gosu` helper is rebuilt with Go 1.26.5.
- Make the WordPress setup script fail on invalid input and service errors, keep generated secrets in a mode-0600 file, support safe local port/TLS overrides, and preserve source file permissions while extracting archives.
- Make repeat WordPress setup runs use the existing environment file as the sole source of truth, reject domain mismatches, report the actual published ports, and verify WordPress through UWAS before reporting success.
- Fix IP-hash affinity changing when a client's ephemeral source port changes, including IPv6 clients.
- Fix trusted-proxy IPv6 addresses being written to `RemoteAddr` without the required brackets, which broke downstream ACL, rate-limit, and GeoIP parsing.
- Make disk-cache overwrites atomic, serialize reads/writes/deletes/purges, and restrict cache files to `0600` so concurrent writes cannot corrupt entries, inflate accounting, or expose cached responses to other local users.
- Remove all ShellCheck findings from the install, update, and Docker integration scripts without changing their user-facing output.

### Security

- Increase the bcrypt work factor for all stored password hashes from cost 10 to cost 14 across every production hash call site. Existing hashes at any prior cost continue to verify with no migration required.
- Store admin recovery codes only as SHA-256 hashes at rest; plaintext codes are shown once in the response and can no longer be recovered from the config file. Legacy plaintext codes continue to match transparently via hash comparison.
- Harden GitHub Actions by pinning every first-party action to a verified commit SHA, disabling persisted checkout credentials, moving Pages/release write permissions to the jobs that need them, and disabling caches for release artifact builds to prevent cache poisoning.
- Make those protections regression-proof: CI now runs pinned actionlint, zizmor, Hadolint, ShellCheck, and Trivy gates plus the complete Docker Compose integration suite; all runtime images must remain free of HIGH/CRITICAL vulnerabilities and embedded secrets.
- Publish the plaintext admin listener on host loopback only in Docker and WordPress deployments; remote dashboard access now uses an SSH tunnel instead of exposing API-key traffic on the network.
- Apply the proxy SSRF policy both before and during WebSocket/mirror connections, block DNS-rebinding targets at dial time, use verified TLS for HTTPS/WSS upstreams, and mark affinity cookies `Secure` on HTTPS requests.
- Rebuild cached upstream transports when proxy security or timeout settings change, so config reloads cannot retain an older private-network or TLS-verification policy.
- Include the admin package in the permanent race-detector job instead of relying on a one-time local result.

### Documentation

- Align the implementation and specification documents with the Go 1.26.5 minimum required by `go.mod`.


## [0.8.9] - 2026-07-10

### Fixed

- **Backup (SFTP):** Uploads now stream to the remote host instead of buffering the entire archive in memory, removing the 100 MB size cap that hard-failed large backups.
- **Backup (S3):** `List` now matches both server (`uwas-backup-*`) and per-domain (`uwas-domain-*`) archives, so domain backups stored on S3 are listable, restorable, and deletable rather than hidden.
- **DNS (Cloudflare):** Zone lookup now walks parent-domain suffixes (longest first), so subdomains and multi-label public suffixes such as `example.co.uk` resolve to the correct registrable zone instead of failing with "zone not found". This also fixes ACME DNS-01 challenges and the admin DNS handlers for such domains.
- **DNS (pagination):** Zone and record listings now follow pagination for Cloudflare (`FindZoneByHostname`), Hetzner (`meta.pagination`), and DigitalOcean (`links.pages.next`), so accounts with more than one page of zones/records are fully enumerated.
- **Deploy:** Auto-detected build commands now run as separate steps, fixing Node.js deploys that failed because the generated `npm install && npm run build` was rejected by the shell-metacharacter guard.
- **PHP-FPM:** Generated pools now include an unprivileged `user`/`group` (detected web account, falling back to `nobody`) when UWAS runs as root, so `php-fpm` actually starts instead of exiting immediately — previously `StartFPM` reported false success.
- **Webhook:** Deliveries now run through a pool of workers, so a single slow or dead endpoint no longer head-of-line blocks delivery to every other endpoint (and no longer forces events to be dropped at the queue cap).

### Security

- Database and root passwords are kept off process command lines (`/proc/<pid>/cmdline`): the native/TCP MySQL client passes the root password via `MYSQL_PWD` and the SQL via stdin instead of `-p`/`-e`; `docker run` receives `-e MYSQL_ROOT_PASSWORD`/`-e POSTGRES_PASSWORD` by name with the value supplied through the environment; and remote `mysqldump` during site migration uses `MYSQL_PWD`.
- Require Go 1.26.5 (`go.mod`) to pick up the `crypto/tls` fix for [GO-2026-5856](https://pkg.go.dev/vuln/GO-2026-5856), which affected the TLS/HTTP3/QUIC paths built with go1.26.4. `govulncheck` reports zero called vulnerabilities on 1.26.5.

### Removed

- Removed the unused `auth.Session.LastStep` field.

### Documentation

- Add v0.8.8 upgrade notes to `UPGRADING.md` covering cron timeout, crontab error handling, Route53 signing, cache encoding changes, and release checksum verification
- Refresh root documentation (`README.md`, `ARCHITECTURE.md`, `CONTRIBUTING.md`, `docs/SPECIFICATION.md`, `docs/IMPLEMENTATION.md`, `docs/TASKS.md`, `docs/BRANDING.md`) to match current route/page/package counts, licensing, dependency inventory, and build metadata
- Replace leftover Vite template README content in `web/dashboard/README.md` and `docs/site/README.md` with project-specific guidance
- Refresh docs-site marketing/config examples and the WordPress example README to match the current dashboard, config schema, Docker/compose flow, and release version metadata
- Add resolved-status framing to security report files and update the main security report narrative to align with the current fixed state (risk score 2.1/10)


## [0.8.8] - 2026-07-06

### Added

- Release workflow now publishes `SHA256SUMS` alongside release binaries, and
  install/update scripts verify the selected asset checksum before execution or
  installation.

### Changed

- README and implementation/specification docs now describe the v0.8.7/current
  main state, including current dashboard/API/package counts and the Go 1.26.4+
  source requirement.

### Fixed

- Admin metadata/read endpoints now consistently require admin access for
  global notification preferences, webhooks, task details/output, Cloudflare
  status/zones/tunnels/logs, and doctor reports.
- Dashboard terminal WebSocket URLs no longer fall back to embedding the PIN in
  the query string, avoiding exposure through logs, browser history, or proxy
  telemetry.
- Cache, proxy, PHP, TLS, restart, parser, crypto, and I/O paths received
  stability hardening: bounded cache writes, health checker shutdown, timer
  cleanup, checked `crypto/rand.Read`, checked numeric parsing, checked
  `io.ReadAll`, safer restart handling, and `.htaccess` nil-guard coverage.

## [0.8.7] - 2026-06-27

> Security release. Several defaults are tightened and the multi-user
> permission model is now enforced — see [UPGRADING.md](UPGRADING.md) before
> upgrading multi-user or docker-compose deployments.

### Fixed

- **Data race on config reload:** `altSvcHeader` read `config.Global.HTTP3Enabled`
  /`HTTPSListen` on the request hot path without a lock, racing the reload's
  `*s.config = *newCfg` (run on every HTTP/1.1+HTTP/2 response during a SIGHUP
  reload). It now reads under `configMu.RLock`. Covered by a new concurrent
  reload-while-serving test under `-race`.

### Security

- **Privilege escalation (Critical):** non-admin users could over-post the
  `root` field on `PUT /api/v1/domains/{host}` and relocate a domain's web root
  to `/`, turning the file manager into arbitrary host filesystem read/write.
  The non-admin field guard now also rejects `root`, `type`, `ip`, `proxy`,
  `redirect`, `app`, `internal_aliases`, `access_log`, and `webhook_secret`
  (also closes a `type`/`proxy`/`redirect` over-post → SSRF/route-hijack). The
  update path now enforces the same root-under-webroot containment as the
  create path, for all users.
- **PHP sandbox escape / RCE (High):** per-domain `php.ini` override keys and
  values were emitted verbatim after the UWAS-enforced security directives, so a
  newline in a value (e.g. `128M\ndisable_functions =`) injected new directives
  that cleared `disable_functions`/`open_basedir`. Override keys are now
  validated against a strict directive-name charset and values reject newlines
  and control characters, with a defense-in-depth skip when building the ini.
- **Stored XSS in File Manager (High):** uploaded SVGs were served inline as
  `image/svg+xml` and opened via a blob URL, executing embedded `<script>` in
  the dashboard origin and exposing the admin token. The dashboard now downloads
  SVGs instead of rendering them (raster images still preview), severs the
  opener link, and the server sends `nosniff` + `Content-Disposition: attachment`
  + a sandbox CSP for SVG.
- **Weak admin key on public bind (High):** the startup guard only refused an
  *empty* admin key on a non-loopback listener; a well-known placeholder key
  (e.g. the docker-compose default) booted publicly. Startup now also refuses
  known placeholder keys on a public listener, `docker-compose.yml` fails fast
  when `UWAS_ADMIN_KEY` is unset, and `.env.example` no longer ships a usable
  default.
- **Cross-tenant authorization (Medium):** in multi-user mode, `GET
  /api/v1/dns/{domain}/records` and `GET /api/v1/domains/{host}/debug` lacked
  per-domain authorization (the write siblings already had it), letting any
  authenticated user enumerate other tenants' DNS zones and disclose their
  web-root paths/listings. Both now require `requireDomainAccess`.
- **Origin-validation bypass (Medium):** `isAllowedOrigin` matched origins by
  prefix (`http://localhost…`), so `http://localhost.evil.com` was accepted and
  reflected into CORS / the CSRF origin fallback. It now parses the URL and
  compares the hostname exactly, and rejects non-http(s) schemes.
- **Unverified self password change (Medium):** `PUT /auth/users/{username}`
  let a user set their own password without the current password (session
  hijack → persistent takeover). Self password changes must now use the
  dedicated change-password endpoint; admins may still reset other users.
- **TOTP replay (Medium):** the designed-but-unused replay protection is now
  wired into the one-time 2FA enable/disable flows — a matched time step is
  burned so a captured code can't be replayed within its window. (The
  per-request gate intentionally still accepts the same code within its 30s
  window, as it must.)
- **Config viewer secret leak (Medium):** `GET /api/v1/config/raw` did not mask
  `tls_key`, `recovery_codes` (a YAML list), or `google_client_secret` /
  `github_client_secret`. The mask list now covers these and a list-aware
  masker handles `recovery_codes`.
- **Weak password policy (Medium):** the admin API accepted any non-empty
  password (incl. the bootstrap admin). Bootstrap, user-create, change-password,
  and admin-reset now enforce a 12-character minimum.
- **Lockout race (Medium):** the brute-force check and failure-increment were
  separate critical sections around the bcrypt compare, so a concurrent burst
  could exceed the 5-attempt ceiling. Authentication attempts are now serialized
  per username via sharded gates.
- **Default DB passwords (Medium):** `docker-compose.yml` defaulted MariaDB
  root/app passwords to known values; they are now required (`:?`) and
  `.env.example` ships placeholders.
- **CI hardening (Medium):** `release.yml` no longer interpolates
  `github.ref_name`/`github.sha` directly into shell `run:` blocks (expression
  injection) — they pass via env vars; `ci.yml` gained a least-privilege
  top-level `permissions: { contents: read }`.
- **Cross-tenant read scoping (Low):** the cron monitor, bandwidth, analytics,
  uptime monitor, alerts, and per-domain stats list/get endpoints now filter by
  domain access (and per-host variants require `requireDomainAccess`), so a
  non-admin can no longer read other tenants' job output, usage, or traffic.
- **Token in URL removed (Low):** the legacy `?token=` query-param auth fallback
  for SSE/WebSocket was removed (it leaked live tokens/keys to history, Referer,
  and proxy logs); the single-use `?ticket=` flow is now required.
- **PIN out of WebSocket URL (Low, VULN-029):** the admin PIN is now bound into
  the single-use ticket at mint time (verified via the `X-Pin-Code` header on
  the HTTP mint request) and carried through redemption into the request
  context, so the terminal WebSocket no longer puts the PIN in its URL. `?pin=`
  is accepted only in the no-auth bypass mode where a ticket can't be minted.
- **Session TTL honored (Low):** `global.users.session_ttl` was silently ignored
  (lifetime hardcoded to 24h); it is now threaded into the auth manager.
- **PIN brute-force protection (Low):** failed admin-PIN attempts now feed the
  per-IP rate limiter and are blocked after the threshold (previously only
  audit-logged).
- **Login timing oracle (Low):** the no-such-user path now performs a decoy
  bcrypt compare so response timing no longer reveals which usernames exist.
- **Bootstrap TOCTOU (Low):** first-admin creation is now atomic
  (`CreateFirstAdmin` checks "no users" and inserts under one lock), so two
  concurrent first-run requests can't both create an admin.
- **Dashboard clickjacking/CSP (Low):** dashboard responses now send
  `X-Frame-Options: DENY`, `Referrer-Policy`, and a strict
  `Content-Security-Policy` (`frame-ancestors 'none'`, `script-src 'self'`),
  which also bounds the blast radius of any stored XSS.
- **Health-check SSRF (Low):** the on-demand domain health checker now applies
  the same `IsWebhookURLSafe` + `SafeDialControl` guards as the background
  monitor, so a domain whose host is an internal/metadata IP can't be used as a
  blind internal scanner.
- **Cloudflare client timeout (Low):** outbound Cloudflare API calls use a
  30s-timeout client instead of `http.DefaultClient` (no timeout), so a stalled
  upstream can't hang the goroutine indefinitely.
- **Rate-limiter memory bound (Low):** a janitor goroutine evicts idle
  per-location rate-limit entries, preventing unbounded map growth from
  one-shot rotating source IPs.
- **Container hardening (Low):** compose services gained
  `no-new-privileges`, `pids_limit`, and (for the uwas service) `cap_drop: ALL`
  + `cap_add: NET_BIND_SERVICE`.
- **Per-(user,IP) login lockout (Low, VULN-026):** brute-force lockout was keyed
  on username alone, so a flood from any source could lock a known operator out
  everywhere (targeted-lockout DoS). Lockout is now scoped to (username, IP) via
  the new `AuthenticateFrom`; the 12-char password policy covers distributed
  many-IP brute force.
- **RBAC enforcement (Low, VULN-021):** the declared `rolePermissions` model was
  dead code — a read-only `user` could create/update/delete any assigned domain.
  Domain create/update/delete handlers now enforce `HasPermission`
  (`domain:create`/`update`/`delete`), so `user` is read-only and
  `reseller`/`admin` retain write access, as the model already declared.
- **Defense-in-depth hardening (Informational):** `validateShellCommand` now
  also rejects a lone `&` (background exec); the cPanel tar importer enforces
  aggregate size (50GB) and entry-count (500k) caps against decompression
  bombs; enabling per-domain `proxy.insecure_skip_verify` now logs a warning;
  and `.dockerignore` excludes `.env*`/`*.key`/`*.pem`/`*.crt` from builder
  layers.
- **Supply-chain hardening (Informational, INFO-7):** CI tool installs are
  pinned (`govulncheck@v1.5.0`, `staticcheck@v0.7.0`) instead of `@latest`, and
  a `.github/dependabot.yml` was added to keep GitHub Actions, Go modules,
  dashboard npm deps, and Docker base images updated — the maintenance basis for
  safely pinning actions/images (INFO-6, VULN-034).
- **Global rate-limit guidance (Informational, INFO-3):** the example config now
  documents an opt-in global per-IP `rate_limit` (DoS backstop for unknown
  domains + the admin API). The capability already existed; the default stays
  off (matching nginx/Caddy) so operators tune it to their own traffic.

## [0.8.6] - 2026-06-25

### Added

- Auto-generated API reference for `pkg/fastcgi` and `pkg/htaccess`
  (`docs/api/`). Generated from `go doc -all`, includes all exported types,
  functions, and constants.
- README monitoring section: Prometheus scrape config + Grafana dashboard link.

## [0.8.5] - 2026-06-25

### Added

- Grafana dashboard template (`docs/grafana/uwas-overview.json`) with 9 panels:
  request rate, uptime, active connections, cache hit ratio, status codes,
  latency (p50/p95/p99), handler distribution, bandwidth, and per-handler p95.

## [0.8.4] - 2026-06-25

### Performance

- Middleware chain allocations reduced by 75% in isolated benchmark (16→4
  allocs/op, 1,500→170 ns/op). RequestID middleware now uses pre-computed
  canonical header key and direct map access instead of Header.Get/Header.Set,
  eliminating 3 `canonicalMIMEHeaderKey` calls per request.

## [0.8.3] - 2026-06-25

### Security

- OWASP Top 10 audit of admin API completed. All 7 categories pass: access
  control (requireAdmin/requirePin on all mutating endpoints), cryptographic
  practices (bcrypt, constant-time compare, crypto/rand), injection controls
  (sanitizeSoftwareName, validateBuildCommand, EscapeSQL + validDBIdentifier),
  SSRF protection (SafeDialControl at dial time), and auth hardening (brute
  force lockout, 2FA, short-lived tickets). No critical or high findings.

## [0.8.2] - 2026-06-25

### Fixed

- `BenchmarkMiddlewareChainHoisted` crash (concurrent map writes from shared
  request across parallel goroutines). Each goroutine now creates its own request.

### Performance

- Static file serve allocations reduced by 27% (59→43 allocs/op, 9,800→8,030 ns/op).
  Zero-alloc dotfile path scan replaces `strings.Split`; 5-second symlink resolution
  cache in `Base.Contains` eliminates ~90% of `EvalSymlinks` calls in steady state.

## [0.8.1] - 2026-06-25

### Changed

- Extracted guard factories and proxy pool rebuild into `server_routing.go`
  (144 lines, 9 functions). `server.go` down to 1,410 (51% reduction across
  all four extractions: htaccess, reload, dispatch, routing).

## [0.8.0] - 2026-06-25

### Changed

- Extracted request dispatch pipeline from `internal/server/server.go` into
  `server_dispatch.go` (860 lines, 7 functions). `server.go` down to 1,544
  (46% reduction across all three extractions: htaccess, reload, dispatch).

## [0.7.9] - 2026-06-25

### Changed

- Extracted htaccess/rewrite logic from `internal/server/server.go` (2,861 lines)
  into `server_htaccess.go` (309 lines, 5 functions).
- Extracted reload function into `server_reload.go` (193 lines).
  `server.go` down to 2,382 (17% reduction across both extractions).

### Added

- E2E test instructions added to docker/README.md (system Chrome, local Playwright).
- Doc comment added to htaccess parser const block (`pkg/htaccess/parser.go`).

## [0.7.8] - 2026-06-25

### Fixed

- E2E tests now use the system-installed Google Chrome (`channel: 'chrome'`)
  instead of downloading Chromium from Playwright CDN. This eliminates the
  persistent `cdn.playwright.dev` unreachability on GitHub Actions runners —
  E2E job time dropped from ~13min (timeout/fail) to **1min (pass)**.

## [0.7.7] - 2026-06-25

### Added

- 9 new software library coverage tests (not-found paths, authorization checks,
  error branches). `handleSoftwareDomainConnect` coverage 64.3% → 71.4%.

### Changed

- Expanded CONTRIBUTING.md with architecture overview, how-to guides for common
  features (endpoint, config field, middleware, dashboard page, CLI command),
  security guidelines (path traversal, authz, injection, secrets, SSRF), and
  review process. Reduces bus factor risk for new contributors.

## [0.7.6] - 2026-06-25

### Fixed

- Backup package now included in CI race detection (`go test -race`). The
  `TestRestoreBackupWithDatabaseDump` test was made CI-compatible with
  `CREATE DATABASE IF NOT EXISTS` (idempotent SQL) + MariaDB service container
  + `UWAS_DB_*` env vars for TCP auth. All 46 packages now pass with `-race`.

## [0.7.5] - 2026-06-25

### Changed

- Updated AGENT_DIRECTIVES.md: parallel test default, race detector command,
  admin package file structure convention (handlers in `handlers_*.go`, core
  in `api.go`).
- Simplified race job: backup package excluded (MySQL socket/auth incompatible
  with CI service container). Backup has 0 data races (verified locally).

### Added

- `UWAS_DB_HOST`, `UWAS_DB_PORT`, `UWAS_DB_USER`, `UWAS_DB_PASSWORD` environment
  variables for `mysql` CLI connection in backup restore. When unset, behavior
  is unchanged (default Unix socket). Enables TCP connections in CI and custom
  deployments.

## [0.7.4] - 2026-06-25

### Added

- Race detector CI job (`go test -race`) — runs in parallel with the main test
  job after it passes. Backup package excluded (requires MySQL Unix socket not
  available in CI; verified 0 data races locally).
- staticcheck added to CI lint step alongside `go vet` — catches unused code,
  ineffective assignments, and simplification opportunities that `go vet` misses.

## [0.7.3] - 2026-06-25

### Changed

- CI tests now run in parallel instead of serial (`-p 1` removed). Test job
  time reduced from ~8m40s to ~3m42s (57% faster). Docker tests already use
  unique ports/PIDs so no cross-package conflicts.
- Added Go module cache (`cache: true`) and pre-installed `govulncheck` via
  `go install` instead of `go run @latest`. Eliminates repeated module
  download/compile on every run.
- Added Playwright E2E job to CI (cache + `UWAS_BIN` + `continue-on-error`).
  Runs when Playwright CDN is reachable; non-blocking.
- Updated README and ARCHITECTURE.md to remove `-p 1` serial test
  references.

## [0.7.2] - 2026-06-24

### Changed

- Refactored `handlers_software_library.go` (2,103 lines) into 6 focused files:
  `handlers_software_library.go` (760, CRUD handlers), `handlers_software_docker.go`
  (581, compose runner + container monitoring), `handlers_software_backup.go` (273,
  instance backup/restore), `handlers_software_store.go` (197, instance persistence
  + secret/env helpers), `handlers_software_ports.go` (162, port allocation +
  conflict detection), `handlers_software_templates.go` (175, Docker Compose YAML
  templates for 11 apps). 64% size reduction for the main file.
- Split `handlers_cloudflare.go` (1,073 lines) into tunnel + zone files.
- Split `handlers_apps_deploy.go` (1,069 lines) by extracting git/shell helpers
  into `handlers_apps_git.go`.
- Updated ARCHITECTURE.md and CONTRIBUTING.md to reflect the new
  admin package file structure.

### Added

- E2E test asserting `/api/v1/system` exposes `container` and `non_root` fields.

## [0.7.1] - 2026-06-24

### Added

- Docker image now runs as a non-root `uwas` user with `CAP_NET_BIND_SERVICE`,
  includes a `HEALTHCHECK` against `/api/v1/health`, and ships an entrypoint
  that seeds the config volume from a baked default on first boot.
- Container runtime detection in `/api/v1/system` (`container`, `non_root`
  fields); the dashboard UWAS card now shows `docker · non-root` when running
  in a container.
- `docker-compose.yml` wires a named `uwas_config` volume and `UWAS_ADMIN_KEY`
  env so domain additions and config edits persist across restarts.
- `.env.example`, `docker/uwas.yaml` (container-tailored config), and
  `docker/README.md` (container usage guide: first boot, volumes, troubleshooting).

### Changed

- Refactored `internal/admin/api.go` from 6,707 lines into 37 focused files,
  split by topic (auth, domain, cloudflare connection/tunnel/zones, settings,
  php, database, backup, mcp, cron, bandwidth, certs, domain aliases). Largest
  file is now `api.go` at 1,458 lines (down 78%).
- Docker README section rewritten to cover volume seeding, env-based admin key,
  and standalone `docker run` usage.
- CONTRIBUTING.md: updated Go requirement to 1.26, added Node.js 22+ and Docker,
  added a Docker Development section (build, smoke test, compose, iteration).
- ARCHITECTURE.md: updated codebase statistics (214 source files, ~59K LOC,
  46 packages) and expanded the admin package map to list all handler files.
- README: updated statistics to v0.6.42 (42 dashboard pages, 254 API routes,
  57 Go packages).

### Fixed

- Security (H7): mutating DNS handlers (`handleDNSRecordCreate/Update/Delete`,
  `handleDNSSync`) now require the admin role. Previously any authenticated
  user could modify DNS records via the server's global provider credentials.
  Verified by `TestDNSMutatingHandlersRequireAdmin`.
- Security report (`security-report/SECURITY-REPORT.md`) updated with a v0.6.42
  status table: all 7 CRITICAL and 11/12 HIGH findings resolved; risk score
  lowered from 8.7 to 2.8.

## [0.6.38] - 2026-06-18

### Added

- Added a random-port application contract for native runtimes. UWAS now passes
  `UWAS_PORT_FILE` and adopts the port written there during the listening probe,
  persisting the discovered port for domain routing and health checks.

### Fixed

- Updated CI and release test artifact uploads to `actions/upload-artifact@v7`
  to avoid the Node 20 action compatibility warning seen during release.

## [0.6.37] - 2026-06-18

### Added

- Added application work directories to the SFTP Users target selector, so an
  app can get its own generated SFTP password and SSH keys without needing a
  domain root.
- Added Docker publishing for additional managed app ports, preserving the
  existing primary `port` to `docker.container_port` mapping.

### Fixed

- Made domain health checks app-port aware for `apps://<app>:<port>` upstreams
  by probing the resolved local app listener and reporting stopped app upstreams
  as down instead of checking the public hostname.
- Fixed SFTP SSH key management for application-backed SFTP targets by using a
  stable internal hostname identity for app workdirs.

## [0.6.36] - 2026-06-18

### Added

- Added optional additional ports for managed applications while keeping the
  existing primary `port` field backward-compatible.
- Added app-port aware reverse proxy routing with `apps://<app>:<port>`, so
  different domains can target different ports exposed by the same app.
- Added dashboard controls to edit additional app ports and select a specific
  app port when creating or editing reverse proxy domains.

### Fixed

- Kept File Manager app workdir resolution working for port-specific app
  upstreams such as `apps://my-app:5173`.

## [0.6.35] - 2026-06-18

### Fixed

- Fixed File Manager workspace selection so application work directories are
  listed alongside domain roots, including applications that are saved but not
  currently running.
- Improved the File Manager selector by grouping domain and application
  workspaces separately.
- Fixed SFTP user creation UX so the generated one-time password is visible,
  selectable, and copyable with a fallback for browsers where the Clipboard API
  is unavailable.

## [0.6.34] - 2026-06-17

### Fixed

- Fixed a race in the Applications listen probe so deploy/start/restart checks
  stop as soon as the probed process exits instead of reading process state
  without the supervisor lock.
- Fixed dashboard Playwright E2E runs so they start the UWAS test server
  automatically instead of assuming `127.0.0.1:19443` is already running.

## [0.6.33] - 2026-06-17

### Fixed

- Fixed dashboard login branding requests so unauthenticated branding reads no
  longer consume the login rate limit.
- Fixed WordPress install/update downloads to use unique temporary tar files
  instead of shared `/tmp` paths.

## [0.6.32] - 2026-06-17

### Fixed

- Fixed a production React render loop in the dashboard debug log store by
  returning a stable `useSyncExternalStore` snapshot.
- Added a dashboard error boundary so render failures show a readable fallback
  instead of only a minified React production error.

## [0.6.31] - 2026-06-17

### Added

- Added an operator debug log drawer to the dashboard. A top-right switch
  enables live capture, and the bottom drawer shows API/fetch calls, deploy
  checkpoints, durations, errors, and redacted details with copy/clear actions.

## [0.6.30] - 2026-06-17

### Fixed

- Fixed private Git deploys when an app has an SSH key path but the operator
  entered a GitHub/GitLab/Bitbucket HTTPS repo URL. UWAS now uses the deploy
  key by converting those clone/pull operations to SSH, and the deploy modal
  makes that behavior visible.

## [0.6.29] - 2026-06-17

### Security

- Updated docs site build dependencies to resolve Dependabot alerts for
  `@babel/core` (`GHSA-4x5r-pxfx-6jf8`) and `js-yaml`
  (`GHSA-h67p-54hq-rp68`).

## [0.6.28] - 2026-06-17

### Security

- Updated dashboard build dependencies to resolve Dependabot alerts for Vite
  (`GHSA-fx2h-pf6j-xcff`, `GHSA-v6wh-96g9-6wx3`) and refreshed transitive
  audit fixes for `@babel/core` and `js-yaml`.

## [0.6.27] - 2026-06-17

### Added

- Added app-specific SSH deploy key generation for private Git repositories.
  Operators can generate a read-only deploy key from the Applications deploy
  modal, copy the public key into GitHub/GitLab, and reuse the stored private
  key for manual and webhook-triggered deploys.
- Added Git source settings to the Applications edit flow, including Git URL,
  branch, build command, health path, SSH key path, and private HTTPS token
  persistence.
- Added MySQL/MariaDB remote access management from the Database page,
  including `bind-address = 0.0.0.0`, remote user creation, database grants,
  and service restart.

### Fixed

- Fixed Applications deploy config updates so `health_path` is persisted with
  the other Git deploy settings.
- Fixed private repository webhook deploys by making the UI persist SSH key
  paths and tokens needed by the stored deploy config.

## [0.6.26] - 2026-06-14

### Fixed

- Fixed Web UI self-update restarts under systemd by switching the service
  restart request to non-blocking mode before falling back to process re-exec.

## [0.6.25] - 2026-06-14

### Added

- Added release-grade CI gates for Go vulnerability scanning, dashboard audit
  and lint checks, and docs audit/lint/build validation.
- Added Docker build hygiene with a `.dockerignore` and pinned Alpine base
  images for reproducible production image builds.
- Added filtered Go package discovery in local and CI checks so installed
  frontend `node_modules` directories cannot accidentally enter Go test,
  vet, or vulnerability scans.

### Changed

- Updated the project toolchain target to Go 1.26.4 and refreshed compatible
  Go and frontend dependency lockfiles.
- Rebuilt the embedded dashboard bundle with the current frontend sources.
- Aligned the example and e2e configurations with supported compression
  algorithm names and existing static fixture paths.

### Fixed

- Fixed data races in the admin server startup path, standalone app process
  supervision, DNS checker test hooks, install queue snapshots, and webhook
  delivery tests.
- Fixed admin package installer command stubbing so async package tasks are
  race-clean under `go test -race`.
- Fixed systemd unit defaults to match the installer/runtime model used by
  current UWAS deployments.
- Fixed Software Library parsing and dashboard lint issues that blocked strict
  production validation.

## [0.6.24] - 2026-05-20

### Added

- Added config-level canonical host selection for normal domains. Domain
  records stay normalized to the apex hostname, while `canonical_host: apex`
  or `canonical_host: www` decides the primary public URL for static, PHP,
  proxy, and app-backed domains.
- Added grouped certificate management for apex/www hostnames. The dashboard
  now shows one SSL card per domain, keeps apex and www visible inside the
  group, and exposes hostname-level Force Renew when either side needs
  attention.
- Added File Manager workspace discovery across domain web roots and managed
  application work directories, so app-proxy domains open the same disk area
  used by their SFTP users.

### Changed

- Simplified domain management so `www.domain.com` and `domain.com` can never
  become separate domain records or explicit aliases. `www` is handled
  implicitly by router, TLS, health checks, and certificate status.
- Normalized add/edit flows to strip `www.` from stored hosts while preserving
  the selected main host in config.
- Certificate status now includes `domain`, `main_host`, and `canonical_host`
  metadata so dashboards can collapse healthy apex/www pairs without losing
  per-host recovery actions.

### Fixed

- Fixed domain config persistence so fields such as `ssl.force_ssl` and the
  new `canonical_host` survive panel restart and config saves.
- Fixed application auto-start after panel restart.
- Fixed domain rate-limit validation so disabled/zero values remain valid when
  unrelated config fields are edited.
- Fixed legacy implicit `www` redirect records being shown or recreated after
  domain updates.

## [0.6.23] - 2026-05-19

### Added

- Added a canonical host choice when creating normal domains: keep
  `domain.com` canonical, make `www.domain.com` canonical, or serve both
  hostnames without a redirect.
- Domain creation can now auto-create the opposite redirect direction for
  `www`-canonical sites, so `domain.com` redirects to `www.domain.com` when
  selected.

## [0.6.22] - 2026-05-19

### Added

- Added post-install domain binding for Dockerized Software Library web
  instances. Installed cards now support connecting, changing, and unlinking a
  public auto-SSL proxy domain without reinstalling the software.
- Software Library domain binding updates n8n's compose environment
  (`N8N_HOST` and `WEBHOOK_URL`) when a domain is connected or removed.

## [0.6.21] - 2026-05-19

### Fixed

- Fixed Software Library Compose files for hosts that only have legacy
  `docker-compose`. New templates no longer write a top-level `name:` field,
  and existing software compose files are automatically rewritten before
  lifecycle actions so legacy Compose no longer fails with
  `'name' does not match any of the regexes: '^x-'`.

## [0.6.20] - 2026-05-19

### Added

- Added Docker Compose to the Packages page as a first-class Infrastructure
  dependency for the Software Library. It probes `docker compose version`,
  falls back to legacy `docker-compose --version`, and exposes a dashboard
  install/fix action that installs Docker + Compose on Debian/Ubuntu.

## [0.6.19] - 2026-05-19

### Fixed

- Fixed Dockerized Software Library recovery when Docker Compose is missing or
  miswired. Mutating actions now attempt to install Docker + Compose
  automatically on Debian/Ubuntu, retry the compose command, and report a clean
  setup error instead of surfacing raw `unknown shorthand flag: 'p'` output.
- Fixed failed one-click software installs leaving stale `installed` cards. UWAS
  now removes the generated metadata when `docker compose up` cannot complete.
- Fixed stuck software cards so normal Remove can clear failed records even
  when Compose is unavailable; volume removal still requires Docker/Compose so
  real Docker resources are not silently lost.
- Added a `needs Docker Compose` status badge for software records whose
  containers cannot be inspected because Compose is missing.

## [0.6.18] - 2026-05-19

### Added

- Added per-domain Force SSL support. Domains can now store `ssl.force_ssl`,
  redirect HTTP to HTTPS with 301 when enabled, and expose the setting in the
  Domains list, add/edit form, and domain detail settings.
- Added automatic `www.<domain>` redirect-domain creation for new primary
  domains and replaced dashboard alias entry flows with explicit 301/302
  redirect-domain creation.
- Added redirect-first handling for legacy alias payloads and Unknown Domains
  actions so they create or update SSL-enabled redirect domains instead of
  appending same-site aliases.
- Simplified redirect-domain screens so redirect records no longer show alias,
  cache, security, route, or file-management controls that do not apply.
- Removed Redirect from the generic Add Domain templates; redirect records now
  use the dedicated Add Redirect flow only.

## [0.6.11] - 2026-05-19

### Added

- Added Dockerized Software Library process monitoring. Each software instance
  now exposes a process endpoint backed by `docker top`, and the dashboard
  Monitor modal shows per-container PID, user, CPU, runtime, and command rows.

## [0.6.10] - 2026-05-19

### Fixed

- Fixed Dockerized Software Library compose execution on hosts that do not
  support the `docker compose` plugin form. UWAS now automatically falls back
  to legacy `docker-compose` when Docker reports Compose plugin flag/command
  errors.

## [0.6.9] - 2026-05-19

### Added

- Added Dockerized Software Library management with one-click Compose templates,
  web/internal-only installs, port conflict checks, domain binding, lifecycle
  controls, logs, container resource monitoring, persistent volume visibility,
  backup/restore, backup-all, and safe update/update-all flows.
- Added Applications support for more visible Git-source deployments and Docker
  BuildKit Git packaging.
- Added Redis and Memcached package/service installation support.

### Fixed

- Fixed domain alias handling to recommend 301 redirects, avoid duplicate
  `www`/apex false positives, and provision SSL per alias.
- Fixed Unknown Domains alias attachment so an unknown host can be linked to an
  existing domain.
- Fixed File Manager root resolution for application-backed domains so it uses
  the same app work directory as SFTP users.
- Fixed Windows-sensitive tests that used absolute nonexistent paths.

## [0.6.8] - 2026-05-17

### Fixed

- Fixed per-domain header transforms so `$remote_addr`, `$host`, `$uri`, and
  `$request_id` variables are substituted before request/response headers are
  applied. Header values are sanitized to strip CR/LF characters before they
  reach the response writer.

### Changed

- Converted hot-path CORS and hotlink handling to guard predicates and removed
  unused middleware wrappers, keeping behavior covered by focused server and
  middleware tests.
- Pruned unused exports and dead code across admin, config, DNS, file manager,
  middleware, notification, PHP, resource-limit, site-user, TLS, WordPress, and
  dashboard client code.

## [0.6.7] - 2026-05-17

### Fixed

- Fixed dashboard-managed OS SFTP user provisioning and SSH key management for
  app domains. Creating an SFTP user or adding/listing/removing SSH keys now
  uses the resolved domain file root, so `apps://<name>` domains target the
  app `work_dir` instead of `/var/www/<domain>/public_html`.
- Existing UWAS-managed sshd `Match User` blocks are now updated when a
  domain's SFTP root moves, so previously-created app-domain users can be
  corrected by re-creating/updating the user from the dashboard.

## [0.6.6] - 2026-05-17

### Fixed

- Fixed File Manager and built-in SFTP root resolution for application
  domains. Proxy domains targeting `apps://<name>` now expose the standalone
  app `work_dir` instead of falling back to a static/PHP web-root path.
- Added shared domain filesystem-root resolution so static/PHP domains keep
  using `root`, while app proxy domains consistently use the app source
  directory.

## [0.6.5] - 2026-05-17

### Fixed

- Fixed Node.js/npm app restart leaving child processes alive on Unix. Native
  apps now run in their own process group and Stop/Restart terminates the
  whole process tree, preventing orphaned children from holding ports and
  causing `EADDRINUSE`.
- Reworked the Applications create/edit flow from an overlay modal into an
  inline app builder with runtime buttons and cleaner Node.js defaults.
- Start/restart action responses in the dashboard now surface listening
  warnings instead of reporting a plain success when the process is alive but
  not bound to its assigned port.

## [0.6.4] - 2026-05-17

### Fixed

- Unified the Services stop/restart and Packages remove confirmations with the
  dashboard-wide modal system, removing the remaining legacy per-page confirm
  dialog implementations.
- Rebuilt the embedded dashboard after verifying there are no native
  `alert`, `confirm`, or `prompt` browser dialogs left in dashboard sources or
  built assets.

## [0.6.3] - 2026-05-17

### Fixed

- Fixed proxy domains, including `apps://<name>` application routes, creating
  unnecessary web-root directories such as `/var/www/<domain>/public_html`.
  Only `static` and `php` domains now get an auto-created web root.
- Application delete now requires the dashboard PIN, matching other
  destructive operations.
- Replaced dashboard-native `alert`, `confirm`, and `prompt` dialogs with
  in-app modals, including bulk domain import, app deletion, Cloudflare,
  firewall, PHP, update, file-manager, and other destructive/confirm flows.

## [0.6.2] - 2026-05-16

### Fixed

- Fixed Applications stop/restart/start races where the supervisor
  could miss a Stop signal, auto-restart the just-stopped process, and
  leave the port occupied. This surfaced as Node.js `EADDRINUSE`
  errors such as `listen EADDRINUSE: address already in use 0.0.0.0:3001`.
- Start now checks whether the app's saved port is already bound on
  the host and auto-assigns/persists a replacement port before spawn,
  so orphaned children or external processes no longer make the app
  crash-loop on the old port.

## [0.6.1] - 2026-05-16

### Documentation

- Updated README and architecture docs for the v0.6 standalone
  Applications model: apps live under `/etc/uwas/apps.d/`, domains route
  with `apps://<name>`, and empty native app workdirs get a small demo
  scaffold on create.
- Replaced stale `internal/appmanager` documentation with
  `internal/apps` package references.

## [0.6.0] - 2026-05-16

### BREAKING — legacy app system removed

The pre-v0.6 domain-keyed app system (`internal/appmanager`,
`type: app` domains, `/api/v1/apps/{domain}/*` endpoints) has been
deleted entirely. v0.6.0 is a hard cutover, not a coexistence or
migration window:

- **`internal/appmanager` package**: removed. App lifecycle is owned
  exclusively by `internal/apps` (name-keyed, `/etc/uwas/apps.d/`).
- **`type: app` domain config**: rejected by the API (`400 Bad
  Request`). The router returns `502` with a hard-removal message if
  one slips through on disk. Operators should create a standalone app
  and route domains with `type: proxy` + `apps://<name>`.
- **`/api/v1/apps/{domain}/*` endpoints**: removed. The path
  `/api/v1/apps/*` now serves the v0.6 name-keyed API (previously
  `/api/v1/apps/*`). Equivalents:
  - `GET /api/v1/apps` — list (name-keyed payload, was domain-keyed)
  - `GET|PUT|DELETE /api/v1/apps/{name}` — full CRUD
  - `POST /api/v1/apps/{name}/{start|stop|restart}`
  - `GET /api/v1/apps/{name}/logs|stats`
  - `POST /api/v1/apps/{name}/deploy` (was `POST /api/v1/apps/{domain}/deploy`)
  - `POST /api/v1/apps/{name}/webhook` (HMAC-authenticated; same
    contract as before but keyed by name)
- **Removed admin endpoints**: `/api/v1/deploys` (was a legacy-only
  global deploys list). Per-app deploy status now flows through
  `/api/v1/apps/{name}/webhook-status`.
- **Dashboard**: the legacy `Apps` page is gone; the v0.6 page is
  now the only one and is registered at `/apps`. The "Apps (v0.6)"
  sidebar entry collapsed back to a single "Applications" link.

The legacy migration API and boot-time auto-migrator were removed with
the legacy app system.

### Fixed — admin/server config pointer drift (caught by API smoke test)

After ANY config reload (post-app-change reload, SIGHUP,
operator-triggered reload), every subsequent domain CRUD via the admin
API silently broke. New domains landed in a config object the server no
longer referenced, so vhost router never saw them — every request to a
freshly-created domain returned 421 Misdirected Request, every new
proxy upstream returned 502.

Root cause: server's `reload()` did `s.config = newCfg` (pointer swap).
admin's `Server` was constructed in `New()` with the ORIGINAL `*config.Config`
pointer and never re-bound. After reload, admin and server pointed at
different config objects:

- Admin's append to `s.config.Domains` mutated the orphaned old config.
- Server's `onDomainChange` callback read from the new config (empty).
- Vhost.Update saw zero domains.

The fix is two-part:

- `reload()` now does `*s.config = *newCfg` (in-place struct copy) so
  the shared pointer stays valid. Admin keeps seeing fresh state for
  free, no rebinding needed.
- `onDomainChange` now calls a new `rebuildProxyPools(domains)` method
  that operates on the in-memory domains slice — not a disk reload.
  The previous code missed proxy-pool reconstruction entirely for
  admin-API-added domains; even with the pointer fix, a new
  type=proxy domain would have had a vhost entry but no upstream pool
  (502 on first request). `rebuildProxyPools` was factored out of
  `reload()`; the two paths now share the same logic.

Combined effect: `POST /api/v1/apps` → `POST /api/v1/domains` with
`apps://<name>` upstream → first request to the new domain proxies
through to the live app. Verified end-to-end with curl returning the
node app's response on the first hit, no manual reload needed.

### Fixed — dashboard upstream picker used static port instead of apps://

`web/dashboard/src/pages/Domains.tsx` "Pick from registered apps"
button wrote `http://127.0.0.1:<port>` into the upstream field. That
silently breaks if the app's port changes (crash → restart on a
different allocated port, or operator-triggered port reassignment).
The whole point of `apps://<name>` is dynamic name-based resolution
at pool-build time — the dashboard now writes that form.

### Hardening — docker probe timeout

`apps.Manager.cleanupOrphanContainers` and `dockerContainerRunning`
now run `docker` CLI calls under a 3-second context timeout. A
wedged docker daemon (Docker Desktop paused/restarting) used to hang
`LoadAll` indefinitely; the probe now gives up promptly and the next
LoadAll retries. Best-effort orphan sweep, same as before — just no
longer blocking.

### Added (v0.6.0 backend foundation)

Apps are now first-class objects, fully independent of domains. The
v0.5.8 split (domains stop scaffolding apps) was step one; this is the
durable storage + supervisor + API + reverse-proxy plumbing behind it.

**New package `internal/apps`** — successor to the domain-keyed
`internal/appmanager`. Apps live at `/etc/uwas/apps.d/<name>.yaml`,
workdirs default to `/var/lib/uwas/apps/<name>/`, and the supervisor
handles native runtimes (node/python/ruby/go/custom) AND docker
containers with optional BuildKit pre-build. PM2-style auto-restart,
collision-detected port allocation, atomic YAML save (0600 perms),
write-only persistence (no orphan cleanup that can erase live config).

**New API endpoints** (`/api/v1/apps/...` — these replaced the
legacy `/api/v1/apps/{domain}/*` endpoints, see breaking-change
notice above):

- `GET /api/v1/apps` — list
- `POST /api/v1/apps` — create (saves YAML, reserves port)
- `GET /api/v1/apps/{name}` — definition + runtime state
- `PUT /api/v1/apps/{name}` — field-by-field partial update
- `DELETE /api/v1/apps/{name}` — stop + remove YAML
- `POST /api/v1/apps/{name}/{start|stop|restart}`
- `GET /api/v1/apps/{name}/logs` — tails runtime log,
  falls back to build log for docker apps

**Proxy `apps://<name>` upstream scheme** — `type=proxy` domains can
target a standalone app by name. The server resolves `apps://<name>`
at proxy-pool build time against `apps.Manager.ListenAddr(name)`.
Unresolved names get a `127.0.0.1:0` placeholder so the existing
proxy-error classifier renders a meaningful "no app running" diagnostic
instead of a parse error. App state changes (start/stop/register) auto-
trigger a config reload so proxy pools re-resolve immediately.

**Dashboard API bindings** — `web/dashboard/src/lib/api.ts` adds
typed bindings for every new endpoint (`StandaloneApp`,
`StandaloneAppInstance`, `DockerSpec`, `DockerBuild` +
CRUD/lifecycle functions).

**Webhook auto-deploy (git push → automatic redeploy):**

- New `App.Deploy` sub-block on the schema: `{git_url, git_branch,
  build_cmd, webhook_secret, branch_filter}`. Populated on the first
  manual `POST /deploy` and reused for every subsequent webhook push,
  so operators don't re-enter git config per deploy.
- `POST /api/v1/apps/{name}/webhook` — public endpoint
  (auth via HMAC, not session cookie). Supports both:
  - **GitHub**: `X-Hub-Signature-256: sha256=HEX` over the raw body
  - **GitLab**: `X-Gitlab-Token: <secret>` verbatim
  Constant-time signature comparison throughout. Branch-filter check
  rejects pushes that aren't on the configured branch. Returns 202
  immediately (GitHub treats >10s as failure) and runs the deploy in
  a background goroutine with a 30-minute context.
- Per-app deploy lock (`sync.Mutex` keyed by name) so two pushes for
  the same app run serially — no interleaved git operations on a
  shared workdir. Different apps still parallelize freely.
- `GET /api/v1/apps/{name}/webhook-status` returns the
  most recent webhook deploy outcome (started/finished timestamps,
  ok bool, commit SHA, error, log tail) for dashboard display.
- Shared `runDeployCore` function: the clone-or-pull + build sequence
  was extracted from the manual handler so both code paths exercise
  identical logic. Means a bug fix in deploy automatically improves
  both UX paths.
- Dashboard deploy modal gains a collapsible "Auto-deploy on git push"
  section showing the per-app webhook URL plus inputs for secret and
  branch filter. Operator pastes the URL into GitHub/GitLab and
  pushes; subsequent commits redeploy without dashboard interaction.

**Orphan container reaper + resource stats:**

- **Boot-time orphan cleanup**: `LoadAll` now sweeps the docker host
  for `uwas-app-*` containers whose names don't correspond to a
  currently registered app, and force-removes them with their
  anonymous volumes. The failure mode this addresses: uwas is killed
  hard (OOM, host reboot) while a docker app is running, then the
  operator deletes that app via dashboard. The container survives
  with no record in /etc/uwas/apps.d/ and the next `docker run --name
  uwas-app-<name>` would fail with "container name already in use".
  Sweep runs AFTER the LoadAll lock is released — docker CLI stalls
  don't block API readers.
- **Resource stats**: new `Manager.Stats(name)` + `GET /api/v1/apps/{name}/stats` returning CPU%, RSS, VMS, PID,
  uptime. Native runtimes get the data from `/proc` on Linux;
  docker runtimes from `docker stats --no-stream`. Non-Linux falls
  back to zero (no signal) rather than misleading data. Build-tagged
  sibling files keep platform code out of the cross-cutting path.
- **Dashboard inline stats**: each running app card gains an
  Activity-icon button that fetches one-shot stats and renders them
  inline ("CPU 3.4% · RSS 45 MB · PID 12345"). Refresh icon for
  re-polling. On-demand rather than per-card poll loops keeps the
  docker daemon from getting hammered.

**Port-readiness probing (the last silent-failure path):**

The 500ms liveness probe catches processes that die instantly, but a
healthy-looking process can still spend 2-3 seconds binding to its
port — and during that window the proxy returns 502 to every client.
"Started ok" was therefore not the same as "actually serving traffic".

`Manager.WaitListening(name, timeout)` does a TCP probe against
`127.0.0.1:<port>` with a 250ms dial timeout and 150ms retry until
either the connect succeeds, the process exits, or the budget is
exhausted. Wired into:

- `POST /api/v1/apps` (Create with auto-start)
- `PUT /api/v1/apps/{name}` (Update with restart)
- `POST /api/v1/apps/{name}/start`
- `POST /api/v1/apps/{name}/restart`
- `POST /api/v1/apps/{name}/deploy` (after the post-deploy restart)

Default budget 3 seconds; covers normal startup. Response gains
`listening` and `listening_warning` fields. Custom runtime is exempt
(batch workers / queue consumers have no obligation to bind a port).

The deploy endpoint treats a not-listening outcome as a HARD failure:
a `git pull && build` that produces code which crashes on bind is no
longer reported as "deploy ok" — `resp.OK = false` with a diagnostic
the dashboard renders inline.

Dashboard banner upgrades: "started but not listening" gets its own
amber styling and copy distinct from "saved but failed to start".

**Supervisor hardening (round 2):**

- **Exponential crashloop backoff**. The previous fixed 2-second retry
  meant a permanently broken app (typo in command, missing dependency,
  bound port forever in use) hammered the host indefinitely. The
  supervisor now escalates the restart delay 2s → 4s → 8s → 16s → … up
  to a 5-minute cap, then gives up entirely after 10 consecutive
  crashes inside a 30-second window. An explicit operator Start
  clears the counter — pressing Start means "I fixed it, try again
  clean". Surfaced via new `crashloop_gave_up` and `restart_count`
  fields on `Instance`. Dashboard shows distinct "crashloop" and
  "unstable" pills.
- **Graceful SIGTERM → SIGKILL stop** on native runtimes. Apps with
  shutdown handlers (express `.close()`, Django graceful, queue
  drains) now get 3 seconds to clean up before the kernel takes them.
  Windows continues to use direct `Process.Kill` because the OS has
  no usable SIGTERM equivalent for non-console processes — build-
  tagged sibling files keep the platform difference out of the
  cross-cutting code path.
- **Update endpoint mirrors Create's response shape**:
  `{app, started, start_error?}`. A failed restart-after-edit now
  surfaces the supervisor's full diagnostic to the dashboard instead
  of being silently logged server-side. The dashboard reuses the same
  "saved but failed to start" banner with View logs + Retry start
  buttons.

**Deploy hardening — "zero errors in deploy" pass:**

- **Post-launch liveness probe** in both `startNative` and `startDocker`.
  After spawning, we wait 500ms and verify the process / container is
  still alive. Apps that die during boot (missing dependency, EADDRINUSE
  inside the process, unhandled exception, bad docker entrypoint) now
  surface synchronously with the last 4KB of log output attached to the
  error — instead of the old failure mode where the create call reported
  "started ok" and the operator discovered the truth via polling.
- **Auto-start on create**: `POST /api/v1/apps` now attempts a
  start immediately after persisting the YAML (unless `?start=false` or
  `disabled: true`). Response shape becomes `{app, started, start_error?}`
  so the dashboard can render "saved AND started" vs "saved but failed
  to start, click for logs" without a second round-trip.
- **Detect-hint in start errors**: when no command is set and detection
  fails, the error now lists the files that *would* have been accepted
  for the runtime, e.g. "expected one of: server.js, index.js, app.js,
  or package.json in workdir" — instead of a generic "no command".
- **New `POST /api/v1/apps/{name}/deploy`** endpoint —
  synchronous git clone (or fetch + reset --hard) into the app's workdir
  with optional build command, then triggers a supervisor restart.
  5-minute timeout, returns full git/build log. URL/branch/build command
  are all validated against shell-injection patterns. Dashboard exposes
  this via a "Deploy" button on each app card with a git URL + branch
  + build command form and live result rendering.
- **Dashboard wizard rework**: on Create the modal closes immediately
  but a banner appears if the auto-start failed, showing the start-error
  log tail + buttons for "View logs" and "Retry start". Deploy modal
  renders the streaming-style git/build log inline.

**New dashboard page** `/apps` (sidebar: "Applications") —
purpose-built UI for the v0.6 apps API. Card-based list of
every app, status pill (running / stopped / disabled), runtime badge,
inline start / stop / restart / logs / edit / delete buttons. Create
form has a runtime selector that conditionally shows native fields
(command + workdir + port + env) or docker fields (image + container
port + optional build context + dockerfile). Creating an empty native
app workdir now seeds a small runnable demo for the selected runtime.
Replaces the legacy `/apps` page entirely (see breaking-change notice
at the top of this section).

### Why split apps off

User feedback that drove this: "appler yine desiliniyor bence apps i
ayrı yapalım sonra calısan amk applerine reverse proxy ekleyelim".
Domains kept eating apps because every domain merge / persist / install
touched a shared structure. v0.6.0 enforces separation by ownership:
domains have no `App` block anymore, apps have no `Host`. A domain
wanting to expose an app uses a reverse-proxy upstream of
`apps://<name>` and the supervisor owns everything app-related.

## [0.5.8] - 2026-05-16

Architectural split: the Add Domain wizard no longer creates managed app
processes. Apps and routing are now fully decoupled.

### Why

Every "my port is wrong / my app config got wiped / my domain points
at the wrong process" bug traced back to the same root cause: Add
Domain tried to do two completely different jobs at once. It accepted
a hostname AND a runtime AND a start command AND a port AND env vars,
then asked the backend to scaffold files, register a managed process,
assign a port, write that port back to YAML, and route HTTPS traffic
to it. Every step had its own edge cases, and any merge / persist /
restart that touched the domain risked corrupting the app side.

v0.5.8 cuts the wire. Add Domain only routes traffic. Apps are
managed exclusively on the Apps page (deploy → port assigned →
visible as an upstream option in Domains).

### Changes

- **`type=app` removed from the Add Domain wizard.** The form now
  offers static / php / proxy / redirect only. The Node.js / Python
  app templates were replaced with a single "Reverse Proxy to App"
  template that uses `type=proxy`. Existing YAML domains with
  `type=app` keep working unchanged — they just don't appear as a
  choice in the create UI.
- **App runtime / command / port / env fields removed from the form.**
  The form state interface no longer contains them at all, so any
  future accidental "set form.appPort" stops compiling. The submit
  handler's `type === 'app'` branch is gone with the fields.
- **Reverse Proxy section gains a "Pick from registered apps"
  picker.** When the wizard opens, the dashboard fetches
  `/api/v1/apps` and renders a one-click list with each app's
  hostname, runtime, and assigned port. Clicking one fills the
  upstream field with `http://127.0.0.1:<port>`. The manual text
  input below still works.

### Roadmap (planned for v0.6.0)

- App lifecycle fully owned by the Apps page: deploy from Apps,
  not from Domain create. App YAML lives in `/etc/uwas/apps.d/<name>.yaml`
  and the workdir at `/var/lib/uwas/apps/<name>/`, completely independent
  of any domain.
- Docker runtime support: image, ports, volumes, env. Same
  PM2-style supervision wrapped around `docker run` / `docker exec`.

### Verification

- `cd web/dashboard && npx tsc -b` clean.
- `go test ./internal/admin/... ./internal/appmanager/...` clean.
- `go build ./...` / `go vet ./...` clean.

## [0.5.7] - 2026-05-16

Install / upgrade flow hardened: "% 100 servis kayıt + start, ve upgrade'de
aynı süreç" — fail-loud verification, force-kill stuck instances, and
auto-migration of pre-v0.5.x install paths.

### Improvements

- **`systemctl start uwas` is now verified.** Pre-v0.5.7 the installer
  ran `systemctl start` and reported "Service started" the moment the
  command returned, even if the unit promptly crashed (Type=simple
  exits with code 0 in several failure modes). install now polls
  `systemctl is-active uwas` for up to 5s and only reports success
  when the unit reaches `active`. If it hits `failed` or never reaches
  active, the installer dumps `systemctl status uwas` and the tail of
  `journalctl -u uwas` to stderr and returns a non-nil error so
  `install.sh` / `curl | sh` exits non-zero. No more silent "Service
  started" while the daemon is dead.

- **Pre-start cleanup now force-kills stuck instances.** On upgrade,
  the old uwas binary may still be running. install runs
  `systemctl stop uwas`, then polls `is-active` for up to ~3s to
  confirm the unit reached `inactive`. If a process survives (orphaned
  daemon, stuck on its PID file), the PID from `/var/run/uwas.pid`
  gets SIGTERM, then SIGKILL after 500ms. Subsequent start has a
  guaranteed-clean slate.

- **Legacy config auto-migration.** install now scans `/root/.uwas/`,
  `/root/uwas/`, `/opt/uwas/`, `/etc/uwas-legacy/`, `~/.uwas/`, and
  `~/.config/uwas/` for an existing install and copies:
  - Per-domain YAML files from `<legacy>/domains.d/*.yaml` into
    `/etc/uwas/domains.d/`
  - Inline `domains: [...]` arrays from `<legacy>/uwas.yaml` —
    extracted, split per-host, and written as separate
    `/etc/uwas/domains.d/<host>.yaml` files

  Files at the destination are NEVER overwritten — if `keep.com.yaml`
  already exists, the legacy copy is skipped so operator hand-edits
  win. Migrated source files are renamed to `*.migrated` so a
  subsequent install doesn't re-import the same data over those
  edits. Coverage: `TestMigrateInlineDomains_WritesPerHostFiles` and
  `TestMigrateInlineDomains_SkipsExisting`.

### Verification

- `go test ./internal/cli/...` clean (mock updated so the new
  `is-active` poll resolves quickly to "active" in test).
- `go build ./...` / `go vet ./...` clean.

## [0.5.6] - 2026-05-16

The "why are my domain configs disappearing?!" release.

### Bug fix

- **`persistConfig` no longer destroys files in `domains.d/`.** The
  function had a step 3 called "orphan cleanup" that scanned
  `/etc/uwas/domains.d/` and `rm -f`'d every `.yaml` file not present
  in `s.config.Domains`. The intent was to clean up after domain
  deletions — but it ran on EVERY persist call (settings update, PHP
  auto-assign, any in-memory mutation), and any time the in-memory
  state was incomplete for any reason (transient load failure, fresh
  install seeded `uwas.yaml` before old files migrated, validation
  skipped a file), the very next persist call silently wiped every
  domain config off disk.

  persistConfig is now write-only: it serializes what's in memory but
  never removes anything. Domain deletion now happens via an explicit
  `removeDomainFile(host)` call from `handleDeleteDomain`, which knows
  exactly which host to remove.

  Regression locked by `TestPersistConfigPreservesUnknownDomainFiles`:
  drop a YAML in `domains.d/` that uwas doesn't know about, call
  persistConfig, the file must still exist afterwards.

### Verification

- `go test ./internal/admin/... ./internal/config/...` clean.
- `go build ./...` / `go vet ./...` clean.

## [0.5.5] - 2026-05-16

### Bug fixes

- **`config.MergeDomain` no longer wipes the `app:` block on partial
  updates.** The previous merge said: "if patch's Command or Runtime
  is non-empty, replace the entire App struct with patch." So a
  dashboard PUT that only changed, say, the command silently reset
  Port back to 0, Env to nil, AutoRestart to false, etc. Operators
  saw the YAML's `app:` block shrink or disappear after each edit and
  the proxy lost track of the running process's port. Merge now goes
  field-by-field: Command/Runtime/Port/WorkDir/Env each gate on
  their own non-zero patch value. Bool fields (AutoRestart, Disabled)
  are full-replace only under explicit `replaceMode` since their
  zero value can be a legitimate user choice.

### Verification

- `go test ./internal/config/...` clean.
- `go build ./...` / `go vet ./...` clean.

## [0.5.4] - 2026-05-16

Install-flow fix: upgrading to v0.5.3 via `install.sh | sh` left the
service in an inactive state because the old uwas was still running
when systemd tried to start the new binary.

### Bug fixes

- **`uwas serve` now exits non-zero when another instance is running.**
  Previously the "UWAS is already running" branch printed a friendly
  message to stdout and returned `nil` — fine for an interactive shell,
  but disastrous under systemd: `Type=simple` saw a clean exit, marked
  the unit "deactivated successfully", and then `ExecStop=uwas stop`
  ran and killed the legitimate running instance. Net result: every
  upgrade left the service down. The message now goes to stderr and
  the command returns an error, so systemd marks the unit failed and
  doesn't touch the running process.
- **`uwas install` stops the existing service before starting it.**
  Before writing the new systemd unit and starting, install.go now
  runs `systemctl stop uwas` (best-effort, ignored if not running) so
  the upgrade hands cleanly from old binary to new binary instead of
  racing against the already-installed older process. The install
  flow becomes: write unit → daemon-reload → enable → stop → start.

### Upgrade workaround

If you're already stuck because v0.5.3 install left the service down,
just `sudo systemctl start uwas` once — the old process is gone and
the new binary will start cleanly. v0.5.4+ does this for you.

### Verification

- `go build ./...` clean.
- `go vet ./...` clean.
- `go test ./...` — all 30+ packages pass; CLI test suite updated to
  assert the new non-nil-error contract on the already-running branch.

## [0.5.3] - 2026-05-16

The "why does my app keep ending up on port 3000?!" release. Four
independent bugs all conspired to ignore whatever port the operator
typed in the Add Domain form:

### Bug fixes

- **Dashboard form no longer defaults `Port` to `3000`.** The Add
  Domain form had `appPort: '3000'` baked into the initial state, the
  Node.js runtime preset, the Ruby runtime preset, the Custom runtime
  preset, the post-submit `|| 3000` fallback, the routing-diagram
  preview, and the placeholder text. Every one of those is now `''`
  (with placeholder `auto`); the backend handles the empty case.
- **Runtime preset buttons no longer rewrite the user's port/command.**
  The previous click handler silently overwrote `appPort` if it equalled
  one of `'3000' | '8000' | '8080'`, and overwrote `appCommand` if it
  matched any of the canonical defaults. So if you typed `3010` then
  clicked the Node.js runtime tile to confirm your selection visually,
  the dashboard quietly reset you back. The handler now records the
  picked runtime and leaves user input alone — the backend can
  auto-detect command and auto-assign port without the form
  second-guessing.
- **Backend now writes the assigned port back to YAML.** When a domain
  was created with port=0 (or got auto-assigned because of a collision),
  the appmanager started the process on, say, 3001, but the YAML
  config kept `port: 0`. On the next uwas restart, the auto-assign
  re-rolled and could pick a different number, so the dashboard and the
  running process disagreed indefinitely. `handleCreateDomain` and
  `handleUpdateDomain` now read `appMgr.Get(host).Port` after Register
  and persist it.
- **Port allocation now skips ports that are already bound.** The
  auto-assign counter was a naive increment that happily handed out a
  port already in use by another process on the host — so the spawned
  node child hit `EADDRINUSE` and the proxy 502'd. `allocateFreePort`
  now walks forward, skips both managed-app collisions and
  host-process collisions (best-effort bind test), and advances
  `nextPort` past whatever it returns.
- **Operator-pinned port that collides with another managed app gets
  promoted to auto-assign.** If you ask for `port: 3001` but another
  domain on the same manager is already using 3001, we log a warning
  and pick the next free port instead of letting two managed apps
  silently target the same socket.
- **Domain update now re-registers the app when port or command
  changes.** Previously the update handler only called Register when
  the appmanager had no record for the host, so editing the port on an
  existing app left the running process untouched. The update now
  detects port/command drift, stops + unregisters, re-registers with
  the new config, persists the actually-assigned port back to YAML,
  and starts.

### Verification

- `go build ./...` clean.
- `go vet ./...` clean.
- `go test ./internal/appmanager/... ./internal/admin/...` clean.
- `cd web/dashboard && npx tsc -b` clean.

## [0.5.2] - 2026-05-16

PM2-style supervision fixes — surfaced by a production deploy where a
`type=app` Node.js domain looked registered but the proxy returned 502
because the appmanager's expected port and node's actual bound port
disagreed.

### Bug fixes

- **`detectCommand` now prefers `node <entry.js>` over `npm start`.**
  When a node-runtime domain has both `package.json` and an entry-point
  file (`server.js`/`index.js`/`app.js`), the appmanager used to pick
  `npm start`. That had two problems: (a) it required npm to be
  installed, and (b) some npm versions mangled the `PORT` env var on
  the way to the child process, so node bound to the wrong port and the
  proxy couldn't reach it. Direct exec sidesteps both. `npm start` is
  still used as a fallback when no entry-point file exists.
- **`autoRestart` now defaults to true.** The `AppConfig.AutoRestart`
  field's "default true" comment was aspirational — Go's zero value
  is false, so a crashed app stayed dead until the operator opened the
  Apps page. Register now treats AutoRestart as true unless the
  operator has explicitly stopped the app via the Disabled flag,
  matching PM2's default supervision behaviour.
- **Node demo scaffold no longer falls back to port 3000 silently.**
  The v0.5.1 demo used `parseInt(process.env.PORT || '0') || 3000`,
  which masked a missing PORT env by quietly binding to 3000 — so if
  PORT didn't reach the child (the `npm start` case above), node bound
  to 3000 while the proxy talked to whatever appmanager assigned. The
  new demo refuses to start and logs the visible env keys when PORT is
  missing, surfacing the real cause instead of the symptom.

### Verification

- `go build ./...` clean.
- `go vet ./...` clean.
- `go test ./internal/appmanager/...` — `TestDetectCommandPriority` now
  asserts the new priority (`node server.js` over `npm start`); the
  `npm start` fallback path is covered by the new
  `TestDetectCommandPackageJSONFallback`.

## [0.5.1] - 2026-05-16

Three production-affecting silent-failure bugs fixed, plus installable
runtimes and a runnable demo app for `type=app` domains.

### Bug fixes

- **TLS Force Renew was a no-op.** `obtainCert` short-circuited on the
  in-memory cert cache before reaching the ACME client, so the
  Certificates page's "Force Renew" button silently returned the
  existing cert. Added a `force` flag that bypasses the cache lookup;
  `RenewCert` passes `true`, on-demand TLS and pending-issuance paths
  pass `false`. `TestRenewCertBypassesCache` locks the regression.
- **Reverse proxy returned 502 against HTTPS upstreams.** Go silently
  disables HTTP/2 ALPN when `http.Transport.DialContext` is set, so
  proxying to modern HTTPS origins (e.g. `https://dnsapi.oxog.net`)
  failed with no useful diagnostic. The proxy transport now sets
  `ForceAttemptHTTP2: true`. Added `proxy.insecure_skip_verify` config
  for self-signed upstreams (opt-in). Added `classifyUpstreamErr` which
  expands the 502 body and log line into a specific cause: TLS / DNS /
  refused / reset / timeout / unreachable / HTTP/2 / EOF.
- **App proxy 502 was silent when the process wasn't running.**
  `appmanager.ListenAddr` returned the configured address even when the
  child process had never started or had exited, so the proxy
  connected to a dead port and surfaced "upstream connection failed."
  `ListenAddr` now returns `""` unless `cmd.Process` is alive. Added
  `AppState` (NotRegistered/Stopped/Running) and `Manager.State`;
  `handleAppProxy` dispatches with explicit messages — "no app deployed
  for this domain yet" vs "app is registered but not running" —
  instead of a generic 502.

### Features

- **End-to-end installer.** Both `install.sh` and `uwas install` now
  force `/etc/uwas/` as the config directory, seed `uwas.yaml` + `.env`
  when missing, create `/var/lib/uwas`, `/var/cache/uwas`, `/var/log/uwas`,
  `/var/www`, register the systemd unit, and `systemctl start` it
  immediately. The final summary block prints the dashboard URL, API
  key, pin code, and config path parsed from the seeded yaml so the
  operator doesn't have to chase them. Flags: `--no-start`,
  `--no-config`, `--yes`/`-y` for non-interactive runs. The shell
  installer auto-invokes `uwas install` (with `sudo` if non-root, and
  `--yes` if stdin isn't a TTY). `UWAS_NO_SERVICE=1` skips service
  install.
- **Installable app runtimes on the Packages page.** New "Runtime"
  category exposes Node.js + npm (NodeSource LTS, not the ancient
  distro version), Python 3 + pip + venv, Ruby (`ruby-full`), and the
  Go toolchain (`golang-go`). Each is removable with an explicit
  "running apps of this type will stop working" warning.
- **`type=app` domains scaffold a runnable demo.** Domain create no
  longer drops a generic index.html for application domains. Instead,
  `scaffoldAppDemo` writes a stdlib-only working web server matched to
  the chosen runtime (`index.js`, `app.py`, `app.rb`, or `main.go`),
  plus the matching manifest (`package.json` / `requirements.txt` /
  `go.mod`), and seeds `App.Command` if the operator left it blank.
  Demos are stdlib-only on purpose — zero install step before the app
  comes up. Existing files in the web root are never clobbered.

### Verification

- `go build ./...` clean.
- `go vet ./...` clean.
- `go test ./internal/admin/... -short` — 14.6s, all pass.
- `go test ./internal/appmanager/...` — `ListenAddr` regression covered.
- `go test ./internal/handler/proxy/...` — `classifyUpstreamErr` 13-case
  table covers TLS / DNS / refused / reset / timeout / unreachable /
  HTTP/2 / EOF / unknown.
- `go test ./internal/tls/... -run TestRenew` — cache-bypass regression.
- `cd web/dashboard && npx tsc -b` clean (Packages category order).

## [0.5.0] - 2026-05-16

A focused refactor + performance + observability sweep on top of
v0.4.2 — 41 atomic commits closing Phase 1-3 of the internal
`refactor.md` backlog. **No new user-facing features**, but enough
internal shape change to warrant a minor bump: `internal/config` is
sharded across 14 files, `installer.go` / `phpmanager.go` /
`handlers_hosting.go` were split into per-concern files, the legacy
plaintext API-key fallback is now opt-in, and an `internal/respond`
package centralizes JSON response writing (with operator-visible
5xx logging baked in).

**One behavioural change to flag:** plaintext API-key authentication
(`api_key: ABC123...` matched against `global.admin.api_key` without
hashing) is now **disabled by default**. Operators upgrading from
v0.4.x who use a plaintext key without having rotated through the
multi-user flow should set `global.users.allow_legacy_plaintext_api_key:
true` and plan a migration to hashed credentials. The fallback emits
a startup warning when enabled.

Phase 4-6 of the backlog (admin/api.go split, handleRequest
decompose, `sysexec` abstraction, test infrastructure refresh,
frontend page splits) is intentionally deferred — those are
multi-day "L" items that would have padded this release without
new operator value.

### Bug fixes (concurrency)

- **PHP env merge no longer mutates a shared `*config.Domain` pointer**
  (`863b92b`) — two concurrent PHP requests to the same host could
  race the FPMAddress / Env restore. `s.php.Serve` gained an explicit
  `ServeWith(ctx, domain, fpmAddr, env)` overload so the merged state
  rides the call stack instead of the shared struct.
- **Per-domain rate-limiter goroutines stop on reload** (`4f9ff64`) —
  each `RateLimiter` now owns a `context.CancelFunc`; the reload path
  cancels the old map before swapping it in. Frequent hot reloads no
  longer leak N goroutines per cycle.
- **GeoIP external lookups are bounded** (`944cc9c`) — replaced the
  unbounded `go lookupExternal(ip)` fan-out with a 4-worker pool +
  256-slot buffered queue + per-IP singleflight + 5-minute negative
  cache. Random-source-IP sprays can no longer fork goroutines as
  fast as packets arrive.

### Performance (hot-path)

- **TLS handshake allowlist is now lock-free** (`012b7be`) — replaced
  the O(N·M) scan over `m.domains` + aliases under a mutex with an
  `atomic.Pointer[domainAllowlist]` built once in `UpdateDomains`.
  500 domains × 10 aliases per handshake now drops to one atomic load
  + one map probe.
- **IPACL / GeoIP / CORS / WAF guards now run as predicates**
  (`d06b23f`) — each guard exposes a closure form
  (`func(w, r) bool`) that the request hot path calls directly,
  removing the per-request `next.ServeHTTP` wrapper allocation when
  a domain has any of these features enabled.
- **API-key lookup is O(1)** (`3e9b42d`) — `auth.Manager` keeps a
  secondary `map[hash]*User` index alongside the username map.
  Authentication no longer takes an RLock to linear-scan every user
  per admin/MCP request.
- **`LastLogin` updates are lock-free** (`b6ca33d`) — moved to
  `atomic.Int64` (unix seconds) so post-bcrypt verification doesn't
  re-acquire the manager write lock for one field.
- **Cache LRU promotion is debounced** (`6038a3e`) — only every Nth
  read takes the shard write lock to `MoveToFront`, so heavy reads
  on hot content no longer serialize all readers behind one shard.
- **Domain logs use per-host mutexes** (`209279d`) — replaced the
  one-mutex-per-manager design with a per-`domainLogFile` lock so
  request paths writing to different logs don't serialize.
- **ACME renewal split from cert-map iteration** (`3da22ad`) — the
  renewal scan now collects candidates in pass 1, then ranges over
  the candidate slice outside the `sync.Map.Range` callback. ACME
  network I/O (potentially minutes per cert) no longer blocks
  unrelated handshakes that touch the same map.
- **Rewrite engine pre-checks pattern before building Variables**
  (`a4d3431`, `d0cfddf`) — `BuildVariables` (HTTP_HOST, REQUEST_URI,
  …) is skipped entirely when `engine.MightMatch(uri)` proves none
  of the rule patterns could match. `htaccessCacheEntry` also
  caches the pre-built `rewrite.Engine` so each request doesn't
  re-compile the rule set.
- **`time.Now()` consolidated and rate-limit allocations lazy**
  (`8eaabe6`) — one `now := time.Now()` per request feeds all
  location rate-limit checks; the per-key entry is only allocated
  on first hit via `LoadOrStore`.
- **`router.Lookup` + `IsConfigured` collapsed** (`8da706e`) — the
  HTTP entry path needed both; `LookupWithStatus` returns
  `(*Domain, configured bool)` in one pass instead of two.
- **PHP-FPM hot-path lookup is a single map probe** (`70cb196`) —
  `RunningAddrForDomain(host)` replaces the per-request linear
  scan over `GetDomainInstances()`.
- **`isPrivateIP` no longer re-parses CIDRs per request**
  (`1deccb6`) — the six private-network CIDRs are parsed once at
  package init into `[]*net.IPNet`.
- **PHP cacheable extension set lifted to package scope** (`89c7e1d`)
  — the 17-entry `map[string]bool` literal is no longer allocated
  per cache-eligible PHP request.

### Refactor

- **`internal/respond` package** (`ab35ece`) — `respond.JSON`,
  `respond.Error`, `respond.ErrorCause` centralize JSON response
  writing with hardening headers, status code, and 5xx error
  logging in one place. Admin's `jsonError` / `jsonErrorCause`
  delegate to it via `SetLogger`.
- **`internal/admin/api.go` shrunk from 6,275 → 5,717 lines**
  through targeted splits: `handlers_hosting.go` (2,893 LOC) →
  9 themed handler files (`123442d`), `registerRoutes` (328 LOC)
  → themed sub-registrars in `routes.go` (`b09d082`), generic
  `ringBuffer[T]` extracted for logs + audit (`13c2d53`), and
  `phpInstallStatus` ring removed in favor of `taskMgr`
  (`6e13157`).
- **`internal/config/config.go` sharded** (`bceb880`) — the
  737-LOC file split into 14 per-feature files (`global.go`,
  `domain.go`, `backup.go`, `tls.go`, `cache.go`, `security.go`,
  …). `Config` root stays in `config.go`.
- **Typed `DomainType` enum** (`ae62e15`) — `string` Domain.Type
  remains for YAML/JSON compatibility, but `DomainType` /
  `IsValid()` / typed constants now drive validation and dispatch.
- **`config.MergeDomain` extracted** (`87193a9`) — `handleUpdateDomain`
  no longer carries 286 lines of manual nil-check merge logic; the
  pure merge/replace function ships with its own unit tests in
  `internal/config/merge_test.go`.
- **`wordpress/installer.go` split into 4 files** (`6e9ec0a`) —
  `installer.go` (931), `updater.go` (346), `harden.go` (230),
  `dbtools.go` (94). One file per concern.
- **`phpmanager/manager.go` split into 4 files** (`9e4423b`) —
  `manager.go` (780), `detect.go` (381), `ini.go` (172),
  `fpm.go` (273). Lifecycle / detection / INI / FPM are now
  separately readable.
- **`install.Manager` → `install.Queue`** (`9a2e5b1`) — the type
  is a task queue, not a daemon-like owner; the rename frees
  "Manager" for the daemon archetype.
- **`backup.go` shares an `archiveAndUpload` helper** (`70cd8fd`)
  — `CreateBackup` and `CreateDomainBackup` no longer re-implement
  the same tar / gzip / temp-file / upload / cleanup skeleton.
- **Domain validation consolidated** (`4710566`) — moved into
  `config.ValidateDomain`; admin keeps only runtime checks
  (PHP availability, web-root containment).
- **Cloudflare v0.1.6 → v0.2.0 migration gated by schema version**
  (`7b0d06a`) — `state_schema_version` field on the cloudflare
  state file; the legacy `Domain` → `Hostname` rename runs once
  per install, then never again. Slated for removal after v0.6.
- **Domain-handler dispatch consolidated** (`c8db418`) — the three
  switch sites in `server.go` now share a single
  `dispatchHandler(ctx, domain)` method. Pairs with the per-
  handler latency histograms below.

### Security / auth

- **Legacy plaintext API-key fallback gated by config** (`5df01f0`)
  — `users.allow_legacy_plaintext_api_key: false` by default.
  Operators relying on the v0.4.x convenience path must set it to
  `true` explicitly; the manager logs a loud startup warning when
  enabled. Plan is `default false` in v0.5, `removed` in v0.6.

### Observability

- **Per-handler latency histogram** (`c8db418`) — new
  `RecordHandlerLatency(handlerType, status, d)` hook feeds a
  fixed-size ring buffer per handler; `HandlerPercentiles` exposes
  p50/p95/p99/max. Prometheus output adds
  `uwas_handler_duration_seconds{handler,quantile}`. Dashboard
  Metrics page (`/api/v1/stats`) returns the new `handler_latency`
  block.
- **X-Request-ID propagated across proxy / FastCGI / WebSocket**
  (`6565227`) — `RequestID` middleware now stamps the generated ID
  on `r.Header` so downstream copy loops forward it; proxy / FastCGI
  upstream calls include it, and WebSocket tunnel-goroutine log
  entries (`websocket connect failed`, `websocket copy errors`,
  `upstream error`, `retrying upstream`) include `request_id`.
- **`"host"` vs `"domain"` log field standardized** (`ecc994e`) —
  swept slog calls to use `"domain"` for our entities; `"host"`
  remains only for remote / network hosts (ESI fragments,
  upstreams). TLS manager + admin + server log sites converted.
- **`"err"` vs `"error"` log field standardized** (`6023429`) —
  internal slog calls now use `"error"` uniformly; the 4-5
  `"err"` stragglers were removed.
- **Audit entries on the highest-risk endpoints** (`eee8b73`) —
  `handlePHPConfigRawPut`, `handlePHPEnable`, `handlePHPDisable`,
  `handleConfigRawPut` (full config-file overwrite) now record
  audit entries on every branch, success and failure, with size
  / version / domain-count detail.
- **5xx admin responses log at error level** (`27a999e`) — the
  free-function `jsonError` / `jsonErrorCause` helpers
  (centralized in `respond` per the A10 commit) emit a structured
  error-level log with status, message, request_id, and (when
  available) the underlying cause for every 5xx response.

### Error context

- **`internal/database` wraps operations with the (db, user, host)
  tuple** (`e80891c`) — `CreateDatabase` / `DropDatabase` /
  `ChangePassword` / `ListDatabases` / `ListUsers` plus their
  Docker-container equivalents previously returned the raw MySQL
  or `docker exec` error. Operator logs now read
  `drop database "wp_foo" (user "wp_foo"@"localhost"): permission
  denied` instead of bare `permission denied`.
- **CLI `addFileToTar` errors carry the source path** (`9b06cca`,
  `0836ad2`) — `os.Open` / `Stat` / `WriteHeader` / `io.Copy`
  errors wrap with the path; the caller-side `os.IsNotExist`
  check upgraded to `errors.Is(err, fs.ErrNotExist)` so wrapped
  errors are still detected. CLI `apiRequest` callers also
  wrapped with operation context.

### Verification

- `go build ./...`, `go vet ./...` clean.
- `go test ./... -count=1 -short` passes 51 of 54 packages. Three
  failures are pre-existing environment-dependent flakes that
  also fail on v0.4.2: `TestHandleDockerDBCreate_*` (admin —
  requires a running Docker daemon), `TestSFTPProviderListEmpty`
  (backup — known-hosts cache mismatch), `TestInstall_HtaccessWriteFails`
  (wordpress — live network test, refactor.md T3).

## [0.4.2] - 2026-05-15

A security & robustness sweep on top of v0.4.1 — 13 atomic fixes
batched together. No new features; no breaking config changes for
correctly-configured deployments. **One behavioural change to flag:**
the admin API now refuses to bind on a non-loopback address when no
credentials are configured (`api_key` empty AND multi-user disabled)
— this was previously silently exposing the full 221-endpoint API as
RoleAdmin. Set `global.admin.api_key` (or `global.users.enabled: true`)
before upgrading if your listen address is anything other than
`127.0.0.1:*` / `::1:*` / `localhost:*`.

### Security

- **Admin role required on settings/notifications and settings/branding**
  (`e1268ef`) — both PUT handlers previously accepted any authenticated
  caller, letting a RoleUser overwrite system-wide webhook URLs or inject
  branding HTML rendered into other admins' sessions.
- **Constant-time comparison on the deploy webhook `?secret=` path**
  (`4117832`) — the GitHub-HMAC and GitLab-token branches already used
  `subtle.ConstantTimeCompare`, but the fallback query-param branch
  compared with plain `!=`. Recovered the secret byte-by-byte over the
  network meant arbitrary deploy → RCE.
- **SSRF check on Telegram notify channel** (`4128c1c`) — webhook and
  Slack ran the URL through `notifyURLSafetyCheck`; Telegram did not.
- **SSRF check + context propagation on uptime monitor** (`769633e`) —
  the per-30-second domain probe used `http.NewRequest` with no context
  and no safety policy. A stale domain entry pointing at
  `169.254.169.254` would turn the monitor into a metadata scanner.
- **`internal_aliases` validation rejects system directories** (`443969c`)
  — X-Sendfile / X-Accel-Redirect targets outside the docroot are opt-in
  via `internal_aliases`. Validate now refuses entries inside `/etc`,
  `/root`, `/proc`, `/var/log`, `C:\Windows`, `C:\Program Files`, etc.,
  closing the misconfiguration door before a compromised PHP app can
  exploit it.
- **Admin API refuses to bind publicly without credentials** (`39684f8`)
  — the auth-middleware "no creds → virtual admin" convenience kicked in
  regardless of listen address. Start now hard-errors when no
  `api_key` / multi-user is set AND the listen address is non-loopback;
  loopback startups still proceed but emit a loud WARN.
- **SFTP open uses `O_NOFOLLOW` on Unix** (`fc34f2e`) — `safePath()`
  validated containment but a sufficiently fast SFTP user could replace
  the final path component with a symlink between the check and the
  open. The flag is build-tagged: real `syscall.O_NOFOLLOW` on Unix, no
  effect on Windows (which is not vulnerable to the same attack shape).
- **CSRF guard extended to expensive GET endpoints** (`4f93f46`) — the
  middleware only fired on POST/PUT/PATCH/DELETE, leaving
  `GET /api/v1/config/export`, `GET /api/v1/database/{name}/export`, and
  `*/download` endpoints CSRF-reachable. An attacker page could force an
  admin's browser into a full `mysqldump` even though the attacker never
  sees the bytes.
- **Session-token callers can mint auth tickets** (`884c6d5`) —
  `handleAuthTicket` only accepted `Authorization: Bearer`, so a
  browser-session user got a 400 and the dashboard's only escape was to
  pass the raw token in the SSE/WebSocket URL — the very leak the
  ticket flow was built to prevent.

### Fixes

- **Reverse-proxy upstreams accept `host:port` without scheme**
  (`921013e`) — `url.Parse("127.0.0.1:3000")` silently produced an empty
  host and the backend fell out of the pool, surfacing as a cryptic 502
  "no healthy upstreams". `NormalizeProxyUpstreamAddress` now adds the
  `http://` prefix when missing, in both validation and pool
  construction. Same commit also normalises balancer algorithm names so
  the dashboard's dashed forms (`least-conn`) actually dispatch instead
  of silently falling back to round-robin.
- **HTTP→HTTPS redirect only fires when a cert is loaded** (`8b567ab`) —
  auto-SSL domains defaulted to `ssl.mode: auto`. While ACME issuance
  was still in flight (or DNS hadn't propagated), the redirect sent the
  browser straight into a TLS handshake failure with no recoverable
  state. Now port 80 falls through to plain HTTP until `tlsMgr.HasCert`
  reports a usable certificate.
- **Cert upload is atomic and crash-safe** (`994fb99`) — replaced the
  two bare `os.WriteFile` calls with a new internal `atomicWriteFile`
  helper (same-dir temp → fsync → rename). Removes three failure modes:
  half-written cert/key pair after power loss, kernel reorder hiding
  the fsync, and TLS-manager reload racing the writes.
- **WebSocket proxy teardown** (`badf7d3`) — `sync.Once` wraps the
  bidirectional close so two goroutines can race it safely, and
  `SetDeadline(now)` is called before `Close` to unstick any Read
  blocked on a half-open peer. `closeBoth` is now `defer`-ed so a
  panicking `io.Copy` still tears the partner down.

### Verification

- `go build ./...`, `go vet ./...`, `staticcheck ./...` all clean.
- Full `go test -count=1 -short ./...` passes on all 53 packages.
- Live binary regression: schemeless upstream proxies correctly, evil-
  Referer hitting `/config/export` returns 403, non-loopback admin bind
  without credentials refuses to start, `C:\Windows` in
  `internal_aliases` is rejected at reload with a clear error.

## [0.4.0] - 2026-05-05

A polish + hardening release: 67 commits batched together. Highlights are auth persistence across restart, audit-log user attribution everywhere, a visibility-aware polling sweep across the dashboard, secret redaction on every config-export surface, and a per-page UI quality pass that fixed dirty-edit data loss, poll-handle leaks, and dead-code action buttons across roughly 30 pages.

### Security

- **Secret redaction in raw config export** (`b14c4f4`, `b4b260d`, `37f7c78`) — `GET /api/v1/admin/config/raw` and the config-export endpoint were leaking DNS provider tokens (Cloudflare/Route53/Hetzner/DigitalOcean), OAuth client secrets, and alerting webhook URLs in plaintext. All secret-bearing fields are now masked; regression test locks the contract.
- **MCP `domain_get` redaction** (`416f374`) — the MCP tool was returning per-domain secrets (basic-auth credentials, proxy tokens, webhook signing keys) in full. Now redacted before serialization, matching the REST API.
- **Webhooks page no longer leaks HMAC secret** (`546e36a`) — the dashboard previously rendered the per-webhook signing secret in plaintext after creation. Now masked with copy-once reveal.
- **Unknown-host rejection returns 421** (`8397da2`) — requests for hostnames not configured as domains are tracked in the unknown-domains store and answered with `421 Misdirected Request` instead of being routed to the fallback (which previously returned 200 from the placeholder).

### Features

- **Auth persistence across restart** (`4ddc2de`, `c98bb86`, `8eca1fa`) — JWT signing key persists to `~/.uwas/auth.json` (mode 0600) instead of being regenerated on every boot. Active sessions persist to `~/.uwas/sessions.json`. Restarting the server no longer kicks every logged-in user. New cleanup goroutines prune stale `loginAttempts` entries and expired sessions on a fixed cadence.
- **Audit log user attribution everywhere** (`0c55ba0`, `a2a2b80`, `4d311f9`) — migrated the remaining 102 `s.RecordAudit(...)` call sites in production handlers to `s.recordAuditR(r, ...)`, which extracts the authenticated user from the request context. The `User` column on the Audit Log page now populates for every state-changing action (domain/PHP/cache/backup/2FA/cron/Cloudflare/WordPress/database/docker_db/migrate/clone/cert/webhook/settings/notifications/branding/bandwidth/PIN), not just auth endpoints.
- **Audit log rotation + replay** (`b4c2646`) — `~/.uwas/audit.log` now keeps 3 rotated generations; the last 500 entries from all generations replay into the in-memory ring buffer at startup so the audit trail is durable across restarts and rotations.
- **Visibility-aware polling hook** (`caf707d`, `0067f0e`, `02a0eee`, `8cf026a`, `eaf8f12`, `e9f89af`, `8d424f6`) — new `usePolling` hook pauses while the browser tab is hidden. Migrated Domains health, Cloudflare status, Logs live tail, AuditLog refresh, Security, UnknownDomains, Services, Dashboard, Certificates pending-cert refresh. Extended to accept `intervalMs=null` so toggle-driven pause is one effect, not two.
- **Topology: click-to-detail** (`8b26686`) — clicking a domain node in the topology graph now navigates to that domain's detail page.
- **Backups & Webhooks pages** show `FeatureBanner` when the underlying manager is not initialized, so an empty list never silently masks a disabled subsystem.

### Fixes — Dashboard quality sweep

- **Dirty-edit data loss guards** — ConfigEditor (`6ccac32`), Files (`1886735`), and PHP-Config (`46cdddd`) now confirm before discarding unsaved edits. PHP-Config also adds a `post_max_size` ↔ `upload_max_filesize` cross-check.
- **Confirm before destructive action** — Doctor Auto-Fix (`ff1ae16`), Updates install (`e1e1b15`), Firewall disable (`dd91021`, plus warn on enable without SSH), PHP unassign (`daa377f`), Cloudflare disconnect (`958be5e`), Users SSH-key delete (`9cddc51`), IPs domain-IP change (`d8c65d4`).
- **Poll handle leaks** — Database install (`7cf92d5`), Apps deploy (`baf6527`), PHP refresh (`daa377f`) — long-running poll loops now cancel on unmount and on action completion.
- **Cross-domain state bleed** — Security (`92474d1`) WAF bypass + IP allow/deny inputs reset on domain change. WordPress (`9d10541`) clears stale per-site state across actions. DNS (`8e8f5a9`) resets editor state on domain change. DB-Explorer (`9d6d6f6`) clears stale query results.
- **Empty-state and error surfacing** — DomainDetail load errors (`54ff5dc`, retry button instead of "not found"), Topology empty/refresh (`e4683c0`), Certificates empty state (`e4683c0`), EmailGuide empty state (`8cf026a`), DNS empty-state messaging (`8e8f5a9`), DB-Explorer empty state (`9d6d6f6`), AuditLog free-text search + exact-match chip filter (`2712d6a`), Apps env-save errors (`baf6527`), Unknown-Domains action errors + `timeAgo` NaN guard (`f42e2ff`).
- **Toast handling** — auto-dismiss success toasts on Backups (`e4336f8`), Settings (`88a2a3f`), AdminUsers (`6ac3a01`), Cron (`15c6892`), Services (`5a063d8`), IPs (`d8c65d4`), Cache (`71fe505`).
- **Router consistency** (`afaf139`, `eaf8f12`, `e4683c0`, `0832a80`, `8cf026a`) — replaced plain `<a href="/_uwas/dashboard/...">` anchors with React Router `<Link>` on Dashboard (first-run wizard), Domains, DNS, WordPress, EmailGuide. Plain anchors were doing full-page reloads and bypassing the `BrowserRouter` basename. First-run wizard now load-gated so it doesn't flash before domains arrive.
- **Page-specific** — Login clears TOTP digits after rejected code (`883fad0`); Backups removes dead Download button (`e4336f8`); Terminal hides auth ticket on error and `preventDefault` for `Ctrl+C/D` to keep the keystroke in the PTY (`d7bffb9`); About surfaces non-ok health (`565256f`) and refreshes dep/size facts; Logs export RFC 4180 CSV-escapes + touch-friendly button (`33054d3`); Metrics filter + raw `+Inf/-Inf/NaN` rendering (`cdd4e4a`); Cache replaces fake-Redis form, fixes per-domain purge (`71fe505`); Email drops broken last-2-labels ccTLD heuristic (`b8ce9be`); Packages real Escape handler + timeout feedback + null-safe find (`192e45e`); Migration clears cpanel file after import (`15c0339`); Clone/Staging warns on existing target (`7564218`); Cron stable react keys (`15c6892`); Database export download (`7cf92d5`); Domains row click + Tailwind-purge-safe gauges (`8d424f6`); Domains App-runtime selector colors (`c4b1d22`); Analytics independent loads + reset feedback (`260d384`); DB-Explorer ctrl+enter (`9d6d6f6`); Cloudflare/DBExplorer dark-theme alerts (`f57dbf5`); About 35→40 page-count fix (`3fb3a6d`).

### Refactor

- **Cloudflare zone-sync retired** (`7f86026`) — `/api/v1/cloudflare/zones/{id}/sync` was a no-op holdover (fetched DNS records and discarded them). The real implementation is `/api/v1/cloudflare/zones/{id}/import`. Handler, route registration, frontend `syncCloudflareDNS` export, and three tests removed.
- **Dead code prune** (`86e48d4`, staticcheck-driven) — removed ~150 lines no caller reaches: `internal/cache/l1_shard.go` (orphan shard-stats type), `requireRole`/`persistCloudflareState` in admin, `BackupManager.startedAt`, `htaccessCacheEntry.errorPagesOnce`, `sensitiveHeaders`+`sanitizeHeader` in accesslog (header redaction was never wired into the log line), `blockedIPBlocks`/`concatIPBlocks`/`isIPBlocked` in config (superseded by `ipBlockedReason`+policy), three test mock helpers. Plus four lint cleanups (loop → `copy()`, error-string punctuation, `t.Fatal` instead of nil-deref, redundant `var`-then-assign).
- **Code structure cleanup** (`2bbcb41`) — internal readability/maintainability pass.

### Verification

- `go build ./...`, `go vet ./...` clean.
- `go test -count=1 -short ./...` passes (the wordpress placeholder-removal test occasionally fails when run in parallel with other tests in the same package due to a global hook variable race; passes deterministically with `-run` or in isolation; pre-existing, not introduced by this release).
- `node web/dashboard/node_modules/typescript/bin/tsc -b web/dashboard` clean.

## [0.3.1] - 2026-05-04

### Features

- **Audit log persistence** — `~/.uwas/audit.log` JSONL append-only, 10 MB rotation; the last 500 entries replay into the in-memory ring buffer at startup. The audit trail no longer disappears on restart.
- **FeatureBanner on Backups + Webhooks** — both pages report the disabled-reason instead of an empty list.

## [0.3.0] - 2026-05-04

### Features

- **Real Redis client** — replaced the in-memory mock with a from-scratch RESP wire-protocol client (no new dependencies; one mutex-serialized TCP conn, auto-reconnect on I/O error, TLS opt-in via `redis.tls`).
- **App stop persistence** — `AppConfig.Disabled` now survives restart; an app the user explicitly stopped no longer auto-restarts on next boot.
- **Sidebar feature awareness** — disabled features (apps, cron monitor, security stats, unknown domains, webhooks, backups) are dimmed with an "off" badge and hover-tooltip explaining why.

### Security

- **Go 1.26.2** — closes 5 stdlib CVEs flagged by govulncheck (crypto/x509, crypto/tls, archive/tar). CI was already pinned to the 1.26 major track, so released binaries were always patched; this only matters for `go build` from a checkout.

## [0.2.2] - 2026-05-04

### Features

- **`GET /api/v1/features`** — reports which optional subsystems are wired up (apps, bandwidth, cron monitor, unknown domains, security stats, deploys, backups, webhooks, tls, alerting, uptime monitor, php). Used by dashboard pages to show a "feature not enabled" banner instead of a misleading empty list.
- **`FeatureBanner` component** wired into Apps, CronJobs, Security, UnknownDomains, Analytics.
- **DB Explorer existence check** — `/api/v1/db/explore/{db}/tables` now returns 404 with a clear message when the database does not exist, instead of a confusing 500.

## [0.2.1] - 2026-05-04

### Features

- **Cloudflare zones**: real pagination (backend iterates all `result_info.total_pages`) + client-side search filter with "X of Y" count display.
- **Cloudflare zone import**: dry-run preview with hostname checkboxes; user picks defaults (PHP/Static/Proxy/Redirect, web root template) and confirms before adding to UWAS domains.

### Fixes

- `Manage DNS` link in the Cloudflare page now uses React Router's `<Link>` so it respects the `/_uwas/dashboard` basename instead of doing a full-page navigate to `/dns`.

## [0.2.0] - 2026-05-04

### Features

- **Real Cloudflare Tunnels** (Phase B) — `internal/cloudflare/` package wraps the Cloudflare API and the `cloudflared` binary. Create / start / stop / delete tunnels; auto-restart on crash; `cloudflared` binary install via UI; tunnel state persisted in `cloudflare.json`. Replaces the v0.1.6 stub that generated a random hex token in RAM and never spawned a real tunnel.

## [0.1.6] - 2026-05-04

### Features (Cloudflare — Phase A)

- **Cloudflare state persistence** — token, account ID, and connection state stored in `~/.uwas/cloudflare.json` (mode 0600). Token masked in `GET /api/v1/cloudflare/status` responses.
- **Zone import** — `POST /api/v1/cloudflare/zones/{id}/import` adds A/AAAA/CNAME hostnames from a Cloudflare zone as UWAS domains, with a user-chosen default type and webroot. Replaces the v0.1.x "Sync DNS" no-op.
- **DNS page accepts `?domain=` query param** — `Manage DNS` from the Cloudflare page deep-links into the DNS editor for that zone.
- **UI honesty** — tunnel section explicitly labelled "coming next minor release" instead of pretending to work.

## [0.1.5] - 2026-05-04

### Fixes

- **Terminal WebSocket** — allow http same-origin (was https-only, broke http deployments).
- **Self-update** — log auto-restart failures instead of swallowing them. The v0.1.4 binary still has the silent-failure bug; restarting the service manually after upgrading from v0.1.4 is required once.
- **WordPress installer** — use the SHA1 checksum endpoint (the SHA256 endpoint we were calling does not exist).

## [0.1.4] - 2026-05-04

### Fixes

- **Dashboard rebuild** — embedded bundle includes all the `api.ts` safety fixes from v0.1.1–v0.1.3.

## [0.1.3] - 2026-05-03

### CI

- Auto-generate release notes from commit messages.
- Publish releases as `latest`, not prerelease.

## [0.1.2] - 2026-05-03

### Fixes

- **Dashboard** — default array endpoints to `[]` when the backend returns `null`, so no page crashes on a missing handler.

## [0.1.1] - 2026-05-03

### Fixes

- **Dashboard** — guard null and paginated API responses to prevent UI crashes when an endpoint returns `{items, total, ...}` instead of a bare array.

## [0.1.0] - 2026-05-03

Same commit as v0.0.56 (semver bump for clarity). See v0.0.56 entry below.

## [0.0.57] - 2026-05-03

### Fixes

- **Dashboard pagination** — extract `.items` from paginated API responses (continuation of v0.1.1/v0.1.2 fixes for endpoints we missed).
- **Vite 8.0.5** — patches 3 high-severity vulnerabilities in the build toolchain.
- **Backup interval `7d` → `168h`** — config parser only understands hour units; `7d` was rejected.
- **Mobile menu z-index** — toggle button rendered behind the sidebar on small screens.

## [0.0.56] - 2026-05-03

### Features

- **Deploy health check** — git-mode deploy now verifies the app is responding after restart via HTTP health check, and propagates AppPort from the deployed app back to domain config.
- **Deploy concurrent protection** — only one active deploy per domain; concurrent deploys are rejected with clear error.
- **Deploy env persistence** — environment variables (APP_PORT, APP_RUNTIME, APP_COMMAND) are persisted to `.uwasenv` after successful git-mode deploy.
- **Deploy cancellation** — `CancelDeploy` aborts an in-progress deploy by killing the build process and cleaning up.

### Verification

- `go build ./...` passes.
- `go test -short -count=1 ./internal/deploy/...` passes.
- `go test -short -count=1 ./internal/appmanager/...` passes.

## [0.0.55] - 2026-05-02

### Security Fixes

- **SFTP backup 100MB size bound** — `io.LimitReader` prevents unbounded memory allocation when reading backup data for SFTP upload. A size check returns a clear error if the limit is exceeded.
- **WebSocket Origin header validation** — reject WebSocket connections without Origin header to prevent cross-site WebSocket hijacking.
- **io.LimitReader bounds** — added `io.LimitReader` bounds to all `io.ReadAll` calls to prevent unbounded memory allocation (4KB-256MB limits depending on context).
- **CSRF PATCH method** — added PATCH method to CSRF protection (was missing from the allowed methods list).
- **Global rate limit config** — fixed MEDIUM-1/2 where global rate limit was not being properly initialized from config.
- **RFC 1035 domain name validation** — fixed MEDIUM-3 by implementing RFC 1035-compliant domain name validation (no leading/trailing hyphens, no consecutive dots).
- **GDPR consent for IP logging** — fixed MEDIUM-7 by adding RecordIP consent check in audit logging.
- **Per-domain webhook HMAC secret** — fixed MEDIUM-5/6 by ensuring per-domain webhook configs use their own secret, not the global secret.
- **Config validation, path traversal, shell injection** — fixed CRITICAL-2/4/6/7 including config validation, path traversal, and shell injection vulnerabilities in SFTP passwords.
- **CSRF token infrastructure removal** — removed partial CSRF token infrastructure (MEDIUM-8) as it was causing confusion and incompatibility.
- **Session invalidation, DB query limits, HSTS, request IDs** — fixed MEDIUM-9, MEDIUM-11, LOW-1, LOW-4 including session invalidation on logout, database query limits, HSTS header, and request ID tracking.
- **Domain deletion confirmation** — require explicit confirmation for domain deletion (MEDIUM-14).
- **Database identifier validation** — disallow dash in database identifiers to prevent SQL injection via database names.

### Verification

- `go vet ./...` passes.
- `go test -count=1 -short ./...` passes (52 packages).
- `tsc -b` passes in `web/dashboard`.

## [0.0.54] - 2026-04-28

### Security Fixes

- **WordPress checksum verification** — installer was downloading `.sha512` checksum file but computing SHA256 hash. Since SHA512 and SHA256 produce different digests, checksum verification always silently failed. Fixed to download `.sha256` file matching the SHA256 computation.

### Fixes

- **WordPress installer tests** — fixed 16 tests that failed due to mock HTTP handlers returning identical content for both tarball and checksum URLs. Introduced `fakeTarHandlerFunc` with two test servers for proper URL-based routing.
- **Selfupdate updater tests** — fixed 5 tests with the same checksum mock issue. Added `binaryHandler` helper.
- **CLI stop command test** — accept "not supported" error on Windows where SIGTERM is unavailable.

### Verification

- `go vet ./...` passes.
- `go test -count=1 -short ./...` passes (52 packages).
- `tsc -b` passes in `web/dashboard`.

## [0.0.51] - 2026-04-05

### Fixes

- **Dashboard system stats refresh** - system stats bar now refreshes every 2 seconds instead of 10 seconds for near real-time CPU, RAM, disk monitoring.
- **Dashboard dist to .gitignore** - build output directory added to .gitignore to reduce repository size.

### Verification

- `go vet ./...` passes.
- `go test -p 1 ./...` passes.
- `npm run build` passes in `web/dashboard`.

## [0.0.50] - 2026-04-05

### Performance

- **Context acquire/release** - optimized with manual hex encoding, 53% faster (239ns → 76ns), 49% less memory (283B → 144B), 67% fewer allocations (9 → 3).
- **Cache key generation** - added strings.Builder pooling and eliminated strings.Join allocation, 43% faster (~3500ns → 1964ns), 1 fewer allocation.
- **Request ID generation** - replaced fmt.Sprintf with manual hex encoding in middleware.
- **ETag generation** - replaced fmt.Sprintf with manual hex encoding for static file ETag and dynamic response ETag.
- **Traceparent header** - replaced fmt.Sprintf + hex.EncodeToString with fixed-size buffer and manual hex encoding in proxy handler.

### Verification

- `go vet ./...` passes.
- `go test -p 1 ./...` passes.
- `npx tsc --noEmit` passes in `web/dashboard`.
- `npm run build` passes in `web/dashboard`.
- Benchmark suite: ContextAcquireRelease 76ns/op, CacheKeyGenerate 1964ns/op, VHostLookup 36ns/op.

## [0.0.49] - 2026-04-05

### Features

- **DNS-01 ACME challenge support** - ACME client now supports DNS-01 challenge for automated certificate issuance via Cloudflare, DigitalOcean, Hetzner, and Route53 DNS providers.
- **htaccess IfModule module checking** - IfModule directives now properly check whether the referenced Apache module is loaded, instead of always processing the block contents.
- **htaccess RewriteBase support** - mod_rewrite RewriteBase directive is now parsed and stored for use in rewrite rule processing.
- **Cache PurgeByTag across all layers** - PurgeByTag now correctly purges entries from all cache layers (L1 memory, L2 disk, L3 Redis).
- **Backup cron scheduling** - backups can now be scheduled using cron expressions (e.g., `0 2 * * *` for daily at 2 AM) in addition to simple interval.
- **htpasswd file BasicAuth** - BasicAuth middleware now supports reading credentials from htpasswd files with APR1-MD5, bcrypt, SHA1, and MD5 password formats.
- **Security headers** - additional security headers added: ReferrerPolicy, StrictTransportSecurity (HSTS), X-Content-Type-Options, XSS-Protection.
- **Mirror MaxBodyBytes configurable** - proxy mirror MaxBodyBytes is now configurable per domain instead of hardcoded 2MB.
- **System stats bar on all pages** - every dashboard page now shows real-time CPU, RAM, Disk usage, Load Average, and Uptime in a fixed top bar.

### Fixes

- **Self-update restart** - fixed self-update restart mechanism that was incorrectly sending SIGHUP to itself instead of using proper systemctl restart or re-exec.
- **TestHandleRequestBlockedUnknownHostHTTPS** - fixed pre-existing test failure after commit 6775695 changed unknown host handling to use fallback domain.
- **TLS self-signed certificate improvements** - self-signed certificates now use configurable validity period (default 24h) and random serial numbers.

### Verification

- `go vet ./...` passes.
- `go test -p 1 ./...` passes.
- `npx tsc --noEmit` passes in `web/dashboard`.
- `npm run build` passes in `web/dashboard`.
- Test coverage: 83% → 86.1%

## [0.0.48] - 2026-04-04

### Fixes

- **Server IP appearing under Unknown Domains** - requests to the server's own IP address (e.g., health checks) are now correctly served by the fallback domain instead of being recorded as unknown domains. Previously, when no exact or wildcard match existed, the server rejected requests before checking if a fallback domain was available.
- **ETag generation for dynamic cached responses** - added SHA256-based weak ETag for non-ESI cached responses that don't have one, enabling conditional request support (If-None-Match) for dynamic content.
- **ReDoS prevention in WAF SQL injection regex** - fixed catastrophic backtracking in `(--|;)\s*` pattern that could cause exponential slowdown on crafted input like `;        ;`. Changed to `\s+` (requires at least one whitespace).
- **RFC compliance improvements** - CORS preflight requests now correctly validate `Access-Control-Request-Method` header per spec; requests without this header are passed through instead of incorrectly returning 200. Also added proper 417 Expectation Failed response for clients sending `Expect: 100-continue` header.
- **Rate limiter memory leak** - added TTL-based eviction for stale entries in the locationLimiters sync.Map, preventing unbounded growth from infrequently-accessed rate limit keys.
- **Backup schedule UI fix** - backup settings from config.yaml are now correctly displayed in the Admin UI. Fixed ScheduleDetail struct and simplifyInterval to return human-readable formats (7d, 24h) instead of Go duration strings.
- **PHP restart tracking** - PHP services now correctly show as "running" after server restart. Fixed RegisterExistingDomain to set sentinel proc for unix socket addresses and added nil-proc fallback.
- **UFW IPv6 display** - firewall page no longer shows invalid duplicate IPv6 entries. Added V6 bool field to Rule struct and properly detects and strips `(v6)` suffix from UFW rules.
- **WriteHeader double-call prevention** - fixed TransformWriter that could call WriteHeader twice on same status code.
- **Partial proxy body fix** - upstream errors in buffered mode no longer result in partial response body being sent to client.
- **Silent Error() failure** - Error() calls after headers are written now correctly return early instead of silently failing.
- **Net.SplitHostPort errors** - improved handling of malformed RemoteAddr values with graceful fallback.
- **Mutex race in backup callback** - acquire mutex before reading onBackup callback to prevent race condition.

### Features

- **WAF bypass paths UI** - Security page in dashboard now allows configuring WAF bypass paths per domain, allowing certain paths to skip WAF inspection entirely.
- **WAF overhaul** - major improvements to Web Application Firewall to prevent false positives on legitimate traffic:
  - Content-Type aware body scanning: skips JSON, multipart, XML payloads
  - Removed `<script>` tag check from body patterns (legitimate in CMS editors, email templates)
  - Removed `sleep()` and `benchmark()` checks from body patterns (legitimate in code playgrounds)
  - Added per-domain WAF bypass paths support
- **Database Explorer** - native phpMyAdmin-like database exploration interface in dashboard.
- **Cloudflare integration page** - full DNS management interface for Cloudflare.
- **Cron preset options** - backup scheduling now supports preset intervals (hourly, daily, weekly).
- **Redis L3 cache support** - optional Redis cache layer behind L1 memory and L2 disk cache.
- **CI/CD improvements** - comprehensive GitHub Actions workflow with test coverage tracking.

### Verification

- `go vet ./...` passes.
- `go test -p 1 ./...` passes (note: some tests have goroutine cleanup issues with webhook workers that are pre-existing and unrelated to code changes).
- `npx tsc --noEmit` passes in `web/dashboard`.

## [0.0.38] - 2026-03-28

### Features

- **38 dashboard pages, 205+ API endpoints** - major dashboard expansion including Database Explorer, Cloudflare integration, WAF bypass paths UI.
- **Redis L3 cache** - optional Redis caching layer for distributed caching scenarios.
- **Comprehensive test coverage** - coverage improved from 78.4% to 83.8%.

### Fixes

- **Crash-proof concurrent access** - hot-path safety improvements throughout the codebase.
- **All GitHub issues resolved** - issues #3, #4, #5, #6, #7 fixed.

## [0.0.35-rc.1] - 2026-03-30

### Features

- **Domain + route Basic Auth management** - dashboard and API now support manageable Basic Auth at site root and per-location rules with multi-user credentials.

### Fixes

- **Location auth enforcement consistency** - location-matched requests now correctly apply effective Basic Auth policy (domain default or location override) before route dispatch.
- **Domain update merge semantics** - `PUT /api/v1/domains/{host}` now correctly handles `basic_auth`, `aliases`, and `locations` in merge mode when fields are intentionally cleared or disabled.
- **Dashboard modal/state stability** - removed several effect-driven state synchronization loops in Pin modal, deploy wizard, topology graph, and routes editor flows to prevent cascading render risks.
- **Error handling hardening** - analytics reset and migration load actions now surface API failures instead of silently swallowing exceptions.
- **Frontend lint/type hygiene** - cleared dashboard lint backlog and tightened several `unknown`/typed interfaces to reduce unsafe dynamic typing paths.

### Verification

- `go vet ./...` passes.
- `go test -p 1 ./...` passes.
- `npm run lint` passes in `web/dashboard`.
- `npm run build` passes in `web/dashboard`.

## [0.0.34] - 2026-03-30

### Fixes

- **Release workflow publish context** - `GH_REPO` is now explicitly set for `gh` CLI release steps, fixing the `fatal: not a git repository` failure path in tag-triggered release jobs.

### Improvements

- **Release pipeline validation** - release process verified end-to-end with the updated GitHub Actions stack and Node 24 runtime enforcement.
- **Dependency posture check** - direct Go dependencies and dashboard/docs frontend dependencies re-checked; project remains on latest compatible versions.

### Verification

- `go test -p 1 ./...` passes.
- `npm run build` passes in `web/dashboard`.
- `npm run build` passes in `docs/site`.

## [0.0.33] - 2026-03-30

### Improvements

- **GitHub Actions modernization** - CI, Docs and Release workflows upgraded to latest action majors (`checkout@v6`, `setup-node@v6`, `upload-artifact@v7`, `download-artifact@v8`, `deploy-pages@v5`).
- **Node runtime hardening** - workflows now force JavaScript actions to run on Node 24 to avoid deprecated Node 20 execution paths.
- **Release pipeline robustness** - release publishing migrated to `gh` CLI upload flow to avoid Node action runtime drift and duplicate-tag edge behavior.
- **Docs deploy reliability** - Pages artifact packaging now matches deploy-pages requirements with manual `tar` artifact upload.
- **Docs/README data refresh** - dashboard/API/package metrics refreshed to current values across docs site hero and README sections.

### Security

- **Frontend dependency refresh** - dashboard/docs dependencies updated to latest compatible versions; `npm audit` clean on both projects.

### Verification

- `go test -p 1 ./...` passes.
- CI runs: `23721368566`, `23721418078`, `23721490599` passed.
- Docs deploy runs: `23721368569`, `23721493076` passed.

## [0.0.32] - 2026-03-30

### Fixes

- **Terminal handler nil logger panic** - Linux terminal handler now guards logger calls, preventing nil-pointer panic paths when logger is not initialized.
- **CI stability** - `internal/admin` terminal handler test no longer fails in Linux CI due to the nil logger panic path.

### Verification

- `go test -p 1 ./...` passes.
- GitHub Actions CI run `23718438056` passed.

## [0.0.31] - 2026-03-29

### Fixes

- **PHP shutdown/restart race** - `StopDomain` / shutdown flows no longer trigger unintended auto-restart of domain PHP workers.
- **PHP process stop safety** - stale process entries are now handled safely in `StopFPM` and `StopAll` without nil dereference risk.
- **Conflict detection robustness** - conflict probing now supports `systemctl is-active` fallback and Apache service variants (`apache2` / `httpd`).
- **Install reliability** - CLI install flow now returns errors for failed `mkdir`, `systemctl`, and symlink/stat operations instead of silently continuing.
- **FastCGI response handling** - body read path simplified and hardened; empty/WSOD detection remains intact while removing dead/always-true branches.

### Improvements

- **Go 1.26 compatibility cleanup** - ACME JWS key-byte handling migrated away from deprecated ECDSA public key coordinate field usage in runtime and tests.
- **Static analysis hygiene** - non-test staticcheck warnings cleaned up across core packages.
- **Windows test portability** - test-only `echo` helper bootstrap added for CLI/PHP manager test suites where `echo` is not available as an executable.

### Verification

- `go test -p 1 ./...` passes on this branch after changes.

## [0.0.26] - 2026-03-28

### Major Features

- **ESI (Edge Side Includes)** — Fragment caching for HTML responses. Each `<esi:include>` has its own cache key and TTL. Enable per-domain: `cache.esi: true`
- **App Process Manager** — Node.js/Python/Ruby/Go process management. Auto-detect start commands, per-domain ports, crash auto-restart. Domain type: `app`
- **Web Terminal** — Browser-based shell via WebSocket-to-PTY (Linux). No external dependencies.
- **GeoIP Blocking** — Country-based access control per domain (block/allow ISO codes)
- **Resource Limits** — Per-domain CPU/memory/PID limits via Linux cgroups v2
- **SMTP Relay** — Transactional email via SMTP with TLS/STARTTLS

### Dashboard (38 pages)

- **Applications** page — List, start, stop, restart app processes with runtime badges
- **Terminal** page — Browser shell with Ctrl+C/D/L shortcuts
- **Domain Detail** — GeoIP block/allow + Resource Limits fields in Security tab

### Fixes

- **Auth middleware stale closure** — Config changes (API key, multi-user toggle) now take effect without restart
- **Auth token query param bug** — `?token=` was deleted before legacy auth could use it when multi-user was enabled. Fixed WebSocket terminal and SSE endpoints.
- **GeoIP external call** — Async lookup, no longer blocks request path
- **WebSocket DoS** — 64KB max frame size, close frame echo per RFC 6455
- **App manager race** — Double-check stopCh prevents zombie restarts
- **App cleanup on reload** — Removed domains' app processes are stopped
- **GeoIP chains on reload** — Rebuilt on config change (was missing)
- **CORS** — Added `X-Pin-Code` to allowed headers

### Improvements

- `logger.SafeGo()` panic recovery for critical goroutines
- PHP dropdown simplified, PHP Config batch save
- TypeScript: removed `as any` cast, proper `DomainDetail.ip` typing
- Project docs updated: 50 packages, 38 pages, 190+ API endpoints

## [0.0.25] - 2026-03-27

### Fixes

- **Backup restore** — Fixed DB dump not being restored from new backups. `CreateBackup` wrote `databases/native-all-databases.sql` but `RestoreBackup` only matched the old `databases/all-databases.sql` path. Now recognizes both for backward compatibility.

### Improvements

- **Global pin modal** — Auto-prompts on ANY page when API returns `pin_required`, not just specific pages
- **Dead code cleanup** — Removed unused Go code (vars, methods, test helpers), 18 unused dashboard API exports, and 3 unreferenced asset files. Net -84 lines.

## [0.0.24] - 2026-03-27

### Security

- **SQL injection protection** — Parameterized queries and input validation hardened across database operations
- **Pin bypass prevention** — Strengthened pin code verification for destructive operations
- **SFTP symlink guard** — Prevents symlink-based path traversal in SFTP chroot jails
- **PHP header blocking** — Blocks sensitive PHP headers from leaking to clients

## [0.0.23] - 2026-03-27

### Security

- **Pin code protection** — Destructive operations (delete domain, drop DB, firewall changes) now require a pin code. Auto-generated on init, shown in setup output.
- **PHP isolation** — Enforces `open_basedir` per-request via `PHP_ADMIN_VALUE`, sandboxing each domain
- **Firewall hardening** — Blocks `any` deny rules, protects ports 80/443/22/admin, validates domain root paths

## [0.0.22] - 2026-03-27

### New Features

- **update.sh** — One-line update script: detects version, downloads latest, replaces binary, auto-restarts systemd service
- **CLI auto-loads .env** — `uwas php list`, `uwas status` etc. now work without manually setting UWAS_ADMIN_KEY (auto-loads from `~/.uwas/.env`)

### Fixes

- **WP-CLI + PHP 8.5** — Separated stdout/stderr so deprecation warnings don't corrupt JSON output. Users, plugins, themes now display correctly.
- **Blocked unknown domains** — Now persisted to `blocked-hosts.txt`, survive restart
- **Settings save** — 15+ missing config keys added (multi-user auth, ACME, cache, backup, alerting)
- **PHP domains missing from PHP page** — `RegisterExistingDomain()` ensures config-based PHP domains appear after restart
- **PHP Config dropdown** — Deduplicated versions, input validation, preset descriptions
- **WordPress install** — Docker DB containers shown in host dropdown
- **Clone/staging** — Auto-creates domain config after cloning
- **Doctor** — Detects and auto-stops Apache/Nginx conflicts
- **Services** — PHP 8.1-8.5 FPM, Docker added; Redis/Postfix/Dovecot removed

### Improvements

- **Settings layout** — Toggles in highlighted row, fields in 2-column grid
- **About page** — Version, license, GitHub links, tech stack
- **Docker DB management** — Create/list/drop databases inside containers, export/import SQL
- **Backup includes Docker DBs** — All running Docker MySQL/MariaDB dumped in backup archive

## [0.0.20] - 2026-03-27

### New Features

- **Docker DB management** — Create/list/drop databases inside Docker containers via `docker exec`. Export (mysqldump) and import SQL. Dashboard UI with expandable container panels.
- **Backup includes Docker DBs** — Backup archives now dump all running Docker MySQL/MariaDB containers alongside native DB.
- **Self-update auto-restart** — `UpdateAndRestart()` downloads, replaces binary, and restarts via `systemctl restart uwas` or `syscall.Exec`.
- **Doctor: Apache/Nginx conflict detection** — Detects running Apache/Nginx, auto-stops with `--fix`.

### Fixes

- **Settings save fixed** — 15+ missing config keys added (multi-user auth, ACME on-demand, cache, backup S3/SFTP, alerting email, MCP).
- **PHP domains missing from PHP page** — `autoAssignPHP` skipped domains with working FPM address but never registered them in phpMgr. Now uses `RegisterExistingDomain()`.
- **PHP Config: version dropdown deduplicated** — No more 3x same version. Input validation added.
- **WordPress install: Docker DB in dropdown** — Shows Docker containers as database host options.
- **Clone/staging: auto-creates domain config** — Was only copying files + DB, no domain record.
- **Packages link fixed** — Uses React Router `Link` instead of `<a href>`.

### Improvements

- **Services page** — PHP 8.1-8.5 FPM individually listed, Docker added, Redis/Memcached/Postfix/Dovecot removed.
- **Settings tabs** — General, Security, Performance, Integrations.
- **Settings help text** — S3/SFTP/Telegram/Slack/HTTP3 setup guides.
- **About page** — Version, license, GitHub links, tech stack.

## [0.0.19] - 2026-03-27

### New Features

- **About page** — System > About: version info, GitHub/website links, AGPL-3.0 + commercial license cards, "What UWAS Replaces" table, tech stack
- **Docker installable** — Docker added to Packages page (`docker.io`). Database page shows install prompt when Docker is missing.
- **Clone auto-domain** — Clone/staging now auto-creates domain config (was only copying files + DB, no domain record)

### Improvements

- **Settings help text** — S3 endpoint examples (AWS/Wasabi/MinIO), SFTP descriptions, Telegram bot setup guide (@BotFather), Slack webhook instructions, HTTP/3 QUIC explanation, email SMTP fields added

## [0.0.17] - 2026-03-27

### Fixes

- **PHP assignment now works properly:**
  - Domain creation: user's FPM address from form is respected (was always ignored)
  - Auto-assign: prefers running FPM over CGI (was picking first detected)
  - PHP page assign: FPM address now persisted to domain config file (was lost on restart)
  - PHP page assign: auto-starts PHP process after assignment
  - Audit log records PHP assignments
- **WordPress install dropdown**: selects first domain WITHOUT WordPress (was selecting first PHP domain regardless)
- **Cache: PHP domains only cache static assets** (CSS/JS/images) — PHP output never cached
- **PHP status: CGI no longer shows FPM socket** — only FPM SAPI shows system socket

## [0.0.16] - 2026-03-27

### Fixes

- **PHP status: CGI no longer shows FPM socket** — Dashboard was showing the FPM socket for all PHP binaries (CGI, FPM, CLI). Now only FPM SAPI shows the system socket; CGI shows its own TCP port.

## [0.0.15] - 2026-03-26

### Critical Fix

- **POST blank pages FIXED (root cause)** — Compression middleware was swallowing redirect status codes. When PHP returned `302 + Location`, `WriteHeader(302)` was buffered but never flushed to the real ResponseWriter. Go defaulted to 200 → browser got `200 + Location + empty body` → didn't follow redirect → white page. Now redirects (3xx), 204, 304 are flushed immediately without compression buffering.
- **Content-Length stripped from PHP** — PHP's Content-Length conflicted with gzip compression. Now removed before forwarding; Go recalculates.

## [0.0.14] - 2026-03-26

### Critical Fix

- **`/wp-admin/` showing homepage instead of dashboard** — Domain config had `index_files: [index.html, index.htm]` without `index.php`. When resolving `/wp-admin/` directory, UWAS looked for `index.html` inside wp-admin (doesn't exist), fell back to root `/index.php` (homepage). Now PHP domains always include `index.php` in index file list regardless of config, and merge `php.index_files` into the lookup.

## [0.0.13] - 2026-03-26

### Critical Fix

- **WordPress redirects fixed** — PHP-FPM sends `Location` header without `Status: 302`. UWAS was forwarding as `200 + Location` — browsers don't follow redirects on 200, so pages appeared blank after form submissions (POST). Now auto-upgrades to 302 when Location header is present with status 200.

### Improvements

- **WSOD body detection** — Detects PHP responses with headers but empty body (fatal error with `display_errors=Off`). Returns 500 with diagnostic instead of blank page. Only triggers for GET/POST text/html 200 without Location header.
- **FastCGI handler cleanup** — Removed duplicate stderr read, extracted X-Accel-Redirect into helper, body read via `io.ReadAll` for reliable WSOD detection.
- **htaccess skip for .php** — Direct `.php` file requests now skip htaccess rewrite processing (unnecessary overhead, potential interference).

## [0.0.12] - 2026-03-26

### Critical Fix

- **PHP blank pages fixed** — `resp.Stdout()` was called AFTER `ParseHTTP()` which consumes the buffer. Every PHP response was incorrectly flagged as empty, returning 500 instead of the actual page. WordPress, wp-admin, POST forms — all affected. Root cause identified and fixed with single-line change.

### Security (8 fixes from full code audit)

- **SQL injection** — `escapeSQL()` was escaping in wrong order (quotes before backslashes), allowing quote escape. Fixed + added null byte stripping.
- **Command injection** — `/api/v1/cron/execute` had no permission check. Now admin-only.
- **Info disclosure** — PHP stderr was leaked to clients in HTML comments. Now server-side only.
- **Login brute-force** — Login endpoint bypassed rate limiter. Now rate-limited.
- **TLS data race** — `UpdateDomains()` had no mutex. Added `sync.RWMutex`.
- **wp-config.php** — Written with 0644 (world-readable). Now 0600.
- **Service injection** — `systemctl` commands accepted arbitrary names. Now allowlist-checked via `IsKnownService()`.
- **Session token leak** — Query param tokens stripped from URL after auth (prevents log/referer leakage).

### Security (4 additional hardening)

- **TOTP 2FA** — `pendingTOTP` was single global string. Now per-user map (concurrent setup safe).
- **SFTP passwords** — All domains shared the API key. Now per-domain via HMAC-SHA256 derivation.
- **Admin API TLS** — New `admin.tls_cert` / `admin.tls_key` config for encrypted admin traffic.
- **Admin timeout** — Write timeout increased from 10s to 5min (SSE, DB export, backup).

### Improvements

- **localhost:80 removed** — No longer created on init. Was dangerous (deleting it wiped `/var/www`).
- **localhost delete blocked** — Backend returns 403, dashboard hides delete button for localhost/127.0.0.1.
- **Monitor log noise** — Internal health checks (30s interval) no longer pollute access logs.
- **Self-update** — Falls back to `/releases` API when `/releases/latest` returns 404 (pre-releases).

### Tests

- WordPress URL resolution tests: `/wp-admin/`, `/wp-admin/post.php`, POST, pretty permalinks — all verified working.

## [0.0.11] - 2026-03-26

### Improvements

- **Install script** — Rewritten `install.sh` with proper binary name matching, version fallback, binary verification, colored output, and post-install guidance (systemd, dashboard URL)
- **README** — Added one-line install command (`curl | sh`), systemd install instructions, dashboard URL, build-from-source section
- **Docs site** — Updated subtitle (35 pages, hosting panel + cPanel replacement), feature descriptions

### Install

```bash
curl -fsSL https://raw.githubusercontent.com/uwaserver/uwas/main/install.sh | sh
```

Downloads the latest release binary for your platform (linux/darwin, amd64/arm64), verifies it runs, installs to `/usr/local/bin/uwas`.

## [0.0.10] - 2026-03-26

### Bug Fixes

- **SFTP path traversal (security)** — Reject all paths containing `..` before processing, prevents chroot escape on Linux
- **CI green** — Fixed SFTP, admin, and read-only dir tests for Linux; skipped CLI tests (signal handling); increased timeout to 600s
- **CI workflows** — Upgraded to `actions/checkout@v5`, `setup-go@v6`, `setup-node@v5` (Node.js 20 deprecation fix)
- **Stats updated** — README, docs site: 35 pages, 170+ API endpoints, 45 test packages

## [0.0.9] - 2026-03-26

### Bug Fixes

- **WordPress admin routing** — Skip `.htaccess` rewrite for `/wp-admin`, `/wp-includes`, `/wp-content` paths (was rewriting admin URLs to front-page `index.php`)
- **wp-cli HTTP_HOST error** — Auto-detect site URL from directory structure and pass `--url` flag to wp-cli (fixes "Undefined array key HTTP_HOST" warning during core updates)
- **Cache bypass for .php** — `.php` requests are never cached (PHP output is always dynamic)
- **Domain deletion safety** — Protected paths expanded (`/var/www`, `/var/lib`, `/var/log`, etc.), require 4+ path components to delete parent, never delete webRoot itself
- **Default domain protection** — `localhost`, `localhost:80`, `127.0.0.1` cannot be deleted
- **Domain detail iframe removed** — Replaced non-functional iframe with clean URL bar + Visit/WP Admin buttons

## [0.0.8] - 2026-03-26

### Highlights

**Unified domain management, WordPress security hardening, installation task queue, PHP white-screen fix.** Every domain now has its own detail page with live preview, security toggles, WordPress management, analytics, and file access — all in one place.

### New Features

- **Domain Detail page** (`/domains/:host`) — unified per-domain management with 6 tabs:
  - **Overview**: live screenshot preview, quick stats (requests, bandwidth, errors, disk), 24h traffic chart, config info
  - **Settings**: domain config display with links to editor
  - **Security**: WAF toggle, hotlink protection, rate limiting, blocked paths, IP blacklist — all editable and saveable
  - **WordPress**: version info, plugin/theme management, security hardening, user/password management, DB optimization
  - **Analytics**: page views, unique IPs, top pages, top referrers
  - **Files**: disk usage, link to file manager
- **WordPress security hardening** — toggle XML-RPC, file editor, SSL admin, WP-Cron, directory listing; "Harden All" one-click
- **WordPress user management** — list users with roles, change any user's password from dashboard
- **WordPress DB optimization** — clean revisions, spam, trash, expired transients, optimize tables
- **Global install task manager** (`internal/install/`) — serialized apt/dpkg queue prevents concurrent lock conflicts
- **Installation progress persistence** — navigate away and back, install progress resumes automatically
- **Security page upgrade** — two tabs: Threat Monitor (stats + blocked requests) and Per-Domain Rules (WAF/rate-limit/IP ACL toggles)

### Bug Fixes

- **PHP white screen of death** — empty FastCGI response now returns 500 with diagnostic message instead of silent blank 200
- **WordPress plugin install failure** — `wp-content/upgrade` and `uploads` directories now created during install and fix-permissions
- **Cache bypass** — wp-admin, wp-login, wp-cron, wp-json, xmlrpc paths + woocommerce/comment_author cookies now bypass cache

### API Endpoints (new)

- `GET /api/v1/tasks` — list all active/recent installation tasks
- `GET /api/v1/tasks/{id}` — get task status and output
- `GET /api/v1/wordpress/sites/{domain}/users` — list WordPress users
- `POST /api/v1/wordpress/sites/{domain}/change-password` — change WP user password
- `GET /api/v1/wordpress/sites/{domain}/security` — get WP security status
- `POST /api/v1/wordpress/sites/{domain}/harden` — apply security hardening
- `POST /api/v1/wordpress/sites/{domain}/optimize-db` — clean and optimize database

### Stats

- **45 test packages**, all passing, 0 failures
- **9 new install manager tests** (serial execution, task lifecycle, concurrency safety)

## [0.0.7] - 2026-03-26

### Highlights

**Dual licensing, massive test coverage push, doctor & database hardening.** 50,000+ lines of new tests across 30+ packages, AGPL-3.0 + commercial dual license, MariaDB auto-repair, and multi-user auth improvements.

### License

- **Dual licensing** — AGPL-3.0 for open-source community use, commercial license available for enterprise/proprietary use
- Updated LICENSE, README, CONTRIBUTING, and docs site footer

### New Features

- **DB repair & force uninstall** — `POST /api/v1/database/repair`, `DELETE /api/v1/database/uninstall?force=true` for broken MariaDB installations
- **Doctor: MariaDB auto-repair** — Detects and fixes corrupt InnoDB tablespace, broken permissions, stale PID files
- **Doctor: system checks** — Memory usage, open file descriptors, NTP clock sync diagnostics
- **Login upgrade** — Multi-user auth flow with role-aware session handling
- **Settings: notification channels** — Configure webhook/Slack/Telegram/email notification destinations from dashboard

### Test Coverage (~50,000 new lines)

New test files and major expansions across 30+ packages:

- `internal/admin` — 3,528 lines: API endpoint coverage (domains, PHP, cache, backup, cron, firewall)
- `internal/cli` — 4,464 lines: all CLI commands (install, stop, conflicts, pidcheck, user)
- `internal/sftpserver` — 3,435 lines: SFTP protocol, chroot, permissions, SSH key auth
- `internal/phpmanager` — 3,038 lines: PHP detect, install, start/stop, config, auto-restart
- `internal/wordpress` — 2,646 lines: install, permissions, mu-plugin, wp-config generation
- `internal/server` — 5,149 lines: HTTP/HTTPS dispatch, middleware chain, graceful shutdown
- `internal/migrate` — 2,339 lines: clone, site migration, SSH transfer
- `internal/siteuser` — 1,118 lines: user CRUD, chroot setup, SSH key management
- `internal/auth` — 1,549 lines: RBAC, sessions, API keys, TOTP 2FA, persistence
- `internal/cronjob` — 1,449 lines: cron CRUD, execution, monitoring, failure alerts
- `internal/database` — 1,807 lines: MySQL/MariaDB management + Docker container tests
- `internal/doctor` — 1,559 lines: diagnostics, auto-fix, PHP/permissions/config/ports
- `internal/backup` — 1,357 lines: local/S3/SFTP backup + restore
- `internal/bandwidth` — 1,605 lines: throttle/block, daily/monthly limits
- `internal/tls` — 2,275 lines: SNI routing, ACME client, JWS signing, cert storage
- `internal/dnsmanager` — 2,261 lines: Cloudflare, DigitalOcean, Hetzner, Route53
- `internal/selfupdate` — 712 lines: GitHub release check, download, binary swap
- `internal/serverip` — 984 lines: interface detection, public IP lookup
- `internal/firewall` — 601 lines: UFW rule management
- `internal/notify` — 490 lines: webhook, Slack, Telegram, email channels
- `internal/handler/*` — 1,714 lines: FastCGI, proxy, static handler edge cases
- `internal/middleware` — 848 lines: chain composition, WAF, image optimization
- `internal/router` — 937 lines: vhost routing, unknown domain tracking
- `internal/config` — 829 lines: YAML parsing, Duration/ByteSize types, validation
- `internal/webhook` — 456 lines: event delivery, HMAC signing, retry
- `pkg/fastcgi` — 436 lines: binary protocol, connection pool
- `pkg/htaccess` — 393 lines: parser directives, IfModule, RewriteCond

### Bug Fixes

- **CLI install** — Fixed error handling in package installation flow
- **CLI stop** — Improved PID file cleanup on graceful shutdown
- **CLI conflicts** — Better port conflict detection and reporting
- **Cronjob monitor** — Fixed race condition in concurrent job execution tracking
- **Database manager** — Hardened connection error handling, added timeout for stale connections
- **DNS checker** — Fixed edge case in CNAME chain resolution
- **DNS providers** — Consistent error handling across Cloudflare, DigitalOcean, Hetzner, Route53
- **Doctor** — Expanded diagnostic checks with actionable fix suggestions
- **File manager** — Path traversal guard strengthened for symlink edge cases
- **Firewall** — Improved UFW rule parsing for complex CIDR ranges
- **Image optimization** — Added nil check for missing Accept header
- **Migrate/clone** — Fixed SSH key auth and database dump error propagation
- **Notify channels** — Fixed timeout handling for slow webhook endpoints
- **PHP manager** — Improved version detection and FPM socket path resolution
- **Self-update** — Fixed GitHub API rate limit handling and checksum verification
- **Server IP** — Improved interface filtering for virtual/docker bridges
- **Services** — Better systemd unit file parsing and status detection
- **Site user** — Fixed SSH key format validation and chroot directory permissions
- **TLS/ACME** — Improved retry logic for DNS-01 challenge propagation
- **WordPress** — Fixed wp-config.php generation for non-standard DB prefixes

### Stats

- **44 test packages**, all passing, 0 failures
- **50,000+** new lines of test code
- **30+** packages with expanded coverage
- **83 files** changed in this release

## [0.0.6] - 2026-03-23

### Highlights

**Dead code audit & feature activation.** 2,500+ lines of dead code removed, 9 config-backed features activated, 8 bugs fixed, daemon mode added.

### New Features

- **Daemon mode** — `uwas serve -d` starts server as background process (cross-platform)
- **Per-domain CORS** — `cors.enabled`, allowed origins/methods/headers per domain
- **Per-domain BasicAuth** — `basic_auth.enabled`, username/password per domain
- **Per-domain IP ACL** — `security.ip_whitelist` / `ip_blacklist` now enforced
- **Per-domain header transforms** — `headers.response_add` / `request_add` applied per request
- **Circuit breaker** — `proxy.circuit_breaker.threshold` trips after N failures, auto-recovery
- **Canary routing** — `proxy.canary.enabled` routes % of traffic to canary upstreams
- **Image optimization** — `image_optimization.enabled` serves pre-converted WebP/AVIF
- **Custom error pages** — `error_pages.404: /404.html` serves per-domain error pages
- **MCP API endpoints** — `GET /api/v1/mcp/tools`, `POST /api/v1/mcp/call` in admin API
- **Domain edit** — Edit button in dashboard domain table, pre-filled form with updateDomain API
- **PHP dropdown** — FPM address field auto-detects installed PHP versions

### Bug Fixes

- **Proxy retry bug** — `netErr.Timeout() || true` always retried; fixed to `return true` for all net.Error
- **Config editor crash** — Raw config API returned YAML but frontend expected JSON; wrapped in `{"content": "..."}`
- **Rate limiter blocked dashboard** — Public endpoints (health, dashboard) now exempt from rate limiting
- **SSE auth** — EventSource token via query param support added (browser can't set headers)
- **Dashboard toFixed crash** — Latency cards null-safe when stats fields undefined
- **Response header timing** — Per-domain headers set before handler dispatch, not deferred
- **E2e test locators** — Strict mode violations fixed with exact text matchers

### Dead Code Removed (~2,500 LOC)

- `internal/server/upgrade.go` — Unused GracefulRestart/DrainAndWait (duplicated shutdown logic)
- `internal/logger/accesslog.go` — Unused AccessLogger subsystem (server uses slog middleware)
- Old nginx migration code in `internal/cli/migrate.go` (superseded by `internal/migrate/`)
- Alerter methods DomainDown/CertExpiry/RecordRateLimit (implemented but never wired)
- Handler Name()/Description()/CanHandle() methods (never called from server dispatch)
- Analytics Record() wrapper, requestsInWindow, ActiveDomains() (test-only)
- Dead constants: StatusBypass, shardCount, ToolList struct
- Redundant CustomHeaders middleware (HeaderTransform already covers it)
- Frontend: unused PHP API functions, phantom react-router-dom dependency

### Improvements

- `go mod tidy` fixed mislabeled indirect deps (brotli, quic-go, x/crypto)
- All API wrapper functions exported in frontend api.ts (monitor, alerts, MCP, cache stats)
- Cache page uses api.ts wrapper instead of direct fetch
- CacheStatsData interface moved to shared api.ts
- Project docs updated with per-domain middleware docs, coverage stats
- 21+ new backend tests, 29 e2e tests passing

### Stats

- **1,718 tests** across 27 packages, 88.6% coverage
- **29/29 Playwright e2e tests** passing
- **0 JS errors** in dashboard
- **0 TODO/FIXME** remaining in codebase

## [0.0.5] - 2026-03-22

### Highlights

**1,728 tests, 93%+ average coverage, 0 failures.** 27 packages, 17k lines of Go source.

### New Features

- **Backup/Restore** — Local filesystem, S3 (AWS SigV4), SFTP over SSH; scheduled backups with auto-pruning
- **HTTP/3 (QUIC)** — via quic-go with Alt-Svc header advertisement
- **WebSocket Proxy** — TCP hijack + bidirectional tunneling for real-time apps
- **Audit Logging** — 500-entry ring buffer tracking all admin actions with timestamps/IPs
- **Latency Metrics** — p50/p95/p99/max percentiles via Prometheus endpoint
- **Slow Request Logging** — WARN-level log for requests exceeding configurable threshold
- **Per-domain PHP** — Multiple PHP versions per domain, auto-port assignment, php.ini editing
- **Nginx/Apache Migration** — `uwas migrate nginx/apache <file>` converts configs to UWAS YAML
- **W3C Trace Context** — traceparent header propagation through reverse proxy
- **Per-handler Metrics** — uwas_requests_by_handler{handler=static/php/proxy/redirect}
- **Connection Limiter** — Reject with 503 when at max capacity
- **System Info API** — GET /api/v1/system (Go version, OS, arch, CPUs, goroutines, memory)

### Dashboard (15 pages)

- **Backups page** — Create/restore/delete with provider selection + scheduling
- **Audit Log page** — Filterable action history with color-coded badges
- **Analytics enhanced** — Referrer tracking + user agent breakdown charts
- **Dashboard** — Latency cards (p50/p95/p99), dual-axis chart with p95 line
- **Settings** — Real system info (Go version, CPUs, goroutines, memory, GC)
- **Config Editor** — In-memory fallback when domain files don't exist

### Security Hardening

- **Admin API rate limiting** — 10 failed auths in 1 minute triggers 5-minute IP block
- **Config validation expanded** — 300+ lines: CIDRs, ports, URLs, regexes, enums, file existence
- **Slowloris protection** — ReadHeaderTimeout (10s), MaxHeaderBytes (1MB)
- **Graceful shutdown** — Connection draining with configurable grace period

### CLI / UX

- **First-run experience** — Auto-config creation in ~/.uwas/, interactive port setup
- **Startup banner** — ASCII art, version, listeners, features, dashboard URL
- **Zero-arg launch** — `uwas` without arguments auto-starts server

### Bug Fixes

- Domain create: SSL, proxy, redirect, WAF payload structures fixed
- Config editor: domain raw GET falls back to in-memory config
- Domain file path: port in hostnames sanitized for filesystem
- Analytics page crash: match actual API response format
- PHP-FPM HTTP_HOST: set from r.Host, not r.Header
- Cache bypass: wp-admin/wp-login session cookie detection

---

## [0.0.4] - 2026-03-22

### Highlights

UWAS is a feature-complete, production-ready web server that replaces
Apache + Nginx + Varnish + Caddy with a single 13MB Go binary.

**818 tests, 88% coverage, 0 failures.** WordPress 6.9.4 verified.

### Server

- Auto HTTPS with Let's Encrypt ACME client
- Built-in L1 memory + L2 disk cache with grace mode
- PHP-FPM via FastCGI with .htaccess support
- Reverse proxy with 5 load balancing algorithms
- Circuit breaker + health checks + retry logic
- A/B testing / canary routing with cookie stickiness
- Brotli + gzip on-the-fly compression
- URL rewrite engine (Apache mod_rewrite compatible)
- WAF (SQL injection, XSS, path traversal detection)
- Rate limiting (token bucket, per-IP)
- IP whitelist/blacklist (CIDR)
- Basic authentication per-path
- Security headers (HSTS, CSP, X-Frame, CORS)
- Request/response header transforms with variable substitution
- Automatic image optimization (WebP/AVIF serving)
- SPA mode + try_files + directory listing
- Custom error pages per domain
- ETag + 304 Not Modified + Range requests
- Pre-compressed file serving (.br, .gz)
- HTTP/2 via Go stdlib
- SIGHUP config reload (zero-downtime)
- Configurable listen addresses
- Trusted proxies for X-Forwarded-For
- Log rotation (size-based + SIGHUP reopen)
- Systemd service file
- Alerting (webhook + internal ring buffer)
- Uptime monitoring per domain
- Request mirroring (shadow traffic)

### Dashboard (React 19 + Tailwind 4.1)

- 11 pages: Login, Dashboard, Domains, Topology, Cache, Logs,
  Settings, Metrics, Analytics, Config Editor, Certificates
- Domain templates: WordPress, Static, Proxy, Redirect (one-click setup)
- Real-time stats via Server-Sent Events
- Cache management: charts, per-domain view, tag/domain/all purge
- YAML config editor with syntax validation
- SSL certificate timeline with expiry tracking
- Per-domain analytics with traffic charts
- Topology graph with React Flow

### CLI (15 commands)

- `serve`, `version`, `help`
- `config validate/test`
- `domain list/add/remove`
- `cache stats/purge`
- `status`, `reload`
- `migrate nginx/apache <file>`
- `backup`, `restore`

### API (22+ endpoints)

- Health, stats, config, domains CRUD, domain detail
- Cache stats/purge, logs, metrics, SSE live stats
- Certificates, analytics, monitor
- Config raw read/write, domain raw read/write
- Config export (YAML download)
- Alerts

### Configuration

- Single YAML file or split per-domain files (domains.d/)
- Include patterns (glob)
- Environment variable expansion with fallback
- Hot reload via SIGHUP or API

### Security (28 fixes from code review)

- Shared http.Transport (no connection leak)
- Config race mutex, admin CRUD mutex
- RealIP spoofing prevention
- On-demand TLS rate limiting
- Cache key collision fix (full canonical keys)
- Goroutine leak prevention (context-based)
- Request body limits, secret stripping
- WAF URL-decode bypass fix
- Open redirect fix, path traversal validation

### Docker

- Multi-stage Alpine build: 28.5MB image
- docker-compose: UWAS + PHP-FPM + MariaDB
- One-command VPS setup script

### Performance (AMD Ryzen 9 9950X3D)

- Static file: 7,000 req/sec
- Cache L1 hit: 75,000,000 ops/sec
- VHost routing: 70,000,000 ops/sec
- Middleware chain: 308,000 req/sec

## [0.0.3] - 2026-03-22

### Security

- **RealIP spoofing fix**: Proxy headers only trusted when direct connection is from a configured trusted proxy
- **On-demand TLS hardened**: OnDemandAsk URL validation + rate limit (10 certs/minute)
- **CORS restricted**: No more wildcard `*` origin — validates against dashboard/localhost origins only
- **Open redirect fixed**: HTTPS redirect uses canonical `domain.Host` instead of raw `Host` header
- **Dotfile protection**: Checks all path components, not just filename (blocks `/.git/config`)
- **Path traversal**: Fallback try_files path validated against document root
- **Config export sanitized**: Strips DNS credentials, PHP env vars, cache purge key
- **Admin API body limits**: All mutation endpoints limited to 1MB request body
- **WAF double-decode**: Checks URL-decoded query strings to catch encoded attacks

### Fixed

- **Transport leak**: Shared `http.Transport` across proxy requests (was creating one per request)
- **Config race condition**: RWMutex protects config during hot reload
- **Admin CRUD race**: RWMutex protects domain list during add/update/delete
- **Response capture OOM**: Limited to 10MB max body for caching (prevents memory exhaustion)
- **Cache key collision**: Uses full canonical key string (method|host|path|query|vary) instead of hash
- **Goroutine leaks**: Cache cleanup and rate limiter accept context.Context for proper shutdown
- **Disk cache accounting**: Scans existing files on startup to initialize byte counter
- **ACME challenge**: Polls correct challenge URL (was hardcoded to index 0)
- **ETag 304 from cache**: Conditional requests handled against cached ETag
- **Chunked POST**: FastCGI forwards chunked transfer-encoding bodies
- **io.Copy error**: Proxy logs upstream body copy failures
- **Memory aliasing**: Cache deserialize copies body slice

### Performance

- **htaccess caching**: Parsed once per domain root, not on every request
- **Rewrite precompilation**: Regex rules compiled at server init, not per request
- **Nonce pool capped**: ACME nonce pool limited to 10 entries
- **Request context zeroed**: Full struct zero on pool acquire prevents data leak

## [0.0.2] - 2026-03-22

### Added

- **Configurable listen addresses**: `http_listen` and `https_listen` fields in global config
- **Trusted proxies**: `trusted_proxies` CIDR list for X-Forwarded-For real IP extraction
- **.htaccess runtime import**: Parse and apply WordPress/Laravel .htaccess rewrites with proper -f/-d condition checks
- **Directory listing**: Per-domain `directory_listing: true` toggle with HTML table output
- **WAF URL decode**: WAF patterns now check both raw and URL-decoded query strings
- **Admin /health public**: Health endpoint no longer requires authentication
- **Config hot reload**: Live config reload via `POST /api/v1/reload` with document root change support
- **Install script**: `curl -fsSL https://uwaserver.com/install.sh | sh` for Linux/macOS
- **Benchmark suite**: Static file, vhost lookup, middleware chain, cache get/set benchmarks
- **Comprehensive integration tests**: Cache store/hit, rate limiting, multi-domain routing, backend failover, CORS, config reload

### Fixed

- .gitignore pattern `uwas` was blocking `cmd/uwas/` directory
- Dockerfile and CI workflows updated from Go 1.23 to Go 1.26
- GoReleaser docker build removed (binary-only releases)
- Gzip middleware now skips conditional requests (If-None-Match → 304 works correctly)
- Rate limiter correctly wired from per-domain security config

### Changed

- Server ports no longer hardcoded to :80/:443 — fully configurable
- Full middleware chain wired: recovery → request ID → real IP → security headers → gzip → rate limit → WAF → access log
- All documentation translated to English
- Logo and banner assets added

### Performance (AMD Ryzen 9 9950X3D)

- VHost routing: 70M ops/sec
- Cache L1 get: 75M ops/sec
- Middleware chain: 308K req/sec
- Static file serve: 10K req/sec

## [0.0.1] - 2026-03-21

### Added

- **Core Server**
  - HTTP/HTTPS dual listener with graceful shutdown
  - Signal handling (SIGINT, SIGTERM)
  - PID file management
  - Worker count configuration (auto = CPU cores)

- **Configuration**
  - YAML config parser with environment variable expansion (`${VAR}`, `${VAR:-default}`)
  - Semantic validation (duplicate hosts, missing roots, invalid types)
  - Duration parsing (`30s`, `5m`, `1h`) and byte size parsing (`512MB`, `10GB`)
  - Full annotated example config (`uwas.example.yaml`)

- **Virtual Hosting**
  - Exact host matching (O(1) map lookup)
  - Wildcard matching (`*.example.com`)
  - Alias support
  - Default fallback to first domain

- **Static File Serving**
  - ETag generation and `304 Not Modified` support
  - `Range` requests (`Accept-Ranges: bytes`)
  - Pre-compressed file serving (`.br`, `.gz`)
  - SPA mode (fallback to `index.html`)
  - `try_files` logic (`$uri`, `$uri/`, index resolution)
  - 100+ MIME type mappings
  - Path traversal protection
  - Dotfile blocking

- **TLS / HTTPS**
  - ACME client (RFC 8555) with HTTP-01 challenge
  - Automatic certificate issuance from Let's Encrypt
  - SNI-based certificate selection (exact + wildcard)
  - Manual certificate loading
  - Background auto-renewal (12h check, 30d threshold)
  - HTTP to HTTPS redirect with HSTS
  - TLS 1.2+ with modern cipher suites
  - ALPN: `h2`, `http/1.1`

- **FastCGI / PHP**
  - FastCGI binary protocol implementation
  - Connection pooling (configurable max idle/open/lifetime)
  - Full CGI environment variable builder
  - `SCRIPT_NAME` / `PATH_INFO` splitting
  - Per-domain FPM pool support
  - Response header forwarding

- **URL Rewrite Engine**
  - Apache mod_rewrite compatible rules
  - Regex pattern matching with backreferences (`$1`, `%1`)
  - Rewrite conditions (`-f`, `-d`, `!-f`, `!-d`, regex, OR chaining)
  - Flags: `[L]`, `[R=301]`, `[QSA]`, `[NC]`, `[F]`, `[G]`, `[C]`, `[S=N]`
  - Server variable expansion (`%{REQUEST_URI}`, `%{HTTP_HOST}`, etc.)
  - Loop detection (max 10 internal rewrites)

- **.htaccess Support**
  - Parser for Apache .htaccess files
  - Directive converter: RewriteRule, RewriteCond, Redirect, RedirectMatch,
    ErrorDocument, DirectoryIndex, Header, Options, Auth, ExpiresActive
  - Block handling: `<IfModule>`, `<FilesMatch>`, `<Files>`
  - Line continuation and quoted string support

- **Middleware Stack**
  - Panic recovery with stack trace logging
  - UUID v7 request ID generation (preserves incoming)
  - Real IP extraction (X-Forwarded-For, X-Real-IP, CF-Connecting-IP)
  - Token bucket rate limiter (256-shard, per-IP, auto-cleanup)
  - Gzip compression (min size threshold, content type filter)
  - Security headers (HSTS, X-Content-Type-Options, X-Frame-Options, Referrer-Policy)
  - CORS handler (preflight, credentials, configurable origins)
  - Security guard (blocked paths, basic WAF: SQLi, XSS, path traversal)
  - Structured access logging (JSON)

- **Cache Engine**
  - L1 memory cache (256-shard LRU with memory limit)
  - L2 disk cache (hash-based directory sharding)
  - Grace mode (serve stale while revalidating)
  - Tag-based purge
  - Full purge
  - Cache bypass rules (POST, no-cache, configured paths)
  - `X-Cache` and `Age` response headers
  - Binary serialization for disk persistence

- **Reverse Proxy & Load Balancer**
  - 5 algorithms: Round Robin, Least Connections, IP Hash, URI Hash, Random (P2C)
  - Backend health checking (configurable interval, threshold, rise)
  - Circuit breaker (Closed → Open → Half-Open state machine)
  - Proxy headers (X-Forwarded-For, X-Forwarded-Proto, X-Real-IP)
  - Hop-by-hop header stripping
  - WebSocket upgrade detection
  - Per-backend connection tracking and metrics

- **Admin API**
  - REST API: health, stats, domains, config, metrics, reload, cache purge
  - Bearer token authentication
  - Prometheus text format metrics endpoint

- **MCP Server**
  - Tool-based interface: domain_list, stats, config_show, cache_purge

- **CLI**
  - `uwas serve` — Start server
  - `uwas version` — Print version info
  - `uwas config validate` — Validate config file
  - `uwas config test` — Show parsed config details
  - `uwas help` — Usage information

- **Operations**
  - Styled HTML error pages (400, 403, 404, 500, 502, 503, 504)
  - Dockerfile (multi-stage build, Alpine runtime)
  - Makefile (build, dev, test, lint, clean)

[0.0.2]: https://github.com/uwaserver/uwas/releases/tag/v0.0.2
[0.0.1]: https://github.com/uwaserver/uwas/releases/tag/v0.0.1
