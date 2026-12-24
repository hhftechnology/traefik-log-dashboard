package httpapi

import (
	"context"
	"encoding/base64"
	"errors"
	"log/slog"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/oapi-codegen/nullable"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/apitime"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/auth"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/delivery"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi/gen"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// Notification destination routes as the generated server registers them.
const (
	listDestinationsRoute  = http.MethodGet + " " + BaseURL + "/notifications/destinations"
	createDestinationRoute = http.MethodPost + " " + BaseURL + "/notifications/destinations"
	testDraftRoute         = http.MethodPost + " " + BaseURL + "/notifications/destinations/test"
	getDestinationRoute    = http.MethodGet + " " + BaseURL + "/notifications/destinations/{destinationId}"
	updateDestinationRoute = http.MethodPatch + " " + BaseURL + "/notifications/destinations/{destinationId}"
	deleteDestinationRoute = http.MethodDelete + " " + BaseURL + "/notifications/destinations/{destinationId}"
	testDestinationRoute   = http.MethodPost + " " + BaseURL + "/notifications/destinations/{destinationId}/test"
)

// Error codes of a failed destination test, in DeliveryTestResult.error.
const (
	codeDeliveryRefused     = "delivery_refused"
	codeDeliveryUnreachable = "delivery_unreachable"
	codeDeliveryBlocked     = "delivery_blocked"
	codeDeliveryTimeout     = "gateway_timeout"
	codeDeliveryUnusable    = "delivery_unusable"
)

const destinationCursorPrefix = "d1."

// Test sends are limited per caller: TestSendBurst at once, then one
// every TestSendEvery.
const (
	TestSendBurst = 5
	TestSendEvery = 12 * time.Second
)

// testLimiter is a token bucket per caller.
type testLimiter struct {
	mu      sync.Mutex
	buckets map[string]*testBucket
}

type testBucket struct {
	tokens float64
	at     time.Time
}

var destinationTests = &testLimiter{buckets: map[string]*testBucket{}}

// take spends a token of key's bucket, or says how long until one is due.
func (l *testLimiter) take(key string, now time.Time) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.buckets) > 10000 {
		for k, b := range l.buckets {
			if now.Sub(b.at) > TestSendBurst*TestSendEvery {
				delete(l.buckets, k)
			}
		}
	}
	b, ok := l.buckets[key]
	if !ok {
		b = &testBucket{tokens: TestSendBurst, at: now}
		l.buckets[key] = b
	}
	b.tokens = math.Min(TestSendBurst, b.tokens+now.Sub(b.at).Seconds()/TestSendEvery.Seconds())
	b.at = now
	if b.tokens >= 1 {
		b.tokens--
		return true, 0
	}
	return false, time.Duration((1 - b.tokens) * float64(TestSendEvery))
}

type destinationHandlers struct {
	svc AlertsProvider
	log *slog.Logger
}

func (h destinationHandlers) routes() map[string]http.HandlerFunc {
	return map[string]http.HandlerFunc{
		listDestinationsRoute:  h.list,
		createDestinationRoute: h.create,
		testDraftRoute:         h.testDraft,
		getDestinationRoute:    h.get,
		updateDestinationRoute: h.update,
		deleteDestinationRoute: h.remove,
		testDestinationRoute:   h.test,
	}
}

func (h destinationHandlers) service(w http.ResponseWriter, r *http.Request) (*AlertsService, bool) {
	svc := h.svc()
	if svc == nil || svc.Channels == nil {
		writeUnavailable(w, r, h.log, errors.New("notifications are not ready"))
		return nil, false
	}
	return svc, true
}

