package pilot

import (
	"fmt"
	"sync"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"go.yaml.in/yaml/v3"
)

// The catalog response uses the object, array and string subset of OpenAPI 3.0
// that JSON Schema understands. Use the same embedded contract for capture
// validation and replay.
var catalogResponseSchema = sync.OnceValues(func() (*jsonschema.Schema, error) {
	var doc map[string]any
	if err := yaml.Unmarshal(contractBytes, &doc); err != nil {
		return nil, err
	}
	var node any = doc
	for _, key := range []string{"paths", "/items", "get", "responses", "200", "content", "application/json", "schema"} {
		obj, ok := node.(map[string]any)
		if !ok || obj[key] == nil {
			return nil, fmt.Errorf("catalog contract missing %q", key)
		}
		node = obj[key]
	}
	compiler := jsonschema.NewCompiler()
	const resource = "urn:catalog:schema"
	if err := compiler.AddResource(resource, node); err != nil {
		return nil, err
	}
	return compiler.Compile(resource)
})
