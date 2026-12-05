package claude

import (
	"bufio"
	"os"
	"reflect"
	"testing"

	"github.com/vitahoang/cli-agent/internal/event"
)

// usageOf returns the Usage events in evs and the index of the first one.
func usageOf(evs []event.Event) (us []event.Usage, at int) {
	at = -1
	for i, e := range evs {
		if u, ok := e.(event.Usage); ok {
			if at < 0 {
				at = i
			}
			us = append(us, u)
		}
	}
	return
}

func TestFixtureUsage(t *testing.T) {
	// The real CLI's result carries model_usage_since_last_result.
	for name, want := range map[string][]event.Usage{
		"text.jsonl":           {{CacheRead: 11837, CacheWrite: 17335}},
		"tool_denied.jsonl":    {{CacheRead: 40919, CacheWrite: 18103}},
		"warm_two_turns.jsonl": {{CacheRead: 11839, CacheWrite: 13956}, {CacheRead: 25795, CacheWrite: 3822}},
		"error.jsonl":          nil,
		"warm_interrupt.jsonl": {{CacheRead: 11839, CacheWrite: 13887}},
	} {
		evs := fixture(t, name)
		us, at := usageOf(evs)
		if !reflect.DeepEqual(us, want) {
			t.Errorf("%s: usage %v, want %v", name, us, want)
		}
		if len(want) > 0 {
			if _, isErr := evs[at+1].(event.Error); !isErr && evs[at+1] != (event.Done{}) {
				t.Errorf("%s: Usage not directly before Done/Error: %#v", name, evs[at+1])
			}
		}
	}
}

func TestParseTurnUsageWarmPath(t *testing.T) {
	f, err := os.Open("testdata/warm_two_turns.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	r := bufio.NewReader(f)
	for i, want := range []event.Usage{{CacheRead: 11839, CacheWrite: 13956}, {CacheRead: 25795, CacheWrite: 3822}} {
		evs, err := turn(t, r)
		if err != nil {
			t.Fatal(err)
		}
		if us, _ := usageOf(evs); !reflect.DeepEqual(us, []event.Usage{want}) {
			t.Errorf("turn %d: usage %v want %v", i+1, us, want)
		}
	}
}

func TestResultUsageObject(t *testing.T) {
	evs := parse(t, `{"type":"result","subtype":"success","is_error":false,"usage":{"cache_creation_input_tokens":5000,"cache_read_input_tokens":7}}`+"\n")
	want := []event.Event{event.Usage{CacheRead: 7, CacheWrite: 5000}, event.Done{}}
	if !reflect.DeepEqual(evs, want) {
		t.Fatalf("got %#v", evs)
	}
	evs = parse(t, `{"type":"result","is_error":true,"result":"boom","usage":{"cache_creation_input_tokens":9}}`+"\n")
	if len(evs) != 2 || evs[0] != (event.Usage{CacheWrite: 9}) {
		t.Fatalf("error turn: %#v", evs)
	}
	evs = parse(t, `{"type":"result","subtype":"success","is_error":false}`+"\n")
	if us, _ := usageOf(evs); len(us) != 0 {
		t.Fatalf("no usage in result must emit none: %#v", evs)
	}
}
