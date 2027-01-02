// Package plugin is the kernel's model of plugins: manifests and how they
// are checked, the drivers plugins speak, the permissions the kernel
// enforces, and grants of those permissions with their tiers.
package plugin

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"slices"
)

// MaxManifest bounds a manifest's encoded size.
const MaxManifest = 64 << 10

// Driver is a wire protocol and its version.
type Driver string

const (
	DriverAgent     Driver = "agent/3"
	DriverACP       Driver = "acp/1"
	DriverRouter    Driver = "router/1"
	DriverAdmission Driver = "admission/1"
	DriverProvider  Driver = "provider/1"
	DriverEnvelope  Driver = "envelope/1"
	// DriverInproc is a shipped plugin's function called in the Node.
	DriverInproc Driver = "inproc/1"
)

var drivers = map[Driver]bool{
	DriverAgent: true, DriverACP: true, DriverRouter: true,
	DriverAdmission: true, DriverProvider: true, DriverEnvelope: true, DriverInproc: true,
}

// Manifest is a plugin's vandra-plugin.json.
type Manifest struct {
	Presentation  *Presentation     `json:"presentation,omitempty"`
	Manifest      int               `json:"manifest"`
	ID            string            `json:"id"`
	Name          string            `json:"name"`
	Version       string            `json:"version"`
	Publisher     string            `json:"publisher,omitempty"`
	Vandra        string            `json:"vandra"`
	Driver        Driver            `json:"driver"`
	Run           map[string]Run    `json:"run,omitempty"`
	Files         map[string]string `json:"files,omitempty"`
	DataVersion   int               `json:"data_version"`
	DataDowngrade []int             `json:"data_downgrade,omitempty"`
	Start         string            `json:"start"`
	Placement     string            `json:"placement"`
	Contributes   Contributes       `json:"contributes"`
	Permissions   []Request         `json:"permissions,omitempty"`
	Declares      []string          `json:"declares,omitempty"`
	Config        configDeclaration `json:"config,omitempty"`
	Cleanup       bool              `json:"cleanup,omitempty"`
	// State is a shipped plugin's fixed legacy location under the Node's
	// directory, where it kept its state before it was a plugin.
	State string `json:"state,omitempty"`

	Settings *Config `json:"-"`
	vandra   Range
}

// A second declaration must not replace rules before the compiler sees them.
type configDeclaration []byte

func (c *configDeclaration) UnmarshalJSON(b []byte) error {
	if *c != nil {
		return fmt.Errorf("duplicate config")
	}
	*c = bytes.Clone(b)
	return nil
}

func (c configDeclaration) MarshalJSON() ([]byte, error) {
	return json.RawMessage(c).MarshalJSON()
}

// Run is how a platform starts the plugin.
type Run struct {
	Path string `json:"path"`
}

// Request is a permission a manifest asks for: its name, and the
// constraints that bound a grant of it (methods, types, fields…), which
// the permission's own check reads.
type Request struct {
	Name        string
	Constraints map[string]json.RawMessage
}

