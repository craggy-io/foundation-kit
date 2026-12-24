// Package manifest parses and validates bundle.yaml. It knows the manifest's fields
// only: it never interprets a kind or opens a contribution's file.
package manifest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/craggy-io/foundation-kit/internal/strictyaml"
)

const (
	// FileName is the manifest's name. It must be at the root of the bundle.
	FileName = "bundle.yaml"

	// APIVersion is the original flat manifest format.
	APIVersion     = "craggy.io/bundle/v1"
	GroupedVersion = "craggy.io/bundle/v2"

	// AssetsDir is the directory at the bundle root that holds assets.
	AssetsDir = "assets"
)

// ImageTypes are the extensions metadata.image may have.
var ImageTypes = []string{".svg", ".png"}

// Codes reported by this package. They match the codes declared in
// bundle/diagnostic.go.
const (
	codeInvalid       = "bundle.manifest_invalid"
	codePathForbidden = "bundle.path_forbidden"
	codeDuplicateID   = "bundle.duplicate_id"
)

// idPattern is the form of bundle, dependency and contribution IDs. It excludes "#",
// which separates the parts of a reference, and "/" and spaces, so that an ID can
// be used safely in paths and logs.
var idPattern = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9._-]*[A-Za-z0-9])?$`)

// digestPattern is the form produced by internal/digest.
var digestPattern = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// ValidID reports whether id can be a bundle, provider or contribution ID.
func ValidID(id string) bool { return idPattern.MatchString(id) }

// typeRefPattern is the form of a dataset type a data_schemas entry
// names: name@version. The harness's datasets package owns the concept;
// this package checks only the form, as it checks the form of an ID.
var typeRefPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]*@\d+$`)

// ValidTypeRef reports whether s has the form of a dataset type ref.
func ValidTypeRef(s string) bool { return typeRefPattern.MatchString(s) }

// Manifest is the parsed form of bundle.yaml.
type Manifest struct {
	APIVersion    string         `yaml:"apiVersion"`
	Metadata      Metadata       `yaml:"metadata"`
	Title         string         `yaml:"title,omitempty"`
	Description   string         `yaml:"description,omitempty"`
	Tags          []string       `yaml:"tags,omitempty"`
	Trigger       any            `yaml:"trigger,omitempty"`
	Application   *Contribution  `yaml:"application,omitempty"`
	Dependencies  []Dependency   `yaml:"dependencies,omitempty"`
	Contributions []Contribution `yaml:"contributions,omitempty"`
	Contracts     []Declaration  `yaml:"contracts,omitempty"`
	Resources     []Declaration  `yaml:"resources,omitempty"`
	Attachments   []Declaration  `yaml:"attachments,omitempty"`
	DataSchemas   []DataSchema   `yaml:"data_schemas,omitempty"`
}

// DataSchema declares one dataset schema the bundle supplies: the type
// it claims and the file that holds it. The file is never opened here;
// the host's dataset validator reads it and holds the entry to it.
type DataSchema struct {
	Type     string              `yaml:"type"`            // required; name@version
	Path     string              `yaml:"path"`            // required; relative to the bundle root, outside assets/
	Title    string              `yaml:"title,omitempty"` // optional; must equal the file's, checked by the host
	Producer *DataSchemaProducer `yaml:"producer,omitempty"`

	// TitleSet reports whether title was written, so a host can hold a
	// written title to the file's without treating an absent one as "".
	TitleSet bool `yaml:"-"`
	// Line is where the entry starts in bundle.yaml, for diagnostics.
	Line int `yaml:"-"`
}

// DataSchemaProducer is declarative production metadata for a schema: a
// template a producer may use, the datasets it reads from, and how
// often fresh data is wanted. Nothing in this package acts on it.
type DataSchemaProducer struct {
	Template string   `yaml:"template"` // required within producer, checked by the host
	From     []string `yaml:"from,omitempty"`
	Cadence  string   `yaml:"cadence,omitempty"`
}

