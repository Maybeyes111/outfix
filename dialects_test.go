package outfix

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestMarkupDialects(t *testing.T) {
	cases := []struct {
		name  string
		input string
		want  string
	}{
		{
			"qwen xml in tool_call",
			"<tool_call>\n<function=get_weather>\n<parameter=city>\nJakarta\n</parameter>\n<parameter=days>\n3\n</parameter>\n</function>\n</tool_call>",
			`{"name":"get_weather","arguments":{"city":"Jakarta","days":3}}`,
		},
		{
			"qwen xml bare",
			"<function=get_weather><parameter=city>Jakarta</parameter><parameter=metric>true</parameter></function>",
			`{"name":"get_weather","arguments":{"city":"Jakarta","metric":true}}`,
		},
		{
			"dropped lt function",
			"<tool_call>function=get_weather><parameter=city>Jakarta</parameter></function></tool_call>",
			`{"name":"get_weather","arguments":{"city":"Jakarta"}}`,
		},
		{
			"dsml invoke",
			"<｜DSML｜function_calls>\n<｜DSML｜invoke name=\"get_weather\">\n<｜DSML｜parameter name=\"city\" string=\"true\">Jakarta</｜DSML｜parameter>\n<｜DSML｜parameter name=\"days\" string=\"false\">3</｜DSML｜parameter>\n</｜DSML｜invoke>\n</｜DSML｜function_calls>",
			`{"name":"get_weather","arguments":{"city":"Jakarta","days":3}}`,
		},
		{
			"sqml guessed invoke",
			"<｜SQML｜function_calls><｜SQML｜invoke name=\"get_weather\"><｜SQML｜parameter name=\"city\" string=\"true\">Jakarta</｜SQML｜parameter></｜SQML｜invoke></｜SQML｜function_calls>",
			`{"name":"get_weather","arguments":{"city":"Jakarta"}}`,
		},
		{
			"sqml plain wrapper invoke",
			"<SQML><invoke name=\"get_weather\"><parameter name=\"city\">Jakarta</parameter></invoke></SQML>",
			`{"name":"get_weather","arguments":{"city":"Jakarta"}}`,
		},
		{
			"sqlm plain wrapper function",
			"<SQLM><function=get_weather><parameter=city>Jakarta</parameter></function></SQLM>",
			`{"name":"get_weather","arguments":{"city":"Jakarta"}}`,
		},
		{
			"minimax invoke",
			"<tool_call><invoke name=\"get_weather\"><parameter name=\"city\">Jakarta</parameter><parameter name=\"days\">3</parameter></invoke></tool_call>",
			`{"name":"get_weather","arguments":{"city":"Jakarta","days":3}}`,
		},
		{
			"claude function_calls invoke",
			"<function_calls><invoke name=\"get_weather\"><parameter name=\"city\">Jakarta</parameter></invoke></function_calls>",
			`{"name":"get_weather","arguments":{"city":"Jakarta"}}`,
		},
		{
			"glm arg pairs",
			"<tool_call>get_weather<arg_key>city</arg_key><arg_value>Jakarta</arg_value><arg_key>days</arg_key><arg_value>3</arg_value></tool_call>",
			`{"name":"get_weather","arguments":{"city":"Jakarta","days":3}}`,
		},
		{
			"gemma call brace",
			`<|tool_call>call:get_weather{city:<|"|>Jakarta<|"|>,days:3}<tool_call|>`,
			`{"name":"get_weather","arguments":{"city":"Jakarta","days":3}}`,
		},
		{
			"gemma colon json",
			`<|tool_call>:get_weather{"city":"Jakarta"}<tool_call|>`,
			`{"name":"get_weather","arguments":{"city":"Jakarta"}}`,
		},
		{
			"gemma parenthesized",
			`<|tool_call>call:get_weather(city="Jakarta", days=3)<tool_call|>`,
			`{"name":"get_weather","arguments":{"city":"Jakarta","days":3}}`,
		},
		{
			"kimi section",
			`<|tool_calls_section_begin|><|tool_call_begin|>functions.get_weather:0<|tool_call_argument_begin|>{"city":"Jakarta","days":3}<|tool_call_end|><|tool_calls_section_end|>`,
			`{"name":"get_weather","arguments":{"city":"Jakarta","days":3}}`,
		},
		{
			"two qwen calls array",
			"<function=a><parameter=x>1</parameter></function>\n<function=b><parameter=y>two words</parameter></function>",
			`[{"name":"a","arguments":{"x":1}},{"name":"b","arguments":{"y":"two words"}}]`,
		},
		{
			"nested json param",
			"<function=search><parameter=filter>{\"tags\":[\"a\",\"b\"]}</parameter></function>",
			`{"name":"search","arguments":{"filter":{"tags":["a","b"]}}}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := Fix(tc.input)
			if err != nil {
				t.Fatalf("Fix error: %v (out=%q)", err, out)
			}
			var got, want any
			if err := json.Unmarshal([]byte(out), &got); err != nil {
				t.Fatalf("output not JSON: %q", out)
			}
			if err := json.Unmarshal([]byte(tc.want), &want); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("got %s want %s", out, tc.want)
			}
		})
	}
}

func TestMarkupDialectNegative(t *testing.T) {
	// Ordinary prose mentioning tags must not be converted.
	in := "We discussed invoke name attributes and arg_key tags in prose."
	out, _ := Fix(in)
	if out == "" {
		t.Fatal("empty output")
	}
	var v any
	if json.Unmarshal([]byte(out), &v) == nil {
		if m, ok := v.(map[string]any); ok {
			if _, has := m["arguments"]; has {
				t.Fatalf("prose converted to tool call: %s", out)
			}
		}
	}
}
