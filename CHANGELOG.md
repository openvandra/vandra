# Unreleased

**Breaking change** — `session.archive` (CLI and API) and `session_archive` (MCP)
now refuse to archive a session with listed descendants by default. Review
the IDs and titles in the `has_descendants` error before retrying with
`"cascade": true`. Existing access and consent checks still apply.

Success returns `status: "archived"` and a `cascaded` array of IDs and titles
for newly archived descendants only. Working descendants stay listed.
Sessions started independently on other Nodes are outside the tree.
