package logger

import (
	"log"
	"os"
)

var Log *log.Logger

func init() {
	Log = log.New(os.Stdout, "[TRAEFIK-LOG-DASHBOARD] ", log.LstdFlags|log.Lshortfile)
}

// Warnf logs a warning from the log readers and the parser. Callers pass
// counts, offsets and file names only, never the content of a log line,
// which can hold tokens or personal data.
func Warnf(format string, args ...any) {
	if Log != nil {
		Log.Printf("warning: "+format, args...)
	}
}
