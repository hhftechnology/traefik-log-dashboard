package delivery

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// DefaultChannelTimeout bounds one request to a destination, as in v3.
const DefaultChannelTimeout = 10 * time.Second

// TelegramAPI is where Telegram messages go: the bot API's sendMessage.
const TelegramAPI = "https://api.telegram.org"

// userAgent names the dashboard to receivers.
const userAgent = "traefik-log-dashboard"

// maxErrorBody is how much of a refusing receiver's body an error keeps.
const maxErrorBody = 200

// Secrets seal destination secrets at rest: *identity.SecretKey.
type Secrets interface {
	ID() string
	Seal(plaintext []byte, aad string) string
	Open(ciphertext, aad string) ([]byte, error)
}

// Errors about a destination's stored secret.
var (
	// ErrNoKey means the server's secret key is not loaded, so no secret
	// can be sealed or opened.
	ErrNoKey = errors.New("the server's secret key is not loaded")
	// ErrOtherKey means the secret was sealed under another key.
	ErrOtherKey = errors.New("the destination's secret was stored under another secret key")
	// ErrNoSecret means the destination has no webhook URL or bot token.
	ErrNoSecret = errors.New("the destination has no webhook URL or bot token")
)

// Settings are a destination's plain settings: what is sealed, and the
// Telegram chat beside it.
type Settings struct {
	Type string
	// URL is the webhook URL of a webhook, Discord or Slack destination,
	// or the Apprise API's /notify/<key> URL.
	URL string
	// BotToken and ChatID are a Telegram destination's.
	BotToken string
	ChatID   string
}

// secret is the value sealed at rest: the URL, or the bot token.
func (s Settings) secret() string {
	if s.Type == store.DestinationTelegram {
		return s.BotToken
	}
	return s.URL
}

// endpoint is where the request goes. A Telegram chat goes in the query,
// so the body stays v3's.
func (s Settings) endpoint() string {
	if s.Type == store.DestinationTelegram {
		return TelegramAPI + "/bot" + s.BotToken + "/sendMessage?chat_id=" + url.QueryEscape(s.ChatID)
	}
	return s.URL
}

// secrets are the strings an error must never show.
func (s Settings) secrets() []string {
	out := []string{}
	if s.BotToken != "" {
		out = append(out, s.BotToken)
	}
	if s.URL != "" {
		out = append(out, secretsOf(s.URL)...)
	}
	return out
}

var (
	botTokenPattern = regexp.MustCompile(`^[0-9]{1,20}:[A-Za-z0-9_-]{20,200}$`)
	chatIDPattern   = regexp.MustCompile(`^(-?[0-9]{1,20}|@[A-Za-z][A-Za-z0-9_]{3,62})$`)
	// apprisePath is the Apprise API's stateful endpoint, /notify/<key>,
	// behind any path prefix; the key is Apprise's own pattern.
	apprisePath = regexp.MustCompile(`^(/[^?#]*)?/notify/[A-Za-z0-9_-]{1,128}/?$`)
)

// ValidationError is a setting that can't be used; Field names it.
type ValidationError struct {
	Field, Reason string
}

func (e *ValidationError) Error() string { return e.Field + ": " + e.Reason }

func invalidSetting(field, reason string) error {
	return &ValidationError{Field: field, Reason: reason}
}

// Validate checks s as the API takes it: an https URL with a host and no
// user name for webhook, Discord, Slack and Apprise (whose URL also ends in
// /notify/<key>), a bot token and a chat for Telegram. It contacts nothing.
func (s Settings) Validate() error {
	switch s.Type {
	case store.DestinationWebhook, store.DestinationDiscord, store.DestinationSlack, store.DestinationApprise:
		if s.BotToken != "" {
			return invalidSetting("botToken", "Only Telegram destinations take a bot token.")
		}
		if s.ChatID != "" {
			return invalidSetting("chatId", "Only Telegram destinations take a chat ID.")
		}
		if err := checkURL(s.URL, false); err != nil {
			return err
		}
		return checkApprise(s)
	case store.DestinationTelegram:
		switch {
		case s.URL != "":
			return invalidSetting("webhookUrl", "Telegram destinations take a bot token and a chat ID, not a URL.")
		case !botTokenPattern.MatchString(s.BotToken):
			return invalidSetting("botToken", "The bot token must look like 123456:ABC-DEF..., as BotFather gives it.")
		case !chatIDPattern.MatchString(s.ChatID):
			return invalidSetting("chatId", "The chat ID must be a number, such as -1001234567890, or a channel name such as @alerts.")
		}
		return nil
	}
	return invalidSetting("type", "Notifications can't be sent to this type yet.")
}