// Entries returns the bundle's one application or its contribution list.
func (m *Manifest) Entries() []Contribution {
	if m.APIVersion == GroupedVersion {
		out := make([]Contribution, 0, len(m.Contracts)+len(m.Resources)+len(m.Attachments))
		for _, group := range []struct {
			name    string
			entries []Declaration
		}{
			{"contracts", m.Contracts}, {"resources", m.Resources}, {"attachments", m.Attachments},
		} {
			for _, item := range group.entries {
				out = append(out, Contribution{ID: item.ID, Kind: item.Format, Path: item.Path, Assets: item.Assets, Line: item.Line, Section: group.name})
			}
		}
		return out
	}
	if m.Application != nil {
		return []Contribution{*m.Application}
	}
	return m.Contributions
}

// SetEntries keeps the single-application form when an edit still has one entry.
func (m *Manifest) SetEntries(entries []Contribution) {
	if m.APIVersion == GroupedVersion {
		m.Contracts, m.Resources, m.Attachments = nil, nil, nil
		for _, item := range entries {
			d := Declaration{ID: item.ID, Format: item.Kind, Path: item.Path, Assets: item.Assets, Line: item.Line}
			switch item.Section {
			case "contracts":
				m.Contracts = append(m.Contracts, d)
			case "attachments":
				m.Attachments = append(m.Attachments, d)
			default:
				m.Resources = append(m.Resources, d)
			}
		}
		return
	}
	if m.Application != nil && len(entries) == 1 {
		m.Application = &entries[0]
		m.Contributions = nil
		return
	}
	m.Application = nil
	m.Contributions = entries
}

// Metadata identifies the bundle.
type Metadata struct {
	ID      string `yaml:"id"`              // required; the bundle's identity
	Version string `yaml:"version"`         // required; the author's release label
	Title   string `yaml:"title,omitempty"` // optional
	// Image is the bundle's display picture, shown across the top of its card: a
	// path under assets/ ending in one of ImageTypes. Optional.
	Image string `yaml:"image,omitempty"`
}

// Dependency declares another bundle that this one's contributions may reference.
type Dependency struct {
	ID     string `yaml:"id"`               // required
	Digest string `yaml:"digest,omitempty"` // optional pin to exact content
}

// Declaration is a file-backed v2 contract, resource or supporting attachment.
// Format identifies the compiler. The consumer owns the content semantics.
type Declaration struct {
	ID     string   `yaml:"id"`
	Format string   `yaml:"format"`
	Path   string   `yaml:"path"`
	Assets []string `yaml:"assets,omitempty"`
	Line   int      `yaml:"-"`
}

// Contribution declares one entry in the bundle.
type Contribution struct {
	Section string   `yaml:"-"`
	ID      string   `yaml:"id"`               // required; unique within the bundle
	Kind    string   `yaml:"kind"`             // required; kind.ParseID validates its form
	Path    string   `yaml:"path"`             // required; relative to the bundle root, outside assets/
	Assets  []string `yaml:"assets,omitempty"` // optional; relative to the bundle root, under assets/

	// Line is where the contribution starts in bundle.yaml, for diagnostics.
	Line int `yaml:"-"`
}

// Diagnostic is a manifest problem. The bundle package converts it to a
// bundle.Diagnostic.
type Diagnostic struct {
	Code         string // one of the code strings declared in bundle/diagnostic.go
	Contribution string // the contribution's ID, if the problem is in one
	Line         int
	Column       int
	Message      string
}

