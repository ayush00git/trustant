# Redis browser: list the app's keys inside its prefix

## Context

Every app has a Redis prefix (`<app>:`) and its own Redis user. The browser
already adds the prefix to every key it reads, writes, deletes or scans, but
**listing keys fails**: `NOPERM User <app> has no permissions to run the 'scan'
command`. The OpenServerless operator removes `SCAN` and `KEYS` from app users on
purpose (`redis_acl.py`): Redis does not filter them by key permission, so an app
could read the names of other apps' keys. The unit tests miss this because their
fake Redis has no permissions.

Also, the view shows the prefix only after a successful scan, and a prefix typed
by the user is added twice.

## Plan

1. **Listing** (`main/browse_redis.go`). `redis_scan` runs `SCAN` as the app's
   user and, only when Redis answers `NOPERM`, as the Redis administrator.
   - The password is read for each call with `ops util kubeget wsk/controller
     .spec.redis.default.password`. It is never stored, logged, or sent to the view.
   - The administrator connection can send `AUTH` and `SCAN` only, always with
     `MATCH <prefix><pattern>`. A returned key outside the prefix is dropped.
   - `TYPE`, `PTTL` and every other command still run as the app's user.
   - One call goes through several `SCAN` pages (bounded), because the keys of
     other apps make most pages empty.
2. **No administrator access.** `redis_scan` returns no keys and a `listing_error`.
   The view says that listing is not available and opens a key by its exact name.
3. **The view knows the prefix** (`main/mcpview-redis.html`). A new app-only tool
   `redis_info` returns it without connecting. It is a fixed label before the
   pattern and key fields, also when Redis fails. A typed prefix is removed once.
   Keys clicked in the list are sent unchanged.
4. **Tests.** The fake Redis refuses `SCAN` to app users; only the app's keys are
   returned; the administrator connection refuses other commands; the fallback
   without administrator access; the view's prefix handling.
5. **Docs.** `spec/23-browsers.md`.

The operator's permissions do not change: giving `SCAN` to app users would show
them the key names of other apps.
