package service

import (
	"bytes"
	"errors"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const codexExecKey = "openai_codex_exec_scopes"

// The name alone is not a contract: an ordinary function called exec takes JSON.
// Snapshot the client declarations *before* any provider-specific lowering.
type codexExecScopes map[string]bool

func declaredCodexExec(body []byte) codexExecScopes {
	if !bytes.Contains(body, []byte(`"exec"`)) {
		return nil
	}
	scopes := codexExecScopes{}
	record := func(ns string, tool gjson.Result) {
		if tool.Get("name").String() != "exec" {
			return
		}
		format := tool.Get("format")
		custom := tool.Get("type").String() == "custom" && (!format.Exists() || format.Get("type").String() == "text")
		if previous, seen := scopes[ns]; seen {
			custom = custom && previous
		}
		scopes[ns] = custom
	}
	visit := func(tools gjson.Result) {
		if !tools.IsArray() {
			return
		}
		tools.ForEach(func(_, tool gjson.Result) bool {
			if tool.Get("type").String() == "namespace" {
				ns := tool.Get("name").String()
				if ns != "" {
					tool.Get("tools").ForEach(func(_, child gjson.Result) bool { record(ns, child); return true })
				}
			} else {
				record(tool.Get("namespace").String(), tool)
			}
			return true
		})
	}
	visit(gjson.GetBytes(body, "tools"))
	visit(gjson.GetBytes(body, "additional_tools"))
	if bytes.Contains(body, []byte(`"additional_tools"`)) {
		gjson.GetBytes(body, "input").ForEach(func(_, item gjson.Result) bool {
			if item.Get("type").String() == "additional_tools" {
				visit(item.Get("tools"))
			}
			return true
		})
	}
	for _, ok := range scopes {
		if ok {
			return scopes
		}
	}
	return nil
}

func codexExecForRequest(c *gin.Context) codexExecScopes {
	if c == nil {
		return nil
	}
	value, _ := c.Get(codexExecKey)
	scopes, _ := value.(codexExecScopes)
	return scopes
}

// Decode one unambiguous, single-field transport envelope. Do not strip
// arbitrary JSON, quoted scripts, code fences or a genuine function schema.
func unwrapCodexExec(value string) (string, bool) {
	raw := strings.TrimSpace(value)
	if !strings.HasPrefix(raw, "{") || !gjson.Valid(raw) {
		return value, false
	}
	var input gjson.Result
	fields := 0
	gjson.Parse(raw).ForEach(func(k, v gjson.Result) bool {
		fields++
		if k.Str == "input" {
			input = v
		}
		return fields < 2
	})
	if fields != 1 || input.Type != gjson.String || strings.TrimSpace(input.Str) == "" {
		return value, false
	}
	return input.Str, true
}

func (scopes codexExecScopes) matches(item gjson.Result) bool {
	return item.Get("name").String() == "exec" && scopes[item.Get("namespace").String()]
}

func (scopes codexExecScopes) fixItem(raw []byte, path string, item gjson.Result, added bool) []byte {
	if !scopes.matches(item) {
		return raw
	}
	switch item.Get("type").String() {
	case "custom_tool_call":
		if v, ok := unwrapCodexExec(item.Get("input").Str); ok {
			raw, _ = sjson.SetBytes(raw, path+".input", v)
		}
	case "function_call":
		args := item.Get("arguments").Str
		input, ok := unwrapCodexExec(args)
		if !ok && !(added && args == "") {
			return raw
		}
		raw, _ = sjson.SetBytes(raw, path+".type", "custom_tool_call")
		raw, _ = sjson.SetBytes(raw, path+".input", input)
		raw, _ = sjson.DeleteBytes(raw, path+".arguments")
		if id := item.Get("id").String(); strings.HasPrefix(id, "fc_") {
			raw, _ = sjson.SetBytes(raw, path+".id", "ctc_"+id[3:])
		}
	}
	return raw
}

func (scopes codexExecScopes) fixOutput(raw []byte, path string) []byte {
	if len(scopes) == 0 || !bytes.Contains(raw, []byte(`"exec"`)) {
		return raw
	}
	gjson.GetBytes(raw, path).ForEach(func(k, item gjson.Result) bool {
		raw = scopes.fixItem(raw, path+"."+strconv.Itoa(int(k.Int())), item, false)
		return true
	})
	return raw
}

// Delay only a possible exec wrapper. Never turn an ambiguous function call
// into custom JavaScript. Keep the original order, sequence numbers, SSE fields
// and per-output identity even when several calls are interleaved.
type codexExecFrame struct {
	payload []byte
	fields  []string
}

type codexExecCall struct {
	id, field string
	frames    []int
	text      strings.Builder
	full      string
}

type codexExecStream struct {
	scopes  codexExecScopes
	pending map[int64]*codexExecCall
	queue   []codexExecFrame
	size    int
}

func (x *codexExecStream) drain() []codexExecFrame {
	frames := x.queue
	x.queue, x.size = nil, 0
	clear(x.pending)
	return frames
}

// Rewrite only after validating the complete argument. Keeping a frame for
// every delta avoids reordering sequence numbers around parallel tools.
func (x *codexExecStream) finish(call *codexExecCall, value string) {
	if value == "" {
		value = call.full
	}
	if value == "" {
		value = call.text.String()
	}
	input, wrapped := unwrapCodexExec(value)
	if !wrapped {
		return
	}
	delta := input
	for _, pos := range call.frames {
		data := x.queue[pos].payload
		event := gjson.GetBytes(data, "type").String()
		switch event {
		case "response.output_item.added", "response.output_item.done":
			if event == "response.output_item.done" && gjson.GetBytes(data, "item."+call.field).Str == "" {
				data, _ = sjson.SetBytes(data, "item."+call.field, value)
			}
			data = x.scopes.fixItem(data, "item", gjson.GetBytes(data, "item"), event == "response.output_item.added")
		default:
			if strings.HasSuffix(event, ".delta") {
				data, _ = sjson.SetBytes(data, "type", "response.custom_tool_call_input.delta")
				data, _ = sjson.SetBytes(data, "delta", delta)
				delta = "" // the complete unwrapped text was emitted once
			} else {
				data, _ = sjson.SetBytes(data, "type", "response.custom_tool_call_input.done")
				data, _ = sjson.DeleteBytes(data, "arguments")
				data, _ = sjson.SetBytes(data, "input", input)
			}
			if id := gjson.GetBytes(data, "item_id").Str; call.field == "arguments" && strings.HasPrefix(id, "fc_") {
				data, _ = sjson.SetBytes(data, "item_id", "ctc_"+id[3:])
			}
		}
		x.queue[pos].payload = data
	}
}

func (x *codexExecStream) restore(data []byte, fields []string) ([]codexExecFrame, error) {
	event := gjson.GetBytes(data, "type").String()
	if event == "response.completed" || event == "response.done" || event == "response.incomplete" {
		data = x.scopes.fixOutput(data, "response.output")
	}
	// A tool declaration is common even on ordinary text-only turns.
	if len(x.pending) == 0 && event != "response.output_item.added" && event != "response.output_item.done" {
		return []codexExecFrame{{payload: data, fields: fields}}, nil
	}
	idx := gjson.GetBytes(data, "output_index").Int()
	item := gjson.GetBytes(data, "item")
	pos := len(x.queue)
	if event == "response.output_item.added" && x.scopes.matches(item) {
		field := ""
		switch item.Get("type").Str {
		case "custom_tool_call":
			field = "input"
		case "function_call":
			field = "arguments"
		}
		if field != "" {
			x.pending[idx] = &codexExecCall{id: item.Get("id").Str, field: field, frames: []int{pos}, full: item.Get(field).Str}
		}
	}
	if event == "response.output_item.done" && x.pending[idx] == nil {
		data = x.scopes.fixItem(data, "item", item, false)
	}
	frame := codexExecFrame{payload: data, fields: fields}
	if len(x.pending) == 0 {
		return []codexExecFrame{frame}, nil
	}
	x.size += len(data)
	for _, field := range fields {
		x.size += len(field)
	}
	if x.size > 8<<20 || len(x.queue) >= 65536 {
		return nil, errors.New("exec input exceeds buffer limit")
	}
	frame.fields = append([]string(nil), fields...)
	x.queue = append(x.queue, frame)
	if call := x.pending[idx]; call != nil {
		id := gjson.GetBytes(data, "item_id").Str
		if event == "response.output_item.done" {
			id = item.Get("id").Str
		}
		if id == "" || call.id == "" || id == call.id {
			switch event {
			case "response.function_call_arguments.delta", "response.custom_tool_call_input.delta":
				call.frames = append(call.frames, pos)
				call.text.WriteString(gjson.GetBytes(data, "delta").Str)
				// Ordinary raw JS can stream as soon as it is not a JSON object.
				if text := strings.TrimSpace(call.text.String()); text != "" && text[0] != '{' {
					delete(x.pending, idx)
				}
			case "response.function_call_arguments.done", "response.custom_tool_call_input.done":
				call.frames = append(call.frames, pos)
				call.full = gjson.GetBytes(data, call.field).Str
			case "response.output_item.done":
				if x.scopes.matches(item) {
					call.frames = append(call.frames, pos)
					x.finish(call, item.Get(call.field).Str)
				}
				delete(x.pending, idx)
			}
		}
	}
	if event == "response.completed" || event == "response.done" {
		for _, call := range x.pending {
			x.finish(call, "")
		}
	}
	if len(x.pending) == 0 || openAIStreamEventTypeIsTerminal(event) || string(data) == "[DONE]" {
		return x.drain(), nil
	}
	return nil, nil
}
