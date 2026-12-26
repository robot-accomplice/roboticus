package llm

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"
)

// messageFieldsOutsideDedupKey are Message fields the provider never receives and
// that nothing on the Complete path reads. Two requests that differ only here get
// the same answer, so they may share one in-flight call. Every other field must
// change the key: a field that is missing from the key lets one caller receive an
// answer computed for a different request (KOP-439).
var messageFieldsOutsideDedupKey = map[string]bool{
	"TopicTag": true, "ContextKind": true, "ToolFailed": true, "ToolStatus": true,
	// OutsideAuthor is the loop's in-memory taint mark (json:"-", KOP-311). No provider sees it,
	// so two requests that differ only in it get the same answer.
	"OutsideAuthor": true,
	// EarlierSitting is read by the context builder before the request is built (json:"-").
	"EarlierSitting": true,
	// SessionSeq is set by the context builder for one request (json:"-").
	"SessionSeq": true,
	// TurnOnly tells the prompt ledger the store will not keep the message (json:"-").
	"TurnOnly": true,
}

func dedupKeyBaseRequest() *Request {
	return &Request{
		Model:    "m",
		Messages: []Message{{Role: "user", Content: "hi"}},
	}
}

// differentValue returns a non-zero value of type t that differs from the zero value.
func differentValue(t *testing.T, typ reflect.Type) reflect.Value {
	t.Helper()
	switch typ {
	case reflect.TypeOf(json.RawMessage{}):
		return reflect.ValueOf(json.RawMessage(`{"k":1}`))
	case reflect.TypeOf(time.Duration(0)):
		return reflect.ValueOf(7 * time.Second)
	}
	v := reflect.New(typ).Elem()
	switch typ.Kind() {
	case reflect.String:
		v.SetString("x")
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Int, reflect.Int64:
		v.SetInt(7)
	case reflect.Float64:
		v.SetFloat(0.7)
	case reflect.Pointer:
		v.Set(reflect.New(typ.Elem()))
		v.Elem().Set(differentValue(t, typ.Elem()))
	case reflect.Slice:
		elem := reflect.New(typ.Elem()).Elem()
		if typ.Elem().Kind() == reflect.Struct {
			elem.Field(0).Set(differentValue(t, typ.Elem().Field(0).Type))
		} else {
			elem.Set(differentValue(t, typ.Elem()))
		}
		v.Set(reflect.Append(v, elem))
	default:
		t.Fatalf("differentValue: add a case for %s", typ)
	}
	return v
}

func mustHash(t *testing.T, req *Request) string {
	t.Helper()
	key, err := hashRequest(req)
	if err != nil {
		t.Fatalf("hashRequest: %v", err)
	}
	return key
}

// requestFieldsOutsideDedupKey are Request fields that carry telemetry only and
// never affect wire output, routing, or response content.
var requestFieldsOutsideDedupKey = map[string]bool{
	// OccupancyLedger records per-turn context-occupancy deltas for diagnostics (KOP-184).
	"OccupancyLedger": true,
}

// Every Request field can change which model answers or what it says (wire fields,
// tool choice, routing labels, route avoidance, timeouts, escalation). Two requests
// that differ in any one of them must not share an in-flight call.
func TestHashRequest_EveryRequestFieldChangesTheKey(t *testing.T) {
	base := mustHash(t, dedupKeyBaseRequest())
	typ := reflect.TypeOf(Request{})
	for i := 0; i < typ.NumField(); i++ {
		f := typ.Field(i)
		if f.Name == "Model" || f.Name == "Messages" || requestFieldsOutsideDedupKey[f.Name] {
			continue // covered by the base request, Message test, or telemetry-only
		}
		t.Run(f.Name, func(t *testing.T) {
			req := dedupKeyBaseRequest()
			reflect.ValueOf(req).Elem().Field(i).Set(differentValue(t, f.Type))
			if mustHash(t, req) == base {
				t.Fatalf("Request.%s does not change the dedup key; a request that differs only in %s would get another caller's answer", f.Name, f.Name)
			}
		})
	}
}

func TestHashRequest_EveryWireMessageFieldChangesTheKey(t *testing.T) {
	base := mustHash(t, dedupKeyBaseRequest())
	typ := reflect.TypeOf(Message{})
	for i := 0; i < typ.NumField(); i++ {
		f := typ.Field(i)
		if messageFieldsOutsideDedupKey[f.Name] || f.Name == "Role" || f.Name == "Content" {
			continue
		}
		t.Run(f.Name, func(t *testing.T) {
			req := dedupKeyBaseRequest()
			reflect.ValueOf(&req.Messages[0]).Elem().Field(i).Set(differentValue(t, f.Type))
			if mustHash(t, req) == base {
				t.Fatalf("Message.%s does not change the dedup key", f.Name)
			}
		})
	}
}

// Message boundaries are part of the request: ["ab"] and ["a","b"] are different
// conversations even though their concatenated bytes match.
func TestHashRequest_MessageBoundariesChangeTheKey(t *testing.T) {
	one := &Request{Model: "m", Messages: []Message{{Role: "user", Content: "ab"}}}
	two := &Request{Model: "m", Messages: []Message{{Role: "user", Content: "a"}, {Role: "user", Content: "b"}}}
	if mustHash(t, one) == mustHash(t, two) {
		t.Fatal("concatenation collision: different message lists share a dedup key")
	}
}

func TestHashRequest_IdenticalRequestsShareTheKey(t *testing.T) {
	first := dedupKeyBaseRequest()
	second := dedupKeyBaseRequest()
	if mustHash(t, first) != mustHash(t, second) {
		t.Fatal("identical requests must share a key, or dedup never collapses anything")
	}
}

// A request whose key cannot be built must report the error. Complete then calls
// without dedup; an empty key would merge it with every other keyless request.
func TestHashRequest_ReportsAnUnkeyableRequest(t *testing.T) {
	req := dedupKeyBaseRequest()
	req.Messages[0].Metadata = json.RawMessage(`{`)
	if key, err := hashRequest(req); err == nil || key != "" {
		t.Fatalf("hashRequest(invalid metadata) = %q, %v; want an error and no key", key, err)
	}
}
