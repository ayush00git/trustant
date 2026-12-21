# 324 - add-tika: Apache Tika connector tool

Issue: trustant/trustant#324

## Problem

truserverless already runs Apache Tika as the internal service `tika` (`http://tika:9998`), but Trustant has no connector for it, unlike S3, PostgreSQL, Redis and Milvus. Agents can't wire text extraction into an action the standard way, so building document RAG apps on Trustant needs hand-written plumbing.

Context: trustable-ai/truchat#2 (build kit for document, email and database RAG on truchat).

## Plan

1. `main/mcp` (`trustant/openserverless-mcp`): new tool `action_add_tika`, same shape as `action_add_milvus`. It injects into `__main__.py` after `## build-context ##`:
   - `#--param TIKA_URL "$TIKA_URL"`
   - a `TikaClient` built only on `requests` (already shipped by the runtime): `extract(data, content_type=None) -> str` (PUT `/tika`), `metadata(data, content_type=None) -> dict` (PUT `/meta`), `version() -> str` (GET `/version`)
   - `init_tika`, which sets `ctx.TIKA` and `ctx.TIKA_URL`

   Tika isn't in the platform config, so the URL defaults to `http://tika:9998`. An unset or non-URL `TIKA_URL` falls back to it. The tool is idempotent, like the other connectors.
2. Register it in `main/mcp/src/index.ts`, with tests in `main/mcp/tests/tika.test.ts` (injection, idempotency, invalid endpoint).
3. Document it in `main/mcp/spec.md`, `main/mcp/README.md` and the tool list in `main/openserverless-instructions.md` / `spec/openserverless-instructions.md`.
4. `main/skills` (`trustable-ai/skills`): new skill `use-tika` covering extraction, S3 import, chunking, and Milvus BM25 indexing and search, which needs no embedding model on Milvus 2.5+.

## Verification

- `npm test` 19/19 and `npm run typecheck` are clean in `main/mcp`.
- Rebuilt the image with `util/build.sh --build`. In the rebuilt Trustant, `action_add_tika` is listed. It wires an action, is idempotent and rejects invalid endpoint names. The wired action passes the tool's verification contract against the in-cluster Tika (`Apache Tika 3.2.3`).
- End to end in a real app (truchat): upload a PDF and a DOCX, extract with `ctx.TIKA`, index in Milvus with BM25, search, delete and re-import, then chat over the documents with qwen4-35b. All steps pass.

## Found while testing

`ops truinst trustant redeploy` deletes Tika. `undeploy` removes `sts/tika svc/tika cm/tika-config` (`main/oplugins-truinst/trustant/opsfile.yml`), but `deploy` doesn't recreate it, because the `tika` task is commented out there and left to the installer. After a redeploy, `tika` no longer resolves until `ops truinst trustant tika` is run by hand. This is not changed here.
