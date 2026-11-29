package cli

import "github.com/isink17/codegraph/internal/parser"

// Keep the capability of the existing non-CGO adapters independent from the
// parser implementation selected by this build.
func noCGOCapabilities() map[string]parser.NoCGOCapability {
	return map[string]parser.NoCGOCapability{
		"cpp": {Parser: true}, "csharp": {Parser: true}, "go": {Parser: true, CallGraph: true},
		"hcl":  {Parser: true},
		"dart": {Parser: true},
		"lua":  {Parser: true},
		"java": {Parser: true}, "kotlin": {Parser: true}, "php": {Parser: true},
		"python": {Parser: true, CallGraph: true}, "ruby": {Parser: true},
		"rust": {Parser: true}, "scala": {Parser: true}, "swift": {Parser: true}, "typescript": {Parser: true},
		"solidity": {Parser: false, CallGraph: false},
		"svelte":   {Parser: false, CallGraph: false},
		"luau":     {Parser: false, CallGraph: false},
		"vue":      {Parser: false, CallGraph: false},
		"astro":    {Parser: false, CallGraph: false},
		"bash":     {Parser: false, CallGraph: false},
		"r":        {Parser: false, CallGraph: false},
		"objc":     {Parser: false, CallGraph: false},
		"pascal":   {Parser: false, CallGraph: false},
		"cobol":    {Parser: false, CallGraph: false},
		"cfml":     {Parser: false, CallGraph: false},
		"vbnet":    {Parser: false, CallGraph: false},
	}
}
