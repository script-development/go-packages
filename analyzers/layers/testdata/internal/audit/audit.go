package audit

import (
	_ "example.test/orchard/internal/repo"
	_ "example.test/orchard/internal/ui" // want `internal/audit imports internal/ui: layer support may not import layer ui`
)
