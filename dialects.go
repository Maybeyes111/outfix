package outfix

import (
	"encoding/json"
	"fmt"
	"html"
	"regexp"
	"strings"
)

// Markup tool-call dialects emitted as plain text by various model families
// (and leaked by gateways that fail to parse them): Qwen XML, DeepSeek DSML,
// MiniMax/Claude invoke, GLM arg_key/arg_value, Gemma special tokens, Kimi
// section tokens, and DSML-style SQML guesses. Conversion target is the
// canonical {"name":...,"arguments":{...}} JSON object (array for several).

type markupParam struct {
	key    string
	value  string
	forceS bool // explicit string="true" attribute
}

func buildMarkupCall(name string, params []markupParam) (string, bool) {
	name = strings.TrimSpace(name)
	if name == "" || funcCallDenylist[strings.ToLower(name)] {
		return "", false
	}
	var b strings.Builder
	b.WriteString(`{"name":`)
	b.Write(mustJSONString(name))
	b.WriteString(`,"arguments":{`)
	for i, p := range params {
		if p.key == "" {
			return "", false
		}
		if i > 0 {
			b.WriteByte(',')
		}
		b.Write(mustJSONString(p.key))
		b.WriteByte(':')
		b.WriteString(markupValueJSON(p.value, p.forceS))
	}
	b.WriteString("}}")
	out := b.String()
	if !json.Valid([]byte(out)) {
		return "", false
	}
	return out, true
}

func markupValueJSON(v string, forceString bool) string {
	v = strings.TrimSpace(html.UnescapeString(v))
	if forceString {
		// Strip one layer of quotes if the model added them anyway.
		if len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"' {
			if jv, ok := convertArgValue(v); ok {
				return jv
			}
		}
		return string(mustJSONString(v))
	}
	if v == "" {
		return `""`
	}
	if jv, ok := convertArgValue(v); ok {
		return jv
	}
	return string(mustJSONString(v))
}

func joinMarkupCalls(calls []string) string {
	if len(calls) == 1 {
		return calls[0]
	}
	return "[" + strings.Join(calls, ",") + "]"
}

// --- Qwen XML: <function=name><parameter=k>v</parameter></function> ---

var (
	qwenFuncRe  = regexp.MustCompile(`(?s)<function=([\w.\-]+)>(.*?)</function>`)
	qwenParamRe = regexp.MustCompile(`(?s)<parameter=([\w.\-]+)>(.*?)</parameter>`)
	// Dropped '<' variant: function=name>... (optionally after <tool_call>)
	droppedFuncRe = regexp.MustCompile(`(?s)(?:^|\n|>)\s*function=([\w.\-]+)>(.*?)</function>`)
)

func convertQwenXML(t string) ([]string, bool) {
	matches := qwenFuncRe.FindAllStringSubmatch(t, -1)
	if len(matches) == 0 {
		matches = droppedFuncRe.FindAllStringSubmatch(t, -1)
	}
	if len(matches) == 0 {
		return nil, false
	}
	var calls []string
	for _, m := range matches {
		var params []markupParam
		for _, pm := range qwenParamRe.FindAllStringSubmatch(m[2], -1) {
			params = append(params, markupParam{key: pm[1], value: pm[2]})
		}
		call, ok := buildMarkupCall(m[1], params)
		if !ok {
			return nil, false
		}
		calls = append(calls, call)
	}
	return calls, true
}

// --- Invoke dialects: DSML / SQML / MiniMax / Claude ---
// <｜DSML｜invoke name="x"><｜DSML｜parameter name="k" string="true">v</...>
// <invoke name="x"><parameter name="k">v</parameter></invoke>

var (
	invokeRe      = regexp.MustCompile(`(?s)<(?:｜(?:DSML|SQML)｜)?invoke\s+name="([^"]+)"\s*>(.*?)</(?:｜(?:DSML|SQML)｜)?invoke>`)
	invokeParamRe = regexp.MustCompile(`(?s)<(?:｜(?:DSML|SQML)｜)?parameter\s+name="([^"]+)"([^>]*)>(.*?)</(?:｜(?:DSML|SQML)｜)?parameter>`)
)

func convertInvoke(t string) ([]string, bool) {
	matches := invokeRe.FindAllStringSubmatch(t, -1)
	if len(matches) == 0 {
		return nil, false
	}
	var calls []string
	for _, m := range matches {
		var params []markupParam
		for _, pm := range invokeParamRe.FindAllStringSubmatch(m[2], -1) {
			params = append(params, markupParam{
				key:    pm[1],
				value:  pm[3],
				forceS: strings.Contains(pm[2], `string="true"`),
			})
		}
		call, ok := buildMarkupCall(m[1], params)
		if !ok {
			return nil, false
		}
		calls = append(calls, call)
	}
	return calls, true
}

// --- GLM: <tool_call>name<arg_key>k</arg_key><arg_value>v</arg_value> ---

var glmRe = regexp.MustCompile(`(?s)(?:<tool_call>\s*)?([\w.\-]+)\s*((?:<arg_key>.*?</arg_value>\s*)+)(?:</tool_call>)?`)
var glmPairRe = regexp.MustCompile(`(?s)<arg_key>(.*?)</arg_key>\s*<arg_value>(.*?)</arg_value>`)

