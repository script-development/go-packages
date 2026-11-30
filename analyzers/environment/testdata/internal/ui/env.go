package ui

import "os"

var (
	_          = os.Getenv("APP_ENV") // want `os.Getenv outside`
	lookup     = os.LookupEnv         // want `os.LookupEnv outside`
	_, _       = lookup("PORT")
	_, present = os.LookupEnv("PORT") // want `os.LookupEnv outside`
)
