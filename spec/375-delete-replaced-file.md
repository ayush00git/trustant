# Code tab: deleting a file must not erase a folder that replaced it, or the reverse

## Problem

The Code tab asks to delete what it listed earlier, then sends only the path.
When a folder has taken the place of a file since (another tab, the assistant, the
terminal), the user agrees to delete a file and `deletePath` removes the folder
with everything in it. In the same way, agreeing to delete a folder deletes a file
that has taken its place.

## Plan

1. `DELETE /api/files/<name>?path=<relpath>` deletes a folder only with
   `&dir=true`. Without it a folder, and with it anything else, is a 409 and
   nothing is deleted. A file or a symlink is removed with `os.Remove`, which never
   deletes a folder that has something in it.
2. `deleteEntry` (`main/web/js/code-tab.js`) sends `dir=true` only when it asked
   the folder question. On the 409 it reads the list again and says what changed.
3. `spec/11-files.md`: the parameter and the 409.
4. Tests: `main/files_test.go` (a folder without `dir=true` and a file with it are a
   409 and keep their content) and `tests/code-tab.test.mjs` (the parameter is sent
   for folders only).

## Done

As planned; the reverse case was added to the plan after the review. The list was
already read again after any failed delete, so the 409 needed no code of its own in
the page.
