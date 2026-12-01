package legacy

import (
	_ "database/sql"        // want `legacy imports database/sql, and an input or result package may not`
	_ "database/sql/driver" // want `legacy imports database/sql/driver, and an input`
	_ "encoding/json"
	_ "example.test/orchard/internal/ledger"     // want `legacy imports example.test/orchard/internal/ledger, and an input`
	_ "example.test/orchard/internal/steps/prep" // want `legacy imports example.test/orchard/internal/steps/prep, and an input`
	_ "example.test/orchard/internal/tally"
	_ "example.test/orchard/internal/web/form" // want `legacy imports example.test/orchard/internal/web/form, and an input`
	_ "example.test/orchard/internal/yields"
	_ "net/http" // want `legacy imports net/http, and an input`
)
