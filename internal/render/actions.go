package render

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"regexp"
	"strings"
	"text/template"
	"text/template/parse"

	"github.com/whoisaliaga/vmforge/internal/catalog"
	"github.com/whoisaliaga/vmforge/internal/topology"
)

//go:embed vmforge-actions.py
var actionsInterpreter []byte

//go:embed templates
var templateFiles embed.FS

const (
	// ActionsInterpreterPath is where the fixed actions interpreter is written.
	ActionsInterpreterPath = "/usr/local/sbin/vmforge-actions"
	// ActionsDocumentPath is where the typed actions data document is written.
	ActionsDocumentPath = "/etc/vmforge/actions.json"

	actionsInterpreterMode = "0755"
	actionsDocumentMode    = "0644"
	templateFileMode       = "0644"
)

var (
	actionPathPattern   = regexp.MustCompile(`^/[A-Za-z0-9._/+-]{1,200}$`)
	actionSHA256Pattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
	actionUnitPattern   = regexp.MustCompile(`^[a-z0-9][a-z0-9@._-]{0,99}\.service$`)
	actionCNPattern     = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]{0,251}[A-Za-z0-9])?$`)
	templateIDPattern   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
	allowedActionHosts  = map[string]struct{}{"github.com": {}}
	allowedActionModes  = map[string]struct{}{"0644": {}, "0755": {}, "0600": {}, "0640": {}}
)

// Action is one typed runtime action executed by the embedded interpreter.
type Action interface {
	isAction()
}

// FetchArchive downloads, verifies, and extracts a pinned archive.
type FetchArchive struct {
	Do              string `json:"do"`
	URL             string `json:"url"`
	SHA256          string `json:"sha256"`
	Dest            string `json:"dest"`
	StripComponents int    `json:"strip_components"`
}

func (FetchArchive) isAction() {}

// FetchFile downloads a pinned file, verifies its sha256, and atomically
// installs it at Dest with Mode (one of 0644, 0755, 0600, 0640). An existing
// Dest is replaced atomically only after the hash matches; a failure leaves
// nothing at Dest.
type FetchFile struct {
	Do     string `json:"do"`
	URL    string `json:"url"`
	SHA256 string `json:"sha256"`
	Dest   string `json:"dest"`
	Mode   string `json:"mode"`
}

func (FetchFile) isAction() {}

// InstallFile atomically installs a staged regular file at Dest with Mode (one
// of 0644, 0755, 0600, 0640). It is used to defer a role file until after
// cloud-init has installed packages, so package postinst scripts do not see a
// configuration whose dependencies are created later by actions.
type InstallFile struct {
	Do   string `json:"do"`
	Src  string `json:"src"`
	Dest string `json:"dest"`
	Mode string `json:"mode"`
}

func (InstallFile) isAction() {}

// SelfSignedCert generates a self-signed certificate and private key with
// OpenSSL. The key ends with mode 0600 (created under a restrictive umask)
// and the certificate with mode 0644. Existing files are overwritten only by
// atomically replacing each destination.
type SelfSignedCert struct {
	Do   string `json:"do"`
	CN   string `json:"cn"`
	Cert string `json:"cert"`
	Key  string `json:"key"`
	Days int    `json:"days"`
}

func (SelfSignedCert) isAction() {}

// SystemdEnable reloads systemd and enables a unit now.
type SystemdEnable struct {
	Do   string `json:"do"`
	Unit string `json:"unit"`
}

func (SystemdEnable) isAction() {}

// SystemdRestart reloads systemd and restarts a unit.
type SystemdRestart struct {
	Do   string `json:"do"`
	Unit string `json:"unit"`
}

func (SystemdRestart) isAction() {}

// FirewallRule permits one TCP or UDP port.
type FirewallRule struct {
	Port  int    `json:"port"`
	Proto string `json:"proto"`
}

// FirewallApply applies a default incoming policy and allows a set of ports.
type FirewallApply struct {
	Do      string         `json:"do"`
	Default string         `json:"default"`
	Allow   []FirewallRule `json:"allow"`
}

func (FirewallApply) isAction() {}

// MarshalJSON keeps an empty allow list encoded as [] instead of null.
func (a FirewallApply) MarshalJSON() ([]byte, error) {
	type firewallApply FirewallApply
	normalized := firewallApply(a)
	if normalized.Allow == nil {
		normalized.Allow = []FirewallRule{}
	}
	return json.Marshal(normalized)
}

// ActionsDocument is the data document read by the actions interpreter.
type ActionsDocument struct {
	Actions []Action `json:"actions"`
}

// MarshalJSON keeps an empty actions list encoded as [] instead of null.
func (d ActionsDocument) MarshalJSON() ([]byte, error) {
	type actionsDocument ActionsDocument
	normalized := actionsDocument(d)
	if normalized.Actions == nil {
		normalized.Actions = []Action{}
	}
	return json.Marshal(normalized)
}

// Validate checks every action with the same fixed rules as the interpreter.
func (d ActionsDocument) Validate() error {
	var problems []string
	for i, action := range d.Actions {
		if action == nil {
			problems = append(problems, fmt.Sprintf("actions[%d]: action is required", i))
			continue
		}
		if err := validateAction(action); err != nil {
			problems = append(problems, fmt.Sprintf("actions[%d]: %v", i, err))
		}
	}
	if len(problems) > 0 {
		return errors.New(strings.Join(problems, "; "))
	}
	return nil
}

// ValidateActions checks every action with the same fixed rules as the interpreter.
func ValidateActions(document ActionsDocument) error {
	return document.Validate()
}

func validateAction(action Action) error {
	switch typed := action.(type) {
	case FetchArchive:
		if typed.Do != "fetch_archive" {
			return fmt.Errorf("do: must be fetch_archive")
		}
		if err := validateActionURL(typed.URL); err != nil {
			return err
		}
		if !actionSHA256Pattern.MatchString(typed.SHA256) {
			return fmt.Errorf("sha256: must be 64 lowercase hex characters")
		}
		if err := validateActionPath(typed.Dest); err != nil {
			return err
		}
		if typed.StripComponents < 0 || typed.StripComponents > 3 {
			return fmt.Errorf("strip_components: must be between 0 and 3")
		}
		return nil
	case FetchFile:
		if typed.Do != "fetch_file" {
			return fmt.Errorf("do: must be fetch_file")
		}
		if err := validateActionURL(typed.URL); err != nil {
			return err
		}
		if !actionSHA256Pattern.MatchString(typed.SHA256) {
			return fmt.Errorf("sha256: must be 64 lowercase hex characters")
		}
		if err := validateActionPathField("dest", typed.Dest); err != nil {
			return err
		}
		if _, allowed := allowedActionModes[typed.Mode]; !allowed {
			return fmt.Errorf("mode: must be one of 0640, 0600, 0644, 0755")
		}
		return nil
	case InstallFile:
		if typed.Do != "install_file" {
			return fmt.Errorf("do: must be install_file")
		}
		if err := validateActionPathField("src", typed.Src); err != nil {
			return err
		}
		if err := validateActionPathField("dest", typed.Dest); err != nil {
			return err
		}
		if _, allowed := allowedActionModes[typed.Mode]; !allowed {
			return fmt.Errorf("mode: must be one of 0640, 0600, 0644, 0755")
		}
		return nil
	case SelfSignedCert:
		if typed.Do != "selfsigned_cert" {
			return fmt.Errorf("do: must be selfsigned_cert")
		}
		if !actionCNPattern.MatchString(typed.CN) {
			return fmt.Errorf("cn: must match ^[A-Za-z0-9]([A-Za-z0-9.-]{0,251}[A-Za-z0-9])?$")
		}
		if err := validateActionPathField("cert", typed.Cert); err != nil {
			return err
		}
		if err := validateActionPathField("key", typed.Key); err != nil {
			return err
		}
		if typed.Days < 1 || typed.Days > 3650 {
			return fmt.Errorf("days: must be between 1 and 3650")
		}
		return nil
	case SystemdEnable:
		if typed.Do != "systemd_enable" {
			return fmt.Errorf("do: must be systemd_enable")
		}
		if err := validateActionUnit(typed.Unit); err != nil {
			return err
		}
		return nil
	case SystemdRestart:
		if typed.Do != "systemd_restart" {
			return fmt.Errorf("do: must be systemd_restart")
		}
		if err := validateActionUnit(typed.Unit); err != nil {
			return err
		}
		return nil
	case FirewallApply:
		if typed.Do != "firewall_apply" {
			return fmt.Errorf("do: must be firewall_apply")
		}
		if typed.Default != "deny" && typed.Default != "allow" {
			return fmt.Errorf("default: must be deny or allow")
		}
		for i, rule := range typed.Allow {
			prefix := fmt.Sprintf("allow[%d]", i)
			if rule.Port < 1 || rule.Port > 65535 {
				return fmt.Errorf("%s.port: must be between 1 and 65535", prefix)
			}
			if rule.Proto != "tcp" && rule.Proto != "udp" {
				return fmt.Errorf("%s.proto: must be tcp or udp", prefix)
			}
		}
		return nil
	default:
		return fmt.Errorf("unknown action %T", action)
	}
}

func validateActionURL(raw string) error {
	for i := 0; i < len(raw); i++ {
		if raw[i] <= 0x20 || raw[i] == 0x7f {
			return fmt.Errorf("url: must not contain whitespace or control characters")
		}
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("url: must be a valid URL: %v", err)
	}
	if parsed.Scheme != "https" {
		return fmt.Errorf("url: must use https")
	}
	if parsed.User != nil {
		return fmt.Errorf("url: must not include credentials")
	}
	host := strings.ToLower(parsed.Hostname())
	if host == "" {
		return fmt.Errorf("url: must include a host")
	}
	if _, allowed := allowedActionHosts[host]; !allowed {
		return fmt.Errorf("url: host %q is not allowed", host)
	}
	return nil
}

func validateActionPath(path string) error {
	return validateActionPathField("dest", path)
}

func validateActionPathField(field, path string) error {
	if !actionPathPattern.MatchString(path) {
		return fmt.Errorf("%s: must match ^/[A-Za-z0-9._/+-]{1,200}$", field)
	}
	for _, segment := range strings.Split(path, "/") {
		if segment == ".." {
			return fmt.Errorf("%s: must not contain a .. segment", field)
		}
	}
	return nil
}

func validateActionUnit(unit string) error {
	if !actionUnitPattern.MatchString(unit) {
		return fmt.Errorf("unit: must match ^[a-z0-9][a-z0-9@._-]{0,99}\\.service$")
	}
	return nil
}

// InterpreterScript returns a copy of the embedded actions interpreter.
func InterpreterScript() []byte {
	return append([]byte(nil), actionsInterpreter...)
}

// TemplateFS returns the embedded role template filesystem rooted at templates/.
func TemplateFS() fs.FS {
	sub, err := fs.Sub(templateFiles, "templates")
	if err != nil {
		panic(fmt.Sprintf("render: embedded templates: %v", err))
	}
	return sub
}

// File is one template file rendered by FromRole.
type File struct {
	Path    string
	Mode    string
	Content []byte
}

// RoleArtifacts is the compiled, typed output of one resolved catalog role.
type RoleArtifacts struct {
	Packages []string
	Actions  []Action
	Files    []File
}

// FromRole compiles a resolved role into packages, typed runtime actions, and
// fixed template files. Template parameters are passed only as data to
// text/template; they never reach actions or command lines. An optional
// TemplateContext supplies the node, peer, provider, and secret data; without
// one only the resolved role parameters are available.
func FromRole(resolved catalog.ResolvedRole, templates fs.FS, contexts ...topology.TemplateContext) (RoleArtifacts, error) {
	if len(contexts) > 1 {
		return RoleArtifacts{}, fmt.Errorf("role %q: at most one template context is allowed", resolved.Role.Role)
	}
	context := defaultTemplateContext(resolved)
	if len(contexts) == 1 {
		context = contexts[0]
	}
	artifacts := RoleArtifacts{
		Packages: append([]string(nil), resolved.Role.Packages...),
	}
	sources := make(map[string]catalog.Source, len(resolved.Role.Sources))
	for _, source := range resolved.Role.Sources {
		sources[source.ID] = source
	}

	for i, action := range resolved.Role.Actions {
		prefix := fmt.Sprintf("actions[%d]", i)
		switch action.Do {
		case "fetch_archive":
			source, exists := sources[action.Source]
			if !exists {
				return RoleArtifacts{}, fmt.Errorf("%s: unknown source %q", prefix, action.Source)
			}
			if source.Kind != "archive" {
				return RoleArtifacts{}, fmt.Errorf("%s: source %q must be of kind archive", prefix, action.Source)
			}
			runtimeAction := FetchArchive{
				Do:              "fetch_archive",
				URL:             source.URL,
				SHA256:          source.SHA256,
				Dest:            action.Dest,
				StripComponents: action.StripComponents,
			}
			if err := validateAction(runtimeAction); err != nil {
				return RoleArtifacts{}, fmt.Errorf("%s: %w", prefix, err)
			}
			artifacts.Actions = append(artifacts.Actions, runtimeAction)
		case "fetch_file":
			source, exists := sources[action.Source]
			if !exists {
				return RoleArtifacts{}, fmt.Errorf("%s: unknown source %q", prefix, action.Source)
			}
			if source.Kind != "file" {
				return RoleArtifacts{}, fmt.Errorf("%s: source %q must be of kind file", prefix, action.Source)
			}
			runtimeAction := FetchFile{
				Do:     "fetch_file",
				URL:    source.URL,
				SHA256: source.SHA256,
				Dest:   action.Dest,
				Mode:   action.Mode,
			}
			if err := validateAction(runtimeAction); err != nil {
				return RoleArtifacts{}, fmt.Errorf("%s: %w", prefix, err)
			}
			artifacts.Actions = append(artifacts.Actions, runtimeAction)
		case "selfsigned_cert":
			cn := action.CN
			if action.CNParam != "" {
				value, exists := resolved.Params[action.CNParam]
				if !exists {
					return RoleArtifacts{}, fmt.Errorf("%s: cn_param references unknown parameter %q", prefix, action.CNParam)
				}
				text, ok := value.(string)
				if !ok {
					return RoleArtifacts{}, fmt.Errorf("%s: cn_param parameter %q must be a string", prefix, action.CNParam)
				}
				cn = text
			}
			runtimeAction := SelfSignedCert{
				Do:   "selfsigned_cert",
				CN:   cn,
				Cert: action.Cert,
				Key:  action.Key,
				Days: action.Days,
			}
			if err := validateAction(runtimeAction); err != nil {
				return RoleArtifacts{}, fmt.Errorf("%s: %w", prefix, err)
			}
			artifacts.Actions = append(artifacts.Actions, runtimeAction)
		case "systemd_enable":
			runtimeAction := SystemdEnable{Do: "systemd_enable", Unit: action.Unit}
			if err := validateAction(runtimeAction); err != nil {
				return RoleArtifacts{}, fmt.Errorf("%s: %w", prefix, err)
			}
			artifacts.Actions = append(artifacts.Actions, runtimeAction)
		case "systemd_restart":
			runtimeAction := SystemdRestart{Do: "systemd_restart", Unit: action.Unit}
			if err := validateAction(runtimeAction); err != nil {
				return RoleArtifacts{}, fmt.Errorf("%s: %w", prefix, err)
			}
			artifacts.Actions = append(artifacts.Actions, runtimeAction)
		case "install_file":
			runtimeAction := InstallFile{
				Do:   "install_file",
				Src:  action.Src,
				Dest: action.Dest,
				Mode: action.Mode,
			}
			if err := validateAction(runtimeAction); err != nil {
				return RoleArtifacts{}, fmt.Errorf("%s: %w", prefix, err)
			}
			artifacts.Actions = append(artifacts.Actions, runtimeAction)
		case "write_template":
			if templates == nil {
				return RoleArtifacts{}, fmt.Errorf("%s: template filesystem is required", prefix)
			}
			if !templateIDPattern.MatchString(action.Template) {
				return RoleArtifacts{}, fmt.Errorf("%s.template: must match ^[A-Za-z0-9][A-Za-z0-9._-]*$", prefix)
			}
			if err := validateActionPath(action.Dest); err != nil {
				return RoleArtifacts{}, fmt.Errorf("%s: %w", prefix, err)
			}
			mode := templateFileMode
			if action.Mode != "" {
				mode = action.Mode
			}
			content, usesSecrets, err := renderRoleTemplate(templates, resolved.Role.Role, action.Template, context)
			if err != nil {
				return RoleArtifacts{}, fmt.Errorf("%s: %w", prefix, err)
			}
			// A generated secret must never land in a file other users can read.
			if usesSecrets && mode != "0600" && mode != "0640" {
				return RoleArtifacts{}, fmt.Errorf("%s: role %q template %q uses .Secrets but would be written with world-readable mode %s (declare mode 0600 or 0640)", prefix, resolved.Role.Role, action.Template, mode)
			}
			artifacts.Files = append(artifacts.Files, File{
				Path:    action.Dest,
				Mode:    mode,
				Content: content,
			})
		default:
			return RoleArtifacts{}, fmt.Errorf("%s.do: unsupported role action %q", prefix, action.Do)
		}
	}

	if err := (ActionsDocument{Actions: artifacts.Actions}).Validate(); err != nil {
		return RoleArtifacts{}, err
	}
	return artifacts, nil
}

func defaultTemplateContext(resolved catalog.ResolvedRole) topology.TemplateContext {
	params := make(map[string]any, len(resolved.Params))
	for name, value := range resolved.Params {
		params[name] = value
	}
	return topology.TemplateContext{
		Params:    params,
		Self:      topology.TemplateSelf{IPs: map[string]string{}},
		Providers: map[string][]topology.TemplateProvider{},
		Secrets:   map[string]string{},
	}
}

// renderRoleTemplate renders a role template and reports whether the template
// references the generated secrets (.Secrets) anywhere.
func renderRoleTemplate(templates fs.FS, roleName, templateID string, context topology.TemplateContext) ([]byte, bool, error) {
	source, err := fs.ReadFile(templates, templateID)
	if err != nil {
		return nil, false, fmt.Errorf("role %q template %q: read template: %w", roleName, templateID, err)
	}
	parsed, err := template.New(templateID).Option("missingkey=error").Parse(string(source))
	if err != nil {
		return nil, false, fmt.Errorf("role %q template %q: parse template: %w", roleName, templateID, err)
	}
	usesSecrets := false
	for _, tpl := range parsed.Templates() {
		if tpl.Tree != nil && nodeReferencesSecrets(tpl.Tree.Root) {
			usesSecrets = true
			break
		}
	}
	data := map[string]any{
		"Params":    context.Params,
		"Self":      context.Self,
		"Peers":     context.Peers,
		"Providers": context.Providers,
		"Secrets":   context.Secrets,
	}
	for name, value := range context.Params {
		if _, reserved := data[name]; reserved {
			continue
		}
		// Compatibility alias: role templates written before the context
		// struct read role parameters directly at the top level.
		data[name] = value
	}
	var output bytes.Buffer
	if err := parsed.Execute(&output, data); err != nil {
		return nil, false, fmt.Errorf("role %q template %q: render template: %w", roleName, templateID, err)
	}
	return output.Bytes(), usesSecrets, nil
}

// nodeReferencesSecrets walks a parsed template tree looking for any field or
// variable path that goes through .Secrets. Plain text (TextNode) is ignored, so
// the word in a comment does not count; a false positive on an unrelated field
// that is also named Secrets is accepted on purpose (conservative).
func nodeReferencesSecrets(node parse.Node) bool {
	switch n := node.(type) {
	case nil:
		return false
	case *parse.ListNode:
		if n == nil {
			return false
		}
		for _, child := range n.Nodes {
			if nodeReferencesSecrets(child) {
				return true
			}
		}
	case *parse.ActionNode:
		return nodeReferencesSecrets(n.Pipe)
	case *parse.IfNode:
		return branchReferencesSecrets(&n.BranchNode)
	case *parse.RangeNode:
		return branchReferencesSecrets(&n.BranchNode)
	case *parse.WithNode:
		return branchReferencesSecrets(&n.BranchNode)
	case *parse.TemplateNode:
		return nodeReferencesSecrets(n.Pipe)
	case *parse.PipeNode:
		if n == nil {
			return false
		}
		for _, decl := range n.Decl {
			if nodeReferencesSecrets(decl) {
				return true
			}
		}
		for _, cmd := range n.Cmds {
			if nodeReferencesSecrets(cmd) {
				return true
			}
		}
	case *parse.CommandNode:
		for _, arg := range n.Args {
			if nodeReferencesSecrets(arg) {
				return true
			}
		}
	case *parse.FieldNode:
		return identifiersReferenceSecrets(n.Ident)
	case *parse.VariableNode:
		return identifiersReferenceSecrets(n.Ident)
	case *parse.ChainNode:
		return identifiersReferenceSecrets(n.Field) || nodeReferencesSecrets(n.Node)
	}
	return false
}

func branchReferencesSecrets(branch *parse.BranchNode) bool {
	return nodeReferencesSecrets(branch.Pipe) || nodeReferencesSecrets(branch.List) || nodeReferencesSecrets(branch.ElseList)
}

func identifiersReferenceSecrets(idents []string) bool {
	for _, ident := range idents {
		if ident == "Secrets" {
			return true
		}
	}
	return false
}

func encodeActionsDocument(document ActionsDocument) ([]byte, error) {
	encoded, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(encoded, '\n'), nil
}
