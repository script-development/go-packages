package ui

import sys "os"

var _ = sys.Getenv("APP_ENV") // want `os.Getenv outside`