func (h destinationHandlers) failure(w http.ResponseWriter, r *http.Request, err error) {
	var ve *delivery.ValidationError
	switch {
	case errors.As(err, &ve):
		invalidField(w, r, http.StatusUnprocessableEntity, ve.Field, ve.Reason)
	case errors.Is(err, store.ErrNotFound):
		writeError(w, r, http.StatusNotFound, codeNotFound, "No such destination.", nil)
	case errors.Is(err, delivery.ErrNoKey), errors.Is(err, delivery.ErrOtherKey):
		writeUnavailable(w, r, h.log, err)
	case errors.Is(err, store.ErrInvalid):
		writeError(w, r, http.StatusUnprocessableEntity, codeValidationFailed, "The destination can't be saved as given.", nil)
	case errors.Is(err, store.ErrUnavailable), errors.Is(err, context.DeadlineExceeded):
		writeUnavailable(w, r, h.log, err)
	default:
		h.log.ErrorContext(r.Context(), "notifications: destination", "request_id", RequestIDFrom(r.Context()),
			"error", delivery.Redact(err))
		writeInternalError(w, r)
	}
}

func (h destinationHandlers) list(w http.ResponseWriter, r *http.Request) {
	svc, ok := h.service(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	limit := defaultPageSize
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > maxPageSize {
			invalidField(w, r, http.StatusBadRequest, "limit", "limit must be 1 to 1000.")
			return
		}
		limit = n
	}
	after := ""
	if c := q.Get("cursor"); c != "" {
		rest, ok := strings.CutPrefix(c, destinationCursorPrefix)
		b, err := base64.RawURLEncoding.DecodeString(rest)
		if !ok || err != nil || len(b) == 0 {
			writeError(w, r, http.StatusBadRequest, codeCursorInvalid, "The cursor is not one this list issued.", nil)
			return
		}
		after = string(b)
	}
	ds, err := svc.Store.Destinations().List(r.Context())
	if err != nil {
		h.failure(w, r, err)
		return
	}
	if after != "" {
		i := slices.IndexFunc(ds, func(d store.Destination) bool { return d.ID == after })
		if i < 0 {
			writeError(w, r, http.StatusConflict, codeCursorExpired, "The destination the cursor points to was deleted; start the list again.", nil)
			return
		}
		ds = ds[i+1:]
	}
	page := gen.DestinationPage{Items: []gen.Destination{}, NextCursor: nullable.NewNullNullable[gen.NextCursor]()}
	for _, d := range ds {
		if len(page.Items) == limit {
			last := page.Items[len(page.Items)-1].Id
			page.NextCursor = nullable.NewNullableWithValue(destinationCursorPrefix + base64.RawURLEncoding.EncodeToString([]byte(last)))
			break
		}
		page.Items = append(page.Items, destinationJSON(d))
	}
	writeJSON(w, http.StatusOK, page)
}

