package streamcheck

import (
	"fmt"
	"strings"
	"time"
)

// RequestPath is the path of the numbered line n: /req-000001 for n = 1.
func RequestPath(n int) string { return fmt.Sprintf("/req-%06d", n) }

// base is the start time of line 1; line n starts n milliseconds later.
var base = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

// AccessLine is a made-up Traefik JSON access log line numbered n. Its
// addresses are documentation ranges and its host ends in example.com.
func AccessLine(n int) string {
	start := base.Add(time.Duration(n) * time.Millisecond)
	return fmt.Sprintf(`{"ClientAddr":"192.0.2.10:51234","ClientHost":"192.0.2.10","ClientPort":"51234",`+
		`"ClientUsername":"-","DownstreamContentSize":%d,"DownstreamStatus":200,"Duration":1500000,`+
		`"OriginContentSize":%d,"OriginDuration":1000000,"OriginStatus":200,"Overhead":500000,`+
		`"RequestAddr":"app.example.com","RequestContentSize":0,"RequestCount":%d,`+
		`"RequestHost":"app.example.com","RequestMethod":"GET","RequestPath":%q,"RequestPort":"-",`+
		`"RequestProtocol":"HTTP/1.1","RequestScheme":"https","RetryAttempts":0,"RouterName":"app@docker",`+
		`"ServiceAddr":"192.0.2.20:8080","ServiceName":"app@docker","ServiceURL":"http://192.0.2.20:8080",`+
		`"StartLocal":%q,"StartUTC":%q,"entryPointName":"websecure","level":"info","msg":"",`+
		`"request_User-Agent":"fixture-client/1.0","time":%q}`,
		100+n, 100+n, n, RequestPath(n),
		start.Format(time.RFC3339Nano), start.Format(time.RFC3339Nano), start.Format(time.RFC3339))
}

// AccessLines are lines from through to, each ending in a newline.
func AccessLines(from, to int) string {
	var b strings.Builder
	for n := from; n <= to; n++ {
		b.WriteString(AccessLine(n))
		b.WriteByte('\n')
	}
	return b.String()
}
