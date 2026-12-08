package typegen

import (
	"testing"

	"github.com/dave/jennifer/jen"
	"github.com/google/jsonschema-go/jsonschema"
)

func TestSchemaTypePanicsOnUnsupportedRef(t *testing.T) {
	assertPanics(t, func() {
		schemaType(nil, &jsonschema.Schema{Ref: "https://example.com/schema.json"}, false)
	})

	assertPanics(t, func() {
		schemaType(map[string]*jsonschema.Schema{}, &jsonschema.Schema{Ref: "#/$defs/Missing"}, false)
	})
}

func TestSchemaTypePanicsOnUnsupportedPrimitive(t *testing.T) {
	assertPanics(t, func() {
		schemaType(nil, &jsonschema.Schema{Type: "unknown"}, false)
	})

	assertPanics(t, func() {
		schemaType(nil, &jsonschema.Schema{Type: "integer", Format: "uint8"}, false)
	})

	assertPanics(t, func() {
		schemaType(nil, &jsonschema.Schema{Type: "number", Format: "float"}, false)
	})
}

func TestNewDeserializeFieldPanicsOnMalformedSkipInvalidItems(t *testing.T) {
	assertPanics(t, func() {
		newDeserializeField(nil, "value", &jsonschema.Schema{
			Type:  "string",
			Extra: map[string]any{"x-deserialize-skip-invalid-items": true},
		}, jen.String(), "string")
	})

	assertPanics(t, func() {
		newDeserializeField(nil, "values", &jsonschema.Schema{
			Type:  "array",
			Extra: map[string]any{"x-deserialize-skip-invalid-items": true},
		}, jen.Index().String(), "[]string")
	})
}

func assertPanics(t *testing.T, f func()) {
	t.Helper()
	defer func() {
		if recover() == nil {
			t.Fatal("expected panic")
		}
	}()
	f()
}

func TestConditionalsAcceptOnlySenderRules(t *testing.T) {
	defs := map[string]*jsonschema.Schema{"Id": {Type: "string"}}
	optionalID := func() *jsonschema.Schema {
		return &jsonschema.Schema{AnyOf: []*jsonschema.Schema{{Ref: "#/$defs/Id"}, {Type: "null"}}}
	}
	whenSet := func(name, typ string) *jsonschema.Schema {
		return &jsonschema.Schema{Required: []string{name}, Properties: map[string]*jsonschema.Schema{name: {Type: typ}}}
	}
	message := func() *jsonschema.Schema {
		return &jsonschema.Schema{
			Type:       "object",
			Properties: map[string]*jsonschema.Schema{"method": {Type: "string"}, "sessionId": optionalID(), "toolCallId": optionalID()},
			Required:   []string{"method"},
			If:         whenSet("toolCallId", "string"),
			Then:       whenSet("sessionId", "string"),
		}
	}

	// mcp/message's shape: toolCallId requires sessionId.
	checkConditionals(defs, "Message", message())

	for name, mutate := range map[string]func(*jsonschema.Schema){
		"else":              func(s *jsonschema.Schema) { s.Else = whenSet("method", "string") },
		"required property": func(s *jsonschema.Schema) { s.Then = whenSet("method", "string") },
		"other type":        func(s *jsonschema.Schema) { s.If = whenSet("toolCallId", "integer") },
		"value constraint":  func(s *jsonschema.Schema) { s.If.Properties["toolCallId"].Pattern = "^call_" },
		"nested":            func(s *jsonschema.Schema) { s.Properties["sessionId"].AnyOf[0] = message() },
		"dependency":        func(s *jsonschema.Schema) { s.DependentRequired = map[string][]string{"toolCallId": {"sessionId"}} },
	} {
		s := message()
		mutate(s)
		t.Run(name, func(t *testing.T) {
			assertPanics(t, func() { checkConditionals(defs, "Message", s) })
		})
	}
}
