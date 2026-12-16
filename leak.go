package outfix

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// Tool-call leak detection.
//
// Some gateways/harnesses (e.g. OpenCode talking to a model whose native
// tool-call markup the gateway does not parse) deliver the model's tool
// call as plain text in message.content with an empty tool_calls array and
// finish_reason "stop". The harness then shows raw markup to the user and
// never executes the function. DetectToolCallLeak recognises that situation
// for every markup dialect dialects.go can convert, so callers can either
// surface an error or rebuild proper tool_calls (see cmd/outfix-proxy).

// LeakedToolCall is one tool call recovered from leaked markup.
type LeakedToolCall struct {
	Name string
	// Arguments is the parsed arguments object as raw JSON.
	Arguments json.RawMessage
}

// ArgumentsString returns Arguments as a JSON string, the shape OpenAI
// tool_calls[].function.arguments expects.
func (c LeakedToolCall) ArgumentsString() string {
	if len(c.Arguments) == 0 {
		return "{}"
	}
	return string(c.Arguments)
}

// ToolCallLeakReport describes tool-call markup found in content that
// should have arrived as structured tool_calls. It implements error so it
// can be returned/logged directly.
type ToolCallLeakReport struct {
	// Dialect is the markup family: "qwen-xml", "dsml", "sqml", "sqlm",
	// "invoke", "glm", "gemma", or "kimi".
	Dialect string
	// Calls are the recovered tool calls, in order of appearance.
	Calls []LeakedToolCall
	// RemainingText is the prose left after removing the markup and its
	// envelopes (trimmed; may be empty).
	RemainingText string
	// FinishReason is the finish_reason reported alongside the content.
	FinishReason string
}

func (r *ToolCallLeakReport) Error() string {
	names := make([]string, len(r.Calls))
	for i, c := range r.Calls {
		names[i] = c.Name
	}
	return fmt.Sprintf(
		"outfix: tool call leaked as %s markup text instead of structured tool_calls (finish_reason=%q, calls=%s); harness would display it as plain text and never execute it",
		r.Dialect, r.FinishReason, strings.Join(names, ", "))
}

// maxLeakProse bounds how much surrounding prose may accompany leaked
// markup before we assume the text is *discussing* the format rather than
// being a leaked call.
const maxLeakProse = 240

var (
	leakGemmaRe = regexp.MustCompile(`(?s)<\|tool_call>(?:call)?:?([\w.\-]+)(\{.*?\}|\(.*?\))<tool_call\|>`)
	leakGLMRe   = regexp.MustCompile(`(?s)(?:<tool_call>\s*)?([\w.\-]+)\s*((?:<arg_key>.*?</arg_value>\s*)+)(?:</tool_call>)?`)
)

// envelopeTokens are wrappers that may surround leaked calls and carry no
// prose of their own.
var envelopeTokens = []string{
	"<tool_call>", "</tool_call>",
	"<function_calls>", "</function_calls>",
	"<｜DSML｜function_calls>", "</｜DSML｜function_calls>",
	"<｜SQML｜function_calls>", "</｜SQML｜function_calls>",
	"<SQML>", "</SQML>", "<SQLM>", "</SQLM>",
	"<|tool_calls_section_begin|>", "<|tool_calls_section_end|>",
}

// explanatoryMarkers suggest the text explains/quotes the markup format
// instead of being a leaked call.
var explanatoryMarkers = []string{
	"example", "for instance", "e.g.", "format:", "like this",
	"contoh", "misalnya", "seperti ini", "formatnya",
}

type leakCandidate struct {
	dialect string
	spans   [][2]int
	calls   []LeakedToolCall
}

// DetectToolCallLeak reports whether content contains tool-call markup
// that was not delivered as structured tool calls. hasToolCalls must say
// whether the message already carries tool_calls; when true, content is
// never flagged. Ordinary prose that merely mentions the tags, markup
// inside code fences, and text explaining the format are not flagged.
// Short prose around the call (e.g. "I'll check the weather.") is kept in
// RemainingText.
func DetectToolCallLeak(content string, hasToolCalls bool, finishReason string) (*ToolCallLeakReport, bool) {
	if hasToolCalls || strings.TrimSpace(content) == "" {
		return nil, false
	}
	// Markup inside a code fence is quoted material, not a leaked call.
	if strings.Contains(content, "```") {
		return nil, false
	}
	// Cheap gates before any regex work.
	if !strings.ContainsAny(content, "<") &&
		!strings.Contains(content, "function=") {
		return nil, false
	}

	attempts := []func(string) (leakCandidate, bool){
		leakKimi, leakGemma, leakInvoke, leakQwen, leakGLM,
	}
	for _, attempt := range attempts {
		cand, ok := attempt(content)
		if !ok || len(cand.calls) == 0 {
			continue
		}
		remaining := remainingProse(content, cand.spans)
		if len(remaining) > maxLeakProse || looksExplanatory(remaining) {
			return nil, false
		}
		return &ToolCallLeakReport{
			Dialect:       cand.dialect,
			Calls:         cand.calls,
			RemainingText: remaining,
			FinishReason:  finishReason,
		}, true
	}
	return nil, false
}