// checkURL accepts an absolute https URL with a host and no user
// information. allowHTTP also takes http, for private targets.
func checkURL(raw string, allowHTTP bool) error {
	u, err := url.Parse(raw)
	switch {
	case raw == "":
		return invalidSetting("webhookUrl", "A webhook URL is required.")
	case err != nil || u.Host == "" || u.Hostname() == "":
		return invalidSetting("webhookUrl", "The webhook URL must be an absolute URL with a host.")
	case u.User != nil:
		return invalidSetting("webhookUrl", "The webhook URL must not hold a user name or password.")
	case u.Scheme == "https", u.Scheme == "http" && allowHTTP:
		return nil
	}
	return invalidSetting("webhookUrl", "The webhook URL must start with https://.")
}

// checkApprise refuses an Apprise URL that isn't the stateful endpoint
// /notify/<key>: the stateless one needs the services' URLs in the body,
// which the dashboard doesn't hold. Other types pass.
func checkApprise(s Settings) error {
	if s.Type != store.DestinationApprise {
		return nil
	}
	u, err := url.Parse(s.URL)
	if err != nil || u.RawQuery != "" || u.Fragment != "" || u.RawPath != "" || !apprisePath.MatchString(u.Path) {
		return invalidSetting("webhookUrl", "The Apprise URL must end in /notify/<key>, the Apprise API's endpoint for a saved configuration, with no query.")
	}
	return nil
}

// Display is the redacted target the API shows for s: the scheme and
// host and a masked path, such as https://discord.com/…/****, or the bot
// API for Telegram. It never holds a secret.
func (s Settings) Display() string {
	if s.Type == store.DestinationTelegram {
		return TelegramAPI + "/bot****"
	}
	u, err := url.Parse(s.URL)
	if err != nil || u.Host == "" {
		return ""
	}
	out := u.Scheme + "://" + u.Host
	if strings.Trim(u.Path, "/") != "" || u.RawQuery != "" {
		out += "/…/****"
	}
	return out
}

// Channels sends notifications to Discord, Telegram, Slack, Apprise and generic webhooks
// over a guarded HTTP client, and seals and opens destination secrets.
type Channels struct {
	Guard *Guard
	// Key seals secrets at rest; nil means it is not loaded.
	Key Secrets
	// AgentName names an agent in a message; nil or "" uses its ID.
	AgentName func(ctx context.Context, id string) string
	// Timeout bounds one request; zero means DefaultChannelTimeout.
	Timeout time.Duration
	// Now returns the current time for timestamps; nil means time.Now.
	Now func() time.Time
	// Endpoint rewrites a request's URL; tests point Telegram at a local
	// receiver with it. Nil sends to the URL as it is.
	Endpoint func(string) string

	clientOnce sync.Once
	client     *http.Client
}

// errRedirect means a receiver answered with a redirect, which is never
// followed: a redirect could lead to an address the guard would refuse
// after the first hop, so no hop is taken at all.
var errRedirect = errors.New("redirects are not followed")

