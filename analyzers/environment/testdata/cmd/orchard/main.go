package main

import "os"

func main() { _ = os.Getenv("PORT") } // want `os.Getenv outside the packages that may read the environment`
