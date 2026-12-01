# Wardrobe

Self-hosted clothes inventory for a household. Single static Go binary, SQLite, one Docker container.

## Run

```sh
docker compose up -d          # http://127.0.0.1:8080
```

## Configuration

| Variable | Default | Meaning |
|---|---|---|
| `WARDROBE_ADDR` | `127.0.0.1:8080` | Listen address (container sets `0.0.0.0:8080`) |
| `WARDROBE_DATA_DIR` | `./data` | SQLite, uploads, backups |
| `WARDROBE_DEFAULT_LOCALE` | `en` | Household fallback language |
| `WARDROBE_BASE_URL` | – | External URL for invite links and notifications |
| `WARDROBE_LOG_LEVEL` | `info` | `debug`, `info`, `warn`, `error` |
| `WARDROBE_SHUTDOWN_TIMEOUT` | `10s` | Graceful shutdown bound |
| `WARDROBE_MAX_UPLOAD_BYTES` | `2097152` | Photo upload cap |

| `WARDROBE_SESSION_TTL` | `720h` | Sliding session lifetime |
| `WARDROBE_ADMIN_EMAIL` / `WARDROBE_ADMIN_PASSWORD` | – | Create the first admin on an empty database and skip the setup wizard |
| `WARDROBE_ADMIN_NAME` | `Admin` | Name for that admin and the household |
| `WARDROBE_JOBS_INTERVAL` | `15m` | How often housekeeping runs (sessions, trash, reminders, backup) |
| `WARDROBE_KEEP_BACKUPS` | `7` | Daily backups kept in `data/backups` |
| `WARDROBE_SMTP_HOST` | – | Enables "Forgot your password?" by email. Leave empty to keep admin-driven resets only |
| `WARDROBE_SMTP_PORT` | `587` | `587` + STARTTLS, `465` implicit TLS, anything else plain (local relay) |
| `WARDROBE_SMTP_USERNAME` / `WARDROBE_SMTP_PASSWORD` | – | SMTP AUTH (PLAIN over TLS); omit for an open relay |
| `WARDROBE_SMTP_FROM` | – | Sender address, required with `SMTP_HOST` |
| `WARDROBE_SMTP_STARTTLS` | `on` | Upgrade to TLS after connecting |
| `WARDROBE_WEATHER` | `on` | Fetch today's forecast from Open-Meteo for outfit suggestions when the household has coordinates |

## Languages

- Shipped: `en` (source), `hi` Hindi, `ga` Irish, `mai` Maithili, plus the generated `en-x-pseudo` for layout testing. Pick with `?lang=`, the account setting, the household default, or `Accept-Language`.
- One flat JSON file per language in `locales/`, same keys as `en.json`; the loader refuses a file with a missing or extra key or a placeholder mismatch.
- A language CLDR has no plural rule for (Maithili) borrows one through `pluralProxy` in `internal/i18n/bundle.go` and gets its own message bundle, so it never falls back to the borrowed language.

## Accounts

- First start with no users redirects everything to `/setup`, which creates the household and the first admin. The page is gone once a user exists.
- Admins invite people from `/admin/users`; an invite is a one-time link (also shown as a QR code) valid for 7 days.
- Roles: `admin` (users, invites, settings) and `member`. The last active admin cannot be demoted or deactivated.
- Admins can reset a password: a temporary one is shown once and the user must change it at next sign-in.
- 10 failed sign-ins lock an account for 15 minutes; `/login` and `/join` are also rate-limited per IP.
- Each user sees their signed-in devices at `/account/sessions` and can sign any of them out.
- `/account/security`: optional two-factor authentication with any TOTP app (QR code or hand-entered key). Turning it on prints 8 single-use recovery codes, shown once; they can be regenerated, and 2FA can be turned off with the password. Sign-in then goes `/login` → `/login/2fa`; the pending step expires after 5 minutes and shares the login lockout and rate limit.
- With SMTP configured, `/forgot` emails a one-hour reset link (`/reset/{token}`); the page answers the same way for unknown addresses. Without SMTP the link is hidden and the page explains to ask an admin.

## Endpoints

- `GET /healthz` `{"status":"ok","schema":2,"version":"..."}`; 503 when the DB is unreachable
- `GET /version`, `GET /static/*`
- `/setup`, `/login`, `/login/2fa`, `/logout`, `/join/{token}`, `/forgot`, `/reset/{token}`
- `GET /sw.js`, `GET /manifest.json`, `/offline` (PWA; see below)
- `/api/v1/*` with `Authorization: Bearer wt_…` (see below)
- `/`, `/account`, `/account/password`, `/account/sessions`
- `/admin/users`, `/admin/invites`
- `/items` (grid or `?view=table`, filters `q owner category color season location status tag sort page`), `/items/new`, `/items/{id}`, `/items/{id}/edit`, photo upload/cover/remove, `/photos/{id}?size=thumb`
- `/locations`

## Items

