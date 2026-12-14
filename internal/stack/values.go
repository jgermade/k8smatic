package stack

import (
	"fmt"
	"os"
	"strings"

	"sigs.k8s.io/yaml"
)

// Values computes the values of a release: valuesFiles in order, then the
// inline values, then each set entry. Maps merge deeply; anything else is
// replaced. getenv is os.LookupEnv outside tests.
func (s *Stack) Values(r Release, getenv func(string) (string, bool)) (map[string]any, error) {
	out := map[string]any{}
	for _, f := range r.ValuesFiles {
		path, err := s.Path(f)
		if err != nil {
			return nil, err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("valuesFiles: %w", err)
		}
		var v map[string]any
		if err := yaml.Unmarshal(data, &v); err != nil {
			return nil, fmt.Errorf("valuesFiles %s: %w", f, err)
		}
		merge(out, v)
	}
	merge(out, deepCopy(r.Values))
	for _, set := range r.Set {
		var value any
		switch {
		case set.Env != "":
			v, ok := getenv(set.Env)
			if !ok {
				return nil, fmt.Errorf("set %s: environment variable %s is not set", set.Name, set.Env)
			}
			value = v
		case set.File != "":
			path, err := s.Path(set.File)
			if err != nil {
				return nil, err
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return nil, fmt.Errorf("set %s: %w", set.Name, err)
			}
			// A trailing newline is almost never part of a secret.
			value = strings.TrimSuffix(strings.TrimSuffix(string(data), "\n"), "\r")
		default:
			value = set.Value
		}
		if err := setPath(out, splitPath(set.Name), value); err != nil {
			return nil, fmt.Errorf("set %s: %w", set.Name, err)
		}
	}
	return out, nil
}

// merge copies src into dst, merging nested maps.
func merge(dst, src map[string]any) {
	for k, v := range src {
		if sm, ok := v.(map[string]any); ok {
			if dm, ok := dst[k].(map[string]any); ok {
				merge(dm, sm)
				continue
			}
		}
		dst[k] = v
	}
}

func deepCopy(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		if sub, ok := v.(map[string]any); ok {
			v = deepCopy(sub)
		}
		out[k] = v
	}
	return out
}

// splitPath splits "a.b\.c" into ["a", "b.c"].
func splitPath(p string) []string {
	var parts []string
	var cur strings.Builder
	for i := 0; i < len(p); i++ {
		switch {
		case p[i] == '\\' && i+1 < len(p) && p[i+1] == '.':
			cur.WriteByte('.')
			i++
		case p[i] == '.':
			parts = append(parts, cur.String())
			cur.Reset()
		default:
			cur.WriteByte(p[i])
		}
	}
	return append(parts, cur.String())
}

func setPath(m map[string]any, path []string, value any) error {
	for i, key := range path[:len(path)-1] {
		next, exists := m[key]
		if !exists {
			child := map[string]any{}
			m[key] = child
			m = child
			continue
		}
		child, ok := next.(map[string]any)
		if !ok {
			return fmt.Errorf("%s is not a map", strings.Join(path[:i+1], "."))
		}
		m = child
	}
	m[path[len(path)-1]] = value
	return nil
}
