package k3s

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"sigs.k8s.io/yaml"
)

// AdoptedMarker is written into the config of a k3s that k8smatic adopted
// instead of installing: later runs keep the settings found there.
const AdoptedMarker = "# k8smatic: adopted from an existing k3s; the settings it had are kept."

// managedKeys are the config keys k8smatic writes itself; Adopt hands their
// values back separately instead of keeping them verbatim.
var managedKeys = map[string]bool{"write-kubeconfig-mode": true, "tls-san": true, "resolv-conf": true}

// Adopted is what an existing k3s was configured with.
type Adopted struct {
	// Kept are the settings k8smatic keeps verbatim (config file keys and
	// `k3s server` flags of the unit, flags winning for single values).
	Kept map[string]any
	// TLSSANs and ResolvConf are the existing values of the keys k8smatic
	// manages; init merges them with its own.
	TLSSANs    []string
	ResolvConf string
}

// Adopt reads the settings of a k3s that k8smatic did not install (or one
// it adopted before) from its config file and systemd unit.
func Adopt(config, unit string) (Adopted, error) {
	settings := map[string]any{}
	if strings.TrimSpace(config) != "" {
		if err := yaml.Unmarshal([]byte(config), &settings); err != nil {
			return Adopted{}, fmt.Errorf("parsing %s: %w", ConfigPath, err)
		}
		if settings == nil {
			settings = map[string]any{}
		}
	}
	flags, err := ServerFlags(unit)
	if err != nil {
		return Adopted{}, err
	}
	for k, v := range flags {
		old, ok := settings[k]
		_, oldList := old.([]any)
		_, newList := v.([]any)
		if ok && (oldList || newList) {
			settings[k] = union(old, v)
		} else {
			settings[k] = v // a command-line flag overrides the config file
		}
	}

	a := Adopted{Kept: map[string]any{}}
	for k, v := range settings {
		switch k {
		case "tls-san":
			for _, s := range list(v) {
				if str, ok := s.(string); ok {
					a.TLSSANs = append(a.TLSSANs, splitComma(str)...)
				}
			}
		case "resolv-conf":
			a.ResolvConf, _ = v.(string)
		default:
			if !managedKeys[k] {
				a.Kept[k] = v
			}
		}
	}
	return a, nil
}

// KeepsTraefik reports whether the adopted settings leave the bundled
// Traefik enabled.
func (a Adopted) KeepsTraefik() bool {
	for _, d := range list(a.Kept["disable"]) {
		if s, ok := d.(string); ok {
			for _, part := range splitComma(s) {
				if part == "traefik" {
					return false
				}
			}
		}
	}
	return true
}

// KubeconfigPath is where this k3s writes its admin kubeconfig.
func (a Adopted) KubeconfigPath() string {
	if p, ok := a.Kept["write-kubeconfig"].(string); ok && p != "" {
		return p
	}
	return KubeconfigPath
}

// secretKey matches settings whose values must never be printed.
var secretKey = regexp.MustCompile(`(?i)token|secret|pass|key|datastore-endpoint|credential`)

// Summary lists the kept settings for the user, hiding secret values.
func (a Adopted) Summary() []string {
	keys := make([]string, 0, len(a.Kept))
	for k := range a.Kept {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var lines []string
	for _, k := range keys {
		v := "(hidden)"
		if !secretKey.MatchString(k) {
			v = jsonValue(a.Kept[k])
		}
		lines = append(lines, k+": "+v)
	}
	return lines
}

// ServerFlags reads the `k3s server` flags from the ExecStart of a systemd
// unit, as config keys: `--disable traefik --disable=servicelb` becomes
// disable: [traefik, servicelb]; a flag without a value becomes true.
func ServerFlags(unit string) (map[string]any, error) {
	exec := execStart(unit)
	if exec == "" {
		return map[string]any{}, nil
	}
	args, err := splitArgs(exec)
	if err != nil {
		return nil, fmt.Errorf("reading the ExecStart of %s: %w", UnitPath, err)
	}
	if len(args) < 2 || !strings.HasSuffix(args[0], "k3s") || args[1] != "server" {
		return nil, fmt.Errorf("the ExecStart of %s is not `k3s server ...`: only k3s servers can be adopted", UnitPath)
	}
	flags := map[string]any{}
	add := func(k string, v any) {
		if old, ok := flags[k]; ok {
			flags[k] = union(old, v)
		} else {
			flags[k] = v
		}
	}
	args = args[2:]
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "--") || len(a) == 2 {
			return nil, fmt.Errorf("unsupported argument %q in the ExecStart of %s", a, UnitPath)
		}
		name := strings.TrimPrefix(a, "--")
		if k, v, ok := strings.Cut(name, "="); ok {
			add(k, scalar(v))
			continue
		}
		if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
			add(name, scalar(args[i+1]))
			i++
			continue
		}
		add(name, true)
	}
	return flags, nil
}