func looksExplanatory(prose string) bool {
	lower := strings.ToLower(prose)
	for _, m := range explanatoryMarkers {
		if strings.Contains(lower, m) {
			return true
		}
	}
	return false
}

func remainingProse(content string, spans [][2]int) string {
	var b strings.Builder
	prev := 0
	for _, sp := range spans {
		if sp[0] < prev { // overlapping span; skip
			continue
		}
		b.WriteString(content[prev:sp[0]])
		prev = sp[1]
	}
	b.WriteString(content[prev:])
	rest := b.String()
	for _, tok := range envelopeTokens {
		rest = strings.ReplaceAll(rest, tok, "")
	}
	return strings.TrimSpace(rest)
}

// parseConverted turns converter output ({"name":...,"arguments":{...}},
// possibly an array) into LeakedToolCalls.
func parseConverted(converted string) ([]LeakedToolCall, bool) {
	trimmed := strings.TrimSpace(converted)
	var raws []json.RawMessage
	if strings.HasPrefix(trimmed, "[") {
		if json.Unmarshal([]byte(trimmed), &raws) != nil {
			return nil, false
		}
	} else {
		raws = []json.RawMessage{json.RawMessage(trimmed)}
	}
	var calls []LeakedToolCall
	for _, raw := range raws {
		var obj struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if json.Unmarshal(raw, &obj) != nil || obj.Name == "" {
			return nil, false
		}
		if len(obj.Arguments) == 0 {
			obj.Arguments = json.RawMessage("{}")
		}
		calls = append(calls, LeakedToolCall{Name: obj.Name, Arguments: obj.Arguments})
	}
	return calls, len(calls) > 0
}

// collect runs a span regex over content and converts each match with the
// dialect converter, requiring every match to parse.
func collect(content string, re *regexp.Regexp, convert func(string) ([]string, bool)) ([][2]int, []LeakedToolCall, bool) {
	locs := re.FindAllStringIndex(content, -1)
	if len(locs) == 0 {
		return nil, nil, false
	}
	var spans [][2]int
	var calls []LeakedToolCall
	for _, loc := range locs {
		converted, ok := convert(content[loc[0]:loc[1]])
		if !ok || len(converted) == 0 {
			return nil, nil, false
		}
		parsed, ok := parseConverted(joinMarkupCalls(converted))
		if !ok {
			return nil, nil, false
		}
		spans = append(spans, [2]int{loc[0], loc[1]})
		calls = append(calls, parsed...)
	}
	return spans, calls, true
}

func leakKimi(content string) (leakCandidate, bool) {
	spans, calls, ok := collect(content, kimiRe, convertKimi)
	return leakCandidate{dialect: "kimi", spans: spans, calls: calls}, ok
}

func leakGemma(content string) (leakCandidate, bool) {
	var acts []RepairAction
	spans, calls, ok := collect(content, leakGemmaRe, func(s string) ([]string, bool) {
		return convertGemma(s, &acts)
	})
	return leakCandidate{dialect: "gemma", spans: spans, calls: calls}, ok
}

func leakInvoke(content string) (leakCandidate, bool) {
	spans, calls, ok := collect(content, invokeRe, convertInvoke)
	if !ok {
		return leakCandidate{}, false
	}
	dialect := "invoke"
	switch {
	case strings.Contains(content, "DSML｜"):
		dialect = "dsml"
	case strings.Contains(content, "SQML｜"), strings.Contains(content, "<SQML>"):
		dialect = "sqml"
	case strings.Contains(content, "<SQLM>"):
		dialect = "sqlm"
	}
	return leakCandidate{dialect: dialect, spans: spans, calls: calls}, true
}

func leakQwen(content string) (leakCandidate, bool) {
	spans, calls, ok := collect(content, qwenFuncRe, convertQwenXML)
	if !ok {
		// Dropped-'<' variant only counts inside an envelope; bare
		// "function=x>...</function>" in prose is too weak a signal.
		if !strings.Contains(content, "<tool_call>") &&
			!strings.Contains(content, "<SQML>") &&
			!strings.Contains(content, "<SQLM>") {
			return leakCandidate{}, false
		}
		spans, calls, ok = collect(content, droppedFuncRe, convertQwenXML)
		if !ok {
			return leakCandidate{}, false
		}
	}
	dialect := "qwen-xml"
	switch {
	case strings.Contains(content, "<SQML>"):
		dialect = "sqml"
	case strings.Contains(content, "<SQLM>"):
		dialect = "sqlm"
	}
	return leakCandidate{dialect: dialect, spans: spans, calls: calls}, true
}

func leakGLM(content string) (leakCandidate, bool) {
	if !strings.Contains(content, "<arg_key>") {
		return leakCandidate{}, false
	}
	spans, calls, ok := collect(content, leakGLMRe, convertGLM)
	return leakCandidate{dialect: "glm", spans: spans, calls: calls}, ok
}
