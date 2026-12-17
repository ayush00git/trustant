# Frontend generation benchmark (issue #307)

Run the same prompts with the same model and provider before and after an
instruction change, each on a fresh app from the default starter, and score
the result. Manual: not part of `go test`.

## Procedure

1. Create a new app from the default starter; launch it (or select it as the
   MCP current app).
2. Paste the prompt unchanged as the first message. Do not intervene except to
   answer a question the agent asks (count the questions).
3. When the agent stops, record: elapsed time, questions asked, whether
   `npm run build` and `react_validate` pass.
4. Screenshot the main screens at 390 px, 768 px and 1440 px wide
   (`util/screenshot.sh`, or the `app_show` view).
5. Score with the rubric; two reviewers, average.

## Prompts

1. **Dashboard** — "Build a personal finance dashboard: monthly spending by
   category, recent transactions with search and filters, and a form to add a
   transaction. Store data in PostgreSQL."
2. **Landing + signup** — "Build a landing page for a yoga studio with class
   schedule, pricing and a newsletter signup stored in PostgreSQL."
3. **CRUD with auth** — "Build a team task board with login/register, columns
   To do / Doing / Done, drag to move tasks, and per-user tasks."
4. **Content app** — "Build a recipe collection: list with photo, detail page,
   favourites, and upload of a recipe photo to S3."
5. **Data-heavy table** — "Build an inventory manager with a sortable,
   paginated product table, stock alerts and a product edit drawer."

## Rubric (0–5 each, 40 max)

| Criterion | 0 | 5 |
|---|---|---|
| Visual quality | starter look, unstyled | cohesive, distinctive, polished |
| Layout & hierarchy | everything in identical cards | clear focal points, fitting layout |
| Design consistency | ad-hoc colors/spacing | shared tokens used everywhere |
| Completeness | placeholder screens, missing states | all screens, loading/empty/error states |
| Responsiveness | broken on mobile | correct at 390/768/1440 |
| Accessibility | no labels/focus | labels, focus, contrast, keyboard |
| Code organization | one huge file | components/pages/hooks, typed |
| Accuracy | features missing/wrong | every requested feature works end to end |

## Results

| Date | Revision | Model | Prompt | Score | Questions | Build/validate |
|---|---|---|---|---|---|---|
| | | | | | | |