- Fields: name, category (seeded two-level tree), owner (a person or shared), brand, size, material, colours, seasons, condition, quantity, price, purchase date, store, location, status, tags, notes.
- Photos: taken with the phone camera or picked from the library; re-encoded to JPEG (metadata stripped), bounded to 1600px, 400px square thumbnail; up to 10 per request, `WARDROBE_MAX_UPLOAD_BYTES` each.
- Search is SQLite FTS5 (prefix matching, diacritics folded) over name, brand, notes, store and tags.
- Delete is a soft delete. `/trash` lists deleted items for 30 days with restore, delete-forever and empty-trash; expired ones are purged on the next cleanup.
- Wear: one tap "worn today" (or any past date) on the item page, one wear per item per day, history with undo; wear count, last worn and cost per wear everywhere; sorts by last worn / most worn / cost per wear; "not worn in N months" filter.
- Laundry: send items from the item page or the table view's bulk bar; `/laundry` lists them and marks the checked ones clean.
- Dashboard `/`: counts, total value, in laundry, unworn in 6 months, worn this week, breakdowns by owner/status/category, recently worn, declutter candidates.

## Lifecycle (on each item page, as collapsible panels)

- Care: wash / bleach / dry / iron / dry-clean choices plus a note.
- Repairs and alterations: dated entries with optional cost.
- Lending: lend to someone with a due date, item status becomes "lent out", `/loans` lists open loans with overdue markers, mark returned from either page.
- Purchase: receipt photo, return-by and warranty dates.
- Left the wardrobe: sold / donated / discarded / lost with date, amount and recipient; status follows; undo puts it back.

## Outfits and wishlist

- `/outfits`: combinations of items with occasion tags and an optional photo (or a mosaic of item thumbnails). "Worn today" on an outfit logs a wear on every piece. Suggestions prefer the least recently worn outfits whose pieces are all in use.
- `/wishlist`: wishes with link, price, priority, "replaces" link to an existing item; total of open wishes; "Bought, add to wardrobe" opens the new-item form prefilled.

## Trips, reminders, notifications, backup

- `/trips`: packing lists. Give a trip a suitcase location and packed items move there; unpacking after the trip returns them home.
- `/reminders`: return deadlines (3 days before), loan due dates and trips (2 days before) appear by themselves; add your own, once or yearly (seasonal swap), for you or everyone.
- `/account/notifications`: Bark (`https://api.day.app/KEY`) or ntfy (`https://ntfy.sh/topic`) channels per user, with a test button. Due reminders are pushed by the housekeeping job.
- `/admin/backup`: download a zip (SQLite snapshot via `VACUUM INTO` + all photos), store one on the server, list stored ones; CSV export and import of items. A backup is also written once a day. Restore with the server stopped: `wardrobe restore <file.zip>` (uses `WARDROBE_DATA_DIR`).

## Insights, labels, activity, settings

- `/insights`: totals, repairs spend, sales income, never-worn count; spend and wears by month (6/12/24/36), value and spend by owner, colours, brands, condition; most worn, best and worst cost per wear.
- `/insights/insurance`: print-ready inventory (photo, category, owner, location, purchase, price, total). Use the browser's print dialog to save a PDF.
- `/labels?kind=locations` or the table view's "QR labels for selected": a print sheet of QR codes that open the matching list or item.
- `/activity`: who did what (add, change, delete, restore, wear, lend, return, dispose, import), pruned after 180 days.
- Table view bulk bar: set status, location, owner or category and add tags to the selected items. Any filter combination can be saved per user as a chip above the filters.
- `/admin/settings`: household name, currency, size system, timezone, default language, optional latitude/longitude for weather.

## Security, API, offline, colours, weather

- **API tokens** are created on `/account/security` (`wt_` prefix, shown once, hashed at rest, revocable, last-used tracked). Send `Authorization: Bearer wt_…`; no cookies or CSRF. Errors are `{"error":"<code>","message":"<localized>"}` with codes `no_token bad_token not_found server date_format date_future status`.
  - `GET /api/v1/me`, `GET /api/v1/summary`
  - `GET /api/v1/items` (same filters as `/items`, 200 per `page`), `GET /api/v1/items/{id}`
  - `POST /api/v1/items/{id}/wear` `{"date":"YYYY-MM-DD"}` (optional, defaults to today) → `{"added":bool,"date":...}`
  - `POST /api/v1/items/{id}/status` `{"status":"active|laundry|storage|lent|for_sale|donated|discarded|lost"}`
- **PWA**: `manifest.json` + `sw.js`. The service worker caches the shell and static assets, serves visited pages from cache when offline and falls back to `/offline`. A wear logged while offline is queued in IndexedDB and replayed (with its CSRF token) when the connection returns, via Background Sync where available or on the next page load.
- **Colour detection**: when a photo is uploaded to an item without colours, the dominant palette colours (ignoring the border) are stored automatically. Edit the item to correct them.
- **Weather**: with household coordinates set, `/outfits` shows today's min/max and rain hint from [Open-Meteo](https://open-meteo.com) (no key, cached 3 h) and keeps only suggestions whose pieces fit the season implied by the max temperature (`<10` winter, `<17` autumn, `<23` spring, else summer). Set `WARDROBE_WEATHER=off` to never call out.

## Testing a live server

- `scripts/smoke.sh <base-url>`: curl flow for setup → invite → join.
- `node scripts/e2e.mjs <base-url> [shots-dir]`: Playwright on a Pixel 7 viewport in the pseudo-locale: setup → add item with photo → grid → search → outfits, trips, reminders, API token, TOTP setup page, asserting the 400px thumbnail and single vertical scroll on every page. Needs `npm i playwright-core axe-core` and `CHROME_PATH` pointing at a Chromium build (or a Playwright browser install).
