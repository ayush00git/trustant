# Code tab: deleting a file must not erase a folder that replaced it

## Problem

The Code tab asks to delete what it listed earlier, then sends only the path.
When a folder has taken the place of a file since (another tab, the assistant, the
terminal), the user agrees to delete a file and `deletePath` removes the folder
with everything in it.

## Plan

1. `DELETE /api/files/<name>?path=<relpath>` deletes a folder only with
   `&dir=true`. Without it, a folder is a 409 and nothing is deleted. A file or a
   symlink is removed with `os.Remove`, which never deletes a folder that has
   something in it.
2. `deleteEntry` (`main/web/js/code-tab.js`) sends `dir=true` only when it asked
   the folder question. On the 409 it reads the list again and says that the file
   is now a folder.
3. `spec/11-files.md`: the parameter and the 409.
4. Tests: `main/files_test.go` (a folder without `dir=true` is a 409 and keeps its
   content) and `tests/code-tab.test.mjs` (the parameter is sent for folders only).

## Done

As planned. The list was already read again after any failed delete, so the 409
needed no code of its own in the page.
