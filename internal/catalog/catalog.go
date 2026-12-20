// Package catalog loads and validates the curated role catalog.
package catalog

import (
	"bytes"
	"embed"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

//go:embed roles/*.yaml
var embeddedRoles embed.FS

// TierCurated is the only supported role tier (ADR-0025 keeps tier local out of v2).
const TierCurated = "curated"

const (
	defaultRoleSourceHost = "github.com"
)

var (
	roleNamePattern    = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,40}[a-z0-9])?$`)
	secretNamePattern  = regexp.MustCompile(`^[a-z0-9]([a-z0-9_-]{0,40}[a-z0-9])?$`)
	packagePattern     = regexp.MustCompile(`^[a-z0-9.+_-]+$`)
	destPattern        = regexp.MustCompile(`^/[A-Za-z0-9._/+-]{1,200}$`)
	unitPattern        = regexp.MustCompile(`^[a-z0-9][a-z0-9@._-]{0,99}\.service$`)
	userNamePattern    = regexp.MustCompile(`^[a-z_][a-z0-9_-]*$`)
	sha256Pattern      = regexp.MustCompile(`^[0-9a-f]{64}$`)
	commitPattern      = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)
	templateIDPattern  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
	cnPattern          = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]{0,251}[A-Za-z0-9])?$`)
	allowedActionModes = map[string]struct{}{"0644": {}, "0755": {}, "0600": {}, "0640": {}}
	// allowedTemplateModes is the closed set of modes for write_template files.
	allowedTemplateModes = map[string]struct{}{"0644": {}, "0600": {}, "0640": {}}
)

// ValidationError identifies one invalid field in a role.
type ValidationError struct {
	Field   string `json:"field"`
	Message string `json:"message"`
}

func (e ValidationError) Error() string {
	if e.Field == "" {
		return e.Message
	}
	return fmt.Sprintf("%s: %s", e.Field, e.Message)
}

// ValidationErrors aggregates every validation error found while loading or resolving roles.
type ValidationErrors []ValidationError

func (e ValidationErrors) Error() string {
	parts := make([]string, len(e))
	for i, item := range e {
		parts[i] = item.Error()
	}
	return strings.Join(parts, "; ")
}

// Role is one curated recipe loaded from YAML.
type Role struct {
	Role     string           `yaml:"role" json:"role"`
	Version  int              `yaml:"version" json:"version"`
	Tier     string           `yaml:"tier" json:"tier"`
	Summary  string           `yaml:"summary" json:"summary"`
	Params   map[string]Param `yaml:"params,omitempty" json:"params,omitempty"`
	Packages []string         `yaml:"packages,omitempty" json:"packages,omitempty"`
	Sources  []Source         `yaml:"sources,omitempty" json:"sources,omitempty"`
	Actions  []Action         `yaml:"actions,omitempty" json:"actions,omitempty"`
	Expose   []Expose         `yaml:"expose,omitempty" json:"expose,omitempty"`
	Provides []Provide        `yaml:"provides,omitempty" json:"provides,omitempty"`
	Requires []string         `yaml:"requires,omitempty" json:"requires,omitempty"`
	Checks   []Check          `yaml:"checks,omitempty" json:"checks,omitempty"`
	Secrets  []Secret         `yaml:"secrets,omitempty" json:"secrets,omitempty"`
}

// Secret declares one build-time generated secret. The value is generated once
// per topology build and never stored in the manifest.
type Secret struct {
	Name  string `yaml:"name" json:"name"`
	Bytes int    `yaml:"bytes" json:"bytes"`
}

// Param declares one typed role parameter.
type Param struct {
	Type    string   `yaml:"type" json:"type"`
	Min     *int     `yaml:"min,omitempty" json:"min,omitempty"`
	Max     *int     `yaml:"max,omitempty" json:"max,omitempty"`
	Default any      `yaml:"default,omitempty" json:"default,omitempty"`
	Values  []string `yaml:"values,omitempty" json:"values,omitempty"`
	Pattern string   `yaml:"pattern,omitempty" json:"pattern,omitempty"`
}

// Source describes one pinned external artifact or repository.
type Source struct {
	ID          string `yaml:"id" json:"id"`
	Kind        string `yaml:"kind" json:"kind"`
	URL         string `yaml:"url" json:"url"`
	SHA256      string `yaml:"sha256,omitempty" json:"sha256,omitempty"`
	Commit      string `yaml:"commit,omitempty" json:"commit,omitempty"`
	Fingerprint string `yaml:"fingerprint,omitempty" json:"fingerprint,omitempty"`
}

// Action describes one typed installation action.
type Action struct {
	Do              string `yaml:"do" json:"do"`
	Source          string `yaml:"source,omitempty" json:"source,omitempty"`
	Dest            string `yaml:"dest,omitempty" json:"dest,omitempty"`
	Mode            string `yaml:"mode,omitempty" json:"mode,omitempty"`
	StripComponents int    `yaml:"strip_components,omitempty" json:"strip_components,omitempty"`
	Template        string `yaml:"template,omitempty" json:"template,omitempty"`
	Unit            string `yaml:"unit,omitempty" json:"unit,omitempty"`
	CN              string `yaml:"cn,omitempty" json:"cn,omitempty"`
	CNParam         string `yaml:"cn_param,omitempty" json:"cn_param,omitempty"`
	Cert            string `yaml:"cert,omitempty" json:"cert,omitempty"`
	Src             string `yaml:"src,omitempty" json:"src,omitempty"`
	Key             string `yaml:"key,omitempty" json:"key,omitempty"`
	Days            int    `yaml:"days,omitempty" json:"days,omitempty"`
	Name            string `yaml:"name,omitempty" json:"name,omitempty"`
	Port            int    `yaml:"port,omitempty" json:"port,omitempty"`
	Proto           string `yaml:"proto,omitempty" json:"proto,omitempty"`
}

