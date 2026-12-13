package stack

import (
	"encoding/json"
	"os"
	"reflect"
	"sort"
	"strings"
	"testing"
)

// TestSchemaMatchesStructs keeps schema.json and the Go types in step: every
// object in the schema must list exactly the JSON fields of its struct.
func TestSchemaMatchesStructs(t *testing.T) {
	var schema map[string]any
	if err := json.Unmarshal(Schema, &schema); err != nil {
		t.Fatalf("schema.json is not valid JSON: %v", err)
	}
	props := func(node map[string]any) map[string]any {
		return node["properties"].(map[string]any)
	}
	item := func(node map[string]any, field string) map[string]any {
		return props(node)[field].(map[string]any)["items"].(map[string]any)
	}
	root := schema
	cases := []struct {
		name string
		node map[string]any
		typ  reflect.Type
	}{
		{"stack", root, reflect.TypeOf(Stack{})},
		{"metadata", props(root)["metadata"].(map[string]any), reflect.TypeOf(Metadata{})},
		{"cluster", props(root)["cluster"].(map[string]any), reflect.TypeOf(Cluster{})},
		{"repository", item(root, "repositories"), reflect.TypeOf(Repository{})},
		{"release", item(root, "releases"), reflect.TypeOf(Release{})},
		{"set", item(item(root, "releases"), "set"), reflect.TypeOf(Set{})},
	}
	for _, c := range cases {
		var want, got []string
		for i := 0; i < c.typ.NumField(); i++ {
			name := strings.Split(c.typ.Field(i).Tag.Get("json"), ",")[0]
			if name != "" && name != "-" {
				want = append(want, name)
			}
		}
		for k := range props(c.node) {
			got = append(got, k)
		}
		sort.Strings(want)
		sort.Strings(got)
		if strings.Join(want, ",") != strings.Join(got, ",") {
			t.Errorf("%s: schema fields %v, struct fields %v", c.name, got, want)
		}
		if c.node["additionalProperties"] != false {
			t.Errorf("%s: schema must set additionalProperties: false", c.name)
		}
	}
}

func TestExampleSchemaCopyIsCurrent(t *testing.T) {
	data, err := os.ReadFile("../../examples/stack.schema.json")
	if err != nil || string(data) != string(Schema) {
		t.Error("examples/stack.schema.json differs from internal/stack/schema.json: copy it again")
	}
}

func TestExampleStackParses(t *testing.T) {
	s, err := Load("../../examples/stack.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Releases) == 0 || s.Cluster == nil {
		t.Errorf("example = %+v", s)
	}
	data, _ := os.ReadFile("../../examples/stack.yaml")
	if !strings.Contains(string(data), "yaml-language-server: $schema=") {
		t.Error("the example should reference the schema")
	}
}

func TestInClusterExampleIsAllowed(t *testing.T) {
	data, err := os.ReadFile("../../examples/in-cluster.yaml")
	if err != nil {
		t.Fatal(err)
	}
	s, err := Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ValidateInCluster("k8smatic"); err != nil {
		t.Error(err)
	}
	if s.Cluster != nil || len(s.Releases) == 0 {
		t.Errorf("example = %+v", s)
	}
}

// TestStackDocsCoverTheSchema keeps docs/stack-file.md in step with the
// schema: every property is documented.
func TestStackDocsCoverTheSchema(t *testing.T) {
	doc, err := os.ReadFile("../../docs/stack-file.md")
	if err != nil {
		t.Fatal(err)
	}
	var schema any
	if err := json.Unmarshal(Schema, &schema); err != nil {
		t.Fatal(err)
	}
	var walk func(v any)
	walk = func(v any) {
		switch v := v.(type) {
		case map[string]any:
			if props, ok := v["properties"].(map[string]any); ok {
				for name := range props {
					if !strings.Contains(string(doc), "`"+name+"`") && !strings.Contains(string(doc), "."+name+"`") {
						t.Errorf("docs/stack-file.md does not document %q", name)
					}
				}
			}
			for _, child := range v {
				walk(child)
			}
		case []any:
			for _, child := range v {
				walk(child)
			}
		}
	}
	walk(schema)
}
