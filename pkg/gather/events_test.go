package gather

import (
	"encoding/json"
	"reflect"
	"testing"

	logtest "github.com/sirupsen/logrus/hooks/test"

	"github.com/thomasbarton/prometheus-motorola-exporter/pkg/hnap"
)

func TestEventLogEntries(t *testing.T) {
	for _, c := range []struct {
		raw  string
		want []string
	}{
		{`{"MotoStatusLogList":"a^1^x}-{b^2^y}-{","GetMotoStatusLogResult":"OK"}`, []string{"a^1^x", "b^2^y"}},
		{`{"MotoStatusLogList":"a^1^x^|+|b^2^y^","GetMotoStatusLogResult":"OK"}`, []string{"a^1^x^", "b^2^y^"}},
		{`{"MotoStatusLogList":"one entry","GetMotoStatusLogResult":"OK"}`, []string{"one entry"}},
		{`{"MotoStatusLogList":"","GetMotoStatusLogResult":"OK"}`, nil},
	} {
		got, err := eventLogEntries(json.RawMessage(c.raw))
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("eventLogEntries(%s) = %q, want %q", c.raw, got, c.want)
		}
	}
}

func TestLogNewEvents(t *testing.T) {
	response := func(list string) *hnap.GetMultipleHNAPsResponse {
		raw, _ := json.Marshal(map[string]string{"MotoStatusLogList": list, "GetMotoStatusLogResult": "OK"})
		return &hnap.GetMultipleHNAPsResponse{HNAP: map[string]json.RawMessage{"GetMotoStatusLogResponse": raw}}
	}
	logged := func(hook *logtest.Hook) []string {
		var out []string
		for _, e := range hook.AllEntries() {
			if e.Message == "modem event" {
				out = append(out, e.Data["event"].(string))
			}
		}
		hook.Reset()
		return out
	}

	hook := logtest.NewGlobal()
	g := &Gatherer{}
	g.logNewEvents(response("a}-{b"))
	if got := logged(hook); !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Errorf("first collection logged %q, want every entry", got)
	}
	g.logNewEvents(response("a}-{b}-{c"))
	if got := logged(hook); !reflect.DeepEqual(got, []string{"c"}) {
		t.Errorf("second collection logged %q, want only the new one", got)
	}
	g.logNewEvents(response("b}-{c"))
	if got := logged(hook); got != nil {
		t.Errorf("a shorter log logged %q, want nothing", got)
	}
}