// scalar turns "true"/"false" into booleans, as the k3s CLI would read them.
func scalar(s string) any {
	switch s {
	case "true":
		return true
	case "false":
		return false
	}
	return s
}

// execStart returns the ExecStart command of a unit, continuation lines
// joined.
func execStart(unit string) string {
	lines := strings.Split(unit, "\n")
	for i := 0; i < len(lines); i++ {
		line := strings.TrimSpace(lines[i])
		if !strings.HasPrefix(line, "ExecStart=") {
			continue
		}
		cmd := strings.TrimPrefix(line, "ExecStart=")
		for strings.HasSuffix(cmd, `\`) && i+1 < len(lines) {
			i++
			cmd = strings.TrimSuffix(cmd, `\`) + " " + strings.TrimSpace(lines[i])
		}
		cmd = strings.TrimSuffix(cmd, `\`)
		// systemd prefixes such as "-" or "@" are not part of the command.
		return strings.TrimLeft(strings.TrimSpace(cmd), "-@:+!")
	}
	return ""
}

// splitArgs splits a command line the way systemd does for simple cases:
// whitespace separated, with single or double quotes.
func splitArgs(s string) ([]string, error) {
	var args []string
	var cur strings.Builder
	inArg := false
	var quote rune
	for _, r := range s {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
		case r == '\'' || r == '"':
			quote, inArg = r, true
		case r == ' ' || r == '\t':
			if inArg {
				args = append(args, cur.String())
				cur.Reset()
				inArg = false
			}
		default:
			cur.WriteRune(r)
			inArg = true
		}
	}
	if quote != 0 {
		return nil, errors.New("unterminated quote")
	}
	if inArg {
		args = append(args, cur.String())
	}
	return args, nil
}

func list(v any) []any {
	switch t := v.(type) {
	case nil:
		return nil
	case []any:
		return t
	default:
		return []any{t}
	}
}

// union joins two values into a list without repeating items.
func union(a, b any) []any {
	var out []any
	seen := map[string]bool{}
	for _, v := range append(list(a), list(b)...) {
		k := jsonValue(v)
		if !seen[k] {
			seen[k] = true
			out = append(out, v)
		}
	}
	return out
}

func splitComma(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// Version is a parsed k3s version such as v1.37.3+k3s1.
type Version struct{ Major, Minor, Patch int }

var versionRE = regexp.MustCompile(`v(\d+)\.(\d+)\.(\d+)`)

// ParseVersion finds a version in s (a version string or the output of
// `k3s --version`).
func ParseVersion(s string) (Version, bool) {
	m := versionRE.FindStringSubmatch(s)
	if m == nil {
		return Version{}, false
	}
	n := func(s string) int { v, _ := strconv.Atoi(s); return v }
	return Version{n(m[1]), n(m[2]), n(m[3])}, true
}

// Less reports whether v is older than o.
func (v Version) Less(o Version) bool {
	if v.Major != o.Major {
		return v.Major < o.Major
	}
	if v.Minor != o.Minor {
		return v.Minor < o.Minor
	}
	return v.Patch < o.Patch
}

// CheckUpgrade says whether going from the installed version to target is
// supported by Kubernetes: no downgrades and at most one minor at a time.
func CheckUpgrade(installed, target string) error {
	from, ok1 := ParseVersion(installed)
	to, ok2 := ParseVersion(target)
	if !ok1 || !ok2 {
		return fmt.Errorf("cannot compare k3s versions %q and %q", installed, target)
	}
	if to.Less(from) {
		return fmt.Errorf("k3s %s is older than the installed %s: downgrades are not supported", target, installed)
	}
	if to.Major != from.Major || to.Minor > from.Minor+1 {
		return fmt.Errorf("k3s %s skips minor versions from the installed %s: upgrade one minor at a time", target, installed)
	}
	return nil
}

// ReleaseFor returns the pinned release whose binary for arch has the given
// sha256.
func ReleaseFor(arch, sha string) (Release, bool) {
	for _, r := range releases {
		if sha != "" && r.SHA256[arch] == sha {
			return r, true
		}
	}
	return Release{}, false
}
