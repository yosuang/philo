package api

import _ "embed"

//go:generate oapi-codegen -config oapi-codegen-protocol.yaml -o ../pkg/protocol/types.gen.go openapi.yaml
//go:generate oapi-codegen -config oapi-codegen.yaml -o ../internal/server/api.gen.go openapi.yaml

//go:embed openapi.yaml
var OpenAPISpec []byte