func convertGLM(t string) ([]string, bool) {
	if !strings.Contains(t, "<arg_key>") {
		return nil, false
	}
	// Support several adjacent GLM calls.
	var calls []string
	rest := t
	for {
		loc := glmRe.FindStringSubmatchIndex(rest)
		if loc == nil {
			break
		}
		m := glmRe.FindStringSubmatch(rest)
		var params []markupParam
		for _, pm := range glmPairRe.FindAllStringSubmatch(m[2], -1) {
			params = append(params, markupParam{key: strings.TrimSpace(pm[1]), value: pm[2]})
		}
		call, ok := buildMarkupCall(m[1], params)
		if !ok {
			return nil, false
		}
		calls = append(calls, call)
		rest = rest[loc[1]:]
		if strings.TrimSpace(rest) == "" {
			break
		}
	}
	if len(calls) == 0 {
		return nil, false
	}
	return calls, true
}

// --- Gemma: <|tool_call>call:name{...}<tool_call|> / :name{...} / call:name(...) ---

var gemmaRe = regexp.MustCompile(`(?s)<\|tool_call>(?:call)?:?([\w.\-]+)(\{.*\}|\(.*\))<tool_call\|>`)
var bareKeyRe = regexp.MustCompile(`([{,]\s*)([A-Za-z_][\w\-]*)(\s*:)`)

func convertGemma(t string, acts *[]RepairAction) ([]string, bool) {
	matches := gemmaRe.FindAllStringSubmatch(t, -1)
	if len(matches) == 0 {
		return nil, false
	}
	var calls []string
	for _, m := range matches {
		name, body := m[1], strings.TrimSpace(m[2])
		if strings.HasPrefix(body, "(") {
			// Parenthesized form reuses the function-call converter.
			var tmp []RepairAction
			conv, ok := tryConvertFunctionCall(name+body, &tmp)
			if !ok {
				return nil, false
			}
			calls = append(calls, conv)
			continue
		}
		// Gemma string delimiter <|"|> and bare keys.
		args := strings.ReplaceAll(body, `<|"|>`, `"`)
		args = bareKeyRe.ReplaceAllString(args, `$1"$2"$3`)
		if !json.Valid([]byte(args)) {
			return nil, false
		}
		call := fmt.Sprintf(`{"name":%s,"arguments":%s}`, mustJSONString(name), args)
		if !json.Valid([]byte(call)) {
			return nil, false
		}
		calls = append(calls, call)
	}
	return calls, true
}

// --- Kimi: <|tool_call_begin|>functions.name:index<|tool_call_argument_begin|>{...}<|tool_call_end|> ---

var kimiRe = regexp.MustCompile(`(?s)<\|tool_call_begin\|>\s*(?:functions\.)?([\w.\-]+?)(?::\d+)?\s*<\|tool_call_argument_begin\|>(.*?)<\|tool_call_end\|>`)

func convertKimi(t string) ([]string, bool) {
	matches := kimiRe.FindAllStringSubmatch(t, -1)
	if len(matches) == 0 {
		return nil, false
	}
	var calls []string
	for _, m := range matches {
		args := strings.TrimSpace(m[2])
		if args == "" {
			args = "{}"
		}
		if !json.Valid([]byte(args)) {
			return nil, false
		}
		call := fmt.Sprintf(`{"name":%s,"arguments":%s}`, mustJSONString(m[1]), args)
		if !json.Valid([]byte(call)) {
			return nil, false
		}
		calls = append(calls, call)
	}
	return calls, true
}

// tryConvertMarkupToolCall converts a whole message that is one or more
// markup-dialect tool calls (optionally wrapped in tool_call/function_calls
// envelopes) into canonical JSON. It refuses when significant non-markup
// text remains, so ordinary prose mentioning tags is untouched.
func tryConvertMarkupToolCall(s string, acts *[]RepairAction) (string, bool) {
	t := strings.TrimSpace(s)
	if t == "" {
		return s, false
	}
	// Cheap gates before any regex work.
	hasMarker := strings.Contains(t, "<function=") || strings.Contains(t, "function=") ||
		strings.Contains(t, "invoke name=") || strings.Contains(t, "<arg_key>") ||
		strings.Contains(t, "<|tool_call>") || strings.Contains(t, "<|tool_call_begin|>")
	if !hasMarker {
		return s, false
	}

	converters := []struct {
		name string
		fn   func(string) ([]string, bool)
	}{
		{"kimi", convertKimi},
		{"gemma", func(x string) ([]string, bool) { return convertGemma(x, acts) }},
		{"invoke", convertInvoke},
		{"qwen-xml", convertQwenXML},
		{"glm", convertGLM},
	}
	for _, c := range converters {
		calls, ok := c.fn(t)
		if !ok || len(calls) == 0 {
			continue
		}
		out := joinMarkupCalls(calls)
		if !json.Valid([]byte(out)) {
			continue
		}
		addAct(acts, ActionConvertedFunctionCall,
			fmt.Sprintf("converted %d %s markup tool call(s) to JSON", len(calls), c.name), 0)
		return out, true
	}
	return s, false
}
