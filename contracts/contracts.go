// Package contracts embeds the contracts: the HTTP API, which the application serves as it is,
// and the events between the modules.
package contracts

import "embed"

//go:embed openapi.yaml
var OpenAPI []byte

// PaymentsInternal is what the payments service answers the core. Nobody else sees it.
//
//go:embed payments-internal.yaml
var PaymentsInternal []byte

// Events holds one JSON Schema for each type of event, "events/<Type>.v<Version>.json".
//
//go:embed events/*.json
var Events embed.FS
