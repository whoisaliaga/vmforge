// Package eval runs the reference prompt suite and compares both generation arms.
package eval

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/whoisaliaga/vmforge/internal/policy"
	"github.com/whoisaliaga/vmforge/internal/spec"
	"gopkg.in/yaml.v3"
)

var promptFilenamePattern = regexp.MustCompile(`^([0-9]{2})-([a-z0-9]+(?:-[a-z0-9]+)*)\.yaml$`)

// Prompt couples the user's Spanish text with the reference intent used to
// verify both evaluation arms.
type Prompt struct {
	ID        string
	Order     int
	Text      string
	Reference spec.VMSpec
}

type promptFile struct {
	Prompt string      `yaml:"prompt"`
	Spec   spec.VMSpec `yaml:"spec"`
}

// LoadSuite strictly loads NN-slug.yaml files and validates every reference
// spec against both the VMSpec schema and the default security policy.
func LoadSuite(dir string) ([]Prompt, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("read evaluation suite %q: %w", dir, err)
	}
	suite := make([]Prompt, 0)
	orders := make(map[int]string)
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".yaml") {
			continue
		}
		matches := promptFilenamePattern.FindStringSubmatch(entry.Name())
		if matches == nil {
			return nil, fmt.Errorf("evaluation prompt %q does not match NN-slug.yaml", entry.Name())
		}
		order, err := strconv.Atoi(matches[1])
		if err != nil {
			return nil, fmt.Errorf("parse order in %q: %w", entry.Name(), err)
		}
		if previous, exists := orders[order]; exists {
			return nil, fmt.Errorf("evaluation prompt order %02d is duplicated by %q and %q", order, previous, entry.Name())
		}
		orders[order] = entry.Name()

		path := filepath.Join(dir, entry.Name())
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read evaluation prompt %q: %w", path, err)
		}
		var decoded promptFile
		decoder := yaml.NewDecoder(bytes.NewReader(data))
		decoder.KnownFields(true)
		if err := decoder.Decode(&decoded); err != nil {
			return nil, fmt.Errorf("decode evaluation prompt %q: %w", path, err)
		}
		var extra any
		if err := decoder.Decode(&extra); err != io.EOF {
			if err == nil {
				return nil, fmt.Errorf("decode evaluation prompt %q: only one YAML document is allowed", path)
			}
			return nil, fmt.Errorf("decode evaluation prompt %q: %w", path, err)
		}
		text := strings.TrimSpace(decoded.Prompt)
		if text == "" {
			return nil, fmt.Errorf("evaluation prompt %q: prompt is required", path)
		}
		if validationErrors := spec.Validate(decoded.Spec); len(validationErrors) != 0 {
			return nil, fmt.Errorf("evaluation prompt %q has invalid reference spec: %v", path, validationErrors)
		}
		if violations := policy.Default().Check(decoded.Spec); len(violations) != 0 {
			return nil, fmt.Errorf("evaluation prompt %q violates security policy: %v", path, violations)
		}
		suite = append(suite, Prompt{
			ID:        strings.TrimSuffix(entry.Name(), ".yaml"),
			Order:     order,
			Text:      text,
			Reference: decoded.Spec,
		})
	}
	if len(suite) == 0 {
		return nil, fmt.Errorf("evaluation suite %q contains no NN-slug.yaml prompts", dir)
	}
	sort.Slice(suite, func(i, j int) bool {
		if suite[i].Order != suite[j].Order {
			return suite[i].Order < suite[j].Order
		}
		return suite[i].ID < suite[j].ID
	})
	return suite, nil
}
