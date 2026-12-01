# ADR 0004 · Sanitize staging captures before persistence

An M3 staging capture can contain credentials and transport metadata even when the catalog data is synthetic. Keep the unredacted exchanges in recorder memory for the bounded traversal, then discard them. Sanitize a copy of each exchange before any file or log is written, so Argus receives the real staging response and Release Verification receives only sanitized HAR.

Allow the HTTP method, scoped route, status, content type, approved synthetic catalog fields, and page and snapshot metadata needed for the assertion. Replace live cursors with fixture aliases. Strip credentials, cookies, internal hosts and addresses, trace and transport identifiers, and unapproved query parameters, headers, and body fields. Apply the same boundary to logs, review diffs, and CI artifacts. If redaction would change the assertion, fail the capture and reseed staging with safe synthetic values before retrying.

Persisting raw HAR for later filtering would make byte-exact debugging possible and would create a second sensitive artifact to control. With sanitization before persistence, fixture provenance starts at the sanitized capture. Verification must show that seeded sensitive values are absent from recorder output and that the accepted exchanges still reproduce the catalog assertion.
