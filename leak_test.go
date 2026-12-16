package outfix

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestDetectToolCallLeakDialects(t *testing.T) {
	cases := []struct {
		name    string
		content string
		dialect string
		fn      string
		args    string
	}{
		{"qwen", "<tool_call>\n<function=get_weather>\n<parameter=city>Jakarta</parameter>\n<parameter=days>3</parameter>\n</function>\n</tool_call>", "qwen-xml", "get_weather", `{"city":"Jakarta","days":3}`},
		{"dsml", "<｜DSML｜function_calls><｜DSML｜invoke name=\"get_weather\"><｜DSML｜parameter name=\"city\" string=\"true\">Jakarta</｜DSML｜parameter></｜DSML｜invoke></｜DSML｜function_calls>", "dsml", "get_weather", `{"city":"Jakarta"}`},
		{"sqml", "<SQML><invoke name=\"get_weather\"><parameter name=\"city\">Jakarta</parameter></invoke></SQML>", "sqml", "get_weather", `{"city":"Jakarta"}`},
		{"sqlm", "<SQLM><function=get_weather><parameter=city>Jakarta</parameter></function></SQLM>", "sqlm", "get_weather", `{"city":"Jakarta"}`},
		{"invoke", "<function_calls><invoke name=\"get_weather\"><parameter name=\"city\">Jakarta</parameter></invoke></function_calls>", "invoke", "get_weather", `{"city":"Jakarta"}`},
		{"glm", "<tool_call>get_weather<arg_key>city</arg_key><arg_value>Jakarta</arg_value></tool_call>", "glm", "get_weather", `{"city":"Jakarta"}`},
		{"gemma", `<|tool_call>call:get_weather{city:<|"|>Jakarta<|"|>,days:3}<tool_call|>`, "gemma", "get_weather", `{"city":"Jakarta","days":3}`},
		{"kimi", `<|tool_calls_section_begin|><|tool_call_begin|>functions.get_weather:0<|tool_call_argument_begin|>{"city":"Jakarta"}<|tool_call_end|><|tool_calls_section_end|>`, "kimi", "get_weather", `{"city":"Jakarta"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rep, ok := DetectToolCallLeak(tc.content, false, "stop")
			if !ok {
				t.Fatalf("leak not detected")
			}
			if rep.Dialect != tc.dialect {
				t.Fatalf("dialect=%q want %q", rep.Dialect, tc.dialect)
			}
			if len(rep.Calls) != 1 || rep.Calls[0].Name != tc.fn {
				t.Fatalf("calls=%+v", rep.Calls)
			}
			var got, want any
			if json.Unmarshal(rep.Calls[0].Arguments, &got) != nil ||
				json.Unmarshal([]byte(tc.args), &want) != nil {
				t.Fatalf("args not JSON: %s", rep.Calls[0].Arguments)
			}
			if rep.Calls[0].ArgumentsString() == "" {
				t.Fatal("empty ArgumentsString")
			}
			var err error = rep
			if !strings.Contains(err.Error(), "leaked") || !strings.Contains(err.Error(), tc.fn) {
				t.Fatalf("error string unclear: %v", err)
			}
			if rep.RemainingText != "" {
				t.Fatalf("remaining=%q want empty", rep.RemainingText)
			}
		})
	}
}

func TestDetectToolCallLeakProseAround(t *testing.T) {
	content := "I'll check the weather for you.\n<tool_call><function=get_weather><parameter=city>Jakarta</parameter></function></tool_call>"
	rep, ok := DetectToolCallLeak(content, false, "stop")
	if !ok {
		t.Fatal("leak with short prose not detected")
	}
	if rep.RemainingText != "I'll check the weather for you." {
		t.Fatalf("remaining=%q", rep.RemainingText)
	}
}

func TestDetectToolCallLeakMultiple(t *testing.T) {
	content := "<function=a><parameter=x>1</parameter></function>\n<function=b><parameter=y>two</parameter></function>"
	rep, ok := DetectToolCallLeak(content, false, "stop")
	if !ok || len(rep.Calls) != 2 || rep.Calls[1].Name != "b" {
		t.Fatalf("rep=%+v ok=%v", rep, ok)
	}
}

func TestDetectToolCallLeakNegatives(t *testing.T) {
	markup := "<tool_call><function=get_weather><parameter=city>Jakarta</parameter></function></tool_call>"
	cases := []struct {
		name         string
		content      string
		hasToolCalls bool
	}{
		{"already tool_calls", markup, true},
		{"plain prose", "The weather in Jakarta is sunny today.", false},
		{"prose mentions tags", "We discussed invoke name attributes and arg_key tags in prose.", false},
		{"code fence quote", "Here is the format:\n```\n" + markup + "\n```", false},
		{"explanatory", "For example, a call looks like this: " + markup, false},
		{"long prose", strings.Repeat("This is a long explanation of the protocol. ", 10) + markup, false},
		{"empty", "", false},
		{"dropped lt bare prose", "function=get_weather><parameter=city>Jakarta</parameter></function> is the shape", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if rep, ok := DetectToolCallLeak(tc.content, tc.hasToolCalls, "stop"); ok {
				t.Fatalf("false positive: %v", rep)
			}
		})
	}
}

func TestToolCallLeakReportIsError(t *testing.T) {
	rep, ok := DetectToolCallLeak("<SQML><invoke name=\"run\"><parameter name=\"cmd\">ls</parameter></invoke></SQML>", false, "stop")
	if !ok {
		t.Fatal("not detected")
	}
	var target *ToolCallLeakReport
	if !errors.As(rep, &target) || target.Dialect != "sqml" {
		t.Fatalf("errors.As failed: %v", rep)
	}
}