// Parse decodes and validates a manifest, reporting every problem it can find.
//
// It accepts the restricted, JSON-compatible subset of YAML described in package
// strictyaml, and rejects unknown fields. Whether a listed asset exists is checked
// by Load, because this package never opens a contribution's files. If any
// diagnostic is returned, the Manifest may be partial and must not be used except to
// label diagnostics.
func Parse(data []byte) (*Manifest, []Diagnostic) {
	root, yamlDiags := strictyaml.Parse(data)
	p := &parser{}
	for _, d := range yamlDiags {
		p.diags = append(p.diags, Diagnostic{Code: codeInvalid, Line: d.Line, Column: d.Column, Message: d.Message})
	}
	if len(yamlDiags) > 0 {
		return &Manifest{}, p.diags
	}
	if root == nil {
		p.diags = append(p.diags, Diagnostic{Code: codeInvalid, Line: 1, Column: 1, Message: "bundle.yaml is empty"})
		return &Manifest{}, p.diags
	}

	m := &Manifest{}
	var sawAPIVersion, sawMetadata, sawApplication, sawContributions, grouped bool
	group := func(name string, dst *[]Declaration) func(*strictyaml.Node) {
		return func(n *strictyaml.Node) {
			grouped = true
			p.each(n, name, func(item *strictyaml.Node, at string) {
				c := p.entry(item, at, "format")
				*dst = append(*dst, Declaration{ID: c.ID, Format: c.Kind, Path: c.Path, Assets: c.Assets, Line: c.Line})
			})
		}
	}
	p.fields(root, "the manifest", map[string]func(*strictyaml.Node){
		"contracts":   group("contracts", &m.Contracts),
		"resources":   group("resources", &m.Resources),
		"attachments": group("attachments", &m.Attachments),
		"apiVersion":  func(n *strictyaml.Node) { sawAPIVersion = true; m.APIVersion = p.str(n, "apiVersion") },
		"metadata": func(n *strictyaml.Node) {
			sawMetadata = true
			p.metadata(n, &m.Metadata)
		},
		"title":       func(n *strictyaml.Node) { m.Title = p.str(n, "title") },
		"description": func(n *strictyaml.Node) { m.Description = p.str(n, "description") },
		"tags": func(n *strictyaml.Node) {
			p.each(n, "tags", func(item *strictyaml.Node, at string) {
				m.Tags = append(m.Tags, p.str(item, at))
			})
		},
		"trigger": func(n *strictyaml.Node) {
			data, diags := n.JSON()
			for _, d := range diags {
				p.diags = append(p.diags, Diagnostic{Code: codeInvalid, Line: d.Line, Column: d.Column, Message: d.Message})
			}
			if len(diags) == 0 {
				dec := json.NewDecoder(bytes.NewReader(data))
				dec.UseNumber()
				if err := dec.Decode(&m.Trigger); err != nil {
					p.at(n, codeInvalid, "", err.Error())
				} else if m.Trigger, err = concreteNumbers(m.Trigger); err != nil {
					p.at(n, codeInvalid, "", err.Error())
				}
			}
		},
		"application": func(n *strictyaml.Node) {
			sawApplication = true
			entry := p.contribution(n, "application")
			m.Application = &entry
		},
		"dependencies": func(n *strictyaml.Node) {
			p.each(n, "dependencies", func(item *strictyaml.Node, at string) {
				m.Dependencies = append(m.Dependencies, p.dependency(item, at))
			})
		},
		"contributions": func(n *strictyaml.Node) {
			sawContributions = true
			p.each(n, "contributions", func(item *strictyaml.Node, at string) {
				m.Contributions = append(m.Contributions, p.contribution(item, at))
			})
		},
		"data_schemas": func(n *strictyaml.Node) {
			p.each(n, "data_schemas", func(item *strictyaml.Node, at string) {
				m.DataSchemas = append(m.DataSchemas, p.dataSchema(item, at))
			})
		},
	})

	switch {
	case !sawAPIVersion:
		p.at(root, codeInvalid, "", "apiVersion is required")
	case m.APIVersion == GroupedVersion:
		if sawApplication || sawContributions {
			p.at(root, codeInvalid, "", "v2 requires contracts, resources or attachments instead of application or contributions")
		}
	case m.APIVersion == APIVersion && grouped:
		p.at(root, codeInvalid, "", "contracts, resources and attachments require craggy.io/bundle/v2")
	case m.APIVersion != APIVersion && m.APIVersion != "":
		p.at(root, codeInvalid, "", fmt.Sprintf("apiVersion %q is not supported, want %q", m.APIVersion, APIVersion))
	}
	if !sawMetadata {
		p.at(root, codeInvalid, "", "metadata is required")
	}
	if sawApplication && sawContributions {
		p.at(root, codeInvalid, "", "application and contributions cannot both be declared")
	}
	p.checkTags(m.Tags, root)
	p.checkDependencies(m)
	p.checkContributions(m)
	p.checkDataSchemas(m)
	return m, p.diags
}

