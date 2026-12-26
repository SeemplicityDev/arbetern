import type { Reads } from '../sample-api.js';

const DOCUMENT = {
  openapi: '3.1.0',
  info: {
    description: 'Everything the console shows and does goes through this API, with the access of whoever calls it. Inside the browser the session cookie is sent with every call; a script sends an API key, or that cookie.',
    title: 'arbetern console API',
    version: 'v1.42.0',
  },
  servers: [{ url: '/' }],
  security: [{ sessionCookie: [] }, { apiKey: [] }],
  tags: [
    { description: 'Who you are and what this deployment is connected to.', name: 'Console' },
    { description: 'Every request runs as a session in its own pod. You see the sessions you opened and those shared with you; state viewers see all.', name: 'Sessions' },
    { description: 'Scheduled and event-driven runs, addressed by label and id.', name: 'Workflows' },
    { description: 'Pull requests and Jira tickets arbetern works on.', name: 'Activity' },
    { description: 'The access policy, the API keys and the audit log.', name: 'Access' },
    { description: 'How the desktop app signs in as a person, and the devices linked that way. Closed to API keys.', name: 'Desktop app' },
  ],
  paths: {
    '/api/me': {
      get: {
        description: `Answers without a sign-in too, as {"anonymous": true}. Called with an API key, it describes the key.

With an API key: any enabled key.`,
        operationId: 'getMe',
        responses: {
          '200': { content: { 'application/json': { schema: { $ref: '#/components/schemas/meAnswer' } } }, description: 'OK' },
          default: { content: { 'application/json': { schema: { $ref: '#/components/schemas/Error' } } }, description: 'An error, as JSON {"error": …} or plain text.' },
        },
        summary: 'Who you are signed in as, your roles and what the access policy grants you',
        tags: ['Console'],
        'x-key': 'any enabled key',
      },
    },
    '/api/settings': {
      get: {
        description: `Answers without a sign-in.

With an API key: any enabled key.`,
        operationId: 'getSettings',
        responses: {
          '200': { content: { 'application/json': { schema: { $ref: '#/components/schemas/settingsAnswer' } } }, description: 'OK' },
          default: { content: { 'application/json': { schema: { $ref: '#/components/schemas/Error' } } }, description: 'An error, as JSON {"error": …} or plain text.' },
        },
        summary: 'The console\'s title, the server\'s build, which optional pages are on and whether the desktop app may connect',
        tags: ['Console'],
        'x-key': 'any enabled key',
      },
    },
    '/api/models': {
      get: {
        description: 'With an API key: read on sessions.',
        operationId: 'getModels',
        responses: {
          '200': { content: { 'application/json': { schema: { $ref: '#/components/schemas/modelsAnswer' } } }, description: 'OK' },
          default: { content: { 'application/json': { schema: { $ref: '#/components/schemas/Error' } } }, description: 'An error, as JSON {"error": …} or plain text.' },
        },
        summary: 'The models a new session can be asked to run on',
        tags: ['Sessions'],
        'x-key': 'read on sessions',
      },
    },
    '/api/sessions': {
      get: {
        description: 'With an API key: read on sessions.',
        operationId: 'getSessions',
        parameters: [{ description: 'A UTC day as YYYY-MM-DD.', in: 'query', name: 'day', required: false, schema: { type: 'string' } }],
        responses: {
          '200': { content: { 'application/json': { schema: { $ref: '#/components/schemas/sessionsAnswer' } } }, description: 'OK' },
          default: { content: { 'application/json': { schema: { $ref: '#/components/schemas/Error' } } }, description: 'An error, as JSON {"error": …} or plain text.' },
        },
        summary: 'The open sessions, or those that ended on a day: yours, and those shared with you',
        tags: ['Sessions'],
        'x-key': 'read on sessions',
      },
      post: {
        description: `Answers 429 when no capacity is left.

With an API key: write on sessions.`,
        operationId: 'postSessions',
        requestBody: { content: { 'application/json': { schema: { $ref: '#/components/schemas/composeRequest' } } } },
        responses: {
          '202': { content: { 'application/json': { schema: { $ref: '#/components/schemas/composeAnswer' } } }, description: 'Accepted' },
          default: { content: { 'application/json': { schema: { $ref: '#/components/schemas/Error' } } }, description: 'An error, as JSON {"error": …} or plain text.' },
        },
        summary: 'Ask the assistant something in a new session',
        tags: ['Sessions'],
        'x-key': 'write on sessions',
      },
    },
    '/api/sessions/{id}/stop': {
      post: {
        description: `For the person who opened the session or who asked the current request.

With an API key: write on sessions.`,
        operationId: 'postSessionsIdStop',
        parameters: [{ in: 'path', name: 'id', required: true, schema: { type: 'string' } }],
        responses: {
          '200': { content: { 'application/json': { schema: { properties: { stopping: { type: 'boolean' } }, type: 'object' } } }, description: 'OK' },
          default: { content: { 'application/json': { schema: { $ref: '#/components/schemas/Error' } } }, description: 'An error, as JSON {"error": …} or plain text.' },
        },
        summary: 'Stop the turn in progress',
        tags: ['Sessions'],
        'x-key': 'write on sessions',
      },
    },
    '/api/sessions/{id}/stream': {
      get: {
        description: `Frames: session, events, confirmations, presence, bye. The stream ends after a few minutes; reconnect with Last-Event-ID.

With an API key: read on sessions.`,
        operationId: 'getSessionsIdStream',
        parameters: [
          { in: 'path', name: 'id', required: true, schema: { type: 'string' } },
          {
            description: 'The last sequence number already received; a reconnect sends it as Last-Event-ID instead.',
            in: 'query',
            name: 'after',
            required: false,
            schema: { type: 'integer' },
          },
        ],
        responses: {
          '200': { content: { 'application/json': { schema: { $ref: '#/components/schemas/eventsAnswer' } } }, description: 'OK' },
          default: { content: { 'application/json': { schema: { $ref: '#/components/schemas/Error' } } }, description: 'An error, as JSON {"error": …} or plain text.' },
        },
        summary: 'Follow a session as Server-Sent Events',
        tags: ['Sessions'],
        'x-key': 'read on sessions',
      },
    },
    '/api/workflows/{label}/{id}/run': {
      post: {
        description: `Takes the workflow_admin role.

Also open to whoever the access policy lets start runs of the service it runs as. Inputs must be ones the workflow declares; the run appears in its history.

With an API key: write on workflows, or a service it may start.`,
        operationId: 'postWorkflowsLabelIdRun',
        parameters: [{ in: 'path', name: 'label', required: true, schema: { type: 'string' } }, { in: 'path', name: 'id', required: true, schema: { type: 'string' } }],
        requestBody: { content: { 'application/json': { schema: { $ref: '#/components/schemas/workflows.runRequest' } } } },
        responses: {
          '202': {
            content: {
              'application/json': { schema: { properties: { accepted: { type: 'boolean' }, id: { type: 'string' }, label: { type: 'string' }, message: { type: 'string' } }, type: 'object' } },
            },
            description: 'Accepted',
          },
          default: { content: { 'application/json': { schema: { $ref: '#/components/schemas/Error' } } }, description: 'An error, as JSON {"error": …} or plain text.' },
        },
        summary: 'Run a workflow now',
        tags: ['Workflows'],
        'x-key': 'write on workflows, or a service it may start',
        'x-role': 'workflow_admin',
      },
    },
    '/api/workflows/{label}/{id}': {
      delete: {
        description: `Takes the workflow_admin role.

Not one managed from git.

With an API key: write on workflows.`,
        operationId: 'deleteWorkflowsLabelId',
        parameters: [{ in: 'path', name: 'label', required: true, schema: { type: 'string' } }, { in: 'path', name: 'id', required: true, schema: { type: 'string' } }],
        responses: {
          '204': { description: 'No Content' },
          default: { content: { 'application/json': { schema: { $ref: '#/components/schemas/Error' } } }, description: 'An error, as JSON {"error": …} or plain text.' },
        },
        summary: 'Delete a workflow',
        tags: ['Workflows'],
        'x-key': 'write on workflows',
        'x-role': 'workflow_admin',
      },
    },
    '/api/access/audit': {
      get: {
        description: `Takes the access_admin role.

Not open to API keys.`,
        operationId: 'getAccessAudit',
        parameters: [{ description: 'A UTC day as YYYY-MM-DD; today when left out.', in: 'query', name: 'day', required: false, schema: { type: 'string' } }],
        responses: {
          '200': { content: { 'application/json': { schema: { $ref: '#/components/schemas/auditAnswer' } } }, description: 'OK' },
          default: { content: { 'application/json': { schema: { $ref: '#/components/schemas/Error' } } }, description: 'An error, as JSON {"error": …} or plain text.' },
        },
        summary: 'Access decisions and policy changes of a day, at most 500',
        tags: ['Access'],
        'x-role': 'access_admin',
      },
    },
    '/api/desktop/devices': {
      get: {
        description: 'Not open to API keys.',
        operationId: 'getDesktopDevices',
        parameters: [{ description: '1 lists everyone\'s devices, for access admins.', in: 'query', name: 'all', required: false, schema: { type: 'string' } }],
        responses: {
          '200': { content: { 'application/json': { schema: { $ref: '#/components/schemas/devicesAnswer' } } }, description: 'OK' },
          default: { content: { 'application/json': { schema: { $ref: '#/components/schemas/Error' } } }, description: 'An error, as JSON {"error": …} or plain text.' },
        },
        summary: 'The devices linked to your sign-in',
        tags: ['Desktop app'],
      },
    },
    '/api/desktop/devices/{id}': {
      delete: {
        description: `Yours, or anyone's for access admins. Its tokens stop working.

Not open to API keys.`,
        operationId: 'deleteDesktopDevicesId',
        parameters: [{ in: 'path', name: 'id', required: true, schema: { type: 'string' } }],
        responses: {
          '204': { description: 'No Content' },
          default: { content: { 'application/json': { schema: { $ref: '#/components/schemas/Error' } } }, description: 'An error, as JSON {"error": …} or plain text.' },
        },
        summary: 'Remove a linked device',
        tags: ['Desktop app'],
      },
    },
    '/api/pulls': {
      get: {
        description: 'With an API key: read on activity.',
        operationId: 'getPulls',
        responses: {
          '200': { content: { 'application/json': { schema: { items: { $ref: '#/components/schemas/github.AutomatedPR' }, type: 'array' } } }, description: 'OK' },
          default: { content: { 'application/json': { schema: { $ref: '#/components/schemas/Error' } } }, description: 'An error, as JSON {"error": …} or plain text.' },
        },
        summary: 'Open pull requests arbetern authored',
        tags: ['Activity'],
        'x-key': 'read on activity',
      },
    },
  },
  components: {
    schemas: {
      Error: { properties: { error: { type: 'string' } }, type: 'object' },
      'access.Entry': {
        properties: {
          action: { type: 'string' },
          allowed: { type: 'boolean' },
          args: { type: 'string' },
          at: { format: 'date-time', type: 'string' },
          detail: { type: 'string' },
          device: { type: 'string' },
          dropped: { type: 'integer' },
          integration: { type: 'string' },
          key: { type: 'string' },
          kind: { type: 'string' },
          principal: { type: 'string' },
          reason: { type: 'string' },
          session: { type: 'string' },
          took_ms: { type: 'integer' },
          tool: { type: 'string' },
        },
        type: 'object',
      },
      'access.Grant': { properties: { read: { items: { type: 'string' }, type: 'array' }, write: { items: { type: 'string' }, type: 'array' } }, type: 'object' },
      auditAnswer: { properties: { day: { type: 'string' }, entries: { items: { $ref: '#/components/schemas/access.Entry' }, type: 'array' } }, type: 'object' },
      composeAnswer: { properties: { opened: { type: 'boolean' }, prompt: { type: 'string' }, session: { type: 'string' } }, type: 'object' },
      composeRequest: { properties: { model: { type: 'string' }, text: { type: 'string' } }, type: 'object' },
      desktopSettings: {
        properties: { bridge: { type: 'integer' }, min_version: { type: 'string' }, refresh_idle_hours: { type: 'integer' }, refresh_max_hours: { type: 'integer' }, signin: { type: 'boolean' } },
        type: 'object',
      },
      deviceView: {
        properties: {
          app_version: { type: 'string' },
          created_at: { format: 'date-time', type: 'string' },
          current: { type: 'boolean' },
          email: { type: 'string' },
          expires_at: { format: 'date-time', type: 'string' },
          id: { type: 'string' },
          idle_until: { format: 'date-time', type: 'string' },
          last_used_at: { format: 'date-time', type: 'string' },
          name: { type: 'string' },
          person: { type: 'string' },
          platform: { type: 'string' },
        },
        type: 'object',
      },
      devicesAnswer: { properties: { devices: { items: { $ref: '#/components/schemas/deviceView' }, type: 'array' } }, type: 'object' },
      eventsAnswer: { properties: { events: { items: { $ref: '#/components/schemas/sessions.Event' }, type: 'array' }, state: { type: 'string' } }, type: 'object' },
      'github.AutomatedPR': {
        properties: {
          comments: { type: 'integer' },
          created_at: { format: 'date-time', type: 'string' },
          draft: { type: 'boolean' },
          label: { type: 'string' },
          number: { type: 'integer' },
          origin: { $ref: '#/components/schemas/github.Origin' },
          repo: { type: 'string' },
          source: { type: 'string' },
          title: { type: 'string' },
          updated_at: { format: 'date-time', type: 'string' },
          url: { type: 'string' },
        },
        type: 'object',
      },
      'github.Origin': { properties: { id: { type: 'string' }, kind: { type: 'string' }, name: { type: 'string' } }, type: 'object' },
      meAnswer: {
        properties: {
          access: { $ref: '#/components/schemas/access.Grant' },
          anonymous: { type: 'boolean' },
          api: { additionalProperties: { type: 'string' }, type: 'object' },
          email: { type: 'string' },
          groups: { items: { type: 'string' }, type: 'array' },
          id: { type: 'string' },
          kind: { type: 'string' },
          may_use: { type: 'boolean' },
          name: { type: 'string' },
          reason: { type: 'string' },
          roles: { items: { type: 'string' }, type: 'array' },
          start: { items: { type: 'string' }, type: 'array' },
        },
        type: 'object',
      },
      modelOption: { properties: { id: { type: 'string' }, name: { type: 'string' } }, type: 'object' },
      modelsAnswer: { properties: { models: { items: { $ref: '#/components/schemas/modelOption' }, type: 'array' } }, type: 'object' },
      'sessions.Event': {
        properties: {
          at: { format: 'date-time', type: 'string' },
          by: { type: 'string' },
          by_id: { type: 'string' },
          call_id: { type: 'string' },
          failed: { type: 'boolean' },
          outcome: { type: 'string' },
          seq: { type: 'integer' },
          steps: { type: 'integer' },
          text: { type: 'string' },
          tool: { type: 'string' },
          turn: { type: 'string' },
          type: { type: 'string' },
          withheld: { type: 'boolean' },
        },
        type: 'object',
      },
      'sessions.ShareEntry': {
        properties: { added_at: { format: 'date-time', type: 'string' }, added_by: { type: 'string' }, label: { type: 'string' }, role: { type: 'string' }, subject: { type: 'string' } },
        type: 'object',
      },
      'sessions.Summary': {
        properties: {
          created_at: { format: 'date-time', type: 'string' },
          ended_at: { format: 'date-time', type: 'string' },
          id: { type: 'string' },
          key: { type: 'string' },
          kind: { type: 'string' },
          opener: { type: 'string' },
          opener_name: { type: 'string' },
          reason: { type: 'string' },
          share: { items: { $ref: '#/components/schemas/sessions.ShareEntry' }, type: 'array' },
          state: { type: 'string' },
          title: { type: 'string' },
        },
        type: 'object',
      },
      sessionsAnswer: {
        properties: { sessions: { items: { $ref: '#/components/schemas/sessions.Summary' }, type: 'array' }, shared: { items: { $ref: '#/components/schemas/sessions.Summary' }, type: 'array' } },
        type: 'object',
      },
      settingsAnswer: { properties: { desktop: { $ref: '#/components/schemas/desktopSettings' }, header: { type: 'string' }, projects: { type: 'boolean' }, version: { type: 'string' } }, type: 'object' },
      'workflows.runRequest': { properties: { inputs: { additionalProperties: { type: 'string' }, type: 'object' } }, type: 'object' },
    },
    securitySchemes: {
      apiKey: {
        description: 'An API key, created by an access admin and sent as Authorization: Bearer <key>. It acts as itself, not as a person, and does only what its own permissions list.',
        scheme: 'bearer',
        type: 'http',
      },
      sessionCookie: {
        description: 'The session cookie the sign-in proxy sets. In the browser it is sent with every call; from a script, copy it from the browser\'s developer tools and send it as a Cookie header.',
        in: 'cookie',
        name: '_oauth2_proxy',
        type: 'apiKey',
      },
    },
  },
};

export const reads: Reads = {
  '/api/openapi.json': () => DOCUMENT,
};