func (c *Channels) httpClient() *http.Client {
	c.clientOnce.Do(func() {
		g := c.Guard
		if g == nil {
			g = &Guard{}
		}
		timeout := c.Timeout
		if timeout <= 0 {
			timeout = DefaultChannelTimeout
		}
		tr := &http.Transport{
			// No proxy from the environment: the guard must see the
			// address the request really reaches.
			Proxy:                 nil,
			DialContext:           g.DialContext,
			ForceAttemptHTTP2:     true,
			MaxIdleConns:          16,
			IdleConnTimeout:       60 * time.Second,
			TLSHandshakeTimeout:   timeout,
			ResponseHeaderTimeout: timeout,
		}
		c.client = &http.Client{
			Transport: tr,
			Timeout:   timeout,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	})
	return c.client
}

func (c *Channels) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func (c *Channels) allowPrivate() bool { return c.Guard != nil && c.Guard.AllowPrivate }

func aad(destID, typ string) string { return "alert destination\x00" + destID + "\x00" + typ }

// sealedPrefix marks a sealed secret in the store.
const sealedPrefix = "v4s1."

// Seal returns the store input fields of s for destination id: the
// sealed secret, the key's ID and the redacted target.
func (c *Channels) Seal(id string, s Settings) (sealed, keyID, target string, err error) {
	if c.Key == nil {
		return "", "", "", ErrNoKey
	}
	return sealedPrefix + c.Key.Seal([]byte(s.secret()), aad(id, s.Type)), c.Key.ID(), s.Display(), nil
}

// Open returns the plain settings of a stored destination.
func (c *Channels) Open(d store.Destination) (Settings, error) {
	s := Settings{Type: d.Type, ChatID: d.ChatID}
	secret := d.URL
	if d.SecretKeyID != "" {
		switch {
		case c.Key == nil:
			return s, ErrNoKey
		case c.Key.ID() != d.SecretKeyID:
			return s, ErrOtherKey
		}
		p, err := c.Key.Open(strings.TrimPrefix(d.URL, sealedPrefix), aad(d.ID, d.Type))
		if err != nil {
			return s, errors.New("the destination's secret can't be read with the server's secret key")
		}
		secret = string(p)
	}
	if secret == "" {
		return s, ErrNoSecret
	}
	if d.Type == store.DestinationTelegram {
		s.BotToken = secret
	} else {
		s.URL = secret
	}
	return s, nil
}

// Check validates s and refuses a host that only resolves to addresses
// the guard blocks.
func (c *Channels) Check(ctx context.Context, s Settings) error {
	if err := s.Validate(); err != nil {
		return err
	}
	if s.Type == store.DestinationTelegram {
		return nil
	}
	u, _ := url.Parse(s.URL)
	g := c.Guard
	if g == nil {
		g = &Guard{}
	}
	if err := g.Check(ctx, u.Hostname()); err != nil {
		return invalidSetting("webhookUrl", "The webhook URL's host is a private or reserved address; set ALERT_ALLOW_PRIVATE_WEBHOOKS=true to allow private targets.")
	}
	return nil
}

// Body is the request body v3 sent to a destination of the type.
func Body(typ string, n Notification, now time.Time) []byte {
	var o Object
	switch typ {
	case store.DestinationDiscord:
		o = Object{
			{"username", "Traefik Log Dashboard"},
			{"allowed_mentions", Object{{"parse", []any{}}}},
			{"embeds", []any{Object{
				{"title", n.Title},
				{"description", n.Message},
				{"color", float64(15158332)},
				{"timestamp", isoTime(now)},
				{"footer", Object{{"text", "Traefik Log Dashboard"}}},
			}}},
		}
	case store.DestinationTelegram:
		o = Object{
			{"text", "*" + n.Title + "*\n" + n.Message},
			{"parse_mode", "Markdown"},
			{"disable_web_page_preview", true},
		}
	case store.DestinationSlack:
		// Incoming webhooks read text as mrkdwn: &, < and > are escaped
		// so a name can't make a mention (<!channel>) or a link.
		o = Object{
			{"text", "*" + slackEscape(n.Title) + "*\n" + slackEscape(n.Message)},
			{"unfurl_links", false},
			{"unfurl_media", false},
		}
	case store.DestinationApprise:
		o = Object{{"title", n.Title}, {"body", n.Message}, {"type", "warning"}, {"format", "text"}}
	default:
		meta := n.Metadata
		if meta == nil {
			meta = Object{}
		}
		o = Object{{"title", n.Title}, {"message", n.Message}, {"timestamp", isoTime(now)}, {"metadata", meta}}
	}
	b, _ := o.MarshalJSON()
	return b
}

var slackEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")

// slackEscape escapes the three characters Slack's formatting reserves.
func slackEscape(s string) string { return slackEscaper.Replace(s) }

// usable checks s before a send. A URL is https, or http while private
// targets are allowed (as v3 allowed it).
func (c *Channels) usable(s Settings) error {
	err := s.Validate()
	var ve *ValidationError
	if err != nil && errors.As(err, &ve) && ve.Field == "webhookUrl" && s.Type != store.DestinationTelegram &&
		c.allowPrivate() && checkURL(s.URL, true) == nil {
		return checkApprise(s)
	}
	return err
}

// Post sends n to the destination s and maps the answer: 2xx success;
// 408, 429, 5xx, timeouts and network errors retryable, with Retry-After
// kept; a redirect, another 4xx, a blocked address or settings that can't
// be used permanent. A generic webhook gets idemKey as its
// Idempotency-Key header. No error holds the URL or token.
func (c *Channels) Post(ctx context.Context, s Settings, n Notification, idemKey string) Result {
	if err := c.usable(s); err != nil {
		return Result{Outcome: Permanent, Err: err}
	}
	target := s.endpoint()
	if c.Endpoint != nil {
		target = c.Endpoint(target)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(Body(s.Type, n, c.now())))
	if err != nil {
		return Result{Outcome: Permanent, Err: errors.New("the destination URL can't be used")}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", userAgent)
	if s.Type == store.DestinationWebhook && idemKey != "" {
		req.Header.Set("Idempotency-Key", idemKey)
	}
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return transportResult(ctx, err, s)
	}
	defer func() { _ = resp.Body.Close() }()
	code := resp.StatusCode
	if code >= 200 && code < 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		return Result{Outcome: Success, StatusCode: code}
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
	msg := fmt.Sprintf("receiver answered %d", code)
	if code >= 300 && code < 400 {
		return Result{Outcome: Permanent, StatusCode: code, Err: fmt.Errorf("%s: %w", msg, errRedirect)}
	}
	if t := strings.TrimSpace(string(body)); t != "" {
		msg += ": " + Redact(errors.New(t), s.secrets()...)
	}
	res := Result{StatusCode: code, Err: errors.New(msg)}
	switch {
	case code == http.StatusRequestTimeout, code == http.StatusTooManyRequests, code >= 500:
		res.Outcome = Retryable
		res.RetryAfter = retryAfter(resp.Header.Get("Retry-After"), c.now())
	default:
		res.Outcome = Permanent
	}
	return res
}

// transportResult maps a request that got no answer. The URL is dropped
// from the error; what is left names the cause.
func transportResult(ctx context.Context, err error, s Settings) Result {
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	var ne net.Error
	switch {
	case errors.Is(err, ErrBlockedAddress):
		return Result{Outcome: Permanent, Err: &redacted{msg: Redact(err, s.secrets()...), cause: ErrBlockedAddress}}
	case errors.Is(err, context.DeadlineExceeded), ctx.Err() != nil, errors.As(err, &ne) && ne.Timeout():
		return Result{Outcome: Retryable, Err: fmt.Errorf("no answer in time: %w", context.DeadlineExceeded)}
	}
	return Result{Outcome: Retryable, Err: errors.New(Redact(err, s.secrets()...))}
}

// redacted is an error whose text was redacted and that still matches its
// cause with errors.Is.
type redacted struct {
	msg   string
	cause error
}

func (e *redacted) Error() string { return e.msg }
func (e *redacted) Unwrap() error { return e.cause }

// retryAfter reads a Retry-After header: seconds, or an HTTP date.
func retryAfter(v string, now time.Time) time.Duration {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0
	}
	if n, err := strconv.ParseFloat(v, 64); err == nil && n > 0 {
		return time.Duration(n * float64(time.Second))
	}
	if t, err := http.ParseTime(v); err == nil && t.After(now) {
		return t.Sub(now)
	}
	return 0
}

