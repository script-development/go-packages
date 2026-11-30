package ui

import _ "example.test/orchard/internal/sqldriver" // want `internal/ui imports internal/sqldriver: layer ui may not import layer data`
