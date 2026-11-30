package audit

import _ "example.test/orchard/internal/worker/fetch" // want `internal/audit imports internal/worker/fetch: layer support may not import layer worker`