// Encode writes m as bundle.yaml, in the order Parse reads it. Comments and line
// numbers are not kept.
func Encode(m *Manifest) ([]byte, error) {
	return strictyaml.Marshal(m)
}

// concreteNumbers keeps integral trigger values exact through Encode and Edit.
func concreteNumbers(v any) (any, error) {
	switch x := v.(type) {
	case map[string]any:
		for k, item := range x {
			converted, err := concreteNumbers(item)
			if err != nil {
				return nil, err
			}
			x[k] = converted
		}
		return x, nil
	case []any:
		for i, item := range x {
			converted, err := concreteNumbers(item)
			if err != nil {
				return nil, err
			}
			x[i] = converted
		}
		return x, nil
	case json.Number:
		if strings.ContainsAny(string(x), ".eE") {
			n, err := strconv.ParseFloat(string(x), 64)
			if err != nil {
				return nil, fmt.Errorf("trigger number %s is out of range", x)
			}
			return n, nil
		}
		n, err := strconv.ParseInt(string(x), 10, 64)
		if err != nil {
			return nil, fmt.Errorf("trigger integer %s is out of range", x)
		}
		return n, nil
	default:
		return v, nil
	}
}

type parser struct {
	diags []Diagnostic

	// lines remembers where each dependency and contribution started.
	depLines []int
}

func (p *parser) at(n *strictyaml.Node, code, contribution, msg string) {
	p.diags = append(p.diags, Diagnostic{Code: code, Contribution: contribution, Line: n.Line, Column: n.Column, Message: msg})
}

// fields decodes a mapping, calling the handler for each known key and reporting
// unknown ones.
func (p *parser) fields(n *strictyaml.Node, what string, handlers map[string]func(*strictyaml.Node)) {
	if n.Kind != strictyaml.Mapping {
		p.at(n, codeInvalid, "", fmt.Sprintf("%s must be a mapping, not %s", what, n.Kind))
		return
	}
	for _, pair := range n.Pairs {
		h, ok := handlers[pair.Key]
		if !ok {
			p.diags = append(p.diags, Diagnostic{Code: codeInvalid, Line: pair.Line, Column: pair.Column,
				Message: fmt.Sprintf("unknown field %q in %s", pair.Key, what)})
			continue
		}
		h(pair.Value)
	}
}

func (p *parser) str(n *strictyaml.Node, field string) string {
	if n.Kind != strictyaml.String {
		p.at(n, codeInvalid, "", fmt.Sprintf("%s must be a string, not %s; quote it if it should be text", field, n.Kind))
		return ""
	}
	return n.Value
}

func (p *parser) each(n *strictyaml.Node, field string, fn func(item *strictyaml.Node, at string)) {
	if n.Kind == strictyaml.Null {
		return
	}
	if n.Kind != strictyaml.Sequence {
		p.at(n, codeInvalid, "", fmt.Sprintf("%s must be a sequence, not %s", field, n.Kind))
		return
	}
	for i, item := range n.Items {
		fn(item, fmt.Sprintf("%s[%d]", field, i))
	}
}

