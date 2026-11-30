package fetch

import (
	_ "example.test/orchard/internal/repo" // want `internal/worker/fetch imports internal/repo: layer worker may not import layer data`
	_ "example.test/orchard/internal/report"
	_ "example.test/orchard/internal/service" // want `internal/worker/fetch imports internal/service: layer worker may not import layer service`
	_ "example.test/orchard/internal/worker/probe"
)
