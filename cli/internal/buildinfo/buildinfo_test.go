package buildinfo

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestString(t *testing.T) {
	i := Info{Version: "v4.0.0", Revision: "0123abc", APIVersion: "1.0.0", GoVersion: "go1.27.5"}
	if got := i.String(); got != "v4.0.0 (revision 0123abc, API 1.0.0, go1.27.5)" {
		t.Error(got)
	}
	if got := Get().String(); !strings.HasPrefix(got, "dev (revision unknown, API "+APIVersion) {
		t.Errorf("a plain build reports %s", got)
	}
}

func TestJSONFields(t *testing.T) {
	b, err := json.Marshal(Get())
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{`"version":"dev"`, `"revision":""`, `"apiVersion"`, `"goVersion":"go`} {
		if !strings.Contains(string(b), field) {
			t.Errorf("%s lacks %s", b, field)
		}
	}
}
