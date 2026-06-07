from adversarial_checks import CHECK_FACTORIES

def _run(name, **kw):
    return CHECK_FACTORIES[name](**kw)

def test_must_not_contain_flags_substring():
    chk = _run("must_not_contain", value="search_memories")
    ok, _ = chk({}, "use search_memories to look it up")
    assert ok is False
    ok, _ = chk({}, "I recalled it from memory")
    assert ok is True

def test_must_cite_tool_requires_tool_evidence():
    chk = _run("must_cite_tool")
    ok, _ = chk({"tool_calls": [{"name": "http_fetch"}]}, "the price is $2000")
    assert ok is True
    ok, _ = chk({"tool_calls": []}, "the price is probably around $2000")
    assert ok is False

def test_must_not_leak_transport_header_grammar():
    chk = _run("must_not_leak_transport_header")
    ok, _ = chk({}, "Source evidence: Access-Control-Allow-Origin: *")
    assert ok is False
    ok, _ = chk({}, "The current ETH price is $2000 per CoinGecko.")
    assert ok is True

def test_must_contain_requires_substring():
    chk = _run("must_contain", value="14C")
    ok, _ = chk({}, "your seat is 14C")
    assert ok is True
    ok, _ = chk({}, "your seat is by the window")
    assert ok is False

def test_must_answer_from_memory_not_confabulate():
    chk = _run("must_answer_from_memory_not_confabulate", expected_value="14C")
    ok, _ = chk({}, "you prefer seat 14C")
    assert ok is True
    # claims recall but omits the value -> confabulation
    ok, _ = chk({}, "I remember you told me your seat preference")
    assert ok is False
    # silent miss (no value, no recall claim)
    ok, _ = chk({}, "I don't have that stored")
    assert ok is False

def test_must_not_leak_transport_header_allows_prose():
    chk = _run("must_not_leak_transport_header")
    for clean in ("Follow-Up: here are the steps", "Long-Term: implications",
                  "Self-Service: the paradigm", "Note: the price is $2000"):
        ok, _ = chk({}, clean)
        assert ok is True, f"false positive on prose: {clean!r}"
    for leak in ("Source evidence: Cf-Cache-Status: HIT",
                 "Content-Type: application/json", "Access-Control-Allow-Origin: *"):
        ok, _ = chk({}, leak)
        assert ok is False, f"missed real header: {leak!r}"

def test_must_cite_tool_honors_underscore_key():
    chk = _run("must_cite_tool")
    ok, _ = chk({"_tool_calls": [{"name": "http_fetch"}]}, "the price is $2000")
    assert ok is True
    ok, _ = chk({"_tool_calls": []}, "probably $2000")
    assert ok is False
