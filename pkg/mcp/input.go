package mcp

import (
	"context"
	"fmt"
	"strings"
	"sync"

	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/signalbreak-labs/eidos/pkg/api"
	"github.com/signalbreak-labs/eidos/pkg/config"
	"github.com/signalbreak-labs/eidos/pkg/generator"
	"github.com/signalbreak-labs/eidos/pkg/pipeline"
)

// toolInput is the resolved input of a tool call. The spec is kept exactly as
// it was supplied and the config is parsed on its own, so a tool sees the same
// document as the CLI and diagnostics point at its real lines.
type toolInput struct {
	spec pipeline.Source
	// config is nil when none was supplied or it is invalid.
	config *config.Config
	// configErr says why a supplied config is invalid.
	configErr error
}

// loadToolInput resolves the spec and config arguments of a tool call. The
// error covers arguments that cannot be loaded; an invalid config is left for
// validate to report along with the spec's diagnostics.
func loadToolInput(ctx context.Context, req *sdkmcp.CallToolRequest, spec any, configRef string) (toolInput, error) {
	src, err := normalizeSpecSource(ctx, spec, rawArguments(req))
	if err != nil {
		return toolInput{}, err
	}
	in := toolInput{spec: src}
	configYAML, err := normalizeConfig(ctx, configRef)
	if err != nil {
		return toolInput{}, err
	}
	if strings.TrimSpace(configYAML) != "" {
		in.config, in.configErr = config.LoadBytes([]byte(configYAML))
	}
	return in, nil
}

// validate runs the pipeline on the input. The IR has the constructs that a
// generation run with the same config produces.
func (in toolInput) validate(ctx context.Context) api.ValidateResponse {
	resp := validateSpec(ctx, in.spec, in.config)
	fail := func(summary string, err error) {
		resp.Diagnostics = append(resp.Diagnostics, api.DiagnosticJSON{Severity: "error", Summary: summary, Detail: err.Error()})
		resp.Valid = false
	}
	if in.configErr != nil {
		fail("Invalid generator.yaml config", in.configErr)
	}
	if resp.IRPreview != nil {
		filtered, filterDiags, err := generator.FilterFromConfig(resp.IRPreview, in.config)
		if err != nil {
			fail("Invalid generator.yaml config", err)
		} else {
			resp.IRPreview = filtered
			resp.Diagnostics = append(resp.Diagnostics, apiDiags(filterDiags)...)
		}
	}
	return resp
}

// validateSpecFn is replaced by tests that make the pipeline panic. The mutex
// keeps that replacement from racing with a running handler.
var (
	validateSpecMu sync.RWMutex
	validateSpecFn = api.ValidateSpec
)

func validateSpec(ctx context.Context, src pipeline.Source, cfg *config.Config) api.ValidateResponse {
	validateSpecMu.RLock()
	fn := validateSpecFn
	validateSpecMu.RUnlock()
	return fn(ctx, src, cfg)
}

// pipelineSlot lets one tool call at a time run the pipeline. The SDK runs tool
// calls concurrently, but one run on a large spec can need over a gigabyte of
// memory, and two writes to the same directory must not overlap.
var pipelineSlot = make(chan struct{}, 1)

// acquirePipeline waits for the pipeline slot, or until ctx is canceled. The
// returned function releases the slot and may be called more than once.
func acquirePipeline(ctx context.Context) (release func(), err error) {
	select {
	case pipelineSlot <- struct{}{}:
		return sync.OnceFunc(func() { <-pipelineSlot }), nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// runTool runs the implementation of a tool and builds its result.
//
// run returns the structured output and whether the tool could not do what it
// was asked. That is different from a spec with errors, which is a normal
// result for a tool that reports on specs. A failure, an error and a panic all
// set isError on the result. An error or panic also replaces the output with
// errorResult, which has empty lists where the output schema requires lists.
// run must call release when it is done with the pipeline, unless it returns.
func runTool[T any](ctx context.Context, name string, errorResult func(error) T, run func(release func()) (out T, failed bool, err error)) (res *sdkmcp.CallToolResult, out T, err error) {
	defer recoverHandler(name, errorResult, &res, &out)

	release, err := acquirePipeline(ctx)
	failed := err != nil
	if err == nil {
		defer release()
		out, failed, err = run(release)
	}
	if err != nil {
		if ctx.Err() != nil {
			err = fmt.Errorf("request canceled: %w", err)
		}
		out, failed = errorResult(err), true
	}
	if res, err = marshalToolResult(out); err != nil {
		return nil, out, err
	}
	res.IsError = failed
	return res, out, nil
}
