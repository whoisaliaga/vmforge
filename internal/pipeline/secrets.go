package pipeline

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io/fs"
	"sort"

	"github.com/whoisaliaga/vmforge/internal/catalog"
	"github.com/whoisaliaga/vmforge/internal/render"
	"github.com/whoisaliaga/vmforge/internal/topology"
)

// GenerateSecrets generates one hex secret value per declared secret name.
// The same name always maps to one value for the whole topology build, and
// two builds produce fresh random values.
func GenerateSecrets(roles []catalog.ResolvedRole) (map[string]string, error) {
	sizes := make(map[string]int)
	owners := make(map[string]string)
	for _, resolved := range roles {
		for _, secret := range resolved.Role.Secrets {
			if previous, exists := sizes[secret.Name]; exists {
				if previous != secret.Bytes {
					return nil, fmt.Errorf("secret %q is declared with different byte lengths %d and %d (roles %q and %q)", secret.Name, previous, secret.Bytes, owners[secret.Name], resolved.Role.Role)
				}
				continue
			}
			sizes[secret.Name] = secret.Bytes
			owners[secret.Name] = resolved.Role.Role
		}
	}
	names := make([]string, 0, len(sizes))
	for name := range sizes {
		names = append(names, name)
	}
	sort.Strings(names)
	generated := make(map[string]string, len(names))
	for _, name := range names {
		buffer := make([]byte, sizes[name])
		if _, err := rand.Read(buffer); err != nil {
			return nil, fmt.Errorf("generate secret %q: %w", name, err)
		}
		generated[name] = hex.EncodeToString(buffer)
	}
	return generated, nil
}

func buildNodeRoleArtifacts(node topology.ExpandedNode, resolved []catalog.ResolvedRole, expanded []topology.ExpandedNode, links []topology.Link, secrets map[string]string, templates fs.FS) (render.RoleArtifacts, error) {
	if templates == nil {
		templates = render.TemplateFS()
	}
	var merged render.RoleArtifacts
	packageSeen := make(map[string]struct{})
	fileOwner := make(map[string]string)
	for _, role := range resolved {
		roleName := role.Role.Role
		context := topology.BuildTemplateContext(node, role, expanded, links, secrets)
		artifacts, err := render.FromRole(role, templates, context)
		if err != nil {
			return render.RoleArtifacts{}, fmt.Errorf("node %q role %q: %w", node.Name, roleName, err)
		}
		for _, name := range artifacts.Packages {
			if _, exists := packageSeen[name]; exists {
				continue
			}
			packageSeen[name] = struct{}{}
			merged.Packages = append(merged.Packages, name)
		}
		merged.Actions = append(merged.Actions, artifacts.Actions...)
		for _, file := range artifacts.Files {
			if owner, exists := fileOwner[file.Path]; exists && owner != roleName {
				return render.RoleArtifacts{}, fmt.Errorf("node %q: roles %q and %q both write %q", node.Name, owner, roleName, file.Path)
			}
			fileOwner[file.Path] = roleName
			merged.Files = append(merged.Files, file)
		}
	}
	return merged, nil
}
