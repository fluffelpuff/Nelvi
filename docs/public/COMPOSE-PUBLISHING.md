**English** · [Deutsch](COMPOSE-PUBLISHING.de.md) · [简体中文](COMPOSE-PUBLISHING.zh-CN.md)

# Nelvi 1.0.0 – Compose publications

Nelvi Compose is **managed only through the Workspace app `nelvi.compose`**.
The separate public Compose service has neither an admin interface nor administrative HTTP endpoints.

## Publishing flow

1. In the Workspace, open the app **Compose**, select a website and, under **Pages**, create a start page with the path `/`.
2. In the page editor, explicitly **save changes as a draft**. Open input stays private.
3. Under **Publish**, prepare and confirm the operation. The Core checks all saved, non-archived pages against the execution-free Compose page format.
4. Only once at least one domain of this website is verified and assigned can the public Compose service deliver the released content through that host.
5. **Take website offline** deactivates the active publication at once; the public service then returns 404. Historical publications and drafts stay unchanged.
6. In the **publication history**, an older version can be selected and restored after explicit confirmation. The restore creates a **new** publication revision with a copy of the earlier content; the draft is not reset by this.

## Security and consistency rules

- Publishing, withdrawing, restoring and querying the history need `nelvi.organizations.manage` and the organization membership checked on the server.
- Public queries read only activated, immutable snapshots for verified hosts, never draft documents or administration tables.
- Optimistic locks (`expectedRevision` for the website and `expectedActiveRevision` for the active publication) prevent overwriting a publication revision that has changed in the meantime.
- The publication covers only the permitted blocks `heading`, `text`, `button` and `divider`. Unknown fields, executable HTML and JavaScript are rejected.
- The publication list returns only metadata: revision, active state, page count and timestamps.
- Archiving the website removes domain bindings and deletes its public snapshots permanently, as before.

## Core methods for the Workspace app

| Method | Parameters | Result |
| --- | --- | --- |
| `compose.publications.list` | `siteId` | `items` with publication metadata |
| `compose.publications.publish` | `siteId`, `expectedRevision`, `expectedActiveRevision` | Metadata of the new snapshot |
| `compose.publications.unpublish` | `siteId`, `expectedActiveRevision` | `unpublished: true` |
| `compose.publications.restore` | `siteId`, `revision`, `expectedActiveRevision` | Metadata of the new restore revision |

These methods are Core protocol methods with Workspace app permissions and **no public Compose web APIs**.

## Authenticated Compose visitors

A published Compose app can use the existing **Nelvi Core identity** of its visitors without taking over a Workspace session. For this, the app must be installed as a signed NAR, allowed for `compose`, released in the organization and its host/path/app slot must be published. Apps not released publicly for guests show a sign-in of their own; with guest apps, a user can switch to signing in.

Sign-in first uses existing Nelvi IAM accounts and no public registration form of its own. The Core issues only a visitor authorization valid for five minutes and bound to user, organization, host, path and slot. JavaScript gets no session token: the Compose host keeps it as an `HttpOnly`/`SameSite=Strict` cookie. On every call, the published app, the user rights and the app permissions are checked again.

The public method allowlist covers only `entities.get`, `entities.query`, `entities.create`, `entities.update` and `entities.delete`. Every operation needs both the corresponding **signed app permission** and an **IAM permission of the visitor** for the respective registered entity type. The Core validates the schema and the organization boundary. `entities.update` and `entities.delete` require `expectedRevision` (optimistic lock); **all three write operations require a valid `idempotencyKey`** and use the existing transactional Core write operations with conflict checking. The Compose adapter takes the key field from the parameters of the function and transfers it outside the entity payload.

The functions are called `nelvi::GetEntity`, `nelvi::QueryEntities`, `nelvi::CreateEntity`, `nelvi::UpdateEntity` and `nelvi::DeleteEntity`; their data types are in `sdk/nexa/nelvi.nxsh`.

**Important:** every new intended mutation needs a new key; on network retries, the same key must be reused. Even a signed-in visitor does **not** get a general permission on all records this way: an entity type with an organization-wide IAM write permission needs additional server-side record and owner rules for user-owned records before it may be used in a public customer portal. Workspace functions, other Core methods, file operations, calls to other apps and general WebSocket bridges stay blocked. Apps for anonymous guests still have no Core access.

In the first implementation, visitor sessions are kept in memory per Core process. With several Core replicas, session affinity must be ensured or the sessions moved to a shared, revocable session store. The public Compose host must be reachable through HTTPS; only localhost may use local HTTP cookies. Service credentials must never get into the browser environment. For production operation, the application still needs an actually successful Angular/Docker build and browser and security acceptance tests.

## Interactive page elements

Besides static headings, texts, links and public collections, the Compose page runtime now supports **tabs**, **accordions/FAQ** and **modal dialogs**. In the page editor, the website administrator adds **"Tabs / FAQ / Dialog +"** and, under *Interaction*, configures the display type and the entries in the format `Label | Content` (one line per entry). Then apply the block, save the page and update the publication.

- Tabs and accordions need 2–8 entries; a dialog needs exactly one entry.
- Entries are **plain text**, without HTML, JavaScript, file access or Core actions. The whole component works for anonymous visitors without sign-in.
- Tabs support the arrow keys, Home and End. Accordions and dialogs have native button operation; the dialog window uses a native `dialog` element with closing by Escape and focus handling.
- Interactions stay limited to the respective component and are **not** executed through Nelvi Core capabilities. Protected data stays protected unchanged.
- The Workspace canvas shows a descriptive preview; the real interaction takes place on the published website.

Example of the new strictly validated document structure:

```json
{"type":"interactive","interaction":{"kind":"tabs","items":[{"label":"Overview","text":"Welcome"},{"label":"Contact","text":"Send us a message"}]}}
```

Publication is still subject to the existing Compose review and publication process. Existing `version: 1` documents need no migration.
