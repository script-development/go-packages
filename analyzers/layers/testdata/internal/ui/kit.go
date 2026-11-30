package ui

import (
	_ "example.test/kit/clock"
	_ "example.test/kit/sqlkit" // want `internal/ui imports example.test/kit/sqlkit: layer ui may not import layer data`
)