func (p *parser) metadata(n *strictyaml.Node, md *Metadata) {
	var sawID, sawVersion bool
	p.fields(n, "metadata", map[string]func(*strictyaml.Node){
		"id":      func(v *strictyaml.Node) { sawID = true; md.ID = p.str(v, "metadata.id") },
		"version": func(v *strictyaml.Node) { sawVersion = true; md.Version = p.str(v, "metadata.version") },
		"title":   func(v *strictyaml.Node) { md.Title = p.str(v, "metadata.title") },
		"image": func(v *strictyaml.Node) {
			md.Image = p.str(v, "metadata.image")
			p.checkImage(v, md.Image)
		},
	})
	if n.Kind != strictyaml.Mapping {
		return
	}
	if !sawID {
		p.at(n, codeInvalid, "", "metadata.id is required")
	} else if md.ID != "" && !ValidID(md.ID) {
		p.at(n, codeInvalid, "", fmt.Sprintf("metadata.id %q is invalid: %s", md.ID, idRule))
	} else if md.ID == "" {
		p.at(n, codeInvalid, "", "metadata.id must not be empty")
	}
	if !sawVersion {
		p.at(n, codeInvalid, "", "metadata.version is required")
	} else if md.Version == "" {
		p.at(n, codeInvalid, "", "metadata.version must not be empty")
	}
}

// checkImage reports a metadata.image that isn't an asset of an image type.
func (p *parser) checkImage(n *strictyaml.Node, image string) {
	switch {
	case n.Kind != strictyaml.String:
		// Already reported by str.
	case !local(image):
		p.at(n, codePathForbidden, "", fmt.Sprintf("metadata.image %q must be a slash-separated path inside the bundle", image))
	case !inAssets(image):
		p.at(n, codePathForbidden, "", fmt.Sprintf("metadata.image %q must be under %s/", image, AssetsDir))
	case !slices.Contains(ImageTypes, strings.ToLower(path.Ext(image))):
		p.at(n, codeInvalid, "", fmt.Sprintf("metadata.image %q must end in one of %s", image, strings.Join(ImageTypes, ", ")))
	}
}

const idRule = "use letters, digits, '.', '_' and '-', starting and ending with a letter or digit"

func (p *parser) dependency(n *strictyaml.Node, at string) Dependency {
	var d Dependency
	p.fields(n, at, map[string]func(*strictyaml.Node){
		"id":     func(v *strictyaml.Node) { d.ID = p.str(v, at+".id") },
		"digest": func(v *strictyaml.Node) { d.Digest = p.str(v, at+".digest") },
	})
	p.depLines = append(p.depLines, n.Line)
	if n.Kind != strictyaml.Mapping {
		return d
	}
	switch {
	case d.ID == "":
		p.at(n, codeInvalid, "", at+".id is required")
	case !ValidID(d.ID):
		p.at(n, codeInvalid, "", fmt.Sprintf("%s.id %q is invalid: %s", at, d.ID, idRule))
	}
	if d.Digest != "" && !digestPattern.MatchString(d.Digest) {
		p.at(n, codeInvalid, "", fmt.Sprintf("%s.digest %q is invalid: want sha256:<64 lower-case hex digits>", at, d.Digest))
	}
	return d
}

func (p *parser) contribution(n *strictyaml.Node, at string) Contribution {
	return p.entry(n, at, "kind")
}

