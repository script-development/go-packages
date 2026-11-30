package ui

type settings struct{}

func (settings) Getenv(string) string { return "" }

func read() string {
	os := settings{}

	return os.Getenv("APP_ENV")
}
