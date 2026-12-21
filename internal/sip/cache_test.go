package sip

import (
	"strconv"
	"testing"
)

func TestResponseCacheStaysWithinLimits(t *testing.T) {
	for _, test := range []struct {
		name            string
		inserts, length int
	}{
		{"entry count", 5000, 16},
		{"retained bytes", 100, 128 << 10},
	} {
		t.Run(test.name, func(t *testing.T) {
			listener, err := New(Config{})
			if err != nil {
				t.Fatal(err)
			}
			build := func() []byte { return make([]byte, test.length) }
			var usage int64
			for i := range test.inserts {
				_, duplicate, delta := listener.responseFor(strconv.Itoa(i), build)
				if duplicate {
					t.Fatalf("insert %d reported as duplicate", i)
				}
				usage += delta
			}
			var bytes int
			for key, entry := range listener.seen {
				bytes += len(key) + len(entry.response)
			}
			if len(listener.seen) > 4096 || bytes > 4<<20 {
				t.Fatalf("cache holds %d entries and %d bytes, want at most 4096 and %d", len(listener.seen), bytes, 4<<20)
			}
			if usage != int64(len(listener.seen)) {
				t.Fatalf("reported usage = %d, want %d", usage, len(listener.seen))
			}
			if _, duplicate, _ := listener.responseFor(strconv.Itoa(test.inserts-1), build); !duplicate {
				t.Fatal("most recent entry was not retained")
			}
		})
	}
}
