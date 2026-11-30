package ui

import "testing"

func notATest(t *testing.T) { t.Run("a name outside a test file", func(t *testing.T) {}) }
