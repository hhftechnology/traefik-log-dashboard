package analytics

import (
	"fmt"
	"maps"
	"time"
)

// equalExact compares everything that merges exactly. Top lists compare
// their totals always and their entries when neither overflowed.
func equalExact(want, got *Summary) error {
	if want.Requests != got.Requests || want.Status != got.Status {
		return fmt.Errorf("requests %d %v, want %d %v", got.Requests, got.Status, want.Requests, want.Status)
	}
	if want.RequestBytes != got.RequestBytes || want.ResponseBytes != got.ResponseBytes ||
		want.ResponseBytesRecords != got.ResponseBytesRecords {
		return fmt.Errorf("bytes differ")
	}
	if !want.Latency.equal(&got.Latency) || !want.OriginLatency.equal(&got.OriginLatency) {
		return fmt.Errorf("latency histograms differ")
	}
	if want.Historical != got.Historical || want.NoTimestamp != got.NoTimestamp || want.Unreadable != got.Unreadable || !maps.Equal(want.Formats, got.Formats) {
		return fmt.Errorf("counters differ")
	}
	for i, d := range want.dims() {
		g := got.dims()[i]
		if d.Total() != g.Total() {
			return fmt.Errorf("%s total %d, want %d", dimNames[i], g.Total(), d.Total())
		}
		if !d.Approximate() && !g.Approximate() && !maps.Equal(d.Items, g.Items) {
			return fmt.Errorf("%s entries differ", dimNames[i])
		}
	}
	return got.Check()
}

func parse(s string) (time.Time, error) { return time.Parse(time.RFC3339Nano, s) }