func (h destinationHandlers) get(w http.ResponseWriter, r *http.Request) {
	svc, ok := h.service(w, r)
	if !ok {
		return
	}
	d, err := svc.Store.Destinations().Get(r.Context(), r.PathValue("destinationId"))
	if err != nil {
		h.failure(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, destinationJSON(d))
}

// settingsOf reads a create body's channel settings.
func settingsOf(body gen.DestinationCreate) delivery.Settings {
	s := delivery.Settings{Type: string(body.Type)}
	if body.WebhookUrl != nil {
		s.URL = *body.WebhookUrl
	}
	if body.BotToken != nil {
		s.BotToken = *body.BotToken
	}
	if v, err := body.ChatId.Get(); err == nil {
		s.ChatID = v
	}
	return s
}

func checkName(w http.ResponseWriter, r *http.Request, name string) bool {
	if n := len([]rune(name)); strings.TrimSpace(name) == "" || n > 256 {
		invalidField(w, r, http.StatusUnprocessableEntity, "name", "The name must be 1 to 256 characters.")
		return false
	}
	return true
}

func (h destinationHandlers) create(w http.ResponseWriter, r *http.Request) {
	svc, ok := h.service(w, r)
	if !ok {
		return
	}
	var body gen.DestinationCreate
	if !decode(w, r, &body) || !checkName(w, r, body.Name) {
		return
	}
	set := settingsOf(body)
	if err := svc.Channels.Check(r.Context(), set); err != nil {
		h.failure(w, r, err)
		return
	}
	in := store.DestinationInput{ID: store.NewID("dst_"), Name: body.Name, Type: set.Type, Enabled: true, ChatID: set.ChatID}
	if body.Enabled != nil {
		in.Enabled = *body.Enabled
	}
	var err error
	if in.URL, in.SecretKeyID, in.Target, err = svc.Channels.Seal(in.ID, set); err != nil {
		h.failure(w, r, err)
		return
	}
	d, err := svc.Store.Destinations().Create(r.Context(), in)
	if err != nil {
		h.failure(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, destinationJSON(d))
}

func (h destinationHandlers) update(w http.ResponseWriter, r *http.Request) {
	svc, ok := h.service(w, r)
	if !ok {
		return
	}
	var body gen.DestinationUpdate
	if !decode(w, r, &body) {
		return
	}
	if body.Name == nil && body.Enabled == nil && body.WebhookUrl == nil && body.BotToken == nil && !body.ChatId.IsSpecified() {
		writeError(w, r, http.StatusBadRequest, codeValidationFailed, "The body changes nothing.", nil)
		return
	}
	if body.Name != nil && !checkName(w, r, *body.Name) {
		return
	}
	d, err := svc.Store.Destinations().Get(r.Context(), r.PathValue("destinationId"))
	if err != nil {
		h.failure(w, r, err)
		return
	}
	in := store.DestinationInput{Name: d.Name, Type: d.Type, URL: d.URL, Enabled: d.Enabled, Description: d.Description,
		ChatID: d.ChatID, SecretKeyID: d.SecretKeyID, Target: d.Target}
	if body.Name != nil {
		in.Name = *body.Name
	}
	if body.Enabled != nil {
		in.Enabled = *body.Enabled
	}
	if body.WebhookUrl != nil || body.BotToken != nil || body.ChatId.IsSpecified() {
		// A secret left out keeps its stored value: it is opened so the
		// settings are checked as a whole, then sealed again.
		set := delivery.Settings{Type: d.Type, ChatID: d.ChatID}
		if (d.Type == store.DestinationTelegram && body.BotToken == nil) || (d.Type != store.DestinationTelegram && body.WebhookUrl == nil) {
			cur, err := svc.Channels.Open(d)
			if err != nil && !errors.Is(err, delivery.ErrNoSecret) {
				h.failure(w, r, err)
				return
			}
			set.URL, set.BotToken = cur.URL, cur.BotToken
		}
		if body.WebhookUrl != nil {
			set.URL = *body.WebhookUrl
		}
		if body.BotToken != nil {
			set.BotToken = *body.BotToken
		}
		if body.ChatId.IsSpecified() {
			set.ChatID, _ = body.ChatId.Get()
		}
		if err := svc.Channels.Check(r.Context(), set); err != nil {
			h.failure(w, r, err)
			return
		}
		in.ChatID = set.ChatID
		if in.URL, in.SecretKeyID, in.Target, err = svc.Channels.Seal(d.ID, set); err != nil {
			h.failure(w, r, err)
			return
		}
	}
	d, err = svc.Store.Destinations().Update(r.Context(), d.ID, in)
	if err != nil {
		h.failure(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, destinationJSON(d))
}

func (h destinationHandlers) remove(w http.ResponseWriter, r *http.Request) {
	svc, ok := h.service(w, r)
	if !ok {
		return
	}
	if err := svc.Store.Destinations().Delete(r.Context(), r.PathValue("destinationId")); err != nil {
		h.failure(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNoContent)
}

// limited answers 429 when the caller has used up its test sends.
func (h destinationHandlers) limited(w http.ResponseWriter, r *http.Request, svc *AlertsService) bool {
	key := "anonymous"
	if p, ok := auth.FromContext(r.Context()); ok && p.ID != "" {
		key = p.ID
	}
	ok, wait := destinationTests.take(key, svc.now())
	if ok {
		return false
	}
	w.Header().Set("Retry-After", strconv.Itoa(max(1, int(math.Ceil(wait.Seconds())))))
	writeError(w, r, http.StatusTooManyRequests, codeRateLimited, "Too many test messages; try again shortly.", nil)
	return true
}

func (h destinationHandlers) testDraft(w http.ResponseWriter, r *http.Request) {
	svc, ok := h.service(w, r)
	if !ok {
		return
	}
	var body gen.DestinationCreate
	if !decode(w, r, &body) || !checkName(w, r, body.Name) {
		return
	}
	set := settingsOf(body)
	if err := set.Validate(); err != nil {
		h.failure(w, r, err)
		return
	}
	if h.limited(w, r, svc) {
		return
	}
	h.send(w, r, svc, set)
}

func (h destinationHandlers) test(w http.ResponseWriter, r *http.Request) {
	svc, ok := h.service(w, r)
	if !ok {
		return
	}
	d, err := svc.Store.Destinations().Get(r.Context(), r.PathValue("destinationId"))
	if err != nil {
		h.failure(w, r, err)
		return
	}
	if h.limited(w, r, svc) {
		return
	}
	set, err := svc.Channels.Open(d)
	if err != nil {
		writeJSON(w, http.StatusOK, deliveryTestResult(delivery.Result{Outcome: delivery.Permanent, Err: err}, 0, false))
		return
	}
	h.send(w, r, svc, set)
}

// send posts the test message through the same guarded client the outbox
// uses. Nothing is stored: a test is not an alert.
func (h destinationHandlers) send(w http.ResponseWriter, r *http.Request, svc *AlertsService, set delivery.Settings) {
	start := time.Now()
	res := svc.Channels.Post(r.Context(), set, delivery.TestNotification(), "")
	writeJSON(w, http.StatusOK, deliveryTestResult(res, time.Since(start), true))
}

func deliveryTestResult(res delivery.Result, took time.Duration, sent bool) gen.DeliveryTestResult {
	out := gen.DeliveryTestResult{Ok: res.Outcome == delivery.Success, StatusCode: nullable.NewNullNullable[int](),
		DurationMs: nullable.NewNullNullable[gen.DurationMs](), Error: nullable.NewNullNullable[gen.ErrorCode](),
		Message: nullable.NewNullNullable[string]()}
	if res.StatusCode >= 100 && res.StatusCode < 600 {
		out.StatusCode.Set(res.StatusCode)
	}
	if sent && res.StatusCode != 0 {
		out.DurationMs.Set(took.Milliseconds())
	}
	if out.Ok {
		return out
	}
	code := codeDeliveryUnreachable
	var ve *delivery.ValidationError
	switch {
	case res.StatusCode != 0:
		code = codeDeliveryRefused
	case errors.Is(res.Err, delivery.ErrBlockedAddress):
		code = codeDeliveryBlocked
	case errors.Is(res.Err, context.DeadlineExceeded):
		code = codeDeliveryTimeout
	case errors.As(res.Err, &ve), errors.Is(res.Err, delivery.ErrNoKey), errors.Is(res.Err, delivery.ErrOtherKey),
		errors.Is(res.Err, delivery.ErrNoSecret), !sent:
		code = codeDeliveryUnusable
	}
	out.Error.Set(code)
	msg := delivery.Redact(res.Err)
	if msg == "" {
		msg = "The destination did not accept the test message."
	}
	if len(msg) > 512 {
		msg = msg[:512]
	}
	out.Message.Set(msg)
	return out
}

// destinationJSON is the contract's Destination: never its URL or token.
func destinationJSON(d store.Destination) gen.Destination {
	secretSet := d.URL != ""
	out := gen.Destination{Id: d.ID, Name: d.Name, Type: gen.DestinationType(d.Type), Enabled: d.Enabled,
		SecretSet: &secretSet, Target: nullable.NewNullNullable[string](), ChatId: nullable.NewNullNullable[string](),
		CreatedAt: apitime.New(d.CreatedAt), UpdatedAt: apitime.New(d.UpdatedAt)}
	if secretSet {
		target := d.Target
		if target == "" {
			// A secret stored without its display form shows only that
			// one is set.
			target = "****"
		}
		out.Target.Set(target)
	}
	if d.Type == store.DestinationTelegram {
		out.ChatId.Set(d.ChatID)
	}
	return out
}
