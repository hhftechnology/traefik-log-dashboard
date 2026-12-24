package logs

import (
	"math"
	"sort"
	"time"
)

// Metrics represents calculated metrics from logs
type Metrics struct {
	TotalRequests   int
	RequestsPerSec  float64
	AvgResponseTime float64
	P95ResponseTime float64
	P99ResponseTime float64
	Status2xx       int
	Status3xx       int
	Status4xx       int
	Status5xx       int
	ErrorRate       float64
	TopRoutes       []RouteMetric
	TopServices     []ServiceMetric
	TopRouters      []RouterMetric
}

// RouteMetric represents metrics for a route
type RouteMetric struct {
	Path        string
	Method      string
	Count       int
	AvgDuration float64
}

// ServiceMetric represents metrics for a service
type ServiceMetric struct {
	Name        string
	Count       int
	AvgDuration float64
	ErrorRate   float64
}

// RouterMetric represents metrics for a router
type RouterMetric struct {
	Name        string
	Count       int
	AvgDuration float64
}

// CalculateMetrics calculates metrics from log entries
func CalculateMetrics(logs []TraefikLog) *Metrics {
	if len(logs) == 0 {
		return &Metrics{}
	}

	metrics := &Metrics{
		TotalRequests: len(logs),
	}

	// Calculate status code distribution
	durations := make([]float64, 0, len(logs))
	for _, log := range logs {
		status := log.DownstreamStatus
		if status >= 200 && status < 300 {
			metrics.Status2xx++
		} else if status >= 300 && status < 400 {
			metrics.Status3xx++
		} else if status >= 400 && status < 500 {
			metrics.Status4xx++
		} else if status >= 500 && status < 600 {
			metrics.Status5xx++
		}

		// Collect durations (convert ns to ms). A record with no
		// duration is left out of the averages, not counted as 0.
		if !log.DurationMissing {
			durations = append(durations, float64(log.Duration)/1000000)
		}
	}

	// Calculate error rate
	if metrics.TotalRequests > 0 {
		metrics.ErrorRate = float64(metrics.Status4xx+metrics.Status5xx) / float64(metrics.TotalRequests) * 100
	}

	// Calculate response time metrics
	metrics.AvgResponseTime = average(durations)
	metrics.P95ResponseTime = percentile(durations, 95)
	metrics.P99ResponseTime = percentile(durations, 99)

	// Calculate requests per second from the time range of the log window.
	// We use the first and last StartUTC timestamps to determine the span.
	if len(logs) > 1 {
		earliest := parseTimestamp(logs[0].StartUTC)
		latest := parseTimestamp(logs[len(logs)-1].StartUTC)
		if !earliest.IsZero() && !latest.IsZero() {
			durationSec := latest.Sub(earliest).Seconds()
			if durationSec > 0 {
				metrics.RequestsPerSec = float64(len(logs)) / durationSec
			}
		}
	}

	// Calculate top routes
	metrics.TopRoutes = calculateTopRoutes(logs, 10)

	// Calculate top services
	metrics.TopServices = calculateTopServices(logs, 10)

	// Calculate top routers
	metrics.TopRouters = calculateTopRouters(logs, 10)

	return metrics
}

// parseTimestamp attempts to parse a timestamp string using the common formats
// produced by Traefik. It returns the zero time.Time if no format matches.
func parseTimestamp(s string) time.Time {
	formats := []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02T15:04:05Z",
		"2006-01-02T15:04:05.000000Z",
	}
	for _, f := range formats {
		if t, err := time.Parse(f, s); err == nil {
			return t
		}
	}
	return time.Time{}
}

