# Publish: retry on the same app or under another name after a failed creation

## Problem

"Create App on <license host>" always creates the remote user `lower(<app name>)`.
When a user with that name is already on the host (409) the production settings
are saved with the local password; if that user belongs to someone else the
publish fails at login. From then on Publish runs straight with the stored
settings and fails again: the form never comes back, so the user can neither
enter the right password nor create the app under another name. The same
happens after a creation that failed half way.

## Plan

1. `POST /api/publish/provision` takes an optional `user`: the name of the app
   on the host. Default `lower(name)`. It must be 5–61 lowercase ASCII letters
   or digits (the Admin API rule), else 400. It is the user that is created,
   polled and saved as `OPS_USER`.
2. Publish form (`web/applist.html`): Create App creates the user typed in
   **User** (empty: the app name). When the user exists the warning says to
   publish on it or to change User and create again.
3. A failed publish or creation shows **Change settings** next to Continue: it
   reopens the form with the stored API Host and User. The password may stay
   empty when one is stored (it is kept), so republishing on the same app and
   creating another one are both possible.
4. MCP PUBLISH tab (`mcpview-publish.html`): a name field next to
   "Create App on <host>", passed as `user` by `publish_provision`; after a
   failed job the target step opens on Change.
5. Tests: provision with `user`, invalid `user`, MCP tool passing `user`.
   Specs: `6-publish.md`, `22-mcpserver.md`.

## Done

As planned. Details:

- `user` is checked with `^[a-z0-9]{5,61}$` before anything is called.
- In the form the password may stay empty only while API Host and User are the
  stored ones; a changed User needs its password (or Create App, which fills it).
- MCP: the field is "Name of the app on the host", next to the Create App
  button; the manual fields still need the password typed.
- Not verified against a real license host: only unit tests.
