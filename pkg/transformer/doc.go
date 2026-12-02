// Package transformer turns the parser's version-agnostic model of an OpenAPI
// document into the parts of the ir.ProviderIR that the generator consumes.
//
// # Pipeline role
//
// pkg/pipeline runs the stages (parser → transformer → ir → generator) for
// every entry point. This package is the mechanics of the second one: it
// extracts operations, groups them into managed resources, converts schemas to
// Terraform types (with allOf flattening and polymorphism), and applies
// generator.yaml overrides to the constructs. pkg/pipeline decides what each
// operation becomes and puts the ProviderIR together.
//
// # Entry points
//
// These are the main functions that pkg/pipeline, pkg/generator and pkg/mcp
// call:
//
//   - OperationsFromSpecWithOptions — operation extraction from a spec.
//   - FilterSpecOperations / UnmatchedPatterns — include/exclude filtering.
//   - InferResourceCRUDWithDiagnostics / PathShape / SplitCRUD — CRUD groups.
//   - IsLifecycleSubpath / HasSecretOrExpiry / SingularName — signs that
//     pkg/pipeline sorts the other operations into constructs by.
//   - ManagedResourceSchemaWithDiagnostics / DataSourceSchema /
//     ListResourceConfigSchema — schemas of inferred constructs.
//   - PathBindings / SetPathBindings — attributes that fill path parameters.
//   - ApplyOperationShapes — what each request and response of a resource has.
//   - PlanConditionalRequests — ETag support of resources.
//   - DetectPagination / ResolvePagination — paging of lists.
//   - ObjectSchemaFromSpecWithDiagnostics /
//     ObjectSchemaFromOperationWithDiagnostics /
//     ResultSchemaFromResponseWithDiagnostics — schema conversion.
//   - ApplyOverridesWithDiagnostics and the *OverrideMatches functions —
//     generator.yaml overrides. DidYouMean suggests a name for one that
//     matches nothing.
//   - ApplyWriteOnlyAttributesWithDiagnostics / InferSensitiveAttributes —
//     spec-driven passes over the finished IR.
//   - MapSecuritySchemeToProviderConfig — security scheme → provider config.
//   - ApplyDynamicUnion — discriminated-union rendering for the generator.
//   - ToSnakeCase / NormalizeOperationID / SanitizeAttributeName — naming.
//   - RequestBodyKind — request media-type selection for wired CRUD bodies.
package transformer
