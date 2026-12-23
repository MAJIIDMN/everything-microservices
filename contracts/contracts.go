// Package contracts embeds the contract, so that the application serves exactly this file.
package contracts

import _ "embed"

//go:embed openapi.yaml
var OpenAPI []byte
