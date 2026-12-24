package alerts

import (
	"encoding/json"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// Delivery statuses as alert history shows each outbox item (T13.4).
const (
	DeliveryPending   = "pending"
	DeliveryRetrying  = "retrying"
	DeliveryDelivered = "delivered"
	DeliveryFailed    = "failed"
	DeliveryUncertain = "uncertain"
	DeliveryCancelled = "cancelled"
)

// DeliveryStatus maps an outbox state to the status history shows: an
// item waiting for its first send or being sent is pending, one waiting
// for another try after a failure is retrying.
func DeliveryStatus(d store.HistoryDelivery) string {
	switch d.State {
	case store.OutboxSucceeded:
		return DeliveryDelivered
	case store.OutboxPermanent:
		return DeliveryFailed
	case store.OutboxUncertain:
		return DeliveryUncertain
	case store.OutboxCancelled:
		return DeliveryCancelled
	case store.OutboxRetryable:
		return DeliveryRetrying
	case store.OutboxInFlight:
		if d.Attempts > 1 {
			return DeliveryRetrying
		}
	}
	return DeliveryPending
}

// expiredError is the error the outbox records on an item that waited
// longer than the maximum age (T13.2).
const expiredError = "expired before delivery"

// ErrorClass is what the last failure of an item met, from its latest
// attempt's status class, or "cancelled" or "expired" when it ended
// without one; "" when nothing failed. It is never an error message, so
// it can't carry a URL or token.
func ErrorClass(d store.HistoryDelivery) string {
	switch {
	case d.State == store.OutboxCancelled:
		return "cancelled"
	case d.State == store.OutboxPermanent && d.LastError == expiredError:
		return "expired"
	case d.LastOutcome == "" || d.LastOutcome == store.AttemptSuccess:
		return ""
	case d.LastStatusClass == "" || d.LastStatusClass == "none":
		return d.LastOutcome
	}
	return d.LastStatusClass
}

// MessageMaxRunes bounds an alert's history message.
const MessageMaxRunes = 2048

// Message says in one line what an alert measured: each parameter with
// its value and threshold, the size of each list, or why it had none. It
// holds no list entries, URLs or notification text.
func Message(e store.AlertEvent) string {
	var p Payload
	if err := json.Unmarshal([]byte(e.Payload), &p); err != nil || len(p.Measures) == 0 {
		if !e.Complete {
			return "Nothing measured; the window had missing data."
		}
		return "Nothing measured."
	}
	parts := make([]string, 0, len(p.Measures))
	for _, m := range p.Measures {
		switch {
		case m.Value != nil:
			s := m.Parameter + " " + formatMeasure(m.Parameter, *m.Value)
			if m.Threshold != nil {
				s += " (threshold " + formatMeasure(m.Parameter, *m.Threshold) + ")"
			}
			parts = append(parts, s)
		case m.Items != nil:
			n := strconv.Itoa(len(m.Items))
			if len(m.Items) == 1 {
				parts = append(parts, m.Parameter+" 1 entry")
			} else {
				parts = append(parts, m.Parameter+" "+n+" entries")
			}
		case m.Unavailable != "":
			parts = append(parts, m.Parameter+" unavailable ("+m.Unavailable+")")
		default:
			parts = append(parts, m.Parameter+" no value")
		}
	}
	msg := strings.Join(parts, "; ")
	if !e.Complete {
		msg += "; the window had missing data"
	}
	if utf8.RuneCountInString(msg) > MessageMaxRunes {
		r := []rune(msg)
		msg = string(r[:MessageMaxRunes-1]) + "…"
	}
	return msg
}

// formatMeasure writes a parameter's value in its unit.
func formatMeasure(param string, v float64) string {
	switch param {
	case "error_rate", "parser_unknown_ratio", "parser_error_ratio":
		return strconv.FormatFloat(v, 'f', 2, 64) + "%"
	case "request_rate":
		return strconv.FormatFloat(v, 'f', 2, 64) + " req/s"
	case "response_time":
		return strconv.FormatFloat(v, 'f', 0, 64) + " ms"
	case "request_count":
		return strconv.FormatFloat(v, 'f', 0, 64)
	}
	return strconv.FormatFloat(v, 'f', -1, 64)
}
