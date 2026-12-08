package typegen

import (
	"fmt"
	"reflect"
	"slices"

	"github.com/google/jsonschema-go/jsonschema"
)

// checkConditionals panics on conditional keywords the generator does not
// model, so a new rule that would change decoding cannot be dropped silently.
//
// The one accepted form is a sender rule between optional fields of an object
// definition: "if property A is set, properties B... must be set too". Upstream
// publishes it in the schema without enforcing it when decoding (for example,
// mcp/message's toolCallId requires sessionId), so generated decoders accept
// such payloads and the field descriptions carry the rule.
func checkConditionals(defs map[string]*jsonschema.Schema, name string, schema *jsonschema.Schema) {
	if schema.If != nil || schema.Then != nil {
		checkSenderRule(defs, name, schema)
	}
	clone := *schema
	clone.If, clone.Then = nil, nil
	rejectConditionals(name, &clone)
}

func checkSenderRule(defs map[string]*jsonschema.Schema, name string, schema *jsonschema.Schema) {
	fail := func(reason string) {
		panic(fmt.Sprintf("%s: unsupported if/then: %s", name, reason))
	}
	if schema.If == nil || schema.Then == nil || schema.Else != nil {
		fail("only if with then and no else is supported")
	}
	if !isObjectSchema(schema) {
		fail("only object definitions can declare a sender rule")
	}
	if len(schema.If.Required) != 1 {
		fail("if must require exactly one property")
	}
	for _, part := range []string{"if", "then"} {
		cond := schema.If
		if part == "then" {
			cond = schema.Then
		}
		rest := *cond
		rest.Required, rest.Properties, rest.PropertyOrder = nil, nil, nil
		if !reflect.DeepEqual(rest, jsonschema.Schema{}) {
			fail(part + " may only list required properties and restate their types")
		}
		if len(cond.Required) == 0 {
			fail(part + " must require a property")
		}
		for prop := range cond.Properties {
			if !slices.Contains(cond.Required, prop) {
				fail(fmt.Sprintf("%s restates %q without requiring it", part, prop))
			}
		}
		for _, prop := range cond.Required {
			declared, restated := schema.Properties[prop], cond.Properties[prop]
			if declared == nil || restated == nil {
				fail(fmt.Sprintf("%s names undeclared property %q", part, prop))
			}
			if slices.Contains(schema.Required, prop) {
				fail(fmt.Sprintf("%s names required property %q", part, prop))
			}
			// A property that is "set" must have the declared type. Anything
			// narrower is a value constraint this form does not cover.
			only := jsonschema.Schema{Type: restated.Type}
			if restated.Type == "" || !reflect.DeepEqual(*restated, only) || schemaKind(defs, declared) != restated.Type {
				fail(fmt.Sprintf("%s must restate %q with its declared type", part, prop))
			}
		}
	}
}

func rejectConditionals(path string, schema *jsonschema.Schema) {
	if schema == nil {
		return
	}
	if schema.If != nil || schema.Then != nil || schema.Else != nil {
		panic(fmt.Sprintf("%s: unsupported if/then/else", path))
	}
	if len(schema.DependentRequired) > 0 || len(schema.DependentSchemas) > 0 || len(schema.DependencySchemas) > 0 || len(schema.DependencyStrings) > 0 {
		panic(fmt.Sprintf("%s: unsupported property dependencies", path))
	}
	for _, branches := range [][]*jsonschema.Schema{schema.AllOf, schema.AnyOf, schema.OneOf, schema.PrefixItems, schema.ItemsArray} {
		for i, branch := range branches {
			rejectConditionals(fmt.Sprintf("%s[%d]", path, i), branch)
		}
	}
	for _, prop := range sortedPropertyNames(schema.Properties) {
		rejectConditionals(path+"."+prop, schema.Properties[prop])
	}
	for _, child := range []*jsonschema.Schema{schema.Not, schema.Items, schema.AdditionalProperties, schema.UnevaluatedProperties} {
		rejectConditionals(path, child)
	}
}