// Expose declares a port that a role listens on.
type Expose struct {
	Port  int    `yaml:"port" json:"port"`
	Proto string `yaml:"proto" json:"proto"`
	Name  string `yaml:"name" json:"name"`
}

// Provide declares one capability served through a named expose port of the same role.
type Provide struct {
	Name string `yaml:"name" json:"name"`
	Via  string `yaml:"via" json:"via"`
}

// Check declares one verification check contributed by a role.
type Check struct {
	Kind   string `yaml:"kind" json:"kind"`
	Unit   string `yaml:"unit,omitempty" json:"unit,omitempty"`
	Method string `yaml:"method,omitempty" json:"method,omitempty"`
	Port   int    `yaml:"port,omitempty" json:"port,omitempty"`
	Path   string `yaml:"path,omitempty" json:"path,omitempty"`
	Scheme string `yaml:"scheme,omitempty" json:"scheme,omitempty"`
	Expect []int  `yaml:"expect,omitempty" json:"expect,omitempty"`
	SHA256 string `yaml:"sha256,omitempty" json:"sha256,omitempty"`
}

// ResolvedRole is a role together with the final typed parameter values.
type ResolvedRole struct {
	Role   Role
	Params map[string]any
}

// SecretNames returns the declared secret names in declaration order.
func (r Role) SecretNames() []string {
	if len(r.Secrets) == 0 {
		return nil
	}
	names := make([]string, len(r.Secrets))
	for i, secret := range r.Secrets {
		names[i] = secret.Name
	}
	return names
}

// MergeRoles resolves several roles of one node into a single merged view.
// Packages are deduplicated in role order, actions and checks are concatenated
// in role order, and expose/provides/requires/secrets are unioned. Conflicts
// between distinct roles are hard errors.
func MergeRoles(resolved []ResolvedRole) (ResolvedRole, error) {
	if len(resolved) == 0 {
		return ResolvedRole{}, fmt.Errorf("at least one resolved role is required")
	}
	merged := ResolvedRole{
		Role: Role{
			Role:    resolved[0].Role.Role,
			Version: resolved[0].Role.Version,
			Tier:    resolved[0].Role.Tier,
			Summary: resolved[0].Role.Summary,
		},
	}
	packageSeen := make(map[string]struct{})
	sourceSeen := make(map[string]struct{})
	destOwner := make(map[string]string)
	unitAction := make(map[string]struct {
		role   string
		action Action
	})
	exposePortOwner := make(map[string]struct {
		name string
		role string
	})
	exposeNameOwner := make(map[string]struct {
		port  int
		proto string
		role  string
	})
	provideOwner := make(map[string]string)
	requireSeen := make(map[string]struct{})
	secretSeen := make(map[string]struct {
		bytes int
		role  string
	})

	for roleIndex, item := range resolved {
		roleName := item.Role.Role
		_ = roleIndex
		for _, name := range item.Role.Packages {
			if _, exists := packageSeen[name]; exists {
				continue
			}
			packageSeen[name] = struct{}{}
			merged.Role.Packages = append(merged.Role.Packages, name)
		}
		for _, source := range item.Role.Sources {
			if _, exists := sourceSeen[source.ID]; exists {
				continue
			}
			sourceSeen[source.ID] = struct{}{}
			merged.Role.Sources = append(merged.Role.Sources, source)
		}
		for _, action := range item.Role.Actions {
			paths := actionPaths(action)
			for _, path := range paths {
				if owner, exists := destOwner[path]; exists && owner != roleName {
					return ResolvedRole{}, fmt.Errorf("roles %q and %q both write %q", owner, roleName, path)
				}
				destOwner[path] = roleName
			}
			if action.Do == "systemd_enable" {
				if previous, exists := unitAction[action.Unit]; exists {
					if previous.role != roleName && !reflect.DeepEqual(previous.action, action) {
						return ResolvedRole{}, fmt.Errorf("roles %q and %q enable unit %q with different config", previous.role, roleName, action.Unit)
					}
				} else {
					unitAction[action.Unit] = struct {
						role   string
						action Action
					}{role: roleName, action: action}
				}
			}
			merged.Role.Actions = append(merged.Role.Actions, action)
		}
		for _, exposed := range item.Role.Expose {
			portKey := fmt.Sprintf("%s/%d", exposed.Proto, exposed.Port)
			if previous, exists := exposePortOwner[portKey]; exists {
				if previous.name != exposed.Name && previous.role != roleName {
					return ResolvedRole{}, fmt.Errorf("roles %q and %q expose %s with different names %q and %q", previous.role, roleName, portKey, previous.name, exposed.Name)
				}
				if previous.name == exposed.Name {
					continue
				}
			} else {
				exposePortOwner[portKey] = struct {
					name string
					role string
				}{name: exposed.Name, role: roleName}
			}
			if previous, exists := exposeNameOwner[exposed.Name]; exists && (previous.port != exposed.Port || previous.proto != exposed.Proto) && previous.role != roleName {
				return ResolvedRole{}, fmt.Errorf("roles %q and %q expose name %q with different ports", previous.role, roleName, exposed.Name)
			}
			exposeNameOwner[exposed.Name] = struct {
				port  int
				proto string
				role  string
			}{port: exposed.Port, proto: exposed.Proto, role: roleName}
			merged.Role.Expose = append(merged.Role.Expose, exposed)
		}
		for _, provided := range item.Role.Provides {
			if owner, exists := provideOwner[provided.Name]; exists && owner != roleName {
				return ResolvedRole{}, fmt.Errorf("roles %q and %q both provide capability %q", owner, roleName, provided.Name)
			}
			provideOwner[provided.Name] = roleName
			merged.Role.Provides = append(merged.Role.Provides, provided)
		}
		for _, capability := range item.Role.Requires {
			if _, exists := requireSeen[capability]; exists {
				continue
			}
			requireSeen[capability] = struct{}{}
			merged.Role.Requires = append(merged.Role.Requires, capability)
		}
		for _, check := range item.Role.Checks {
			merged.Role.Checks = append(merged.Role.Checks, check)
		}
		for _, secret := range item.Role.Secrets {
			if previous, exists := secretSeen[secret.Name]; exists {
				if previous.bytes != secret.Bytes {
					return ResolvedRole{}, fmt.Errorf("roles %q and %q declare secret %q with different byte lengths %d and %d", previous.role, roleName, secret.Name, previous.bytes, secret.Bytes)
				}
				continue
			}
			secretSeen[secret.Name] = struct {
				bytes int
				role  string
			}{bytes: secret.Bytes, role: roleName}
			merged.Role.Secrets = append(merged.Role.Secrets, secret)
		}
	}
	return merged, nil
}

