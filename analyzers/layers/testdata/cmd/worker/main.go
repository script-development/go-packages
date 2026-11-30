package main

import _ "example.test/orchard/internal/ui" // want `cmd/worker imports internal/ui: layer worker may not import layer ui`

func main() {}
