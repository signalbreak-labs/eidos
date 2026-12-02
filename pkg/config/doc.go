// Package config loads, validates, and emits generator.yaml configuration.
//
// Use Load or LoadBytes to parse a generator.yaml file, ApplyDefaults to fill
// in optional defaults, and Validate to check structural and value constraints.
// Validate returns an error for settings that cannot work, and adds a warning
// for settings that have no effect.
//
// Use WriteStarterGeneratorConfigBytes to write serialized generator.yaml bytes
// atomically; the content of a starter configuration comes from
// pipeline.GenerateStarterConfig.
package config
