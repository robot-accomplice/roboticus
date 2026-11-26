package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"
)

// indentedSchemaTool declares its schema the way most built-in tools do: an indented
// JSON literal. json.Marshal compacts a json.RawMessage, so the indentation never
// reaches the model.
type indentedSchemaTool struct{}

const indentedSchema = `{
	"type": "object",
	"properties": {
		"query": { "type": "string", "description": "text to find" }
	}
}`

func (indentedSchemaTool) Name() string        { return "indented" }
func (indentedSchemaTool) Description() string { return "stub" }
func (indentedSchemaTool) Risk() RiskLevel     { return RiskSafe }
func (indentedSchemaTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(indentedSchema)
}
func (indentedSchemaTool) Execute(context.Context, string, *Context) (*Result, error) {
	return &Result{Output: "ok"}, nil
}

// Every ToolDef the registry builds must carry the parameter schema as the wire carries
// it. The context budget, the footprint report and the surface digest all read
// Parameters. With the indented source bytes, the budget charged the loyd 16k EA route
// 211 tokens of whitespace the model never saw (4,295 -> 4,084), and memory yielded to
// cover them.
func TestToolDefs_CarryWireSchemaBytes(t *testing.T) {
	var want bytes.Buffer
	if err := json.Compact(&want, []byte(indentedSchema)); err != nil {
		t.Fatal(err)
	}
	reg := NewRegistry()
	reg.Register(indentedSchemaTool{})

	paths := map[string]json.RawMessage{
		"DefFor":         reg.DefFor("indented").Function.Parameters,
		"ToolDefs":       reg.ToolDefs()[0].Function.Parameters,
		"defsFromRanked": defsFromRanked(reg, []RankedTool{{Descriptor: &ToolDescriptor{Name: "indented"}}})[0].Function.Parameters,
	}
	for path, got := range paths {
		if !bytes.Equal(got, want.Bytes()) {
			t.Errorf("%s Parameters = %q, want the compact wire form %q", path, got, want.String())
		}
	}
}
