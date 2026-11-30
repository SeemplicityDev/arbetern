# Figma Integration

Sessions can read Figma designs: a file's pages and frames, the details of a
frame or component (layout, text, colors, the components it uses), rendered
images, comment threads, the components and styles a library publishes, and
a team's folders and their files. They use the Figma REST API.

The integration is **read-only**: the connector only sends `GET` requests, and
no tool creates, edits or deletes anything in Figma.

## Access

The integration id is `figma`. Every tool is a read: a person reaches them when
the access policy lists them under `integrations.figma.read`, and a service
principal when `figma` is in its `read` list. See [ACCESS.md](ACCESS.md).

## Tools

| Tool | Description |
|---|---|
| `figma_get_file` | The file's name, version, last change and link, and every page with its top-level frames: type, name, node id, size and dev status |
| `figma_get_nodes` | Up to 10 nodes as an indented outline, one node per line: size, text and font, auto-layout, fills and strokes as hex, corner radius, opacity, the component an instance comes from with its property values, named styles and dev status. `depth` (1-10, default 4) bounds how far down each subtree goes |
| `figma_render_nodes` | Renders up to 10 nodes as `png` (default), `jpg`, `svg` or `pdf` and returns a link per node, which Figma keeps for up to 30 days |
| `figma_get_comments` | Comment threads, newest first, with author, time, state, the node a thread is pinned to and the replies. `open_only` and `limit` (default 20, max 100) narrow it |
| `figma_get_components` | The components and styles a file publishes to its team library, optionally filtered by name with `query` |
| `figma_list_folders` | A team's folders (what Figma used to call projects), or with `folder` that folder's subfolders. Without `team` it lists the teams in `FIGMA_TEAM_IDS`; the Figma API cannot discover teams |
| `figma_list_folder_files` | The files directly in a folder, most recently changed first, with keys and links |

Every file tool takes the link as it was shared (`figma.com/design/…`,
`/file/…`, `/board/…`, `/proto/…`, branch links) or a bare file key. A link with
`node-id` selects that node, so `figma_get_nodes` and `figma_render_nodes` need
no `node_ids` for it. Output is capped at about 48 KB; a larger outline ends with
a count of the nodes left out.

## Credential and settings

| Environment variable | Required | Description |
|---|---|---|
| `FIGMA_API_TOKEN` | yes | A personal access token or a plan access token, sent as the `X-Figma-Token` header |
| `FIGMA_TEAM_IDS` | no | Comma-separated team ids or team links. `figma_list_folders` lists these when a request names no team, so nobody has to supply one. A team's id is the number after `team/` in its link in the Figma file browser. An entry that is neither disables the integration with a startup log line |

Either kind of token works:

- **Personal access token.** Create it in Figma under **Settings → Security →
  Personal access tokens**. `file_content:read` covers the file, node and image
  tools; add `file_comments:read`, `library_content:read` and `folders:read`
  for the other tools. A personal token expires after at most 90 days, and it
  reads as its owner: everyone the policy grants `figma` sees what the owner
  can open.
- **Plan access token** (Organization and Enterprise plans). An organization
  admin creates it; it belongs to no person, lasts up to a year and can be
  limited to selected files.
  See [Figma's guide](https://developers.figma.com/docs/rest-api/plan-access-tokens/).

Figma rate-limits the API per token owner's seat and per plan
([rate limits](https://developers.figma.com/docs/rest-api/rate-limits/)). Reading
a file, its nodes or its images is the most limited kind of call: a View or Collab
seat gets only a few of them a month, a Dev or Full seat several a minute. Use a
Dev or Full seat's personal token, or a plan access token.

## Helm

Set the keys in `secretValues` (see [`helm/values.yaml`](../helm/values.yaml)):

```yaml
secretValues:
  figma-api-token: "…"
  # figma-team-ids: "…"   # optional
```

The chart wires each into its environment variable only when the key is present.

## Reliability and security

- `429` and `5xx` responses and transport errors are retried up to three times
  with backoff. A `Retry-After` longer than 30 seconds, which Figma sends once a
  seat's budget is spent, is not waited out: the model is told when the limit
  resets.
- The token is only ever sent to `api.figma.com`, redirects are not followed,
  and file keys and node ids are validated before they reach a request path.
- The token is read from the environment (a Kubernetes Secret in the chart) and
  never logged. The model sees a sanitized error; Figma's own message and the
  rate-limit headers go to the pod log.
