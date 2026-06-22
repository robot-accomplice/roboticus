package llm

import "testing"

// TestFormatDispatch_SerializerEndpointCoherency is the serializer<->endpoint
// coherency guard for the whole APIFormat set. Two INDEPENDENT switches key off
// provider.Format: prepareRequest picks the wire SERIALIZER
// (serializerKindForFormat, client_formats.go) and requestURL picks the ENDPOINT
// (endpointKindForFormat, client_url.go). If they drift, the client marshals one
// provider's wire shape and POSTs it to a different provider's endpoint (e.g.
// Google-shaped JSON sent to /v1/chat/completions) — a runtime HTTP 400, never a
// compile error. This test makes that drift unshippable.
//
// Single source: serializerEndpointPairing declares, once, which endpoint consumes
// each serializer's wire shape. ValidAPIFormats() is the single source for the
// supported-format set. The test asserts that for EVERY supported format the
// endpoint its serializer pairs with equals the endpoint the runtime actually
// routes it to, and that no pairing entry is stale and no dedicated endpoint is
// left unreached (which would mean a format escaped the single-source set).

// serializerEndpointPairing is the single source for "which endpoint consumes the
// wire shape this serializer produces". Each serializer marshals exactly one
// endpoint's request contract; this is the canonical 1:1 pairing that the
// runtime's two format switches must jointly honor.
var serializerEndpointPairing = map[serializerKind]endpointKind{
	serializerOpenAICompatible: endpointOpenAIChat,
	serializerOpenAIResponses:  endpointOpenAIResponses,
	serializerAnthropic:        endpointAnthropicMessages,
	serializerGoogle:           endpointGoogleGenerate,
}

func TestFormatDispatch_SerializerEndpointCoherency(t *testing.T) {
	reachedSerializers := map[serializerKind]bool{}
	reachedEndpoints := map[endpointKind]bool{}

	// 1. Producer/consumer agreement: for every supported format, the endpoint its
	//    serializer pairs with must equal the endpoint the runtime routes it to.
	//    This is the core invariant — the two switches cannot disagree.
	for _, format := range ValidAPIFormats() {
		ser := serializerKindForFormat(format)
		endpoint := endpointKindForFormat(format)
		reachedSerializers[ser] = true
		reachedEndpoints[endpoint] = true

		wantEndpoint, ok := serializerEndpointPairing[ser]
		if !ok {
			t.Errorf("format %q -> serializer %q has no entry in serializerEndpointPairing; "+
				"every serializer must declare the endpoint that consumes its wire shape", format, ser)
			continue
		}
		if endpoint != wantEndpoint {
			t.Errorf("format %q is INCOHERENT: serializer %q produces the wire shape consumed by endpoint %q, "+
				"but the runtime routes the format to endpoint %q; the serializer and endpoint switches disagree "+
				"(the client would marshal one provider and POST it to another)", format, ser, wantEndpoint, endpoint)
		}
	}

	// 2. No stale pairing entry: every declared serializer must be reached by at
	//    least one supported format. A pairing entry no format uses is DRY debt
	//    that hides which serializers are actually live.
	for ser := range serializerEndpointPairing {
		if !reachedSerializers[ser] {
			t.Errorf("serializer %q is declared in serializerEndpointPairing but no format in ValidAPIFormats() uses it; "+
				"remove the stale pairing entry or add the missing format", ser)
		}
	}

	// 3. Completeness of the single-source set: every endpoint the pairing maps to
	//    must be reached by some supported format. An unreached dedicated endpoint
	//    means a format that routes to it is missing from ValidAPIFormats() and so
	//    would escape this and every other per-format coherency check.
	for ser, endpoint := range serializerEndpointPairing {
		if !reachedEndpoints[endpoint] {
			t.Errorf("endpoint %q (paired with serializer %q) is reached by no format in ValidAPIFormats(); "+
				"a format routing to it is missing from the single-source set", endpoint, ser)
		}
	}
}
