package repo

import _ "example.test/orchard/internal/service" // want `internal/repo imports internal/service: layer data may not import layer service`
