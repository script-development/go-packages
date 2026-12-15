package validation

import (
	"encoding/json"
	"os"
	"strconv"
	"testing"
)

// TestDatesAgainstPHP holds the date grammar to PHP's verdicts in testdata/dates.json, recorded by
// recorder/tables.php: every value the grammar reads, PHP reads as the same date and timestamp.
func TestDatesAgainstPHP(t *testing.T) {
	t.Parallel()

	var table struct {
		Rows []struct {
			Value     json.RawMessage `json:"value"`
			Date      bool            `json:"date"`
			Timestamp json.RawMessage `json:"timestamp"`
		} `json:"rows"`
	}
	b, err := os.ReadFile("testdata/dates.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &table); err != nil {
		t.Fatal(err)
	}
	read, unread := 0, 0
	for _, row := range table.Rows {
		v, ok := (&parser{s: row.Value}).value(0)
		if !ok {
			t.Fatalf("value %s doesn't parse", row.Value)
		}
		if isDate(v) && !row.Date {
			t.Errorf("%s is a date here, and PHP refuses it", row.Value)
		}
		if ts, ok := timestamp(v); ok {
			read++
			if v.k == kString && isDate(v) != row.Date {
				t.Errorf("%s: date %v, PHP %v", row.Value, isDate(v), row.Date)
			}
			if got := strconv.FormatInt(ts, 10); got != string(row.Timestamp) {
				t.Errorf("%s: timestamp %s, PHP %s", row.Value, got, row.Timestamp)
			}
		}
		if row.Date && !isDate(v) {
			unread++
		}
	}
	t.Logf("%d values read as PHP reads them, %d dates PHP reads and this grammar doesn't", read, unread)
}