func (r *Request) UnmarshalJSON(b []byte) error {
	if err := json.Unmarshal(b, &r.Name); err == nil {
		return nil
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(b, &obj); err != nil {
		return fmt.Errorf("a permission is a name or an object with a name")
	}
	if err := json.Unmarshal(obj["name"], &r.Name); err != nil {
		return fmt.Errorf("a permission object needs a name")
	}
	delete(obj, "name")
	r.Constraints = obj
	return nil
}

func (r Request) MarshalJSON() ([]byte, error) {
	if len(r.Constraints) == 0 {
		return json.Marshal(r.Name)
	}
	obj := map[string]any{"name": r.Name}
	for k, v := range r.Constraints {
		obj[k] = v
	}
	return json.Marshal(obj)
}

// declarations are the capabilities a plugin may declare: shown to a
// person at install, not enforced.
var declarations = map[string]bool{
	"network.outbound": true, "files.read": true, "files.write": true,
	"exec": true, "browser.profile": true,
}

// ParseManifest reads and checks a manifest before anything of the
// plugin runs. shipped allows what only a manifest built into Vandra may
// say: the inproc driver, a legacy state path, a shipped id, and no
// package files.
func ParseManifest(b []byte, shipped bool) (*Manifest, error) {
	if len(b) > MaxManifest {
		return nil, fmt.Errorf("manifest: over %d bytes", MaxManifest)
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var m Manifest
	if err := dec.Decode(&m); err != nil {
		return nil, fmt.Errorf("manifest: %w", err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, fmt.Errorf("manifest: trailing data")
	}
	if err := m.check(shipped); err != nil {
		return nil, fmt.Errorf("manifest %q: %w", m.ID, err)
	}
	return &m, nil
}

func (m *Manifest) check(shipped bool) error {
	if m.Manifest != 1 {
		return fmt.Errorf("manifest: version %d is not 1", m.Manifest)
	}
	if !ValidID(m.ID) {
		return fmt.Errorf("id: lowercase letters, digits and single hyphens, starting with a letter, at most %d", maxIDLen)
	}
	if reservedIDs[m.ID] || (!shipped && shippedIDs[m.ID]) {
		return fmt.Errorf("id: reserved")
	}
	if !validName(m.Name) {
		return fmt.Errorf("name: 1 to 128 bytes of printable UTF-8, no bidirectional formatting")
	}
	if !validVersion(m.Version) {
		return fmt.Errorf("version: %q is not a semantic version without build metadata", m.Version)
	}
	r, err := parseRange(m.Vandra)
	if err != nil {
		return err
	}
	m.vandra = r
	if !drivers[m.Driver] {
		return fmt.Errorf("driver: unknown %q", m.Driver)
	}
	if err := m.checkSource(shipped); err != nil {
		return err
	}
	if m.DataVersion < 0 {
		return fmt.Errorf("data_version: negative")
	}
	for _, v := range m.DataDowngrade {
		if v <= m.DataVersion {
			return fmt.Errorf("data_downgrade: %d is not newer than data_version %d", v, m.DataVersion)
		}
	}
	if m.Start != "eager" && m.Start != "lazy" {
		return fmt.Errorf("start: eager or lazy")
	}
	if m.Placement != "every" && m.Placement != "nodes" {
		return fmt.Errorf("placement: every or nodes")
	}
	if m.Presentation != nil && (!shipped || !m.Presentation.valid()) {
		return fmt.Errorf("invalid plugin presentation")
	}
	if err := checkContributes(m.Contributes, m.Driver, m.ID); err != nil {
		return err
	}
	if err := checkRequests(m.Permissions); err != nil {
		return err
	}
	if err := m.checkLegacy(); err != nil {
		return err
	}
	for _, d := range m.Declares {
		if !declarations[d] {
			return fmt.Errorf("declares: unknown %q", d)
		}
	}
	if shipped && m.Config != nil {
		m.Settings, err = compileConfig(m.Config)
		if err != nil {
			return err
		}
	} else if m.Config != nil {
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(m.Config, &obj); err != nil || obj == nil {
			return fmt.Errorf("config: a JSON schema object")
		}
	}
	return nil
}

// checkSource checks where the plugin's code comes from: a shipped plugin
// is in the vandra binary and has no files; any other has a publisher key
// and runs a listed file, never in the Node's process.
func (m *Manifest) checkSource(shipped bool) error {
	if shipped {
		if len(m.Run) != 0 || len(m.Files) != 0 || m.Publisher != "" {
			return fmt.Errorf("a shipped plugin has no run, files or publisher")
		}
		if m.State != "" {
			if err := checkPath(m.State); err != nil {
				return fmt.Errorf("state: %w", err)
			}
		}
		return nil
	}
	if m.Driver == DriverInproc {
		return fmt.Errorf("driver: %s is for shipped plugins only", DriverInproc)
	}
	if m.State != "" {
		return fmt.Errorf("state: for shipped plugins only")
	}
	if !validPublisher(m.Publisher) {
		return fmt.Errorf("publisher: ed25519:<base64 key>")
	}
	if len(m.Run) == 0 {
		return fmt.Errorf("run: no platform")
	}
	return checkFiles(m.Files, m.Run)
}

func checkRequests(reqs []Request) error {
	seen := map[string]bool{}
	for _, r := range reqs {
		if _, ok := permissions[r.Name]; !ok {
			return fmt.Errorf("permissions: unknown %q", r.Name)
		}
		if seen[r.Name] {
			return fmt.Errorf("permissions: %q twice", r.Name)
		}
		seen[r.Name] = true
		for name, raw := range r.Constraints {
			if err := checkValues(raw); err != nil {
				return fmt.Errorf("permissions: %s: %s: %w", r.Name, name, err)
			}
		}
	}
	return nil
}

// Bounds of a constraint's value list.
const (
	maxValues   = 256
	maxValueLen = 256
)

// checkValues holds a constraint to what a use is checked against: a
// list of the values it may ask for.
func checkValues(raw json.RawMessage) error {
	var values []string
	if err := json.Unmarshal(raw, &values); err != nil || values == nil {
		return fmt.Errorf("a constraint is a list of strings")
	}
	if len(values) > maxValues {
		return fmt.Errorf("over %d values", maxValues)
	}
	for _, v := range values {
		if v == "" || len(v) > maxValueLen {
			return fmt.Errorf("a value is 1 to %d bytes", maxValueLen)
		}
	}
	return nil
}

// checkLegacy holds a plugin of a driver that predates manifests to what
// its protocol carries: the grants a local plugin of that driver may get,
// and no cleanup, which the protocol has no call for.
func (m *Manifest) checkLegacy() error {
	d, ok := localDrivers[m.Driver]
	if !ok {
		return nil
	}
	if m.Cleanup {
		return fmt.Errorf("cleanup: driver %s has no cleanup call", m.Driver)
	}
	for _, r := range m.Permissions {
		if !slices.Contains(d.created, r.Name) && !slices.Contains(d.optional, r.Name) {
			return fmt.Errorf("permissions: driver %s carries no %q", m.Driver, r.Name)
		}
	}
	return nil
}

// RunsOn reports why a Node of platform and Vandra version cannot run m:
// "" if it can, else "vandra" or "platform".
func (m *Manifest) RunsOn(platform, version string) string {
	if !m.vandra.Allows(version) {
		return "vandra"
	}
	if m.Run != nil {
		if _, ok := m.Run[platform]; !ok {
			return "platform"
		}
	}
	return ""
}
