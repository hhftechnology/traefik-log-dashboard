package cards

import (
	"strings"
	"testing"

	"github.com/hhftechnology/traefik-log-dashboard/cli/internal/logs"
)

// TestErrorRatesPrintAsPercent checks that rates, which are in percent
// already, are printed as they are.
func TestErrorRatesPrintAsPercent(t *testing.T) {
	m := &logs.Metrics{Status5xx: 1, TotalRequests: 40, ErrorRate: 2.5}
	if got := RenderErrorSummary(m, 80); !strings.Contains(got, "Error Rate: 2.50%") {
		t.Errorf("error summary does not say 2.50%%:\n%s", got)
	}
	services := []logs.ServiceMetric{{Name: "web@docker", Count: 40, AvgDuration: 12, ErrorRate: 2.5}}
	if got := RenderBackends(services, 80); !strings.Contains(got, "Err: 2.5%") {
		t.Errorf("services do not say 2.5%%:\n%s", got)
	}
}
