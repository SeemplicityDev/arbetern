import type { SessionsPost } from '../../js/api.gen.js';

/** A Slack thread arbetern started in a channel at a time the API would write. */
export function slackPost(channel: string, at: string): SessionsPost {
  const seconds = Math.floor(Date.parse(at) / 1000);
  return { channel, thread_ts: `${seconds}.000100`, url: `https://acme.slack.com/archives/${channel}/p${seconds}000100`, at };
}
