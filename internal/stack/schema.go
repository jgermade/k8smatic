package stack

import _ "embed"

// Schema is the JSON Schema of the stack file, for editor completion:
//
//	# yaml-language-server: $schema=<path or URL to the schema>
//
//go:embed schema.json
var Schema []byte
