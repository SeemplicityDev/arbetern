---
name: figma-designs
description: Use when the request shares a Figma link or asks what a design, screen, frame or component looks like, how to implement it, what feedback a design has, or which components and styles a design system offers.
integrations: [figma]
---

# Figma designs

Read-only access to Figma files: nothing can be changed.

## Tools

- figma_get_file: the pages of a file and their top-level frames. Start here when a link selects no node.
- figma_get_nodes: the details of frames or components (layout, text, colors, the components they use). This is the tool for describing or implementing a design.
- figma_render_nodes: image links of nodes, for showing or sharing a design.
- figma_get_comments: comment threads, for feedback and open questions.
- figma_get_components: the components and styles a library file publishes.
- figma_list_folders and figma_list_folder_files: finding a file in a team's folders (what Figma used to call projects). Without a team, figma_list_folders uses the teams this deployment is set up with; ask for a team link only when it says none is.

## Few calls

- Pass the link exactly as it was shared. A link with `node-id` already selects its node, so figma_get_nodes and figma_render_nodes need nothing else.
- Ask about frames, not whole pages: a page holds every screen and the outline is cut off once it is large. Use figma_get_file to find the frames, then ask for up to 10 of them in one figma_get_nodes call.
- Figma allows few file reads per minute for one token. Never repeat a call with the same arguments; work from the outline you already have.
- When Figma reports the rate limit is exhausted, tell the person when it resets instead of retrying.

## Answering

- Quote sizes, spacing, colors and fonts from the outline rather than estimating them, and name the components and styles it reports.
- Include the node link the tool returns so the person can open the frame.
- A file the token's owner cannot open comes back as not found; say so and ask for access or another link.