func (p *parser) entry(n *strictyaml.Node, at, format string) Contribution {
	c := Contribution{Line: n.Line}
	var assetNodes []*strictyaml.Node
	p.fields(n, at, map[string]func(*strictyaml.Node){
		"id":   func(v *strictyaml.Node) { c.ID = p.str(v, at+".id") },
		format: func(v *strictyaml.Node) { c.Kind = p.str(v, at+"."+format) },
		"path": func(v *strictyaml.Node) { c.Path = p.str(v, at+".path") },
		"assets": func(v *strictyaml.Node) {
			p.each(v, at+".assets", func(item *strictyaml.Node, itemAt string) {
				c.Assets = append(c.Assets, p.str(item, itemAt))
				assetNodes = append(assetNodes, item)
			})
		},
	})
	if n.Kind != strictyaml.Mapping {
		return c
	}
	switch {
	case c.ID == "":
		p.at(n, codeInvalid, "", at+".id is required")
	case !ValidID(c.ID):
		p.at(n, codeInvalid, c.ID, fmt.Sprintf("%s.id %q is invalid: %s", at, c.ID, idRule))
	}
	if c.Kind == "" {
		p.at(n, codeInvalid, c.ID, at+"."+format+" is required")
	}
	switch {
	case c.Path == "":
		p.at(n, codeInvalid, c.ID, at+".path is required")
	case !local(c.Path):
		p.at(n, codePathForbidden, c.ID, fmt.Sprintf("%s.path %q must be a slash-separated path inside the bundle", at, c.Path))
	case inAssets(c.Path) || c.Path == AssetsDir:
		p.at(n, codePathForbidden, c.ID, fmt.Sprintf("%s.path %q must be outside %s/", at, c.Path, AssetsDir))
	case c.Path == FileName:
		p.at(n, codePathForbidden, c.ID, fmt.Sprintf("%s.path must not be the manifest", at))
	}
	seen := map[string]bool{}
	for i, a := range c.Assets {
		an := assetNodes[i]
		itemAt := fmt.Sprintf("%s.assets[%d]", at, i)
		switch {
		case a == "":
			// Already reported by str, or an empty string.
			if an.Kind == strictyaml.String {
				p.at(an, codeInvalid, c.ID, itemAt+" must not be empty")
			}
		case !local(a):
			p.at(an, codePathForbidden, c.ID, fmt.Sprintf("%s %q must be a slash-separated path inside the bundle", itemAt, a))
		case !inAssets(a):
			p.at(an, codePathForbidden, c.ID, fmt.Sprintf("%s %q must be under %s/", itemAt, a, AssetsDir))
		case seen[a]:
			p.at(an, codeDuplicateID, c.ID, fmt.Sprintf("%s %q is listed twice", itemAt, a))
		}
		seen[a] = true
	}
	return c
}

// dataSchema parses one data_schemas entry: shape only. The schema
// file is never opened, and producer values are only typed; whether
// the entry agrees with the file is the host's dataset validator's.
func (p *parser) dataSchema(n *strictyaml.Node, at string) DataSchema {
	d := DataSchema{Line: n.Line}
	var sawProducer bool
	p.fields(n, at, map[string]func(*strictyaml.Node){
		"type":  func(v *strictyaml.Node) { d.Type = p.str(v, at+".type") },
		"path":  func(v *strictyaml.Node) { d.Path = p.str(v, at+".path") },
		"title": func(v *strictyaml.Node) { d.TitleSet = true; d.Title = p.str(v, at+".title") },
		"producer": func(v *strictyaml.Node) {
			sawProducer = true
			if v.Kind == strictyaml.Null {
				return
			}
			prod := &DataSchemaProducer{}
			p.fields(v, at+".producer", map[string]func(*strictyaml.Node){
				"template": func(f *strictyaml.Node) { prod.Template = p.str(f, at+".producer.template") },
				"from": func(f *strictyaml.Node) {
					p.each(f, at+".producer.from", func(item *strictyaml.Node, itemAt string) {
						prod.From = append(prod.From, p.str(item, itemAt))
					})
				},
				"cadence": func(f *strictyaml.Node) { prod.Cadence = p.str(f, at+".producer.cadence") },
			})
			d.Producer = prod
		},
	})
	if n.Kind != strictyaml.Mapping {
		return d
	}
	switch {
	case d.Type == "":
		p.at(n, codeInvalid, "", at+".type is required")
	case !ValidTypeRef(d.Type):
		p.at(n, codeInvalid, "", fmt.Sprintf("%s.type %q is not a dataset type (name@version)", at, d.Type))
	}
	switch {
	case d.Path == "":
		p.at(n, codeInvalid, "", at+".path is required")
	case !local(d.Path):
		p.at(n, codePathForbidden, "", fmt.Sprintf("%s.path %q must be a slash-separated path inside the bundle", at, d.Path))
	case inAssets(d.Path) || d.Path == AssetsDir:
		p.at(n, codePathForbidden, "", fmt.Sprintf("%s.path %q must be outside %s/", at, d.Path, AssetsDir))
	case d.Path == FileName:
		p.at(n, codePathForbidden, "", fmt.Sprintf("%s.path must not be the manifest", at))
	}
	if sawProducer && d.Producer != nil {
		seen := map[string]bool{}
		for _, f := range d.Producer.From {
			if seen[f] {
				p.at(n, codeDuplicateID, "", fmt.Sprintf("%s.producer.from lists %q twice", at, f))
			}
			seen[f] = true
		}
	}
	return d
}

