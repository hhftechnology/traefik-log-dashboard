package analytics

import (
	"strings"
)

// uaRule maps a token found in a User-Agent header to a family. Rules are
// tried in order, so a browser that names another one it is built on
// (Edge names Chrome and Safari) comes first.
type uaRule struct {
	token, family string
}

var uaRules = []uaRule{
	// Crawlers and tools first: many send a browser-like string too.
	{"googlebot", "Googlebot"},
	{"bingbot", "Bingbot"},
	{"yandexbot", "YandexBot"},
	{"duckduckbot", "DuckDuckBot"},
	{"baiduspider", "Baiduspider"},
	{"applebot", "Applebot"},
	{"facebookexternalhit", "Facebook"},
	{"gptbot", "GPTBot"},
	{"claudebot", "ClaudeBot"},
	{"ahrefsbot", "AhrefsBot"},
	{"semrushbot", "SemrushBot"},
	{"uptimerobot", "UptimeRobot"},
	{"headlesschrome", "Headless Chrome"},
	{"curl/", "curl"},
	{"wget/", "Wget"},
	{"go-http-client", "Go HTTP client"},
	{"python-requests", "Python Requests"},
	{"python-urllib", "Python urllib"},
	{"aiohttp", "Python aiohttp"},
	{"okhttp", "OkHttp"},
	{"java/", "Java"},
	{"node-fetch", "Node.js"},
	{"axios", "Node.js"},
	{"postmanruntime", "Postman"},
	{"insomnia", "Insomnia"},
	{"traefik", "Traefik"},
	{"kube-probe", "Kubernetes probe"},
	{"prometheus", "Prometheus"},
	{"grafana", "Grafana"},
	// Browsers, most specific first.
	{"edg/", "Edge"},
	{"edga/", "Edge"},
	{"edgios/", "Edge"},
	{"opr/", "Opera"},
	{"opera", "Opera"},
	{"samsungbrowser", "Samsung Internet"},
	{"yabrowser", "Yandex Browser"},
	{"vivaldi", "Vivaldi"},
	{"brave", "Brave"},
	{"firefox/", "Firefox"},
	{"fxios/", "Firefox"},
	{"crios/", "Chrome"},
	{"chromium/", "Chromium"},
	{"chrome/", "Chrome"},
	{"safari/", "Safari"},
	{"msie ", "Internet Explorer"},
	{"trident/", "Internet Explorer"},
}

// UserAgentFamily turns a User-Agent header into a bounded family name,
// such as Firefox or curl, so the top list shows what clients are rather
// than one entry per header string or Unknown for all of them (#81). The
// header value itself is never stored.
func UserAgentFamily(ua string) string {
	ua = strings.TrimSpace(ua)
	if ua == "" {
		return NotAvailable
	}
	lower := strings.ToLower(ua)
	for _, r := range uaRules {
		if strings.Contains(lower, r.token) {
			return r.family
		}
	}
	if strings.Contains(lower, "bot") || strings.Contains(lower, "crawler") || strings.Contains(lower, "spider") {
		return "Other bot"
	}
	// A tool names itself first, as product/version; a browser-like string
	// that matched nothing above is not worth its first token (Mozilla).
	if !strings.HasPrefix(lower, "mozilla") {
		end := strings.IndexAny(ua, "/ ;(")
		if end < 0 {
			end = len(ua)
		}
		if tok := ua[:min(end, 40)]; tok != "" && printable(tok) {
			return tok
		}
	}
	return "Other"
}

func printable(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}
