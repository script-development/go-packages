package ui

import . "os"

var _ = Getenv("APP_ENV") // want `os.Getenv outside`