// Senders are the outbox senders of the channels.
func (c *Channels) Senders() map[string]Sender {
	return map[string]Sender{
		store.DestinationDiscord:  channelSender{c},
		store.DestinationTelegram: channelSender{c},
		store.DestinationWebhook:  channelSender{c},
		store.DestinationSlack:    channelSender{c},
		store.DestinationApprise:  channelSender{c},
	}
}

// channelSender sends an outbox item through its destination's channel.
// No channel is treated as dropping repeats: a generic webhook gets the
// Idempotency-Key header, but nothing says its receiver honors it, so a
// send cut off midway stays uncertain and is not sent again.
type channelSender struct{ c *Channels }

func (s channelSender) Send(ctx context.Context, m Message) Result {
	set, err := s.c.Open(m.Destination)
	if err != nil {
		if errors.Is(err, ErrNoKey) {
			// A restart with the key loaded can still deliver it.
			return Result{Outcome: Retryable, Err: err}
		}
		return Result{Outcome: Permanent, Err: err}
	}
	name := ""
	if s.c.AgentName != nil {
		name = s.c.AgentName(ctx, m.Event.AgentID)
	}
	n, err := AlertNotification(m.Event.Payload, m.Event.RuleName, m.Event.AgentID, name)
	if err != nil {
		return Result{Outcome: Permanent, Err: err}
	}
	return s.c.Post(ctx, set, n, m.IdempotencyKey)
}
