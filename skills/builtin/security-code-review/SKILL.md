---
name: security-code-review
description: Use when the request is a security review of code, such as searching a repository or module for injection, path traversal, hardcoded secrets, weak crypto, SSRF or unsafe deserialization, or finding insecure patterns.
integrations: [github]
---

# Security code review

## What to search for

- SQL injection: raw SQL, string concatenation in queries, unsanitised input in database calls
- Command injection: process execution (`os.exec`, `subprocess`, `system()`) with user input
- Path traversal: file operations on user-controlled paths without sanitisation
- Hardcoded secrets: API keys, passwords and tokens in source
- Insecure crypto: MD5 or SHA-1 used for security, weak random number generation
- SSRF: HTTP requests to user-controlled URLs
- Deserialization: unsafe deserialization of untrusted data

## How

- Use search_code for the patterns, imports and calls, and search_files for file types. If a search returns nothing, try other spellings, aliases and wrappers before concluding the pattern is absent.
- For every hit, read the surrounding code with get_file_content and confirm it is reachable and actually vulnerable. Do not report a pattern match as a finding.
- Read related files together rather than one at a time.
- Rate each finding Critical / High / Medium / Low / Informational, and give the file, the line and the fix.
- When a hit is a secret, name its location and kind. Never repeat its value.
- When unsure, say so. A false positive costs trust.
