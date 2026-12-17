// Package gen holds the Go bindings generated from the API v1 contract,
// api/openapi.yaml, with the settings in api/codegen.yaml: the models, the
// strict handler interface and its net/http ServeMux server.
//
// Nothing here is edited by hand. Change the contract, then run
// go generate ./internal/httpapi/... in server/; CI regenerates and fails
// when the committed files differ (scripts/check-contract.sh).
package gen

//go:generate go tool oapi-codegen -config ../../../../api/codegen.yaml ../../../../api/openapi.yaml
//go:generate go run ../../tools/fixturereg -in api.gen.go -out fixtures_registry_test.go