func actionPaths(action Action) []string {
	switch action.Do {
	case "selfsigned_cert":
		var paths []string
		if action.Cert != "" {
			paths = append(paths, action.Cert)
		}
		if action.Key != "" {
			paths = append(paths, action.Key)
		}
		return paths
	default:
		if action.Dest == "" {
			return nil
		}
		return []string{action.Dest}
	}
}

// LoadOptions configures catalog loading.
type LoadOptions struct {
	// AllowedSourceHosts is the allowlist for source URL hosts. A nil slice uses
	// the default {"github.com"}; an explicit empty slice allows no host.
	AllowedSourceHosts []string
}

// Catalog is an immutable, name-indexed set of curated roles.
type Catalog struct {
	roles map[string]Role
}

// Default loads the embedded curated catalog.
func Default() (*Catalog, error) {
	return Load(embeddedRoles)
}

// Load reads every roles/*.yaml file from fsys, validates it strictly, and
// returns the resulting catalog.
func Load(fsys fs.FS, options ...LoadOptions) (*Catalog, error) {
	allowedHosts := map[string]struct{}{defaultRoleSourceHost: {}}
	if len(options) > 0 && options[0].AllowedSourceHosts != nil {
		allowedHosts = make(map[string]struct{}, len(options[0].AllowedSourceHosts))
		for _, host := range options[0].AllowedSourceHosts {
			allowedHosts[strings.ToLower(host)] = struct{}{}
		}
	}

	files, err := fs.Glob(fsys, "roles/*.yaml")
	if err != nil {
		return nil, fmt.Errorf("catalog: list role files: %w", err)
	}
	sort.Strings(files)
	if len(files) == 0 {
		return nil, fmt.Errorf("catalog: no role files found")
	}

	var allErrors ValidationErrors
	roles := make(map[string]Role, len(files))
	roleOrigins := make(map[string]string, len(files))
	for _, file := range files {
		data, readErr := fs.ReadFile(fsys, file)
		if readErr != nil {
			allErrors = append(allErrors, ValidationError{Field: "$", Message: fmt.Sprintf("%s: %v", file, readErr)})
			continue
		}
		role, parseErrors := decodeRole(data)
		if len(parseErrors) > 0 {
			for _, item := range parseErrors {
				allErrors = append(allErrors, ValidationError{
					Field:   item.Field,
					Message: fmt.Sprintf("%s: %s", file, item.Message),
				})
			}
			continue
		}
		roleErrors := validateRole(role, allowedHosts)
		allErrors = append(allErrors, roleErrors...)

		if origin, exists := roleOrigins[role.Role]; exists {
			allErrors = append(allErrors, ValidationError{
				Field:   "role",
				Message: fmt.Sprintf("must not be duplicated (also defined in %s and %s)", origin, file),
			})
			continue
		}
		roleOrigins[role.Role] = file
		roles[role.Role] = role
	}
	if len(allErrors) > 0 {
		return nil, allErrors
	}
	return &Catalog{roles: roles}, nil
}

// Get returns the role with the given name.
func (c *Catalog) Get(name string) (Role, bool) {
	role, ok := c.roles[name]
	return role, ok
}