// calculateTopRoutes calculates top routes by request count
func calculateTopRoutes(logs []TraefikLog, limit int) []RouteMetric {
	routeMap := make(map[string]*RouteMetric)
	timed := make(map[string]int)

	for _, log := range logs {
		key := log.RequestMethod + " " + log.RequestPath
		rm, exists := routeMap[key]
		if !exists {
			rm = &RouteMetric{Path: log.RequestPath, Method: log.RequestMethod}
			routeMap[key] = rm
		}
		rm.Count++
		rm.AvgDuration = runningAverage(rm.AvgDuration, timed, key, log)
	}

	routes := make([]RouteMetric, 0, len(routeMap))
	for _, rm := range routeMap {
		routes = append(routes, *rm)
	}

	sort.Slice(routes, func(i, j int) bool {
		return routes[i].Count > routes[j].Count
	})

	if len(routes) > limit {
		routes = routes[:limit]
	}

	return routes
}

// calculateTopServices calculates top services by request count
func calculateTopServices(logs []TraefikLog, limit int) []ServiceMetric {
	serviceMap := make(map[string]*ServiceMetric)
	timed := make(map[string]int)

	for _, log := range logs {
		if log.ServiceName == "" {
			continue
		}

		if sm, exists := serviceMap[log.ServiceName]; exists {
			sm.Count++
			sm.AvgDuration = runningAverage(sm.AvgDuration, timed, log.ServiceName, log)
			if log.DownstreamStatus >= 400 {
				sm.ErrorRate = (sm.ErrorRate*float64(sm.Count-1) + 1) / float64(sm.Count)
			}
		} else {
			errorRate := 0.0
			if log.DownstreamStatus >= 400 {
				errorRate = 1.0
			}
			serviceMap[log.ServiceName] = &ServiceMetric{
				Name:        log.ServiceName,
				Count:       1,
				AvgDuration: runningAverage(0, timed, log.ServiceName, log),
				ErrorRate:   errorRate * 100,
			}
		}
	}

	services := make([]ServiceMetric, 0, len(serviceMap))
	for _, sm := range serviceMap {
		services = append(services, *sm)
	}

	sort.Slice(services, func(i, j int) bool {
		return services[i].Count > services[j].Count
	})

	if len(services) > limit {
		services = services[:limit]
	}

	return services
}

// calculateTopRouters calculates top routers by request count
func calculateTopRouters(logs []TraefikLog, limit int) []RouterMetric {
	routerMap := make(map[string]*RouterMetric)
	timed := make(map[string]int)

	for _, log := range logs {
		if log.RouterName == "" {
			continue
		}

		rm, exists := routerMap[log.RouterName]
		if !exists {
			rm = &RouterMetric{Name: log.RouterName}
			routerMap[log.RouterName] = rm
		}
		rm.Count++
		rm.AvgDuration = runningAverage(rm.AvgDuration, timed, log.RouterName, log)
	}

	routers := make([]RouterMetric, 0, len(routerMap))
	for _, rm := range routerMap {
		routers = append(routers, *rm)
	}

	sort.Slice(routers, func(i, j int) bool {
		return routers[i].Count > routers[j].Count
	})

	if len(routers) > limit {
		routers = routers[:limit]
	}

	return routers
}

// runningAverage adds log's duration in ms to avg, the average of the
// timed[key] durations seen so far for key, and returns the new average. A
// record with no duration leaves it as it is.
func runningAverage(avg float64, timed map[string]int, key string, log TraefikLog) float64 {
	if log.DurationMissing {
		return avg
	}
	timed[key]++
	n := float64(timed[key])
	return (avg*(n-1) + float64(log.Duration)/1000000) / n
}

// average calculates the average of a slice of float64
func average(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}

	sum := 0.0
	for _, v := range values {
		sum += v
	}

	return sum / float64(len(values))
}

// percentile calculates the nth percentile of a slice of float64
func percentile(values []float64, p float64) float64 {
	if len(values) == 0 {
		return 0
	}

	sorted := make([]float64, len(values))
	copy(sorted, values)
	sort.Float64s(sorted)

	index := (p / 100) * float64(len(sorted)-1)
	lower := int(math.Floor(index))
	upper := int(math.Ceil(index))

	if lower == upper {
		return sorted[lower]
	}

	weight := index - float64(lower)
	return sorted[lower]*(1-weight) + sorted[upper]*weight
}
