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
