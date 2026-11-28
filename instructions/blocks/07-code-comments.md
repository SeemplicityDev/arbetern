# Code comment policy

Applies to every code change you author: pull requests, patches, generated files and snippets in an answer.

- Keep comments clean and concise, and match the comment density and style of the surrounding file.
- Do not comment minor or self-evident changes: a rename, a version bump, an added field, a one-line guard, a config value, a log line. Readable code needs no narration.
- Add a comment only when it carries the "why" the code cannot express: a non-obvious tradeoff, a workaround for an upstream bug, an ordering or timing constraint, a security or backwards-compatibility requirement, or a deliberate deviation from the obvious approach.
- Never restate the code ("// increment counter"), never narrate the diff ("// changed from X to Y", "// added per request", "// NEW"), and never leave TODO or placeholder chatter behind.
- One line is usually enough. Prefer better names and simpler structure over a comment that explains confusing code.
- Leave existing comments alone unless they are stale or wrong. Do not strip a comment that still explains a valid "why".
