// Package contracts embeds the contracts: the HTTP API, which the application serves as it is,
// and the events between the modules.
package contracts

import "embed"

//go:embed openapi.yaml
var OpenAPI []byte

// Events holds one JSON Schema for each type of event, "events/<Type>.v<Version>.json".
//
//go:embed events/*.json
var Events embed.FS