func (p *parser) checkDataSchemas(m *Manifest) {
	types := map[string]int{}
	paths := map[string]int{}
	for _, d := range m.DataSchemas {
		if d.Type != "" {
			if line, dup := types[d.Type]; dup {
				p.diags = append(p.diags, Diagnostic{Code: codeDuplicateID, Line: d.Line,
					Message: fmt.Sprintf("data_schemas declares the type %q twice (first on line %d)", d.Type, line)})
			} else {
				types[d.Type] = d.Line
			}
		}
		if d.Path != "" {
			if line, dup := paths[d.Path]; dup {
				p.diags = append(p.diags, Diagnostic{Code: codeDuplicateID, Line: d.Line,
					Message: fmt.Sprintf("data_schemas names the path %q twice (first on line %d)", d.Path, line)})
			} else {
				paths[d.Path] = d.Line
			}
		}
	}
}

func (p *parser) checkDependencies(m *Manifest) {
	seen := map[string]bool{}
	for i, d := range m.Dependencies {
		if d.ID == "" {
			continue
		}
		line := p.depLines[i]
		if d.ID == m.Metadata.ID {
			p.diags = append(p.diags, Diagnostic{Code: codeInvalid, Line: line,
				Message: fmt.Sprintf("dependencies[%d]: a bundle cannot depend on itself", i)})
		}
		if seen[d.ID] {
			p.diags = append(p.diags, Diagnostic{Code: codeDuplicateID, Line: line,
				Message: fmt.Sprintf("dependency %q is declared twice", d.ID)})
		}
		seen[d.ID] = true
	}
}

func (p *parser) checkContributions(m *Manifest) {
	first := map[string]int{}
	for _, c := range m.Entries() {
		if c.ID == "" {
			continue
		}
		if line, dup := first[c.ID]; dup {
			p.diags = append(p.diags, Diagnostic{Code: codeDuplicateID, Contribution: c.ID, Line: c.Line,
				Message: fmt.Sprintf("contribution ID %q is already used on line %d", c.ID, line)})
			continue
		}
		first[c.ID] = c.Line
	}
}

func (p *parser) checkTags(tags []string, at *strictyaml.Node) {
	seen := map[string]bool{}
	for _, tag := range tags {
		if tag == "" || strings.TrimSpace(tag) != tag || seen[tag] {
			p.at(at, codeInvalid, "", fmt.Sprintf("tag %q must be nonempty, trimmed and unique", tag))
		}
		seen[tag] = true
	}
}

// local reports whether path is a clean, slash-separated path inside the bundle.
func local(path string) bool {
	return fs.ValidPath(path) && path != "." && !strings.Contains(path, `\`)
}

func inAssets(path string) bool { return strings.HasPrefix(path, AssetsDir+"/") }
