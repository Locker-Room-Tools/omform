// Package docs exposes the published input contract to the MCP adapter.
package docs

import _ "embed"

//go:embed change-signature.schema.json
var ChangeSignature string