// Names returns every role name in sorted order.
func (c *Catalog) Names() []string {
	names := make([]string, 0, len(c.roles))
	for name := range c.roles {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// Summary returns a deterministic, compact text summary of every role,
// suitable for use as a stable LLM prompt prefix.
func (c *Catalog) Summary() string {
	var out strings.Builder
	for i, name := range c.Names() {
		role, _ := c.Get(name)
		if i > 0 {
			out.WriteString("\n")
		}
		fmt.Fprintf(&out, "role %s (version %d)\n", role.Role, role.Version)
		fmt.Fprintf(&out, "summary: %s\n", role.Summary)
		if len(role.Params) == 0 {
			out.WriteString("params: none\n")
		} else {
			out.WriteString("params:\n")
			paramNames := make([]string, 0, len(role.Params))
			for paramName := range role.Params {
				paramNames = append(paramNames, paramName)
			}
			sort.Strings(paramNames)
			for _, paramName := range paramNames {
				fmt.Fprintf(&out, "  %s: %s\n", paramName, describeParam(role.Params[paramName]))
			}
		}
		fmt.Fprintf(&out, "provides: %s\n", formatProvides(role))
		fmt.Fprintf(&out, "requires: %s\n", joinOrNone(sortedCopy(role.Requires)))
		if len(role.Expose) == 0 {
			out.WriteString("expose: none\n")
			continue
		}
		exposed := append([]Expose(nil), role.Expose...)
		sort.Slice(exposed, func(i, j int) bool {
			if exposed[i].Proto != exposed[j].Proto {
				return exposed[i].Proto < exposed[j].Proto
			}
			if exposed[i].Port != exposed[j].Port {
				return exposed[i].Port < exposed[j].Port
			}
			return exposed[i].Name < exposed[j].Name
		})
		parts := make([]string, len(exposed))
		for j, item := range exposed {
			parts[j] = fmt.Sprintf("%s/%d(%s)", item.Proto, item.Port, item.Name)
		}
		fmt.Fprintf(&out, "expose: %s\n", strings.Join(parts, ", "))
	}
	return out.String()
}

func describeParam(p Param) string {
	var out strings.Builder
	out.WriteString(p.Type)
	switch p.Type {
	case "int":
		switch {
		case p.Min != nil && p.Max != nil:
			fmt.Fprintf(&out, "[%d..%d]", *p.Min, *p.Max)
		case p.Min != nil:
			fmt.Fprintf(&out, "[>=%d]", *p.Min)
		case p.Max != nil:
			fmt.Fprintf(&out, "[<=%d]", *p.Max)
		}
	case "enum":
		values := sortedCopy(p.Values)
		fmt.Fprintf(&out, "{%s}", strings.Join(values, ","))
	case "string":
		if p.Pattern != "" {
			fmt.Fprintf(&out, " pattern=%s", strconv.Quote(p.Pattern))
		}
	}
	if p.Default != nil {
		fmt.Fprintf(&out, " default=%s", formatDefault(p.Default))
	}
	return out.String()
}

func formatDefault(value any) string {
	switch typed := value.(type) {
	case string:
		return strconv.Quote(typed)
	case bool:
		return strconv.FormatBool(typed)
	case int:
		return strconv.Itoa(typed)
	case int64:
		return strconv.FormatInt(typed, 10)
	default:
		return fmt.Sprint(typed)
	}
}

func sortedCopy(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	copied := append([]string(nil), values...)
	sort.Strings(copied)
	return copied
}

func joinOrNone(values []string) string {
	if len(values) == 0 {
		return "none"
	}
	return strings.Join(values, ", ")
}

func formatProvides(role Role) string {
	if len(role.Provides) == 0 {
		return "none"
	}
	provides := append([]Provide(nil), role.Provides...)
	sort.Slice(provides, func(i, j int) bool {
		if provides[i].Name != provides[j].Name {
			return provides[i].Name < provides[j].Name
		}
		return provides[i].Via < provides[j].Via
	})
	exposes := make(map[string]Expose, len(role.Expose))
	for _, exposed := range role.Expose {
		if _, exists := exposes[exposed.Name]; !exists {
			exposes[exposed.Name] = exposed
		}
	}
	parts := make([]string, len(provides))
	for i, provided := range provides {
		if exposed, ok := exposes[provided.Via]; ok {
			parts[i] = fmt.Sprintf("%s via %s/%d(%s)", provided.Name, exposed.Proto, exposed.Port, provided.Via)
			continue
		}
		parts[i] = fmt.Sprintf("%s via %s", provided.Name, provided.Via)
	}
	return strings.Join(parts, ", ")
}

// Resolve applies defaults, validates every parameter, rejects unknown
// parameters, and returns the role with its final parameter values.
func (r Role) Resolve(params map[string]any) (ResolvedRole, error) {
	var errs ValidationErrors
	add := func(field, message string) {
		errs = append(errs, ValidationError{Field: field, Message: message})
	}

	providedNames := make([]string, 0, len(params))
	for name := range params {
		providedNames = append(providedNames, name)
	}
	sort.Strings(providedNames)
	for _, name := range providedNames {
		if _, exists := r.Params[name]; !exists {
			add("params."+name, "unknown parameter")
		}
	}

	paramNames := make([]string, 0, len(r.Params))
	for name := range r.Params {
		paramNames = append(paramNames, name)
	}
	sort.Strings(paramNames)

	finalValues := make(map[string]any, len(r.Params))
	for _, name := range paramNames {
		param := r.Params[name]
		field := "params." + name
		value, provided := params[name]
		if !provided {
			if param.Default == nil {
				add(field, "is required")
				continue
			}
			value = param.Default
		}
		resolved, problem := resolveParam(param, value)
		if problem != "" {
			add(field, problem)
			continue
		}
		finalValues[name] = resolved
	}
	if len(errs) > 0 {
		return ResolvedRole{}, errs
	}
	return ResolvedRole{Role: r, Params: finalValues}, nil
}

func resolveParam(param Param, value any) (any, string) {
	switch param.Type {
	case "int":
		number, ok := toInt(value)
		if !ok {
			return nil, "must be an integer"
		}
		if param.Min != nil && number < *param.Min {
			return nil, fmt.Sprintf("must be at least %d", *param.Min)
		}
		if param.Max != nil && number > *param.Max {
			return nil, fmt.Sprintf("must not exceed %d", *param.Max)
		}
		return number, ""
	case "string":
		text, ok := value.(string)
		if !ok {
			return nil, "must be a string"
		}
		expression, err := regexp.Compile(param.Pattern)
		if err != nil {
			return nil, "pattern is invalid"
		}
		if !expression.MatchString(text) {
			return nil, fmt.Sprintf("must match %s", param.Pattern)
		}
		return text, ""
	case "enum":
		text, ok := value.(string)
		if !ok {
			return nil, "must be a string"
		}
		for _, allowed := range param.Values {
			if text == allowed {
				return text, ""
			}
		}
		return nil, fmt.Sprintf("must be one of %s", strings.Join(param.Values, ", "))
	case "bool":
		flag, ok := value.(bool)
		if !ok {
			return nil, "must be a boolean"
		}
		return flag, ""
	default:
		return nil, "has unsupported type"
	}
}

func toInt(value any) (int, bool) {
	switch typed := value.(type) {
	case int:
		return typed, true
	case int8:
		return int(typed), true
	case int16:
		return int(typed), true
	case int32:
		return int(typed), true
	case int64:
		return int(typed), true
	case uint:
		return int(typed), uint64(typed) <= uint64(maxInt())
	case uint8:
		return int(typed), true
	case uint16:
		return int(typed), true
	case uint32:
		return int(typed), true
	case uint64:
		return int(typed), typed <= uint64(maxInt())
	default:
		return 0, false
	}
}

func maxInt() int {
	return int(^uint(0) >> 1)
}

func decodeRole(data []byte) (Role, []ValidationError) {
	var role Role
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)

	if err := decoder.Decode(&role); err != nil {
		if err == io.EOF {
			return Role{}, []ValidationError{{Field: "$", Message: "document is empty"}}
		}
		return Role{}, []ValidationError{{Field: "$", Message: err.Error()}}
	}

	var extra any
	err := decoder.Decode(&extra)
	switch {
	case err == nil:
		return Role{}, []ValidationError{{Field: "$", Message: "only one YAML or JSON document is allowed"}}
	case err != io.EOF:
		return Role{}, []ValidationError{{Field: "$", Message: err.Error()}}
	}
	return role, nil
}

func validateRole(role Role, allowedHosts map[string]struct{}) []ValidationError {
	var errs []ValidationError
	add := func(field, message string) {
		errs = append(errs, ValidationError{Field: field, Message: message})
	}

	if role.Role == "" {
		add("role", "role is required")
	} else if !roleNamePattern.MatchString(role.Role) {
		add("role", "must match ^[a-z0-9]([a-z0-9-]{0,40}[a-z0-9])?$")
	}
	if role.Version < 1 {
		add("version", "must be at least 1")
	}
	if role.Tier != TierCurated {
		add("tier", `must be curated (tier "local" is out of scope)`)
	}
	if strings.TrimSpace(role.Summary) == "" {
		add("summary", "summary is required")
	}

	paramNames := make([]string, 0, len(role.Params))
	for name := range role.Params {
		paramNames = append(paramNames, name)
	}
	sort.Strings(paramNames)
	for _, name := range paramNames {
		if name == "" {
			add("params", "parameter name is required")
			continue
		}
		validateParam("params."+name, role.Params[name], add)
	}

	for i, pkg := range role.Packages {
		if !packagePattern.MatchString(pkg) {
			add(fmt.Sprintf("packages[%d]", i), "must match ^[a-z0-9.+_-]+$")
		}
	}

	sourceKinds := make(map[string]string, len(role.Sources))
	for i, source := range role.Sources {
		prefix := fmt.Sprintf("sources[%d]", i)
		if source.ID == "" {
			add(prefix+".id", "id is required")
		} else if _, exists := sourceKinds[source.ID]; exists {
			add(prefix+".id", "must not be duplicated")
		} else {
			sourceKinds[source.ID] = source.Kind
		}
		validateSource(prefix, source, allowedHosts, add)
	}

	fileSourcesReferenced := make(map[string]struct{})
	for i, action := range role.Actions {
		validateAction(fmt.Sprintf("actions[%d]", i), action, sourceKinds, role.Params, add)
		if action.Do == "fetch_file" && action.Source != "" {
			fileSourcesReferenced[action.Source] = struct{}{}
		}
	}
	for i, source := range role.Sources {
		if source.Kind != "file" {
			continue
		}
		if _, referenced := fileSourcesReferenced[source.ID]; !referenced {
			add(fmt.Sprintf("sources[%d].id", i), "file source must be referenced by a fetch_file action")
		}
	}

	exposeNames := make(map[string]struct{}, len(role.Expose))
	for i, exposed := range role.Expose {
		prefix := fmt.Sprintf("expose[%d]", i)
		if exposed.Port < 1 || exposed.Port > 65535 {
			add(prefix+".port", "must be between 1 and 65535")
		}
		if exposed.Proto != "tcp" && exposed.Proto != "udp" {
			add(prefix+".proto", "must be tcp or udp")
		}
		if strings.TrimSpace(exposed.Name) == "" {
			add(prefix+".name", "name is required")
		} else if _, exists := exposeNames[exposed.Name]; exists {
			add(prefix+".name", "must not be duplicated")
		} else {
			exposeNames[exposed.Name] = struct{}{}
		}
	}

	providedNames := make(map[string]struct{}, len(role.Provides))
	for i, provided := range role.Provides {
		prefix := fmt.Sprintf("provides[%d]", i)
		if !roleNamePattern.MatchString(provided.Name) {
			add(prefix+".name", "must match ^[a-z0-9]([a-z0-9-]{0,40}[a-z0-9])?$")
		}
		if provided.Name != "" {
			if _, exists := providedNames[provided.Name]; exists {
				add(prefix+".name", "must not be duplicated")
			} else {
				providedNames[provided.Name] = struct{}{}
			}
		}
		if provided.Via == "" {
			add(prefix+".via", "via is required")
		} else if _, exists := exposeNames[provided.Via]; !exists {
			add(prefix+".via", fmt.Sprintf("must reference an expose name of the same role, got %q", provided.Via))
		}
	}
	for i, capability := range role.Requires {
		if !roleNamePattern.MatchString(capability) {
			add(fmt.Sprintf("requires[%d]", i), "must match ^[a-z0-9]([a-z0-9-]{0,40}[a-z0-9])?$")
		}
	}

	for i, check := range role.Checks {
		validateCheck(fmt.Sprintf("checks[%d]", i), check, add)
	}

	secretNames := make(map[string]struct{}, len(role.Secrets))
	for i, secret := range role.Secrets {
		prefix := fmt.Sprintf("secrets[%d]", i)
		if !secretNamePattern.MatchString(secret.Name) {
			add(prefix+".name", "must match ^[a-z0-9]([a-z0-9_-]{0,40}[a-z0-9])?$")
		}
		if secret.Name != "" {
			if _, exists := secretNames[secret.Name]; exists {
				add(prefix+".name", "must not be duplicated")
			} else {
				secretNames[secret.Name] = struct{}{}
			}
		}
		if secret.Bytes < 16 || secret.Bytes > 64 {
			add(prefix+".bytes", "must be between 16 and 64")
		}
	}

	return errs
}

func validateParam(prefix string, param Param, add func(string, string)) {
	switch param.Type {
	case "int":
		if param.Values != nil {
			add(prefix+".values", "only allowed for enum parameters")
		}
		if param.Pattern != "" {
			add(prefix+".pattern", "only allowed for string parameters")
		}
		if param.Min != nil && param.Max != nil && *param.Min > *param.Max {
			add(prefix+".min", "must not exceed max")
		}
		if param.Default != nil {
			value, ok := toInt(param.Default)
			if !ok {
				add(prefix+".default", "must be an integer")
			} else if outOfIntRange(value, param.Min, param.Max) {
				add(prefix+".default", intRangeMessage(param.Min, param.Max))
			}
		}
	case "string":
		if param.Pattern == "" {
			add(prefix+".pattern", "pattern is required for string parameters")
		} else if _, err := regexp.Compile(param.Pattern); err != nil {
			add(prefix+".pattern", fmt.Sprintf("must be a valid regex: %v", err))
		}
		if param.Values != nil {
			add(prefix+".values", "only allowed for enum parameters")
		}
		if param.Min != nil || param.Max != nil {
			add(prefix+".min", "only allowed for int parameters")
		}
		if param.Default != nil {
			text, ok := param.Default.(string)
			if !ok {
				add(prefix+".default", "must be a string")
			} else if expression, err := regexp.Compile(param.Pattern); err == nil && !expression.MatchString(text) {
				add(prefix+".default", fmt.Sprintf("must match %s", param.Pattern))
			}
		}
	case "enum":
		if len(param.Values) == 0 {
			add(prefix+".values", "values are required for enum parameters")
		}
		seen := make(map[string]struct{}, len(param.Values))
		for _, value := range param.Values {
			if _, exists := seen[value]; exists {
				add(prefix+".values", "must not contain duplicates")
				break
			}
			seen[value] = struct{}{}
		}
		if param.Pattern != "" {
			add(prefix+".pattern", "only allowed for string parameters")
		}
		if param.Min != nil || param.Max != nil {
			add(prefix+".min", "only allowed for int parameters")
		}
		if param.Default != nil {
			text, ok := param.Default.(string)
			if !ok {
				add(prefix+".default", "must be a string")
			} else if _, exists := seen[text]; !exists {
				add(prefix+".default", fmt.Sprintf("must be one of %s", strings.Join(param.Values, ", ")))
			}
		}
	case "bool":
		if param.Values != nil {
			add(prefix+".values", "only allowed for enum parameters")
		}
		if param.Pattern != "" {
			add(prefix+".pattern", "only allowed for string parameters")
		}
		if param.Min != nil || param.Max != nil {
			add(prefix+".min", "only allowed for int parameters")
		}
		if param.Default != nil {
			if _, ok := param.Default.(bool); !ok {
				add(prefix+".default", "must be a boolean")
			}
		}
	default:
		add(prefix+".type", "must be int, string, enum or bool")
	}
}

func outOfIntRange(value int, min, max *int) bool {
	if min != nil && value < *min {
		return true
	}
	if max != nil && value > *max {
		return true
	}
	return false
}

func intRangeMessage(min, max *int) string {
	switch {
	case min != nil && max != nil:
		return fmt.Sprintf("must be between %d and %d", *min, *max)
	case min != nil:
		return fmt.Sprintf("must be at least %d", *min)
	case max != nil:
		return fmt.Sprintf("must not exceed %d", *max)
	default:
		return "is out of range"
	}
}

func validateSource(prefix string, source Source, allowedHosts map[string]struct{}, add func(string, string)) {
	if source.Kind != "archive" && source.Kind != "file" && source.Kind != "git" && source.Kind != "apt_repo" {
		add(prefix+".kind", "must be archive, file, git or apt_repo")
	}

	if source.URL == "" {
		add(prefix+".url", "url is required")
	} else {
		parsed, err := url.Parse(source.URL)
		if err != nil {
			add(prefix+".url", "must be a valid URL: "+err.Error())
		} else {
			if parsed.Scheme != "https" {
				add(prefix+".url", "must use https")
			}
			host := strings.ToLower(parsed.Hostname())
			if host == "" {
				add(prefix+".url", "must include a host")
			} else if _, allowed := allowedHosts[host]; !allowed {
				add(prefix+".url", fmt.Sprintf("host %q is not allowed", host))
			}
		}
	}

	switch source.Kind {
	case "archive":
		if !sha256Pattern.MatchString(source.SHA256) {
			add(prefix+".sha256", "must be 64 lowercase hex characters")
		}
		if source.Commit != "" {
			add(prefix+".commit", "not allowed for archive sources")
		}
		if source.Fingerprint != "" {
			add(prefix+".fingerprint", "not allowed for archive sources")
		}
	case "file":
		if !sha256Pattern.MatchString(source.SHA256) {
			add(prefix+".sha256", "must be 64 lowercase hex characters")
		}
		if source.Commit != "" {
			add(prefix+".commit", "not allowed for file sources")
		}
		if source.Fingerprint != "" {
			add(prefix+".fingerprint", "not allowed for file sources")
		}
	case "git":
		if !commitPattern.MatchString(source.Commit) {
			add(prefix+".commit", "must be a 40 or 64 character lowercase hex commit SHA")
		}
		if source.SHA256 != "" {
			add(prefix+".sha256", "not allowed for git sources")
		}
		if source.Fingerprint != "" {
			add(prefix+".fingerprint", "not allowed for git sources")
		}
	case "apt_repo":
		if strings.TrimSpace(source.Fingerprint) == "" {
			add(prefix+".fingerprint", "fingerprint is required for apt_repo sources")
		}
		if source.SHA256 != "" {
			add(prefix+".sha256", "not allowed for apt_repo sources")
		}
		if source.Commit != "" {
			add(prefix+".commit", "not allowed for apt_repo sources")
		}
	}
}

func validateAction(prefix string, action Action, sourceKinds map[string]string, params map[string]Param, add func(string, string)) {
	switch action.Do {
	case "fetch_archive":
		validateSourceReference(prefix+".source", action.Source, "archive", sourceKinds, add)
		validateDest(prefix+".dest", action.Dest, add)
		if action.StripComponents < 0 || action.StripComponents > 3 {
			add(prefix+".strip_components", "must be between 0 and 3")
		}
		rejectFields(prefix, []bool{
			action.Src != "", action.Template != "", action.Unit != "", action.Name != "", action.Port != 0, action.Proto != "",
			action.Mode != "", action.CN != "", action.CNParam != "", action.Cert != "", action.Key != "", action.Days != 0,
		}, add)
	case "fetch_file":
		validateSourceReference(prefix+".source", action.Source, "file", sourceKinds, add)
		validateDest(prefix+".dest", action.Dest, add)
		if _, allowed := allowedActionModes[action.Mode]; !allowed {
			add(prefix+".mode", "must be one of 0640, 0600, 0644, 0755")
		}
		rejectFields(prefix, []bool{
			action.Src != "", action.StripComponents != 0, action.Template != "", action.Unit != "", action.Name != "", action.Port != 0, action.Proto != "",
			action.CN != "", action.CNParam != "", action.Cert != "", action.Key != "", action.Days != 0,
		}, add)
	case "install_file":
		validateDest(prefix+".src", action.Src, add)
		validateDest(prefix+".dest", action.Dest, add)
		if _, allowed := allowedActionModes[action.Mode]; !allowed {
			add(prefix+".mode", "must be one of 0640, 0600, 0644, 0755")
		}
		rejectFields(prefix, []bool{
			action.Source != "", action.StripComponents != 0, action.Template != "", action.Unit != "", action.Name != "", action.Port != 0, action.Proto != "",
			action.CN != "", action.CNParam != "", action.Cert != "", action.Key != "", action.Days != 0,
		}, add)
	case "selfsigned_cert":
		if action.CN != "" && action.CNParam != "" {
			add(prefix+".cn", "cn and cn_param are mutually exclusive")
		} else if action.CN == "" && action.CNParam == "" {
			add(prefix+".cn", `must match ^[A-Za-z0-9]([A-Za-z0-9.-]{0,251}[A-Za-z0-9])?$`)
		}
		if action.CN != "" && !cnPattern.MatchString(action.CN) {
			add(prefix+".cn", `must match ^[A-Za-z0-9]([A-Za-z0-9.-]{0,251}[A-Za-z0-9])?$`)
		}
		if action.CNParam != "" {
			param, exists := params[action.CNParam]
			if !exists {
				add(prefix+".cn_param", fmt.Sprintf("unknown parameter %q", action.CNParam))
			} else if param.Type != "string" {
				add(prefix+".cn_param", fmt.Sprintf("parameter %q must be a string", action.CNParam))
			}
		}
		validateDest(prefix+".cert", action.Cert, add)
		validateDest(prefix+".key", action.Key, add)
		if action.Days < 1 || action.Days > 3650 {
			add(prefix+".days", "must be between 1 and 3650")
		}
		rejectFields(prefix, []bool{
			action.Source != "", action.Dest != "", action.Src != "", action.StripComponents != 0, action.Template != "", action.Unit != "",
			action.Name != "", action.Port != 0, action.Proto != "", action.Mode != "",
		}, add)
	case "git_checkout":
		validateSourceReference(prefix+".source", action.Source, "git", sourceKinds, add)
		validateDest(prefix+".dest", action.Dest, add)
		rejectFields(prefix, []bool{
			action.Src != "", action.StripComponents != 0, action.Template != "", action.Unit != "", action.Name != "", action.Port != 0, action.Proto != "",
			action.Mode != "", action.CN != "", action.CNParam != "", action.Cert != "", action.Key != "", action.Days != 0,
		}, add)
	case "write_template":
		if action.Template == "" {
			add(prefix+".template", "template is required")
		} else if !templateIDPattern.MatchString(action.Template) {
			add(prefix+".template", "must match ^[A-Za-z0-9][A-Za-z0-9._-]*$")
		}
		validateDest(prefix+".dest", action.Dest, add)
		// A template may be written world-readable (default), group-readable or
		// owner-only; executable templates are not supported.
		if action.Mode != "" {
			if _, allowed := allowedTemplateModes[action.Mode]; !allowed {
				add(prefix+".mode", "must be one of 0600, 0640, 0644")
			}
		}
		rejectFields(prefix, []bool{
			action.Source != "", action.Src != "", action.StripComponents != 0, action.Unit != "", action.Name != "", action.Port != 0, action.Proto != "",
			action.CN != "", action.CNParam != "", action.Cert != "", action.Key != "", action.Days != 0,
		}, add)
	case "systemd_enable":
		validateUnit(prefix+".unit", action.Unit, add)
		rejectFields(prefix, []bool{
			action.Source != "", action.Src != "", action.Dest != "", action.StripComponents != 0, action.Template != "", action.Name != "", action.Port != 0, action.Proto != "",
			action.Mode != "", action.CN != "", action.CNParam != "", action.Cert != "", action.Key != "", action.Days != 0,
		}, add)
	case "systemd_restart":
		validateUnit(prefix+".unit", action.Unit, add)
		rejectFields(prefix, []bool{
			action.Source != "", action.Src != "", action.Dest != "", action.StripComponents != 0, action.Template != "", action.Name != "", action.Port != 0, action.Proto != "",
			action.Mode != "", action.CN != "", action.CNParam != "", action.Cert != "", action.Key != "", action.Days != 0,
		}, add)
	case "user_create":
		if !userNamePattern.MatchString(action.Name) {
			add(prefix+".name", "must match ^[a-z_][a-z0-9_-]*$")
		}
		rejectFields(prefix, []bool{
			action.Source != "", action.Src != "", action.Dest != "", action.StripComponents != 0, action.Template != "", action.Unit != "", action.Port != 0, action.Proto != "",
			action.Mode != "", action.CN != "", action.CNParam != "", action.Cert != "", action.Key != "", action.Days != 0,
		}, add)
	case "firewall_allow":
		if action.Port < 1 || action.Port > 65535 {
			add(prefix+".port", "must be between 1 and 65535")
		}
		if action.Proto != "tcp" && action.Proto != "udp" {
			add(prefix+".proto", "must be tcp or udp")
		}
		rejectFields(prefix, []bool{
			action.Source != "", action.Src != "", action.Dest != "", action.StripComponents != 0, action.Template != "", action.Unit != "", action.Name != "",
			action.Mode != "", action.CN != "", action.CNParam != "", action.Cert != "", action.Key != "", action.Days != 0,
		}, add)
	default:
		add(prefix+".do", fmt.Sprintf("unknown action %q", action.Do))
	}
}

func rejectFields(prefix string, unexpected []bool, add func(string, string)) {
	for _, present := range unexpected {
		if present {
			add(prefix, "contains fields not allowed for this action")
			return
		}
	}
}

func validateSourceReference(field, sourceID, requiredKind string, sourceKinds map[string]string, add func(string, string)) {
	if sourceID == "" {
		add(field, "source is required")
		return
	}
	kind, exists := sourceKinds[sourceID]
	if !exists {
		add(field, fmt.Sprintf("unknown source %q", sourceID))
		return
	}
	if kind != requiredKind {
		add(field, fmt.Sprintf("source %q must be of kind %s", sourceID, requiredKind))
	}
}

func validateDest(field, dest string, add func(string, string)) {
	if !destPattern.MatchString(dest) {
		add(field, "must match ^/[A-Za-z0-9._/+-]{1,200}$")
		return
	}
	for _, segment := range strings.Split(dest, "/") {
		if segment == ".." {
			add(field, "must not contain a .. segment")
			return
		}
	}
}

func validateUnit(field, unit string, add func(string, string)) {
	if !unitPattern.MatchString(unit) {
		add(field, `must match ^[a-z0-9][a-z0-9@._-]{0,99}\.service$`)
	}
}

func validateCheck(prefix string, check Check, add func(string, string)) {
	hasUnit := check.Unit != ""
	hasMethod := check.Method != ""
	hasPort := check.Port != 0
	hasPath := check.Path != ""
	hasScheme := check.Scheme != ""
	hasExpect := len(check.Expect) > 0
	hasSHA := check.SHA256 != ""

	switch check.Kind {
	case "systemd_active":
		validateUnit(prefix+".unit", check.Unit, add)
		if hasMethod || hasPort || hasPath || hasScheme || hasExpect || hasSHA {
			add(prefix, "contains fields not allowed for systemd_active")
		}
	case "tcp_listen":
		if check.Port < 1 || check.Port > 65535 {
			add(prefix+".port", "must be between 1 and 65535")
		}
		if hasUnit || hasMethod || hasPath || hasScheme || hasExpect || hasSHA {
			add(prefix, "contains fields not allowed for tcp_listen")
		}
	case "http_get":
		if check.Port < 1 || check.Port > 65535 {
			add(prefix+".port", "must be between 1 and 65535")
		}
		if check.Method != "" && check.Method != "GET" {
			add(prefix+".method", "must be GET")
		}
		if check.Scheme != "" && check.Scheme != "http" && check.Scheme != "https" {
			add(prefix+".scheme", "must be http or https")
		}
		validateHTTPPath(prefix+".path", check.Path, add)
		if len(check.Expect) == 0 {
			add(prefix+".expect", "at least one expected HTTP status is required")
		}
		for i, status := range check.Expect {
			if status < 100 || status > 599 {
				add(fmt.Sprintf("%s.expect[%d]", prefix, i), "must be an HTTP status between 100 and 599")
			}
		}
		if hasUnit || hasSHA {
			add(prefix, "contains fields not allowed for http_get")
		}
	case "file_sha256":
		validateSafePath(prefix+".path", check.Path, add)
		if !sha256Pattern.MatchString(check.SHA256) {
			add(prefix+".sha256", "must be 64 lowercase hex characters")
		}
		if hasUnit || hasMethod || hasPort || hasScheme || hasExpect {
			add(prefix, "contains fields not allowed for file_sha256")
		}
	case "cluster_members":
		if hasUnit || hasMethod || hasPort || hasPath || hasScheme || hasExpect || hasSHA {
			add(prefix, "contains fields not allowed for cluster_members")
		}
	default:
		add(prefix+".kind", "must be one of systemd_active, tcp_listen, http_get, file_sha256, cluster_members")
	}
}

func validateHTTPPath(field, path string, add func(string, string)) {
	if path == "" {
		add(field, "path is required")
		return
	}
	if !strings.HasPrefix(path, "/") {
		add(field, "path must start with /")
		return
	}
	if strings.IndexFunc(path, func(r rune) bool {
		return r <= 0x20 || r == 0x7f
	}) >= 0 {
		add(field, "path must not contain whitespace or control characters")
	}
}

func validateSafePath(field, path string, add func(string, string)) {
	if path == "" {
		add(field, "path is required")
		return
	}
	if !strings.HasPrefix(path, "/") {
		add(field, "path must start with /")
		return
	}
	if strings.IndexFunc(path, func(r rune) bool {
		return r <= 0x20 || r == 0x7f
	}) >= 0 {
		add(field, "path must not contain whitespace or control characters")
		return
	}
	for _, segment := range strings.Split(path, "/") {
		if segment == ".." {
			add(field, "must not contain a .. segment")
			return
		}
	}
}
