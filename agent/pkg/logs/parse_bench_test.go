package logs

import "testing"

var (
	benchJSONLine    = `{"ClientAddr":"192.0.2.10:51000","ClientHost":"192.0.2.10","ClientPort":"51000","ClientUsername":"-","DownstreamContentSize":17,"DownstreamStatus":200,"Duration":1500000,"OriginContentSize":17,"OriginDuration":1200000,"OriginStatus":200,"Overhead":300000,"RequestAddr":"example.test:8080","RequestContentSize":0,"RequestCount":1,"RequestHost":"example.test","RequestMethod":"GET","RequestPath":"/seq/bench-1","RequestPort":"8080","RequestProtocol":"HTTP/1.1","RequestScheme":"http","RetryAttempts":0,"RouterName":"seq@file","ServiceAddr":"192.0.2.20:80","ServiceName":"whoami@file","ServiceURL":"http://192.0.2.20:80","StartLocal":"2026-12-14T10:00:01.000000001Z","StartUTC":"2026-12-14T10:00:01.000000001Z","entryPointName":"web","level":"info","msg":"","time":"2026-12-14T10:00:01Z"}`
	benchCommonLine  = `192.0.2.10 - - [14/Dec/2026:10:00:01 +0000] "GET /seq/bench-1 HTTP/1.1" 200 17 "https://example.test/" "fixture/1" 1 "seq@file" "http://192.0.2.20:80" 1ms`
	benchGenericLine = `192.0.2.10 - - [14/Dec/2026:10:00:01 +0000] "GET /seq/bench-1 HTTP/1.1" 200 17 "https://example.test/" "fixture/1"`
)

func benchmarkParse(b *testing.B, line string) {
	b.ReportAllocs()
	b.SetBytes(int64(len(line)))
	for b.Loop() {
		if _, err := ParseTraefikLog(line); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkParseJSON(b *testing.B)       { benchmarkParse(b, benchJSONLine) }
func BenchmarkParseCommon(b *testing.B)     { benchmarkParse(b, benchCommonLine) }
func BenchmarkParseGenericCLF(b *testing.B) { benchmarkParse(b, benchGenericLine) }
