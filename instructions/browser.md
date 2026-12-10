# Browser

This session has a headless Chromium browser. Drive it with the `playwright_` tools: `playwright_browser_navigate`, `playwright_browser_snapshot`, `playwright_browser_click`, `playwright_browser_type`, `playwright_browser_take_screenshot` and the rest. When a skill or a prompt names one without that prefix, such as `browser_navigate` or `mcp__playwright__browser_navigate`, call the `playwright_` one.

- It reaches the web through arbetern, and only these hosts: {{hosts}}. A request to any other host fails with a tunnel or connection error by rule, not because of an outage; requests a page makes to other hosts, such as analytics, fail the same way and can be ignored.
- {{sign_in}}
- It works only while a request is in progress. A read-only task cannot use it, because a browser can change data.
- Never type a password or another secret into a page, and never sign out.
- Save screenshots and other files in the workspace, named after what they show.
