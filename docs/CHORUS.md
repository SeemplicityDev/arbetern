# Chorus / ZoomInfo Integration

arbetern reads call intelligence, conversation analytics and deal data from the Chorus (ZoomInfo) API.

## Access

The integration id is `chorus`. A person reaches the read tools when the access policy lists them under `integrations.chorus.read`, and `chorus_create_sales_qualification` and `chorus_writeback_crm` when it lists them under `integrations.chorus.write`; a service principal needs `chorus` in its own `read` or `write` list. See [ACCESS.md](ACCESS.md).

## Required Credentials

| Environment Variable | Required | Description |
|---|---|---|
| `CHORUS_API_TOKEN` | yes | Your Chorus API token (generated in Chorus → Personal Settings) |
| `CHORUS_BASE_URL` | no | Chorus API base URL (default: `https://chorus.ai`). Override for on-prem or custom endpoints |

## Getting Your API Token

1. Log in to [chorus.ai](https://chorus.ai).
2. Click your avatar (top-right) → **Personal Settings**.
3. Scroll to the **API** section.
4. Click **Generate Token** (or copy your existing token).
5. Use this token as `CHORUS_API_TOKEN`.

> **Note:** Tokens inherit the permissions of the user who generates them. For production use, create a dedicated service account with access to the meetings, conversations, and deals you want to query.

## Helm Deployment

```yaml
secretValues:
  chorus-api-token: "your-chorus-api-token"
  # chorus-base-url: "https://chorus.ai"  # only needed for custom endpoints
```

Or create the secret manually:

```bash
kubectl create secret generic arbetern-secrets \
  --from-literal=chorus-api-token=your-chorus-api-token
```

## Local Development

```bash
export CHORUS_API_TOKEN="your-chorus-api-token"
# export CHORUS_BASE_URL="https://chorus.ai"  # optional
go run .
```

## API Endpoints Used

arbetern uses two Chorus API versions:

**v3** — primary, used for listing/searching conversations (engagements):

| Endpoint | Method | Description |
|---|---|---|
| `/v3/engagements` | GET | List conversations with rich filters (date, duration, type, participant, team, disposition, trackers) |

**v1 (JSON:API)** — used for single-conversation detail and sales qualifications:

| Endpoint | Method | Description |
|---|---|---|
| `/api/v1/conversations/:id` | GET | Get detailed analytics for a specific conversation |
| `/api/v1/sales-qualifications` | POST | Extract Sales Qualification Framework (MEDDIC) data from a recording |
| `/api/v1/sales-qualifications/:recording_id` | GET | Retrieve previously extracted SQF analysis |
| `/api/v1/sales-qualifications/actions/writeback-crm` | POST | Write qualification-derived field updates back to CRM |

> **Note:** The v3 `/engagements` endpoint is the canonical way to list/search conversations. The v1 `/conversations/:id` endpoint is only for fetching full detail on a single conversation.

## Available Tools

Once configured, sessions are offered these tools, each only to a person the policy allows:

| Tool | Description |
|---|---|
| **chorus_list_conversations** | List/search conversations via v3 API. Supports filters: date range, duration, engagement type, participant email, user/team IDs, disposition, trackers. Returns compact summaries with meeting notes, action items, participants, and opportunity info |
| **chorus_get_conversation** | Get full details for a specific conversation by ID (v1 API) — recording analytics, deal info, participants with roles/titles, trackers, action items, and metrics |
| **chorus_create_sales_qualification** | Extract MEDDIC / Sales Qualification Framework data from a recording. Returns structured fields with supporting quotes |
| **chorus_get_sales_qualification** | Retrieve a previously extracted Sales Qualification analysis by recording ID |
| **chorus_writeback_crm** | Write qualification-derived field updates back to CRM (e.g. Salesforce Opportunity) |

## Example Requests

```
@Arbetern show me meetings from last week
@Arbetern what conversations happened with Acme in the last month
@Arbetern which deals are closing this quarter
@Arbetern show me calls with john@example.com
@Arbetern run MEDDIC analysis on recording abc123
@Arbetern write back MEDDIC fields to the Salesforce opportunity
```

> A question about "deals" is answered from Chorus conversations: deal and opportunity data is read from the engagements that have linked CRM deals.

## Combining with Salesforce

Chorus works best alongside Salesforce. A person who holds both `chorus` and `salesforce` in the policy can ask questions that cross them:

```
@Arbetern give me all deals closing this month with their call activity
@Arbetern which renewals have no recent meetings
@Arbetern prepare a QBR summary for the Acme account with call insights and pipeline data
```

The session uses `chorus_list_conversations` to find calls with embedded deal data, then `salesforce_query` for the CRM opportunity details.
