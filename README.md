# outfix — LLM output repair: malformed JSON fix & tool call parser

[![CI](https://github.com/Maybeyes111/outfix/actions/workflows/ci.yml/badge.svg)](https://github.com/Maybeyes111/outfix/actions/workflows/ci.yml)

**Your model said the right thing in the wrong format. outfix fixes the format.**

`outfix` is a zero-dependency Go library (plus Python/JavaScript ports and an
OpenAI-compatible cleaning proxy) that repairs malformed LLM output before it
hits your application logic: broken JSON, reasoning blocks, code fences,
chat-template bleed, and — the fun one — **tool calls that leak as plain text
markup instead of structured `tool_calls`**, so your harness (OpenCode,
Claude Code, Hermes, your own agent loop) displays them instead of running
them.

```text
model:  I'll check.
        <SQML><invoke name="get_weather"><parameter name="city">Jakarta</parameter>
        <parameter name="days">3</parameter></invoke></SQML>
harness: *shows that as chat text, runs nothing, loop stalls* 😭

outfix-proxy: detects the leak, rebuilds it as a real tool call 👇
{"tool_calls":[{"id":"call_outfix_0","type":"function",
  "function":{"name":"get_weather","arguments":"{\"city\":\"Jakarta\",\"days\":3}"}}],
 "finish_reason":"tool_calls"}
```

No yelling at the model required. (Though "woi, bikin command yang bener"
also works surprisingly often.)

Zero external dependencies. Stdlib only. Thread-safe. Never panics.

---

## ⚠️ Status: early & honest

**This project works, but it is far from perfect.**

Real-world tested so far:

| Model | Route | Result |
|---|---|---|
| DeepSeek V4 Pro | 9router (`xkiro/...`) | **8/8 prompts pass** (4 clean, 4 repaired) |
| DeepSeek V4 Flash | 9router (`xkiro/...`) | **8/8 prompts pass** (5 clean, 3 repaired) |
| Qwen 3.8 Max | 9router | *pending* — upstream returned 503 during testing |
| GLM | — | not tested yet |

Real failing outputs captured from those runs live in `testdata/live/` and are
enforced as regression tests (`TestLiveCorpus`). Everything else is still
synthetic. Heuristics can misfire on unusual-but-valid content, and the public
API may change before v1.0.

If you run this against a real model and something breaks (or cleans when it
shouldn't), **please [open an issue](../../issues/new) with the raw input** —
real-world failing samples are the single most valuable contribution right now.

> Catatan (Bahasa Indonesia): proyek ini belum sempurna. Sudah diuji ke
> DeepSeek V4 (pro/flash) lewat 9router dengan hasil 16/16 pass, tapi Qwen
> belum (provider lagi down saat pengujian) dan GLM belum sama sekali. Kalau
> kamu menemukan output aneh yang gagal dibersihkan, tolong laporkan ke issue
> ya — sangat membantu. Terima kasih!

---

## Function calling leak? Markup tool call dialects

Every model family invented its own on-the-wire tool call syntax, and every
gateway occasionally fails to parse it — the call lands in `message.content`
as raw markup with `finish_reason: "stop"` and no `tool_calls`. outfix
recognizes the dialects and converts them to canonical
`{"name": ..., "arguments": {...}}` JSON (an array when there are several):

| Dialect | Leaked shape |
|---|---|
| Qwen XML tool call | `<tool_call><function=get_weather><parameter=city>Jakarta</parameter></function></tool_call>` (also bare, and with the `<` dropped) |
| DeepSeek DSML | `<｜DSML｜invoke name="get_weather"><｜DSML｜parameter name="city" string="true">Jakarta</｜DSML｜parameter></｜DSML｜invoke>` |
| SQML / SQLM-style invoke | `<SQML><invoke name="get_weather"><parameter name="city">Jakarta</parameter></invoke></SQML>` |
| MiniMax / Claude invoke | `<function_calls><invoke name="get_weather"><parameter name="city">Jakarta</parameter></invoke></function_calls>` |
| GLM arg pairs | `<tool_call>get_weather<arg_key>city</arg_key><arg_value>Jakarta</arg_value></tool_call>` |
| Gemma special tokens | `<\|tool_call>call:get_weather{city:<\|"\|>Jakarta<\|"\|>}<tool_call\|>` |
| Kimi section tokens | `<\|tool_call_begin\|>functions.get_weather:0<\|tool_call_argument_begin\|>{...}<\|tool_call_end\|>` |

Parameter values are typed when they clearly are (`3` → number, `true` →
bool, nested JSON stays JSON); `string="true"` forces a string.

### Detect the leak, don't just clean it

Cleaning markup into JSON *text* still leaves the harness with nothing to
execute. `DetectToolCallLeak` tells you a call leaked, in which dialect, and
what it was trying to call:

```go
rep, leaked := outfix.DetectToolCallLeak(content, hasToolCalls, finishReason)
if leaked {
    log.Printf("WARNING %v", rep)
    // outfix: tool call leaked as sqml markup text instead of structured
    // tool_calls (finish_reason="stop", calls=get_weather); harness would
    // display it as plain text and never execute it
    for _, c := range rep.Calls {
        _ = c.Name               // "get_weather"
        _ = c.ArgumentsString()  // {"city":"Jakarta","days":3}
    }
    _ = rep.RemainingText        // prose around the call, e.g. "I'll check."
}
```

It deliberately does **not** flag: responses that already carry real
`tool_calls`, prose that merely mentions tags, markup quoted inside code
fences, or explanatory text ("example:", "contoh", ...) discussing the
format. Short prose around a leaked call is preserved in `RemainingText`.

---

## Universal: use it from anywhere

| Language | How | Status |
|---|---|---|
| **Go** | `go get github.com/Maybeyes111/outfix` | reference implementation |
| **Python** | `pip install` from `ports/python/` (or copy the package) | ported, 25 tests pass |
| **JavaScript / Node** | `ports/javascript/outfix.mjs` (ESM, zero deps) | ported, 25 tests pass |
| **Any language (C ABI)** | `go build -buildmode=c-shared -o outfix.so ./capi` | planned |
| **Browser / WASM** | `GOOS=js GOARCH=wasm go build -o outfix.wasm .` | core builds clean |

The Python and JavaScript ports are line-for-line ports of the Go pipeline and
are validated against the same live-model corpus (`testdata/live/`). Action
type strings are identical across languages, so audit trails match.
(Note: the markup-dialect converter and leak detector above are Go-first;
the ports have not caught up yet.)

## OpenAI proxy for chat gateways (OpenCode, Hermes Agent, Telegram bots)

Chat gateways and coding harnesses speak the OpenAI-compatible protocol.
Instead of patching every client, run **outfix-proxy** between your harness
and any OpenAI-compatible provider — every assistant message gets cleaned,
and leaked markup tool calls get **rebuilt as structured `tool_calls`**
(JSON and SSE streaming alike, even when the markup is split across chunks)
before they reach the client:

```bash
go install github.com/Maybeyes111/outfix/cmd/outfix-proxy@latest

# sit between your harness and your router/provider
outfix-proxy -listen :8643 \
             -upstream http://localhost:20128/v1 \
             -model deepseek -verbose
```

Then point your gateway's provider at the proxy instead of the upstream:

```yaml
# ~/.hermes/config.yaml (Hermes Agent)
providers:
  custom:
    base_url: http://127.0.0.1:8643/v1
    api_key_env: ROUTER_API_KEY
```

Telegram users now see `{"result": 42}` instead of
`</think>Sure!\n```json\n{"result": 42}`. Both non-streaming JSON **and**
SSE streaming responses are cleaned — streamed deltas are buffered and
flushed as one clean payload at `finish_reason` (see `-stream-mode` /
`-max-stream-buffer`). Upstream fields (`id`, `usage`, ...) survive the
rewrite; real `tool_calls` are never touched.

## Install

```bash
go get github.com/Maybeyes111/outfix
```

Requires Go 1.21+.

## Quick start: structured output repair

```go
clean, err := outfix.Fix(raw)
```

Input:

```
</think>
Here is your JSON:
{"result": 42}
```

Output:

```json
{"result": 42}
```

## Full control

```go
proc := outfix.New(outfix.Options{
    TargetFormat:   outfix.FormatJSON,
    StripReasoning: true,
    RepairJSON:     true,
    ModelHint:      outfix.ModelQwen,
})

res, err := proc.Process(raw)
if res.Cleaned {
    log.Printf("outfix repairs: %v", res.Repairs)
}
json.Unmarshal([]byte(res.Output), &v)
```

### Options

| Field | Meaning |
|---|---|
| `TargetFormat` | `FormatAuto`, `FormatJSON`, `FormatXML`, `FormatPlainText` |
| `StripReasoning` | remove `<think>` / `<reasoning>` / `<reflection>` blocks |
| `RepairJSON` | fix malformed JSON |
| `RepairXML` | fix malformed XML |
| `ModelHint` | skip detection, force rules for a model family |
| `MaxRepairDepth` | 1 = conservative, 2 = moderate (default), 3 = aggressive |

### Result

| Field | Meaning |
|---|---|
| `Output` | cleaned text (original input if repair failed — never empty) |
| `Cleaned` | true if anything changed |
| `Repairs` | audit trail: what was changed and where |
| `Confidence` | 1.0 = output verified valid JSON/XML, 0.0 = could not verify |
| `ModelGuess` | detected model family (`Qwen`, `DeepSeek`, ...) |

## What it cleans

| Artifact | Example | Action type |
|---|---|---|
| Reasoning blocks | `<think>...</think>` | `stripped_think_block` |
| Orphan close tag | leading `</think>` | `stripped_orphan_close_tag` |
| Tool-call wrappers | `<tool_call>{...}</tool_call>` | `unwrapped_tool_call` |
| Markup tool-call dialects | Qwen XML / DSML / SQML / GLM / Gemma / Kimi (above) | `converted_function_call` |
| Chat template bleed | `<\|im_start\|>assistant` | `stripped_chat_template` |
| Code fences | ```` ```json ... ``` ```` / `~~~` | `stripped_code_fence` |
| Preamble | `Sure! Here is your JSON:` | `removed_preamble` |
| Postamble | `Let me know if you need more!` | `removed_postamble` |
| XML bleed into text/JSON | trailing `</content>` | `stripped_xml_bleed` / `fixed_xml_orphan_close` |
| Box-drawing noise | `╭───╮ │ result │ ╰───╯` | `stripped_box_drawing` |
| Python literals | `{'a': True, 'b': None}` | `fixed_python_literals` |
| Single quotes | `{'city': "Jakarta"}` | `fixed_single_quotes` |
| Trailing commas | `[1, 2,]` | `fixed_trailing_comma` |
| Bare keys | `{name: "x"}` | `quoted_bare_keys` |
| Truncated JSON | `{"items": [1, 2` | `repaired_truncated_json` |
| NDJSON | two objects on two lines | `merged_ndjson` |
| Function-call written as code | `get_weather(city="X")` / `get_weather({...})` | `converted_function_call` |
| XML-attribute tool call | `<create_ticket title="x" urgent="false"/>` | `converted_function_call` |
| Prose-style calls | `book_hotel with city="X", nights=2` (one per line → array) | `converted_function_call` |
| Wrong param types | `{city: Jakarta}` bare values | `quoted_bare_values` (depth 3) |
| Stringified JSON args | `"arguments": "{...}"` as string | `unwrapped_stringified_json` (depth 3) |
| Unicode escapes | `\u003c` → `<` | `normalized_unicode_escapes` |
| CRLF / excess whitespace | `\r\n`, blank-line runs | `normalized_line_endings` |

Multiple sequential `<tool_call>` blocks are merged into one JSON array.

## CLI

```bash
go install github.com/Maybeyes111/outfix/cmd/outfix@latest

# pipe from anywhere
ollama run qwen2.5 "give me weather json" | outfix -verbose -model qwen

# from a saved response file
outfix -verbose -f response.txt

# strict JSON target, aggressive repairs
outfix -format json -depth 3 -f response.txt
```

Cleaned output goes to stdout; audit trail goes to stderr.

## Design guarantees

- **Never panics** — internal recovery returns the original input.
- **Never empty** — non-empty input never produces empty output.
- **Fallback** — if verification fails after repairs, you get the original
  input back with `ErrRepairFailed`, plus the audit trail of what was tried.
- **Thread-safe** — a `Processor` holds no mutable state; share it freely.
- **Fast** — full pipeline runs well under 1 ms for inputs under 4 KB
  (see `BenchmarkProcess4KB`); detector regexes are gated behind cheap
  substring checks, which made the 4 KB benchmark ~3.5× faster
  (~420µs → ~120µs/op) with identical output.

## Limitations

- Heuristic string surgery, not a parser-grade transformer. Exotic edge cases
  exist (deeply nested unterminated strings, pathological quote soup).
- Model detection is intentionally simple: `<think>`-family tags map to
  Qwen/DeepSeek heuristics; GLM is currently indistinguishable from generic.
- XML repair targets fragments and common bleed patterns, not full documents
  with namespaces/DTD validation.
- Leak detection is conservative by design: a leaked call buried in long
  prose (>240 chars around it) is not flagged, to avoid false positives on
  text that discusses tool-call formats. Hermes-style
  `<tool_call>{"name":...}</tool_call>` JSON leaks are not detected yet, and
  the proxy's Anthropic `/messages` path cleans text but does not rebuild
  `tool_use` blocks yet.

## Contributing

Failing raw outputs (as issue reports or test cases) are worth more than code
right now. If you contribute code, keep the zero-dependency rule and add
table-driven tests.

## Radical fuzzing (the dumbest AI we could build)

`chaos/` contains a hand-written x86-64 assembly garbage generator
(xorshift64* PRNG + raw binary character tables) that emits maximally
polluted "LLM" output. `cmd/radical-ai` feeds 50,000 of those through the
pipeline and enforces hard invariants:

- never panics (zero escaped panics across the full run)
- output is never empty for non-empty input; failures return the original
- `Confidence == 1.0` implies byte-verified valid JSON

The same corpus is replayed through the Python and JavaScript ports — all
three implementations must produce **byte-identical** output:

```bash
go run ./cmd/radical-ai -n 50000        # invariants + corpus generation
python ports/python/radical_check.py    # python: 300/300 identical to Go
node ports/javascript/radical_check.mjs # js:      300/300 identical to Go
```

## FAQ (things people actually ask)

**My tool call shows up as text in OpenCode / my harness instead of running.**
That's a function calling leak: the gateway failed to parse the model's
native markup (Qwen XML, DeepSeek DSML, SQML-style invoke, ...) and put it in
`content` with no `tool_calls`. Run outfix-proxy in front of the provider —
it detects the leak and rebuilds structured `tool_calls` — or call
`DetectToolCallLeak` yourself.

**How do I remove `<think>` reasoning blocks from Qwen / DeepSeek output?**
`outfix.Fix(raw)` strips paired, nested, case-variant, and orphan `<think>` /
`<reasoning>` / `<reflection>` blocks automatically.

**The model hit max_tokens and my JSON is cut off. Can it be repaired?**
Yes — `repaired_truncated_json` closes unterminated strings, arrays, objects,
and even completes partial literals (`tru` → `true`) at depth 3.

**The model wrote a function call as text (`get_weather(city="X")`) instead of
calling the tool.**
outfix converts prose/Python-style invocations, object-argument calls,
XML-attribute calls (`<tool k="v"/>`), markup dialects (Qwen XML, DSML,
SQML, GLM, Gemma, Kimi), and `name with key=value` lines into standard
tool-call JSON — single call or array.

**My JSON is valid but arguments arrived as a string.**
At depth 3, stringified JSON values (`"arguments": "{...}"`) are inlined into
real objects.

**Chinese models return Python dicts with single quotes and `True/False/None`.**
Handled by `fixed_single_quotes` + `fixed_python_literals`.

**There's `</content>` junk after an otherwise good answer.**
Orphan template tags are removed from JSON tails *and* from plain-text/code
answers without touching surrounding content.

**I just want a CLI.**
`echo '<think>hmm</think>{"a":1}' | outfix -verbose`

---

## Multi-turn agent loops (harnesses like Claude Code, OpenCode, Hermes)

Harnesses are **multi-turn**: assistant output gets appended to context and the
next turn imitates whatever it saw. Three rules keep that safe:

1. **Clean at the boundary** — run each *assistant* message through outfix
   **before** you parse its tool calls and **before** it enters history.
2. **Never rewrite history retroactively** — user/tool/system messages only
   get conservative normalization (escapes, CRLF, whitespace), because a user
   literally asking *"what does `<think>` mean?"* must not be mangled.
3. **Feed the cleaned text forward** — later turns then imitate clean output,
   not pollution.

The role-aware `Session` API does exactly this:

```go
sess := outfix.NewSession(outfix.Options{StripReasoning: true, RepairJSON: true})
res, _ := sess.ProcessTurn("assistant", rawModelOutput) // full pipeline
_,   _ = sess.ProcessTurn("user", userText)             // pass-through safe
for _, t := range sess.Turns() { /* audit trail */ }
```

Same API exists in the Python (`Session.process_turn`) and JavaScript
(`Session.processTurn`) ports. See `examples/multi-turn` for a runnable
mini-harness with realistic model reasoning.

Ready-made recipes for popular harnesses — OpenCode (custom provider),
Claude Code (PostToolUse hook script), Hermes Agent (provider swap) — are in
[INTEGRATIONS.md](INTEGRATIONS.md), each checked against upstream docs.

## License

[MIT](LICENSE)
