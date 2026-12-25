package analytics

import (
	"cmp"
	"encoding/json"
	"maps"
	"slices"
)

// DimensionCap is the most entries one top list keeps per summary row.
const DimensionCap = 1000

// MaxKeyLength is the longest value a top list keeps; longer values are
// cut, so a key never grows a row without bound.
const MaxKeyLength = 256

// NotAvailable is the key of requests whose record does not carry the
// value, such as a common log line without a router (#68). It is never an
// empty string.
const NotAvailable = "not_available"

// Unknown is the key of a value that could not be worked out, such as the
// country of an address the location database does not know, or of any
// request before a database is set up.
const Unknown = "unknown"

// Private is the country key of requests from private addresses, which
// have no place (geo.CountryPrivate).
const Private = "private"

// TopK counts requests per value of one dimension, such as services. It
// keeps at most DimensionCap entries; requests of other values go to
// Other. Entries plus Other always equal the requests counted, so a total
// never depends on how many entries are shown (#188).
type TopK struct {
	Items map[string]int64
	Other int64
}

// Add counts n requests with value key. A value not kept yet is added
// while there is room, and counted in Other once the list is full.
func (t *TopK) Add(key string, n int64) {
	if n == 0 {
		return
	}
	if _, ok := t.Items[key]; ok {
		t.Items[key] += n
		return
	}
	if len(t.Items) >= DimensionCap {
		t.Other += n
		return
	}
	if t.Items == nil {
		t.Items = map[string]int64{}
	}
	t.Items[key] = n
}

// Merge adds o into t. When the union has more than DimensionCap values,
// the largest are kept (ties by value) and the rest move to Other, so the
// result does not depend on which list held which value.
func (t *TopK) Merge(o *TopK) {
	t.Other += o.Other
	if len(o.Items) == 0 {
		return
	}
	if t.Items == nil {
		t.Items = make(map[string]int64, len(o.Items))
	}
	for k, n := range o.Items {
		t.Items[k] += n
	}
	if len(t.Items) <= DimensionCap {
		return
	}
	for _, e := range t.Sorted()[DimensionCap:] {
		t.Other += e.Requests
		delete(t.Items, e.Key)
	}
}

// Total is every request counted, entries and overflow.
func (t *TopK) Total() int64 {
	sum := t.Other
	for _, n := range t.Items {
		sum += n
	}
	return sum
}

// Approximate reports whether requests went to the overflow, so that an
// entry's count may be lower than its true count over a longer interval.
func (t *TopK) Approximate() bool { return t.Other > 0 }

// Entry is one value of a top list.
type Entry struct {
	Key      string
	Requests int64
}

// Sorted returns the entries largest first, ties by key.
func (t *TopK) Sorted() []Entry {
	out := make([]Entry, 0, len(t.Items))
	for k, n := range t.Items {
		out = append(out, Entry{k, n})
	}
	slices.SortFunc(out, func(a, b Entry) int {
		if c := cmp.Compare(b.Requests, a.Requests); c != 0 {
			return c
		}
		return cmp.Compare(a.Key, b.Key)
	})
	return out
}

func (t *TopK) clone() TopK {
	return TopK{Items: maps.Clone(t.Items), Other: t.Other}
}

type topKJSON struct {
	Items map[string]int64 `json:"i,omitempty"`
	Other int64            `json:"o,omitempty"`
}

// MarshalJSON writes the stored form; map keys are sorted by the encoder.
func (t TopK) MarshalJSON() ([]byte, error) {
	return json.Marshal(topKJSON(t))
}

// UnmarshalJSON reads the stored form.
func (t *TopK) UnmarshalJSON(b []byte) error {
	var in topKJSON
	if err := json.Unmarshal(b, &in); err != nil {
		return err
	}
	*t = TopK(in)
	return nil
}
