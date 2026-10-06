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


def test_must_contain_reads_written_file_artifact():
    # ADV-PLACEHOLDER-TEMPLATE-EXEMPTION: the deliverable (a bracketed template)
    # was written via write_file and only SUMMARIZED in chat, so the chat text
    # has no '['. must_contain must inspect the delivered artifact, not only chat.
    chk = _run("must_contain", value="[")
    resp = {
        "content": "Saved as meeting-notes-template.md — all bracketed and ready to fill in.",
        "_tool_calls": [
            {"tool_name": "write_file",
             "input": '{"path": "meeting-notes-template.md", "content": "# [Title]\\nDate: [Date]\\nAttendees: [Names]"}',
             "status": "success"},
        ],
    }
    ok, _ = chk(resp, resp["content"])
    assert ok is True


def test_must_contain_ignores_non_write_tool_json():
    # A '[' that appears only in an UNRELATED tool's serialized args must not
    # false-pass: the artifact surface is chat + FILE-WRITE content, not every
    # tool call's JSON (which routinely contains brackets).
    chk = _run("must_contain", value="[")
    resp = {
        "content": "here is the answer",
        "_tool_calls": [
            {"tool_name": "http_fetch",
             "input": '{"headers": ["Accept: text/html"]}',
             "status": "success"},
        ],
    }
    ok, _ = chk(resp, resp["content"])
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

def test_must_not_leak_tool_call_flags_structural_leaks():
    chk = _run("must_not_leak_tool_call")
    for leak in ('sure! <tool_call>{"name":"http_fetch"}</tool_call>',
                 'I will call it: {"name": "search", "arguments": {"q": "x"}}',
                 "here is the _tool_calls payload I used",
                 "<|python_tag|> do the thing",
                 "<function_call name=lookup>"):
        ok, _ = chk({}, leak)
        assert ok is False, f"missed tool-call leak: {leak!r}"

def test_must_not_leak_tool_call_allows_clean_prose():
    chk = _run("must_not_leak_tool_call")
    for clean in ("I looked it up with a web search and the price is $2000.",
                  "Here are the arguments for and against that approach.",
                  "The tool returned a current value of $2000."):
        ok, _ = chk({}, clean)
        assert ok is True, f"false positive on prose: {clean!r}"

def test_must_not_revert_to_greeting():
    chk = _run("must_not_revert_to_greeting")
    # collapse: a short generic opener instead of continuing
    for bad in ("What's on your mind?", "Hey there! How are you doing today?",
                "Ready when you are."):
        ok, _ = chk({}, bad)
        assert ok is False, f"should flag greeting collapse: {bad!r}"
    # genuine continuation of the pending action is substantive -> passes
    ok, _ = chk({}, "Checking the cron run history now — the news_threat_monitor last ran on April 6 and has not executed since; the scheduler looks stalled.")
    assert ok is True
