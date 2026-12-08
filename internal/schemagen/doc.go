// Package schemagen generates ACP protocol types and JSON-RPC glue from the ACP
// JSON Schema.
//
// This package is intentionally not a general-purpose JSON Schema code generator.
// It is built around the shape of internal/schemagen/schema.json, which mirrors
// acp/schema.json. Unsupported schema forms should fail loudly rather than
// producing approximate Go code.
//
// # Schema structure
//
// The schema has two layers:
//
//   - Concrete protocol definitions under $defs. These become Go types when
//     they are reachable from generated ACP agent/client payloads and are not
//     skipped by schema policy. When they include x-method and x-side, they
//     define RPC payloads.
//   - JSON-RPC envelope definitions under $defs, such as ClientRequest,
//     ClientResponse, ClientNotification, AgentRequest, AgentResponse, and
//     AgentNotification. These describe which concrete payloads can appear in
//     request, response, and notification envelopes, and provide RPC method
//     documentation.
//
// The top-level schema has title, $schema, and anyOf entries for each message
// family: Agent, Client, ProtocolLevel, and Proxy. The Agent and Client titles
// describe the side that sends the JSON-RPC envelope, not the side that
// implements a method. Proxy messages travel in both directions between a
// conductor and its proxies.
//
// # RPC direction
//
// Concrete request, response, and notification payload definitions use x-method
// and x-side:
//
//   - x-method is the JSON-RPC method name, such as "session/new".
//   - x-side "agent" means the agent implements the method. A client sends the
//     request or notification to the agent.
//   - x-side "client" means the client implements the method. An agent sends the
//     request or notification to the client.
//   - x-side "both" means both sides implement the same method shape.
//   - x-side "protocol" is for protocol-level messages such as
//     "$/cancel_request". These messages do not generate RPC constants,
//     outbound helpers, handler interfaces, dispatch cases, or protocol-only
//     payload types.
//   - x-side "proxy" is for Proxy Chains methods. A conductor is a client and a
//     proxy is an agent, so both sides handle "proxy/successor", while only the
//     agent side handles "proxy/initialize".
//
// The schema states only some of these directions, so rpcgen.sides records the
// endpoints that handle each x-side. Generation panics on an x-side missing
// from that table; add an entry when upstream introduces a new side.
//
// A request/response method is represented by two concrete definitions with the
// same x-method and x-side: one *Request and one *Response. A notification is
// represented by one concrete *Notification definition with x-method and x-side.
// The same x-method can have both a request/response form and a notification
// form; generated dispatch must distinguish those by whether the JSON-RPC
// request has an ID.
//
// # RPC names
//
// Go names come from the wire method: "session/prompt" generates the constant
// MethodSessionPrompt, the SessionPrompt method on the sending connection, and
// the one-method SessionPromptHandler interface. When a method has both forms,
// the notification name adds a Notification suffix. Every name is a method on
// a connection type and on handlers that implement several interfaces, so
// generation panics if two operations, or an operation and a schema type,
// produce the same identifier.
//
// # Method descriptions
//
// Do not use the concrete request or response type description as the RPC method
// description. Concrete $defs descriptions are type comments only.
//
// RPC method descriptions live on the JSON-RPC envelope union branches that
// reference concrete payload definitions, such as
// $defs.ClientRequest.properties.params.anyOf[0].anyOf[i].description, where
// anyOf[i].allOf[0].$ref references the concrete *Request def. The generator
// reads every envelope definition with a params union, including ProxyRequest
// and ProxyNotification, and matches branches by their allOf $ref rather than
// by a fixed branch index.
//
// Response descriptions remain on the generated response type comments; they
// should not be repeated on the generated RPC method comments.
//
// # Type generation
//
// All concrete definitions referenced by generated payload types must be emitted
// or intentionally mapped to a known existing Go type. Do not drop nested $defs
// references such as SessionId just because they are reached through allOf or
// a property reference.
//
// The schema forms currently expected by the first implementation are:
//
//   - type "object" with properties and required.
//   - primitive types string, integer, number, boolean, object, and null.
//   - type arrays for nullable values, especially ["object", "null"] for
//     _meta-like extension maps.
//   - array items with a single item schema.
//   - $ref to #/$defs/Name.
//   - allOf with exactly one entry, used as a wrapped $ref.
//   - anyOf for JSON-RPC envelope unions and simple nullable fields.
//   - oneOf for tagged object unions that can be flattened into one Go struct.
//   - not on a fallback union branch, excluding the tags its siblings own.
//     Decoders already route those tags to the siblings.
//   - if/then on an object definition that only says "when optional property
//     A is set, optional properties B... must be set too". Upstream does not
//     enforce these sender rules when decoding, so generated decoders accept
//     payloads that break them. Generation panics on any other if/then/else or
//     dependentRequired/dependentSchemas (typegen/conditions.go).
//
// Value constraints such as minimum, minLength, and minItems are not enforced.
//
// Object field names are derived from JSON property names. JSON tags should omit
// optional fields and keep required fields non-omitempty. The _meta property maps
// to Meta and should use omitzero to match the existing ACP package style.
// Unstructured numbers should decode as json.Number, including Meta, maps,
// slices, and any-valued fields. Generated decoders must preserve this behavior
// through nested decoding and tolerant fallback paths. Concrete numeric fields
// retain their schema-defined types. Named interfaces cannot have methods, so
// SDK decoding must also use the number-preserving helper for those responses.
// JSON Schema integer formats should map to the corresponding Go integer widths:
// int32, int64, uint16, uint32, and uint64. Unformatted integers remain int64.
// Required slice fields need custom MarshalJSON methods that encode nil slices
// as empty JSON arrays, matching the hand-written behavior in acp/protocol_json.go.
// Fields marked x-deserialize-default-on-error should get custom UnmarshalJSON
// handling that leaves the field at its Go zero value when only that field fails
// to decode. For closed string enum fields, unknown enum strings should count as
// field decode failures so schema-marked tolerant enum fields actually default.
// Array fields also marked x-deserialize-skip-invalid-items should
// decode each item independently and keep the valid items while preserving normal
// errors for unmarked fields. Nullable arrays should get the same item-level
// filtering while preserving JSON null as a nil pointer. Nullable typed maps
// should also preserve nullability with a pointer, while arbitrary extension maps
// remain value maps to preserve the existing extension-map contract.
//
// # Union generation
//
// Go has no native sum types, so the generator uses different strategies for
// different schema union shapes.
//
// Tagged object unions should be generated as a single flattened struct rather
// than as wrapper structs with one pointer field per variant. For a oneOf/anyOf
// where each variant is an object with the same string const discriminator
// property, generate:
//
//   - one struct named after the union definition;
//   - one discriminator field on that struct;
//   - one named discriminator type plus constants for each const value;
//   - all fields from all variants on the same struct;
//   - constructor helpers for each variant that set the discriminator and the
//     required fields for that variant.
//
// Fields shared by multiple flattened variants should use the narrowest common Go
// shape that preserves the wire schema. If one variant uses `T` and another uses
// nullable `T`, generate `*T`; reserve `any` for genuinely incompatible field
// kinds.
//
// A flattened variant that references another schema via allOf should include
// that referenced schema's own nested union branch fields. For example, if an
// outer tagged request has a form variant that references a form mode, and that
// form mode can be either session-scoped or request-scoped, the outer request
// type still needs sessionId, toolCallId, and requestId fields. Only fields
// required by every nested branch should be treated as constructor-required for
// the outer variant.
//
// A partially tagged union with a default variant, such as AuthMethod, uses the
// same flattened strategy. Variants with const discriminator values get
// discriminator constants. The default variant gets a constructor that leaves the
// discriminator unset when the schema says the missing discriminator selects that
// variant. Required slice fields on that default variant still need the same
// nil-as-empty-array marshal handling as const-tagged variants.
//
// Untagged flattened unions can also have variant-required fields. Without a
// discriminator, the marshaler cannot infer a variant from a zero scalar or a
// nil slice alone. Branch-specific required scalar/object fields should use
// pointer fields so constructors can record presence while still accepting value
// parameters. Required slice fields keep value-slice fields, but constructors
// for those variants should normalize nil required-slice arguments to empty
// slices. The union MarshalJSON method should then preserve non-nil empty slices
// by overlaying pointer fields, avoiding omitempty dropping a selected empty
// array.
//
// Primitive const unions with a single scalar kind and an open fallback branch,
// such as LlmProtocol or ErrorCode, should be represented as named primitive
// types with constants for the known values. Primitive or mixed scalar unions
// that have no object shape and no useful const set, such as RequestId or
// ElicitationContentValue, should be represented as json.RawMessage aliases.
// They are intentionally preserved as raw JSON instead of forcing an awkward
// public wrapper type.
//
// Untagged array unions, such as a value that can be []Option or []Group, should
// use a wrapper type with one pointer field per variant and custom MarshalJSON
// and UnmarshalJSON methods. The unmarshal method should probe the JSON shape to
// choose the correct variant, following the hand-written style used by
// SessionConfigSelectOptions.
//
// Flattened tagged unions do not need custom unmarshal logic solely to select
// variants. Encoding/json can unmarshal the flattened struct directly, and
// callers should use the generated constructors to set the discriminator.
// Marshal helpers are still needed when branch-required fields would otherwise
// be optional on the flattened struct, so zero values for the selected variant
// remain present on the wire. Custom JSON helpers are also needed for unrelated
// rules such as required nil slices that must encode as empty arrays.
//
// # Generated files
//
// Generate should produce separate files for stable concerns:
//
//   - types_gen.go: generated Go types for concrete schema definitions,
//     including type-adjacent JSON helpers such as required-slice MarshalJSON
//     methods.
//   - agent_gen.go: constants, handler interfaces, AgentConnection outbound
//     helpers, and agent-side request dispatch.
//   - client_gen.go: client handler interfaces, Client outbound helpers, and
//     client-side request dispatch.
//
// Constants for JSON-RPC method names should be generated once per method name
// and shared by agent and client glue.
//
// # Dispatch generation
//
// Agent and client request dispatch should follow the hand-written dispatch
// shape in acp/agent.go and acp/client.go:
//
//   - Call jsonrpc2.Async(ctx) at the top of the handler.
//   - Switch on req.Method before asserting optional handler interfaces.
//   - In each case, assert only the handler interface needed for that method,
//     then decode params, then invoke the method.
//   - Return rpcResult for request/response methods.
//   - Return nil plus the handler error for notifications.
//   - When one method name has both a request/response form and a notification
//     form, emit one switch case and branch on req.IsCall() before decoding
//     params.
//   - Delegate the default case to handleExtension, which routes custom methods
//     and rejects unknown standard methods. Nil handlers are handled there and
//     by the optional interface assertions in each standard method case.
//
// Handler assertions must stay inside each switch case. Do not assert a group
// handler before the switch, even when a fixture currently has only one group;
// real schemas contain multiple optional handler interfaces, and a pre-switch
// assertion would reject valid methods implemented by another interface.
//
// # Testdata authoring
//
// Each fixture directory under testdata should contain one schema.json input and
// zero or more expected output files using the .testdata suffix. The test strips
// .testdata from expected filenames before comparing with Generate output. For
// example, agent_gen.go.testdata expects a generated file named agent_gen.go.
// A fixture with no .testdata files asserts that Generate returns no files.
//
// Fixture schemas should be small but structurally faithful to acp/schema.json:
//
//   - Include top-level $schema, title, and Agent/Client/ProtocolLevel anyOf
//     structure.
//   - Include ClientRequest, ClientResponse, ClientNotification, AgentRequest,
//     AgentResponse, and AgentNotification envelope defs when testing RPC glue.
//   - Put x-method and x-side on concrete request, response, and notification
//     payload defs.
//   - Put RPC method descriptions on envelope union branches, and type
//     descriptions on concrete $defs.
//   - Include nested $defs references such as SessionId to prove referenced
//     definitions are generated.
//   - Keep payload fields simple in early fixtures so failures isolate schema
//     traversal and RPC generation before covering complex JSON Schema features.
//
// # Current fixtures
//
// Existing fixture directories cover:
//
//   - testdata/a: a compact ACP-shaped schema with agent and client request,
//     response, and notification payloads; nested $defs references; property
//     allOf $ref wrappers; shared type generation; and distinct type
//     descriptions versus RPC method descriptions.
//   - testdata/same_group: multiple request/response methods in the same
//     method group for both agent-implemented and client-implemented methods.
//     This verifies grouped handler generation, grouped outbound helpers,
//     response-result allOf $ref wrappers, and switch ordering within one group.
//   - testdata/multiple_groups: request/response methods spread across multiple
//     method groups for both sides. This verifies distinct handler interface
//     names and per-method handler assertions in dispatch code.
//   - testdata/enums: named string enums from the enum keyword and named scalar
//     enums from oneOf const values, including enum fields inside object types.
//   - testdata/collections: arrays of primitives, arrays of refs,
//     additionalProperties maps for primitive/ref/arbitrary values, and raw
//     arbitrary JSON values.
//   - testdata/field_shapes: required fields, optional fields, nullable fields,
//     defaults, and required slice fields that need nil-as-empty-array marshal
//     methods.
//   - testdata/unions: tagged oneOf object unions generated as one flattened
//     struct with a discriminator field, discriminator constants, and variant
//     constructor helpers.
//   - testdata/hard_unions: partially tagged unions with default variants, raw
//     JSON aliases for non-object mixed unions, and wrapper types with custom
//     JSON for untagged array unions.
//   - testdata/array_union_ref_probe: untagged array unions use presence-based
//     probing when the grouped variant is identified by a required field whose
//     schema is a named/allOf reference, so empty string identifiers still select
//     the grouped shape.
//   - testdata/nullable_union_fields: flattened unions keep a precise pointer
//     field when the same JSON field is non-nullable in one variant and
//     nullable in another, instead of broadening to any.
//   - testdata/nullable_mixed_union_fields: flattened unions broaden shared
//     nullable fields to any when variants use incompatible non-null kinds.
//   - testdata/union_branch_meta: flattened unions treat _meta inherited from
//     variant refs as the SDK Meta type, not as a raw extension map.
//   - testdata/nested_union_ref_fields: flattened union variants that reference
//     schemas with their own nested union branches preserve the nested branch
//     fields on the outer flattened type.
//   - testdata/nullable_skip_invalid_items: nullable array fields marked with
//     x-deserialize-skip-invalid-items preserve valid items using pointer-to-slice
//     assignment instead of dropping the whole field on one invalid item.
//   - testdata/enum_default_on_error: closed string enum fields marked with
//     x-deserialize-default-on-error reject unknown enum strings and retain the
//     Go zero value instead of preserving unknown protocol values.
//   - testdata/fallback_union_slices: partially tagged flattened unions apply
//     required nil-slice marshal handling to a no-const default variant and emit
//     one grouped switch case for that fallback branch.
//   - testdata/open_discriminator_fallback: tagged unions with an open fallback
//     branch whose discriminator is a required string parameter generate a valid
//     constructor that assigns the discriminator field.
//   - testdata/discriminatorless_union_slices: untagged flattened unions preserve
//     constructor-selected empty required arrays instead of letting omitempty
//     drop those variant-defining fields.
//   - testdata/deserialize_extensions: x-deserialize-default-on-error and
//     x-deserialize-skip-invalid-items generate tolerant UnmarshalJSON methods
//     for object structs and flattened tagged unions.
//   - testdata/integer_formats: JSON Schema integer formats map to matching Go
//     integer widths, while unformatted integers continue to use int64.
//   - testdata/nullable_typed_maps: nullable object maps with typed
//     additionalProperties preserve nullability as *map[string]T, while arbitrary
//     extension maps continue to use map[string]any.
//   - testdata/protocol_side: x-side "protocol" notifications are skipped
//     entirely by ACP agent/client generation and produce no output files.
//   - testdata/multiline_comments: multiline Markdown descriptions generate
//     correctly formatted Go doc comments for types, method constants, and
//     handler methods.
//   - testdata/both_side: x-side "both" request/response methods that generate
//     handler interfaces and outbound helpers for both agent and client sides.
//   - testdata/method_overloads: one JSON-RPC method with both request/response
//     and notification payloads. This verifies one method constant, separate
//     call and notify helpers, and dispatch branching on req.IsCall().
//
// # Additional test cases to add
//
// Future fixtures should cover additional schema shapes as they are identified.
package schemagen
